//go:build windows || darwin

package systemtest

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/ee/agent/agenttest"
	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// needed skips the test unless this machine may be changed.
func needed(t *testing.T) {
	t.Helper()
	if os.Getenv("KUDURRU_AGENT_SYSTEM_TESTS") != "1" {
		t.Skip("KUDURRU_AGENT_SYSTEM_TESTS=1 is not set; this test changes the machine")
	}
	if !administrator() {
		t.Fatal("the system test needs administrator rights")
	}
}

// step runs one part. The parts build on each other, so the first failure ends the test;
// what was installed is removed all the same.
func step(t *testing.T, name string, f func(t *testing.T)) {
	t.Helper()
	if !t.Run(name, f) {
		t.FailNow()
	}
}

// program returns the agent's program in a folder that is not its place.
func program(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("KUDURRU_AGENT_PROGRAM"); p != "" {
		p, err := filepath.Abs(p)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	name := "kudurru-agent"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	dir := t.TempDir()
	out := filepath.Join(dir, name)
	// Both, as in the archive of a release: "install" on macOS takes the icon from beside itself.
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", dir, "../cmd/...") //nolint:gosec // G204: the programs of this test
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	return out
}

// world is a machine with the agent and a server for it.
type world struct {
	t      *testing.T
	agent  string // the program that the test runs
	server *agenttest.Server
	online bool // the DNS of the network works without the agent
}

func newWorld(t *testing.T, agent string) *world {
	t.Helper()
	_, err := resolve(t.Context(), public())
	if err != nil {
		t.Logf("not tested: whether the DNS of the network comes back, because it does not work now: %v", err)
	}
	return &world{t: t, agent: agent, server: newServer(t), online: err == nil}
}

// newServer starts a server on this machine.
func newServer(t *testing.T) *agenttest.Server {
	t.Helper()
	l, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := agenttest.New("https://" + l.Addr().String() + "/dns-query")
	t.Cleanup(s.Serve(l))
	return s
}

// link is an enrollment link for one device after the other.
func link(s *agenttest.Server) string { return s.Link(s.Token(agenttest.TokenOptions{MaxUses: 100})) }

// explain shows the log of the service after a failure. It names no secret, and the ones
// of this test end with it.
func (w *world) explain(state string) {
	if !w.t.Failed() {
		return
	}
	b, err := os.ReadFile(filepath.Join(state, "logs", "agent.log")) //nolint:gosec // G304: a fixed place
	if err != nil {
		w.t.Logf("the service has no log: %v", err)
		return
	}
	w.t.Logf("the end of the service's log:\n%s", b[max(0, len(b)-32<<10):])
}

type result struct {
	out  string
	code int
}

// run starts a program with administrator rights, the ones of the test.
func (w *world) run(stdin, name string, args ...string) result {
	w.t.Helper()
	// The context of a test has ended when it cleans up.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(w.t.Context()), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: programs of this test
	cmd.Stdin = strings.NewReader(stdin)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		w.t.Fatalf("%s: %v", name, err)
	}
	r := result{out.String(), cmd.ProcessState.ExitCode()}
	w.t.Logf("%s %s: exit %d\n%s", filepath.Base(name), strings.Join(hide(args), " "), r.code, r.out)
	return r
}

// hide keeps links out of the log of the test.
func hide(args []string) []string {
	out := slices.Clone(args)
	for i, a := range out {
		if j := strings.Index(a, deviceproto.LinkPrefix); j >= 0 {
			out[i] = a[:j] + "…"
		}
	}
	return out
}

// must is run for what has to work.
func (w *world) must(stdin, name string, args ...string) string {
	w.t.Helper()
	r := w.run(stdin, name, args...)
	if r.code != 0 {
		w.t.Fatalf("%s failed", filepath.Base(name))
	}
	return r.out
}

