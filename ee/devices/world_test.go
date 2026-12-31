package devices

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/audit"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/devicestatus"
	"github.com/robertherbaugh/kudurru/internal/devicetls"
	"github.com/robertherbaugh/kudurru/internal/license"
	"github.com/robertherbaugh/kudurru/internal/store"
)

// The examples of dev-docs/device-agent.md 5 belong together: one encryption key, one
// instance, one laptop.
const (
	specInstance = "6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914"
	specPin      = "sha256/ZX9bW/aC4RkfWwf9CpQ6Jbh12SyHGhUxOGJRJLIyvdI="
	specFirst    = "kdd_k7q2mfa5xw3c_ICEiIyQlJicoKSorLC0uLzAxMjM0NTY3ODk6Ozw9Pj8"
	specSecond   = "kdd_r5dy7gsu4mqe_YGFiY2RlZmdoaWprbG1ub3BxcnN0dXZ3eHl6e3x9fn8"
	specToken    = "kde_t4m6zqp2hd7n_QEFCQ0RFRkdISUpLTE1OT1BRUlNUVVZXWFlaW1xdXl8" //nolint:gosec // G101: the example of the specification
	specMachine  = "4c4c4544-0042-3510-8052-b4c04f564433"
	specID       = "k7q2mfa5xw3c"
	specTokenID  = "t4m6zqp2hd7n" //nolint:gosec // G101: an ID
)

