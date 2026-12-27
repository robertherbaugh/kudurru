package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/api/runtimekinds"
	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/ee/devices"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/license"
	"github.com/robertherbaugh/kudurru/internal/runtimeowners"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/store/replication"
	"github.com/robertherbaugh/kudurru/internal/store/sqlite"
)

// fakePublication is a node that serves a revision.
type fakePublication struct {
	mu      sync.Mutex
	serves  uint64
	changed chan struct{}
}

func (p *fakePublication) publish(revision uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.serves = revision
	close(p.changed)
	p.changed = make(chan struct{})
}

func (p *fakePublication) subscribe() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.changed
}

func (p *fakePublication) served(a replication.Authority) (bool, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.serves >= a.Installed.Revision, false
}

func deviceRevision(n uint64) replication.Authority {
	return replication.Authority{Installed: replication.Generation{Revision: n}}
}

// TestDeviceCommitGroup: enrollments within the window go on without waiting for each
// other's publication, and the next group begins when the last one is served.
func TestDeviceCommitGroup(t *testing.T) {
	p := &fakePublication{changed: make(chan struct{})}
	g := &deviceCommitGroup{served: p.served, changed: p.subscribe, window: 50 * time.Millisecond}
	enter := func(limit time.Duration) error {
		ctx, cancel := context.WithTimeout(t.Context(), limit)
		defer cancel()
		_, err := g.enter(ctx, nil)
		return err
	}
	for i := range uint64(5) {
		if err := enter(time.Second); err != nil {
			t.Fatal("an enrollment waited inside the window", err)
		}
		g.leave(deviceRevision(i+1), true)
	}
	time.Sleep(60 * time.Millisecond)
	if err := enter(50 * time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("a commit after the window made the publication in preparation obsolete:", err)
	}
	p.publish(4)
	if err := enter(20 * time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("the last commit of the group is not served yet:", err)
	}
	go func() { time.Sleep(20 * time.Millisecond); p.publish(5) }()
	if err := enter(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	// A command that changed nothing opens no group.
	g.leave(deviceRevision(9), false)
	time.Sleep(60 * time.Millisecond)
	if err := enter(20 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	// One at a time, and a waiter that gives up does not keep the turn.
	if err := enter(20 * time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("two at the same time", err)
	}
	g.leave(replication.Authority{}, false)
	if err := enter(20 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	g.leave(replication.Authority{}, false)
}

// TestDeviceGroupGivesWay: the request of an administrator ends a group early, and the next
// commit waits for his answer, but not for the requests that came later and not for ever.
func TestDeviceGroupGivesWay(t *testing.T) {
	p := &fakePublication{changed: make(chan struct{})}
	g := &deviceCommitGroup{served: p.served, changed: p.subscribe, window: time.Hour}
	enter := func() <-chan time.Time {
		out := make(chan time.Time, 1)
		go func() {
			if mine, err := g.enter(t.Context(), nil); !mine || err != nil {
				t.Error("the turn never came", err)
			}
			out <- time.Now()
		}()
		return out
	}
	waits := func(turn <-chan time.Time, why string) {
		t.Helper()
		select {
		case <-turn:
			t.Fatal(why)
		case <-time.After(50 * time.Millisecond):
		}
	}
	admin := func(method string) (answer func()) {
		in, out, ended := make(chan struct{}), make(chan struct{}), make(chan struct{})
		handler := g.admins.track(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { close(in); <-out }))
		go func() {
			defer close(ended)
			handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(method, "/api/v1/settings", nil))
		}()
		<-in
		return func() { close(out); <-ended }
	}

	<-enter()
	g.leave(deviceRevision(1), true)
	read := admin(http.MethodGet)
	<-enter()
	g.leave(deviceRevision(2), true)
	read()

	first := admin(http.MethodPatch)
	turn := enter()
	waits(turn, "a commit made the publication obsolete that an administrator waits for")
	p.publish(2)
	waits(turn, "a commit came between an administrator's publication and his own commit")
	later := admin(http.MethodPost)
	first()
	<-turn // later has no answer yet
	g.leave(deviceRevision(3), true)
	p.publish(3)
	start := time.Now()
	if waited := (<-enter()).Sub(start); waited < deviceGroupYield {
		t.Fatalf("waited %v for a request without an answer, want %v", waited, deviceGroupYield)
	}
	g.leave(deviceRevision(4), true)
	later()
	if g.admins.any() {
		t.Fatal("a request with an answer still counts")
	}
}

// TestDeviceGroupSharesCommits: the machines that arrive during a commit share the next
// one, whoever gives up before that is not in it, and whoever gives up later still learns
// what became of its command.
func TestDeviceGroupSharesCommits(t *testing.T) {
	type commit struct {
		commands []*deviceCommand
		finish   chan struct{}
	}
	commits := make(chan commit)
	var revision uint64
	g := &deviceCommitGroup{
		served:  func(replication.Authority) (bool, bool) { return true, false },
		changed: func() <-chan struct{} { return nil },
		window:  time.Minute,
		commit: func(commands []*deviceCommand) (replication.Authority, bool) {
			c := commit{commands: commands, finish: make(chan struct{})}
			commits <- c
			<-c.finish
			revision++
			for _, c := range commands {
				c.target, c.changed = deviceRevision(revision), true
				close(c.done)
			}
			return deviceRevision(revision), true
		},
	}
	type result struct {
		c   *deviceCommand
		err error
	}
	start := func(ctx context.Context) (*deviceCommand, <-chan result) {
		c, out := &deviceCommand{done: make(chan struct{})}, make(chan result, 1)
		go func() { out <- result{c, g.run(ctx, c)} }()
		return c, out
	}
	waiting := func(want int) {
		t.Helper()
		eventually(t, 10*time.Second, "the commands wait", func() bool {
			g.mu.Lock()
			defer g.mu.Unlock()
			return len(g.waiting) == want
		})
	}

	_, first := start(t.Context())
	running := <-commits
	if len(running.commands) != 1 {
		t.Fatalf("the first commit has %d commands", len(running.commands))
	}
	impatient, giveUp := context.WithCancel(t.Context())
	_, gone := start(impatient)
	late, leave := context.WithCancel(t.Context())
	lateCommand, lateResult := start(late)
	waiting(2)
	var rest []<-chan result
	for range deviceGroupSize {
		_, out := start(t.Context())
		rest = append(rest, out)
	}
	waiting(deviceGroupSize + 2)
	giveUp()
	if r := <-gone; !errors.Is(r.err, context.Canceled) || r.c.changed {
		t.Fatalf("a command that nobody has begun: %+v", r)
	}
	close(running.finish)
	if r := <-first; r.err != nil || r.c.target != deviceRevision(1) {
		t.Fatalf("the first command: %+v", r)
	}

	running = <-commits
	if len(running.commands) != deviceGroupSize || running.commands[0] != lateCommand {
		t.Fatalf("the second commit has %d commands", len(running.commands))
	}
	leave()
	select {
	case r := <-lateResult:
		t.Fatalf("a command left while its commit was running: %+v", r)
	case <-time.After(20 * time.Millisecond):
	}
	close(running.finish)
	if r := <-lateResult; r.err != nil || r.c.target != deviceRevision(2) {
		t.Fatalf("the late command: %+v", r)
	}
	running = <-commits
	if len(running.commands) != 1 {
		t.Fatalf("the third commit has %d commands", len(running.commands))
	}
	close(running.finish)
	for _, out := range rest {
		if r := <-out; r.err != nil || !r.c.changed {
			t.Fatalf("a command of the group: %+v", r)
		}
	}
	waiting(0)
}

// TestDeviceCommandsInOneTransaction runs commands against a real store: each sees what the
// ones before it wrote, one that changes nothing is alone with its answer, and one that
// fails after a write takes nobody with it.
func TestDeviceCommandsInOneTransaction(t *testing.T) {
	scheme, err := runtimekinds.NewScheme()
	if err != nil {
		t.Fatal(err)
	}
	s, err := sqlite.Open(filepath.Join(t.TempDir(), sqlite.FileName), sqlite.Options{Scheme: scheme, InternalKinds: privateStoreKinds(), ValidateReplicaEntry: runtimeowners.ValidateEntry, ValidateReplicaImage: runtimeowners.ValidateImage})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	writer, err := s.WriterToken()
	if err != nil {
		t.Fatal(err)
	}
	transactions := 0
	var refuse error // by the check of the last command, at the commit
	transact := func(run func(context.Context, *config.Config, *sqlite.CommandTx) error) (replication.Authority, bool, error) {
		transactions++
		before := s.Authority()
		err := s.Command(sqlite.WithWriterToken(t.Context(), writer), writer.Term(), func(ctx context.Context, tx *sqlite.CommandTx) error {
			return run(ctx, &config.Config{}, tx)
		})
		return s.Authority(), s.Authority() != before, err
	}
	key := func(name string) store.Key { return store.Key{Kind: devicev1.KindDevice, Name: name} }
	create := func(name string) func(context.Context, devices.Tx) error {
		return func(ctx context.Context, tx devices.Tx) error {
			_, err := tx.Apply(ctx, &devicev1.Device{
				TypeMeta:   metav1.TypeMeta{APIVersion: public.GroupVersion.String(), Kind: devicev1.KindDevice},
				ObjectMeta: metav1.ObjectMeta{Name: name},
				Spec: devicev1.DeviceSpec{Name: name, State: devicev1.StateActive, Kind: devicev1.DeviceKindAgent, Platform: "linux", Group: "default/default", EnrolledVia: devicev1.ViaFile, EnrolledAt: metav1.Now(),
					Credentials: []devicev1.DeviceCredential{{ID: name, Form: devicev1.FormHeader, SHA256: strings.Repeat("ab", 32), CreatedAt: metav1.Now()}}},
			}, store.ApplyOptions{Manager: store.ManagerAPI, CreateOnly: true})
			return err
		}
	}
	names := func(ctx context.Context, tx devices.Tx) string {
		t.Helper()
		list, err := tx.List(ctx, devicev1.KindDevice, store.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, o := range list.Items {
			out = append(out, o.GetName())
		}
		return strings.Join(out, " ")
	}
	run := func(fns ...func(context.Context, devices.Tx) error) []*deviceCommand {
		commands := make([]*deviceCommand, len(fns))
		for i, fn := range fns {
			commands[i] = &deviceCommand{fn: fn, request: context.WithValue(t.Context(), deviceTestKey{}, i), done: make(chan struct{})}
		}
		transactions = 0
		commitCommands(commands, transact)
		for i, c := range commands {
			select {
			case <-c.done:
			default:
				t.Fatalf("command %d did not end", i)
			}
		}
		return commands
	}
	stored := func(want string) {
		t.Helper()
		list, err := s.List(t.Context(), devicev1.KindDevice, store.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, o := range list.Items {
			out = append(out, o.GetName())
		}
		if got := strings.Join(out, " "); got != want {
			t.Fatalf("stored: %q, want %q", got, want)
		}
	}
	show := func(c *deviceCommand) string {
		return fmt.Sprintf("{staged %t, changed %t, failed %v, err %v}", c.staged, c.changed, c.failed, c.err)
	}
	const a, b, c, d = "aaaaaaaaaaaa", "bbbbbbbbbbbb", "cccccccccccc", "dddddddddddd"

	var saw string
	got := run(create(b), func(ctx context.Context, tx devices.Tx) error {
		saw = names(ctx, tx)
		return devices.ErrUnchanged
	}, create(a), func(ctx context.Context, tx devices.Tx) error {
		if ctx.Value(deviceTestKey{}) != 3 {
			t.Error("the command has not the values of its own request")
		}
		saw += "; " + names(ctx, tx)
		if err := tx.Delete(ctx, key(b), store.DeleteOptions{Manager: store.ManagerAPI}); err != nil {
			return err
		}
		saw += "; " + names(ctx, tx)
		return nil
	})
	if want := b + "; " + a + " " + b + "; " + a; saw != want {
		t.Errorf("the commands saw %q, want %q", saw, want)
	}
	for i, c := range got {
		if c.err != nil || !c.changed || c.staged == (i == 1) || errors.Is(c.failed, devices.ErrUnchanged) != (i == 1) {
			t.Errorf("command %d: %s", i, show(c))
		}
	}
	if transactions != 1 {
		t.Errorf("%d transactions, want 1", transactions)
	}
	stored(a)

	// The second one is refused by the store, which ends a transaction for good.
	got = run(create(b), create(a), create(c))
	if got[0].err != nil || got[2].err != nil || !got[2].staged || got[1].err == nil || got[1].staged || !errors.Is(got[1].failed, store.ErrConflict) || transactions != 2 {
		t.Errorf("after %d transactions: %s, %s, %s", transactions, show(got[0]), show(got[1]), show(got[2]))
	}
	stored(a + " " + b + " " + c)

	// Nothing changed at all: no commit.
	before := s.Authority()
	got = run(func(context.Context, devices.Tx) error { return devices.ErrUnchanged })
	if got[0].changed || !errors.Is(got[0].failed, devices.ErrUnchanged) || s.Authority() != before {
		t.Errorf("a command without a change: %s", show(got[0]))
	}

	// More conditions than one transaction of the store takes, and the last one fails.
	refuse = errLicenseChanged
	var many []func(context.Context, devices.Tx) error
	for range sqlite.MaxCommitChecks + 1 {
		many = append(many, func(_ context.Context, tx devices.Tx) error {
			if err := tx.(commitChecker).RequireCommitCheck(func(context.Context) error { return nil }); err != nil {
				return err
			}
			return devices.ErrUnchanged
		})
	}
	many = append(many, func(ctx context.Context, tx devices.Tx) error {
		if err := tx.(commitChecker).RequireCommitCheck(func(context.Context) error { return refuse }); err != nil {
			return err
		}
		return create(d)(ctx, tx)
	})
	if last := run(many...)[len(many)-1]; !errors.Is(last.err, refuse) || last.changed {
		t.Errorf("a commit whose condition fails: %s", show(last))
	}
	stored(a + " " + b + " " + c)
	refuse = nil
	if last := run(many...)[len(many)-1]; last.err != nil || !last.changed {
		t.Errorf("a commit whose conditions hold: %s", show(last))
	}
	stored(a + " " + b + " " + c + " " + d)
}

type deviceTestKey struct{}

// deviceLicenseTx is a Tx of SQLite as far as the license uses it.
type deviceLicenseTx struct {
	devices.Tx
	check func(context.Context) error
}

func (t *deviceLicenseTx) RequireCommitCheck(check func(context.Context) error) error {
	t.check = check
	return nil
}

// deviceCountTx is one of Kubernetes: its count comes from the API server.
type deviceCountTx struct {
	devices.Tx
	live, asked int
}

func (t *deviceCountTx) CountSeats(context.Context, int) (int, error) { t.asked++; return t.live, nil }

func TestDeviceLicense(t *testing.T) {
	sign := trustTestKey(t)
	key := func(nodes, seats int) string {
		return sign(license.Claims{Plan: license.PlanEnterprise, Nodes: nodes, Devices: seats, Features: []license.Feature{license.FeatureDevices}})
	}
	m, err := newLicenseManager()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Set(key(2, 100), "test"); err != nil {
		t.Fatal(err)
	}
	var nodes atomic.Int32
	nodes.Store(2)
	var failure error
	l := newDeviceLicense(m, func(context.Context) (int, error) { return int(nodes.Load()), failure })
	recount := func() { l.mu.Lock(); defer l.mu.Unlock(); l.until = time.Time{} }

	// SQLite: the commit is bound to the license that was checked.
	tx := &deviceLicenseTx{}
	if err := l.CheckNew(t.Context(), tx, 99); err != nil || tx.check == nil || tx.check(t.Context()) != nil {
		t.Fatal(err)
	}
	if err := l.CheckNew(t.Context(), &deviceLicenseTx{}, 100); !errors.Is(err, license.ErrDeviceLimit) {
		t.Fatal(err)
	}
	if err := m.Set(key(2, 50), "test"); err != nil {
		t.Fatal(err)
	}
	if err := tx.check(t.Context()); !errors.Is(err, errLicenseChanged) {
		t.Fatal("the commit goes on although the license was replaced:", err)
	}

	// Over the node limit, which is also a lapsed license of a cluster.
	nodes.Store(3)
	if err := l.CheckNodes(t.Context()); err != nil {
		t.Fatal("counted again too early", err)
	}
	recount()
	if err := l.CheckNodes(t.Context()); !errors.Is(err, license.ErrNodeLimit) {
		t.Fatal(err)
	}
	if err := l.CheckNew(t.Context(), tx, 0); !errors.Is(err, license.ErrNodeLimit) {
		t.Fatal(err)
	}
	// A list of nodes that cannot be read refuses nobody.
	unknown := newDeviceLicense(m, func(context.Context) (int, error) { return 0, errors.New("no store") })
	if err := unknown.CheckNew(t.Context(), tx, 0); err != nil {
		t.Fatal(err)
	}

	// Kubernetes: near the limit the store counts, because this replica may not have seen
	// what the others enrolled.
	nodes.Store(1)
	recount()
	if err := m.Set(key(2, 100), "test"); err != nil {
		t.Fatal(err)
	}
	far := &deviceCountTx{live: 100}
	if err := l.CheckNew(t.Context(), far, 10); err != nil || far.asked != 0 {
		t.Fatal(err, far.asked)
	}
	near := &deviceCountTx{live: 100}
	if err := l.CheckNew(t.Context(), near, 60); !errors.Is(err, license.ErrDeviceLimit) || near.asked != 1 {
		t.Fatal(err, near.asked)
	}
	free := &deviceCountTx{live: 60}
	if err := l.CheckNew(t.Context(), free, 100); err != nil { // others were revoked
		t.Fatal(err)
	}
}

// TestDevicesWithoutEncryptionKey: the node starts, and what needs the key says so.
func TestDevicesWithoutEncryptionKey(t *testing.T) {
	cfg := devicesConfig(t)
	d, err := newDeviceRuntime(deviceRuntimeOptions{Config: cfg, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.mount(nil, "default", nil); err != nil {
		t.Fatal(err)
	}
	if d.api() != nil || d.agent != nil {
		t.Fatal("devices are offered although nothing can be derived")
	}
	on := *cfg
	on.Devices.Enabled = true
	d.apply(&on)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = d.listener.run(ctx) }()
	eventually(t, 5*time.Second, "the reason", func() bool { return d.listener.State().State == api.DeviceListenerFailed })
	messages := d.messages(t.Context())
	if len(messages) != 1 || messages[0].Reason != devices.ReasonListenerFailed {
		t.Fatalf("%+v", messages)
	}
}