func (w *world) status() (ipc.Status, error) {
	ctx, cancel := context.WithTimeout(w.t.Context(), 10*time.Second)
	defer cancel()
	c, err := ipc.Dial(ctx, false)
	if err != nil {
		return ipc.Status{}, err
	}
	a, err := ipc.Do(ctx, c, ipc.Request{Op: ipc.OpStatus})
	if err != nil {
		return ipc.Status{}, err
	}
	if a.Status == nil {
		return ipc.Status{}, errors.New("no status")
	}
	return *a.Status, nil
}

// until waits for a state. It asks for names meanwhile, as the programs of a computer do:
// the agent learns from the answers that its settings have changed.
func (w *world) until(limit time.Duration, states ...ipc.State) ipc.Status {
	w.t.Helper()
	return w.untilStatus(limit, fmt.Sprint(states), func(s ipc.Status) bool { return slices.Contains(states, s.State) })
}

func (w *world) untilStatus(limit time.Duration, what string, ok func(ipc.Status) bool) ipc.Status {
	w.t.Helper()
	var last ipc.Status
	var err error
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		if last, err = w.status(); err == nil && ok(last) {
			return last
		}
		_, _ = resolve(w.t.Context(), unique("wait"))
	}
	w.t.Fatalf("not %s after %s: %+v, %v", what, limit, last, err)
	return last
}

var names int

// unique returns a name that nobody has asked for before, so no cache knows it.
func unique(what string) string {
	names++
	return fmt.Sprintf("%s-%d-%d.example.com", what, os.Getpid(), names)
}

// resolve asks the system, as every program does.
func resolve(ctx context.Context, name string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return net.DefaultResolver.LookupHost(ctx, name)
}

// protected checks that names of the system go to the server of the test.
func (w *world) protected() {
	w.t.Helper()
	name := unique("protected")
	var got []string
	var err error
	for range 10 {
		if got, err = resolve(w.t.Context(), name); err == nil {
			break
		}
		time.Sleep(time.Second)
	}
	if err != nil || !slices.Contains(got, agenttest.Answer) || !w.server.Saw(name) {
		w.t.Fatalf("%s: %v, %v; the server saw it: %v", name, got, err, w.server.Saw(name))
	}
}

// public returns a name that nobody has asked for before and that the internet knows. A name
// that does not exist would prove little: Windows says the same without any DNS server.
func public() string { return strings.TrimSuffix(unique("open"), "example.com") + "github.io" }

// open checks that names go to the DNS of the network again, and not to the server of the
// test.
func (w *world) open() {
	w.t.Helper()
	name := public()
	var got []string
	var err error
	for range 10 {
		if got, err = resolve(w.t.Context(), name); err == nil || !w.online {
			break
		}
		time.Sleep(time.Second)
	}
	if slices.Contains(got, agenttest.Answer) || w.server.Saw(name) {
		w.t.Fatalf("%s still went to the server: %v", name, got)
	}
	if w.online && err != nil {
		w.t.Fatalf("this machine has lost its DNS: %v", err)
	}
}

func (w *world) policy(f func(*deviceproto.Policy)) {
	w.server.SetPolicy(func(p *deviceproto.Policy, _ *deviceproto.Logging) { f(p) })
}

// finding looks for a code in the diagnosis.
func (w *world) finding(code string) *platform.Finding {
	w.t.Helper()
	r := w.run("", w.agent, "doctor", "--json")
	var answer struct {
		Findings []platform.Finding `json:"findings"`
		Result   string             `json:"result"`
		Fix      string             `json:"fix"`
	}
	b := []byte(r.out)
	if i := bytes.IndexByte(b, '{'); i >= 0 {
		b = b[i:]
	}
	if err := json.UnmarshalRead(io.LimitReader(bytes.NewReader(b), 1<<20), &answer); err != nil {
		w.t.Fatalf("doctor: %v", err)
	}
	for _, f := range answer.Findings {
		if f.Code == code {
			return &f
		}
	}
	return nil
}

// same compares two pictures of the DNS settings.
func same(t *testing.T, when, before, after string) {
	t.Helper()
	if before != after {
		t.Fatalf("%s the DNS settings differ.\nbefore:\n%s\nafter:\n%s", when, before, after)
	}
}