var (
	specKey, _ = hex.DecodeString("000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	specTime   = time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
	laptop     = netip.MustParseAddr("192.168.1.57")
	admin      = api.DeviceCaller{Name: "admin", Key: "User:1:admin", Approver: true}
	dana       = api.DeviceCaller{Name: "dana", Key: "User:2:dana"}
)

const specSettings = `
devices:
  enabled: true
  instance: 6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914
  endpoints:
    - {id: home, dns: "https://192.168.1.10:8443/dns-query", scope: lan}
    - {id: away, dns: "https://dns.home.example:8443/dns-query", scope: public}
  enrollment:
    dashboardURL: https://dns.home.example
`

// world is a server in memory: the store, the license, the settings and the clock.
// With kube set it behaves like Kubernetes: each write takes effect at once and
// ErrConflict runs the command again; else like SQLite, all or nothing.
type world struct {
	t       *testing.T
	service *Service
	handler http.Handler

	writer sync.Mutex // one command at a time
	mu     sync.Mutex // the fields below
	stored map[store.Key]store.Object
	frozen map[store.Object]string // every object that was handed out, as JSON
	last   int                     // resourceVersion
	kube   bool
	// broken is asked before each write; an error is that of the store.
	broken func(write string) error

	commits  int
	audits   []audit.Event
	commands []Command
	runErr   error           // of the next Run, before fn
	denied   map[string]bool // verbs that the second check refuses

	cfg     *config.Config
	now     time.Time
	seats   int // 0: the license covers no devices
	nodes   error
	log     bytes.Buffer
	status  *devicestatus.Registry
	others  []NodeStatus
	forgot  []string
	options HandlerOptions
}

func settings(t *testing.T, doc string) *config.Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kudurru.yaml")
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// newWorld starts a server with the settings of the examples, 100 seats and the client
// group default/default. change may change its options.
func newWorld(t *testing.T, change ...func(*Options)) *world {
	t.Helper()
	w := &world{
		t: t, stored: map[store.Key]store.Object{}, frozen: map[store.Object]string{}, cfg: settings(t, specSettings), now: specTime, seats: 100,
		denied: map[string]bool{},
	}
	w.status = devicestatus.New(devicestatus.Options{Public: func(id string) bool {
		return slices.ContainsFunc(w.settings().DeviceEndpoints(), func(e deviceproto.Endpoint) bool { return e.ID == id && e.Scope == deviceproto.ScopePublic })
	}})
	w.add(&v1alpha1.ClientGroup{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "default"}})
	opts := Options{
		Runner: w, Reader: w, License: fakeLicense{w}, Key: specKey, Version: "0.3.0",
		Settings: func(context.Context) (*config.Config, error) { return w.settings(), nil },
		Instance: func(context.Context) (string, error) { return specInstance, nil },
		Pins:     func() []string { return []string{specPin} },
		Status: func(context.Context) []NodeStatus {
			return append([]NodeStatus{{Node: "dns1", Devices: w.status.Snapshot()}}, w.others...)
		},
		Forget:     func(id string) { w.forgot = append(w.forgot, id); w.status.Forget(id) },
		Now:        w.clock,
		Logger:     slog.New(slog.NewTextHandler(lockedWriter{w}, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Interfaces: func() ([]netip.Addr, error) { return nil, nil },
		Lookup:     func(context.Context, string) ([]netip.Addr, error) { return nil, errors.New("no such host") },
	}
	for _, f := range change {
		f(&opts)
	}
	var err error
	if w.service, err = New(opts); err != nil {
		t.Fatal(err)
	}
	w.options = HandlerOptions{
		Service: w.service, Node: "dns1",
		Seen:   func(id string, from netip.Addr) { w.status.Touch(id, from, "", w.clock()) },
		Report: func(id string, r deviceproto.Status) { w.status.Report(id, r, w.clock()) },
	}
	w.serve()
	t.Cleanup(w.audit)
	return w
}

// serve makes the handler from w.options.
func (w *world) serve() {
	w.t.Helper()
	h, err := NewHandler(w.options)
	if err != nil {
		w.t.Fatal(err)
	}
	w.handler = h
}

// audit runs at the end of every test: nobody changed an object of the store in place,
// and no secret, digest or code went into an audit event or the log.
func (w *world) audit() {
	for o, want := range w.frozen {
		if got, _ := json.Marshal(o); string(got) != want {
			w.t.Errorf("an object of the store was changed in place:\n%s\n%s", want, got)
		}
	}
	events, _ := json.Marshal(w.audits)
	for where, text := range map[string]string{"an audit event": string(events), "the log": w.log.String()} {
		for _, mark := range []string{"kde_", "kdd_", "kdd-", "kdl1_", "sha256", "SHA256", "machineHash"} {
			if strings.Contains(text, mark) {
				w.t.Errorf("%s holds %q: %s", where, mark, text)
			}
		}
	}
}

type lockedWriter struct{ w *world }

func (l lockedWriter) Write(b []byte) (int, error) {
	l.w.mu.Lock()
	defer l.w.mu.Unlock()
	return l.w.log.Write(b)
}

func (w *world) clock() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.now
}

func (w *world) wait(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = w.now.Add(d)
}

func (w *world) settings() *config.Config {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg
}

func (w *world) configure(change func(*config.Config)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	next := *w.cfg
	change(&next)
	w.cfg = &next
}

type fakeLicense struct{ w *world }

func (l fakeLicense) Status() license.Status {
	st := license.Status{State: license.StateActive, Plan: license.PlanBusiness, Nodes: 1, Devices: l.w.seats}
	if l.w.seats > 0 {
		st.Features = []license.Feature{license.FeatureDevices}
	}
	return st
}

func (l fakeLicense) CheckNew(ctx context.Context, tx Tx, counted int) error {
	if _, ok := tx.(*memoryTx); !ok {
		return fmt.Errorf("the license got %T, not the Tx of its Runner", tx)
	}
	return errors.Join(l.Status().CheckDevices(counted), l.CheckNodes(ctx))
}

func (l fakeLicense) CheckNodes(context.Context) error { return l.w.nodes }

// add stores an object without a command.
func (w *world) add(o store.Object) store.Object {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.save(w.stored, o)
}

func (w *world) save(to map[store.Key]store.Object, o store.Object) store.Object {
	o = o.DeepCopyObject().(store.Object)
	w.last++
	o.SetResourceVersion(strconv.Itoa(w.last))
	if o.GetUID() == "" {
		o.SetUID(types.UID("uid-" + strconv.Itoa(w.last)))
		o.SetCreationTimestamp(metav1.NewTime(w.now))
	}
	to[store.KeyOf(o)] = o
	data, _ := json.Marshal(o)
	w.frozen[o] = string(data)
	return o
}

// Run implements Runner.
func (w *world) Run(ctx context.Context, command Command, fn func(context.Context, Tx) error) error {
	w.writer.Lock()
	defer w.writer.Unlock()
	w.mu.Lock()
	w.commands = append(w.commands, command)
	err := w.runErr
	w.runErr = nil
	for _, v := range command.Verbs {
		if w.denied[v] {
			err = api.DeviceError(http.StatusForbidden, api.KeyForbidden, "missing permission", "", 0)
		}
	}
	w.mu.Unlock()
	if err != nil {
		return err
	}
	for try := 1; ; try++ {
		tx := &memoryTx{w: w, view: w.stored}
		if !w.kube {
			tx.view = maps.Clone(w.stored)
		}
		err := fn(ctx, tx)
		if w.kube && errors.Is(err, store.ErrConflict) && try < 5 {
			continue
		}
		if err == nil && tx.lost != nil {
			err = tx.lost
		}
		if err != nil {
			return err
		}
		w.mu.Lock()
		if !w.kube {
			w.stored = tx.view
			w.audits = append(w.audits, tx.audits...)
			w.commits++
		}
		w.mu.Unlock()
		return nil
	}
}

type memoryTx struct {
	w      *world
	view   map[store.Key]store.Object
	audits []audit.Event
	lost   error // SQLite: after an error of a write nothing can be committed
}

func (tx *memoryTx) Get(_ context.Context, key store.Key, into store.Object) error {
	return tx.w.read(tx.view, key, into)
}

func (tx *memoryTx) List(_ context.Context, kind store.Kind, _ store.ListOptions) (store.ObjectList, error) {
	return tx.w.list(tx.view, kind), nil
}

// write runs one write with the rules of the drivers.
func (tx *memoryTx) write(name string, do func() error) error {
	tx.w.mu.Lock()
	defer tx.w.mu.Unlock()
	if tx.lost != nil {
		return tx.lost
	}
	err := error(nil)
	if tx.w.broken != nil {
		err = tx.w.broken(name)
	}
	if err == nil {
		err = do()
	}
	if err != nil && !tx.w.kube {
		tx.lost = fmt.Errorf("the transaction is lost: %w", err)
	}
	if err == nil && tx.w.kube {
		tx.w.commits++
	}
	return err
}

func (tx *memoryTx) Apply(_ context.Context, o store.Object, opts store.ApplyOptions) (store.Object, error) {
	var out store.Object
	key := store.KeyOf(o)
	err := tx.write("apply "+key.String(), func() error {
		have, ok := tx.view[key]
		switch {
		case opts.Manager != store.ManagerAPI:
			return fmt.Errorf("manager %q", opts.Manager)
		case ok && opts.CreateOnly, !ok && !opts.CreateOnly, ok && have.GetResourceVersion() != opts.ExpectedResourceVersion:
			return store.ErrConflict
		case ok && store.ManagedBy(have) != "" && store.ManagedBy(have) != opts.Manager:
			return &store.ErrManagedBy{}
		}
		o = o.DeepCopyObject().(store.Object)
		if ok {
			o.SetUID(have.GetUID())
			o.SetCreationTimestamp(have.GetCreationTimestamp())
		}
		store.SetManagedBy(o, opts.Manager)
		out = tx.w.save(tx.view, o)
		return nil
	})
	return out, err
}

func (tx *memoryTx) Delete(_ context.Context, key store.Key, opts store.DeleteOptions) error {
	return tx.write("delete "+key.String(), func() error {
		have, ok := tx.view[key]
		if !ok {
			return store.ErrNotFound
		}
		if opts.ExpectedUID == "" || opts.ExpectedResourceVersion == "" {
			return errors.New("a deletion without preconditions")
		}
		if err := store.CheckDeletePreconditions(have, opts); err != nil {
			return err
		}
		delete(tx.view, key)
		return nil
	})
}

func (tx *memoryTx) RecordAudit(_ context.Context, e audit.Event) error {
	return tx.write("audit "+e.Action, func() error {
		if tx.w.kube {
			tx.w.audits = append(tx.w.audits, e)
			return nil
		}
		tx.audits = append(tx.audits, e)
		return nil
	})
}

func (w *world) read(from map[store.Key]store.Object, key store.Key, into store.Object) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	o, ok := from[key]
	if !ok {
		return store.ErrNotFound
	}
	switch into := into.(type) {
	case *devicev1.Device:
		*into = *o.(*devicev1.Device).DeepCopy()
	case *devicev1.DeviceToken:
		*into = *o.(*devicev1.DeviceToken).DeepCopy()
	case *v1alpha1.ClientGroup:
		*into = *o.(*v1alpha1.ClientGroup).DeepCopy()
	default:
		return fmt.Errorf("read into %T", into)
	}
	return nil
}

func (w *world) list(from map[store.Key]store.Object, kind store.Kind) store.ObjectList {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := store.ObjectList{}
	for key, o := range from {
		if key.Kind == kind {
			out.Items = append(out.Items, o)
		}
	}
	slices.SortFunc(out.Items, func(a, b store.Object) int { return strings.Compare(a.GetName(), b.GetName()) })
	return out
}

// Get implements Reader.
func (w *world) Get(_ context.Context, key store.Key, into store.Object) error {
	return w.read(w.serving(), key, into)
}

// List implements Reader.
func (w *world) List(_ context.Context, kind store.Kind, _ store.ListOptions) (store.ObjectList, error) {
	return w.list(w.serving(), kind), nil
}

func (w *world) serving() map[store.Key]store.Object {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.kube {
		return maps.Clone(w.stored)
	}
	return w.stored
}

// DeviceByCredential implements Reader.
func (w *world) DeviceByCredential(_ context.Context, id string) (*devicev1.Device, error) {
	for _, o := range w.list(w.serving(), kindDevice).Items {
		if d := o.(*devicev1.Device); credentialOf(d, id) != nil {
			return d, nil
		}
	}
	return nil, store.ErrNotFound
}

func (w *world) devices() []*devicev1.Device {
	list, _ := readDevices(context.Background(), w)
	return list
}