// The other user has no administrator rights. Where he is needed, this test program runs
// itself as him: "helper" with an output file, a word and its arguments.
func TestMain(m *testing.M) {
	if len(os.Args) > 3 && os.Args[1] == "helper" {
		out, code := helper(os.Args[3], os.Args[4:])
		if err := os.WriteFile(os.Args[2], []byte(out), 0o600); err != nil { //nolint:gosec // G703: the test names it
			os.Exit(99)
		}
		os.Exit(code)
	}
	os.Exit(m.Run())
}

// The exit codes of the helper. What was denied is not the same as what went wrong: a
// folder that does not exist protects nothing.
const (
	helperFailed = 1
	helperDenied = 5
)

// helper does what a user may try. Its arguments come from the test.
//
//nolint:gosec // G304, G703: whatever the test names
func helper(what string, args []string) (string, int) {
	say := func(err error) (string, int) {
		switch {
		case err == nil:
			return "ok", 0
		case errors.Is(err, fs.ErrPermission), errors.Is(err, ipc.ErrDenied):
			return err.Error(), helperDenied
		default:
			return err.Error(), helperFailed
		}
	}
	switch what {
	case "query": // address name: 0 when the server answers
		q := new(dns.Msg)
		q.SetQuestion(dns.Fqdn(args[1]), dns.TypeA)
		c := dns.Client{Net: "udp", Timeout: 3 * time.Second}
		_, _, err := c.Exchange(q, args[0])
		return say(err)
	case "hold": // address file: takes UDP and TCP until the file is gone
		pc, err := net.ListenPacket("udp4", args[0])
		if err != nil {
			return say(err)
		}
		l, err := net.Listen("tcp4", args[0])
		if err != nil {
			return say(err)
		}
		if err := os.WriteFile(args[1]+".held", nil, 0o600); err != nil {
			return say(err)
		}
		for end := time.Now().Add(5 * time.Minute); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
			if _, err := os.Stat(args[1]); err != nil {
				break
			}
		}
		_, _ = pc.Close(), l.Close()
		return say(nil)
	case "write": // path: 0 when an existing file can be opened for writing
		f, err := os.OpenFile(args[0], os.O_WRONLY, 0)
		if err == nil {
			err = f.Close()
		}
		return say(err)
	case "create": // path
		f, err := os.OpenFile(args[0], os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			err = errors.Join(f.Close(), os.Remove(args[0]))
		}
		return say(err)
	case "mkdir": // path
		return say(os.Mkdir(args[0], 0o700))
	case "list": // path
		_, err := os.ReadDir(args[0])
		return say(err)
	case "endpoint": // admin or status: 0 when it lets this user in
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, err := ipc.Dial(ctx, args[0] == "admin")
		if err == nil {
			err = c.Close()
		}
		return say(err)
	case "take": // tries to be the service: 0 when it can
		l, err := ipc.Listen(false)
		if err == nil {
			err = l.Close()
		}
		return say(err)
	case "run": // program arguments
		cmd := exec.Command(args[0], args[1:]...)
		b, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil {
			return say(err)
		}
		return string(b), cmd.ProcessState.ExitCode()
	default:
		return "unknown: " + what, 98
	}
}

// refused checks that the other user cannot do something, and that it is a matter of his
// rights. A program, a query and a taken endpoint only have to fail: they have codes and
// errors of their own.
func (w *world) refused(what string, args ...string) {
	w.t.Helper()
	switch r := w.asUser(what, args...); {
	case r.code == 0:
		w.t.Errorf("a normal user can: %s %q: %s", what, args, r.out)
	case r.code == helperDenied, r.code != 98 && r.code != 99 && slices.Contains([]string{"run", "query", "take"}, what):
	default:
		w.t.Errorf("a normal user was not refused, it went wrong: %s %q: %d %s", what, args, r.code, r.out)
	}
}

// allowed checks that he can.
func (w *world) allowed(what string, args ...string) string {
	w.t.Helper()
	r := w.asUser(what, args...)
	if r.code != 0 {
		w.t.Errorf("a normal user cannot: %s %q: %d %s", what, args, r.code, r.out)
	}
	return r.out
}