func (w *world) device(id string) *devicev1.Device {
	w.t.Helper()
	d := &devicev1.Device{}
	if err := w.Get(context.Background(), store.Key{Kind: kindDevice, Name: id}, d); err != nil {
		w.t.Fatalf("device %s: %v", id, err)
	}
	return d
}

func (w *world) token(id string) *devicev1.DeviceToken {
	w.t.Helper()
	d := &devicev1.DeviceToken{}
	if err := w.Get(context.Background(), store.Key{Kind: kindToken, Name: id}, d); err != nil {
		w.t.Fatalf("token %s: %v", id, err)
	}
	return d
}

func (w *world) actions() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := []string{}
	for _, e := range w.audits {
		out = append(out, e.Action)
	}
	return out
}

func (w *world) committed() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.commits
}

// addToken stores a token and returns its secret.
func (w *world) addToken(spec devicev1.DeviceTokenSpec) string {
	wire, _ := devicecred.NewToken()
	return w.addTokenWire(wire, spec)
}

func (w *world) addTokenWire(wire string, spec devicev1.DeviceTokenSpec) string {
	w.t.Helper()
	id, _, _ := devicecred.ParseToken(wire)
	spec.SHA256 = devicecred.Hash(wire)
	if spec.Group == "" && spec.Device == "" {
		spec.Group = "default/default"
	}
	t := &devicev1.DeviceToken{ObjectMeta: metav1.ObjectMeta{Name: id}, Spec: spec}
	if err := t.Validate(); err != nil {
		w.t.Fatal(err)
	}
	w.add(t)
	return wire
}

func after(d time.Duration) *metav1.Time {
	t := metav1.NewTime(specTime.Add(d))
	return &t
}

// machine is a laptop with its credential.
type machine struct {
	host, platform, id string
	credential         string
	from               netip.Addr
}

func newMachine(host string) *machine {
	wire, _ := devicecred.Generate(devicecred.FormHeader)
	return &machine{host: host, platform: "linux", id: "machine of " + host, credential: wire, from: laptop}
}

func (m *machine) request(activation deviceproto.Activation) deviceproto.EnrollRequest {
	p, _ := devicecred.FromHeaderValue(m.credential)
	return deviceproto.EnrollRequest{
		Credential: deviceproto.NewCredential{ID: p.ID, SHA256: devicecred.Hash(m.credential)}, Activation: activation,
		Device: deviceproto.DeviceFacts{
			Hostname: m.host, Platform: deviceproto.Platform(m.platform), OSVersion: "10.0.26200", Arch: "amd64", AgentVersion: "0.3.0",
			Machine: deviceproto.MachineHash(specInstance, m.id),
		},
	}
}

func (m *machine) deviceID() string {
	p, _ := devicecred.FromHeaderValue(m.credential)
	return p.ID
}

// answer is one reply of the agent API.
type answer struct {
	t      *testing.T
	status int
	header http.Header
	body   []byte
}

func (a answer) key() deviceproto.ErrorKey { return deviceproto.DecodeError(a.body).Key }

func (a answer) want(status int, key deviceproto.ErrorKey) answer {
	a.t.Helper()
	if a.status != status || a.key() != key {
		a.t.Fatalf("got %d %s, want %d %s", a.status, a.body, status, key)
	}
	return a
}

func (a answer) into(v any) {
	a.t.Helper()
	if err := deviceproto.DecodeStrict(a.body, v); err != nil {
		a.t.Fatalf("the agent would drop %s: %v", a.body, err)
	}
}

func (a answer) enrolled(status int) deviceproto.EnrollReply {
	a.t.Helper()
	a.want(status, "")
	var r deviceproto.EnrollReply
	a.into(&r)
	return r
}

type request struct {
	method, path string
	auth         string // bearer
	body         any
	from         netip.Addr
	header       map[string]string // "" removes one
}

// call sends one request to the handler.
func (w *world) call(r request) answer {
	w.t.Helper()
	var body io.Reader = http.NoBody
	switch b := r.body.(type) {
	case nil:
	case string:
		body = strings.NewReader(b)
	default:
		data, err := deviceproto.Encode(b)
		if err != nil {
			w.t.Fatal(err)
		}
		body = bytes.NewReader(data)
	}
	req := httptest.NewRequest(r.method, deviceproto.BasePath+r.path, body)
	from := r.from
	if !from.IsValid() {
		from = laptop
	}
	req.RemoteAddr = netip.AddrPortFrom(from, 40000).String()
	if r.auth != "" {
		req.Header.Set("Authorization", "Bearer "+r.auth)
	}
	if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(deviceproto.HeaderFormat, "1")
	for k, v := range r.header {
		if v == "" {
			req.Header.Del(k)
			continue
		}
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	w.handler.ServeHTTP(rec, req)
	out := answer{t: w.t, status: rec.Code, header: rec.Header(), body: rec.Body.Bytes()}
	if out.header.Get("Cache-Control") != "no-store" {
		w.t.Errorf("%s %s: Cache-Control %q", r.method, r.path, out.header.Get("Cache-Control"))
	}
	if out.header.Get("Access-Control-Allow-Origin") != "" {
		w.t.Error("a CORS header")
	}
	if out.status >= 400 && out.status != 404 && out.status != 405 {
		if k := out.key(); k.Status() != out.status {
			w.t.Errorf("status %d with the key %s", out.status, k)
		}
		if limited := out.status == http.StatusTooManyRequests; limited && out.header.Get("Retry-After") == "" {
			w.t.Error("429 without Retry-After")
		}
	}
	for _, secret := range []string{"kde_", "kdd_", "kdd-"} {
		if bytes.Contains(out.body, []byte(secret)) {
			w.t.Errorf("the reply holds a secret: %s", out.body)
		}
	}
	return out
}

func (w *world) enroll(m *machine, token string) answer {
	w.t.Helper()
	kind := deviceproto.ActivationToken
	if token == "" {
		kind = deviceproto.ActivationBrowser
	}
	return w.call(request{method: http.MethodPost, path: deviceproto.PathEnroll, auth: token, body: m.request(kind), from: m.from})
}

// enrolled enrolls a new machine that needs no approval.
func (w *world) enrolled(host string, spec devicev1.DeviceTokenSpec) *machine {
	w.t.Helper()
	m := newMachine(host)
	if spec.MaxUses == 0 {
		spec.MaxUses = 1
	}
	w.enroll(m, w.addToken(spec)).want(http.StatusCreated, "")
	return m
}

func (w *world) config(m *machine) answer {
	w.t.Helper()
	return w.call(request{method: http.MethodGet, path: deviceproto.PathConfig, auth: m.credential, from: m.from})
}

// refused checks an error of the admin API.
func refused(t *testing.T, err error, status int, key string) {
	t.Helper()
	_ = apiError(t, err, status, key)
}

// apiError is refused for a test that reads more of the error.
func apiError(t *testing.T, err error, status int, key string) *api.Error {
	t.Helper()
	var e *api.Error
	if !errors.As(err, &e) || e.Status != status || e.Body.Key != key {
		t.Fatalf("got %v, want %d %s", err, status, key)
	}
	return e
}

// both runs a test on a store like SQLite and on one like Kubernetes.
func both(t *testing.T, test func(t *testing.T, w *world)) {
	for name, kube := range map[string]bool{"sqlite": false, "kubernetes": true} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.kube = kube
			test(t, w)
		})
	}
}

// certificates is the listener's certificate as devicetls makes it.
func certificates(t *testing.T, key []byte, now func() time.Time) *devicetls.Certificates {
	t.Helper()
	c, err := devicetls.New(devicetls.Options{Key: key, Now: now, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	return c
}
