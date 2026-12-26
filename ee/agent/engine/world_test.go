package engine_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/ee/agent/agenttest"
	"github.com/robertherbaugh/kudurru/ee/agent/engine"
	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/fake"
	"github.com/robertherbaugh/kudurru/ee/agent/store"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// The addresses of a world.
var (
	serverAddr   = netip.MustParseAddr("203.0.113.10")
	routerAddr   = netip.MustParseAddr("192.0.2.1")
	portalAddr   = netip.MustParseAddr("192.0.2.80")
	stubAddr     = netip.MustParseAddrPort("127.0.0.55:53")
	serverURL    = "https://dns.home.example:8443/dns-query"
	networkSays  = "192.0.2.77" // what the network's DNS answers for every test name
	checkOf      = "nmcheck.gnome.org"
	checkAnswers = "NetworkManager is online\n"
)

// world is a computer, its network, the owner's server and the time, all in memory.
// Everything in it runs inside one synctest bubble.
type world struct {
	t       *testing.T
	net     *fake.Net
	machine *fake.Machine
	router  *fake.Resolver
	server  *agenttest.Server
	stop    func() // of the server
	dir     string
	managed atomic.Pointer[store.Managed] // the agent reads it at any time; see manage
	log     *engine.Ring

	agent *engine.Agent
	os    platform.OS
	wrap  func(platform.OS) platform.OS
	end   func() error
	ended chan struct{}
	err   error
}

// inWorld runs f in a bubble with a world whose server works.
func inWorld(t *testing.T, f func(t *testing.T, w *world)) {
	t.Helper()
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		w := &world{t: t, net: fake.NewNet(), dir: dir, log: new(engine.Ring)}
		w.machine = fake.NewMachine(w.net)
		w.server = agenttest.New(serverURL)
		var err error
		w.router, err = w.net.ServeDNS(netip.AddrPortFrom(routerAddr, 53),
			"dns.home.example. 60 IN A "+serverAddr.String(), "*. 60 IN A "+networkSays,
			checkOf+". 60 IN A "+portalAddr.String())
		w.must(err)
		w.serve()
		w.home()
		defer func() {
			if w.agent != nil {
				w.quit()
			}
			w.stop()
			w.must(w.router.Close())
		}()
		f(t, w)
	})
}

func (w *world) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

// serve puts the server on its address.
func (w *world) serve() {
	l, err := w.net.Listen(netip.AddrPortFrom(serverAddr, 8443))
	w.must(err)
	w.stop = w.server.Serve(l)
}

func network(id string) platform.Network {
	return platform.Network{ID: id, Links: []platform.Link{{
		Index: 2, Name: "wlan0", Default: true, Resolvers: []netip.AddrPort{netip.AddrPortFrom(routerAddr, 53)}, Suffixes: []string{"lan"},
	}}}
}

func (w *world) home() { w.machine.SetNetwork(network("home")) }

// start runs a new process of the agent on the machine.
func (w *world) start() {
	w.t.Helper()
	st := store.New(w.dir)
	logger := slog.New(slog.NewTextHandler(w.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	o, err := w.machine.New(platform.Options{StateDir: w.dir, Journal: st.Journal(), Logger: logger})
	w.must(err)
	w.os = o
	if w.wrap != nil {
		w.os = w.wrap(o)
	}
	st.SetSealer(w.os)
	w.agent, err = engine.New(engine.Options{
		OS: w.os, Store: st, Version: "0.3.0", Logger: logger, Log: w.log, Lookup: w.machine.Lookup, GOOS: "linux", GOARCH: "amd64",
		Managed: func() (store.Managed, store.Problem, error) {
			if m := w.managed.Load(); m != nil {
				return *m, store.NoProblem, nil
			}
			return store.Managed{}, store.NoProblem, nil
		},
		Roots: w.server.Roots(),
	})
	w.must(err)
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	agent := w.agent
	w.ended = ended
	go func() {
		defer close(ended)
		w.err = errors.Join(agent.Run(ctx), o.Close())
	}()
	w.end = func() error { cancel(); <-ended; return w.err }
}

// quit ends the process as a shutdown does.
func (w *world) quit() {
	w.t.Helper()
	w.must(w.end())
	w.agent = nil
}

func (w *world) restart() {
	w.t.Helper()
	w.quit()
	w.start()
}

// crash ends the process without its last step, by going back to the files and the
// settings of the machine that were there while it ran.
func (w *world) crash() {
	w.t.Helper()
	settings := w.machine.Settings()
	kept := w.t.TempDir()
	w.must(os.CopyFS(kept, os.DirFS(w.dir)))
	w.quit()
	for k, v := range settings {
		w.machine.Change(k, v)
	}
	w.must(os.RemoveAll(w.dir))
	w.must(os.CopyFS(w.dir, os.DirFS(kept)))
}

// manage writes the managed policy; machine.PolicyChanged tells the agent.
func (w *world) manage(m store.Managed) { w.managed.Store(&m) }

// admin and user send one request, as the two endpoints do.
func (w *world) admin(r ipc.Request) (ipc.Response, error) {
	return w.ask(ipc.Caller{User: "0", Admin: true}, r)
}
func (w *world) user(r ipc.Request) (ipc.Response, error) { return w.ask(ipc.Caller{User: "1000"}, r) }

func (w *world) ask(c ipc.Caller, r ipc.Request) (ipc.Response, error) {
	var out ipc.Response
	err := w.agent.Handle(context.Background(), c, r, func(a ipc.Response) error { out = a; return nil })
	return out, err
}

func codeOf(err error) string {
	if r := (*ipc.Refusal)(nil); errors.As(err, &r) {
		return r.Code
	}
	return ""
}

// until waits until the agent shows a state, at most for the given time.
func (w *world) until(limit time.Duration, want ipc.State) ipc.Status {
	w.t.Helper()
	return w.wait(limit, string(want), func(s ipc.Status) bool { return s.State == want })
}

func (w *world) wait(limit time.Duration, what string, ok func(ipc.Status) bool) ipc.Status {
	w.t.Helper()
	end := time.Now().Add(limit)
	for {
		synctest.Wait()
		s := w.agent.Status()
		if ok(s) {
			return s
		}
		if !time.Now().Before(end) {
			w.t.Fatalf("after %v the agent is %q (%q, %q) and not %q\n%s", limit, s.State, s.Reason, s.Message, what, w.log.Bytes())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// eventually waits for something that no status shows.
func (w *world) eventually(limit time.Duration, what string, ok func() bool) {
	w.t.Helper()
	w.wait(limit, what, func(ipc.Status) bool { return ok() })
}

// inUse is eventually on a machine whose programs ask for a name every few seconds.
func (w *world) inUse(limit time.Duration, what string, ok func() bool) {
	w.t.Helper()
	asked := time.Time{}
	w.eventually(limit, what, func() bool {
		if time.Since(asked) > 5*time.Second {
			asked = time.Now()
			_ = w.who("used.example")
		}
		return ok()
	})
}

// who asks for a name as a program of the machine and says who answered: "server",
// "network", or the code of an answer without an address.
func (w *world) who(name string) string {
	w.t.Helper()
	m, err := w.machine.Query(context.Background(), name, dns.TypeA)
	if err != nil {
		return "nobody: " + err.Error()
	}
	for _, rr := range m.Answer {
		if a, ok := rr.(*dns.A); ok {
			switch a.A.String() {
			case agenttest.Answer:
				return "server"
			case networkSays:
				return "network"
			}
			return a.A.String()
		}
	}
	return dns.RcodeToString[m.Rcode]
}

func (w *world) expect(name, want string) {
	w.t.Helper()
	if got := w.who(name); got != want {
		w.t.Fatalf("%s was answered by %q, want %q (state %q)\n%s", name, got, want, w.agent.Status().State, w.log.Bytes())
	}
}

// enroll enrolls with a fresh token and waits for protection.
func (w *world) enroll() string {
	w.t.Helper()
	link := w.server.Link(w.server.Token(agenttest.TokenOptions{}))
	_, err := w.admin(ipc.Request{Op: ipc.OpEnroll, Bundle: link})
	w.must(err)
	w.until(10*time.Second, ipc.StateProtected)
	return link
}

func (w *world) policy(f func(*deviceproto.Policy)) {
	w.server.SetPolicy(func(p *deviceproto.Policy, _ *deviceproto.Logging) { f(p) })
}

// untouched fails when anything of the agent is left on the machine.
func (w *world) untouched() {
	w.t.Helper()
	got := w.machine.Settings()
	if got[fake.SettingDNS] != "network" || got[fake.SettingDomains] != "" || got[fake.SettingStrict] != "off" || got[fake.SettingSticky] != "no" {
		w.t.Fatalf("the machine is not as it was before: %v\n%s", got, w.log.Bytes())
	}
}

// web is a small web server in the network, for the check for a sign-in page.
type web struct {
	mu    sync.Mutex
	reply string
	hits  int
}

func (w *world) web(at netip.AddrPort, reply string) *web {
	l, err := w.net.Listen(at)
	w.must(err)
	s := &web{reply: reply}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			buf := make([]byte, 4096)
			_, _ = c.Read(buf)
			s.mu.Lock()
			s.hits++
			r := s.reply
			s.mu.Unlock()
			_, _ = io.WriteString(c, r)
			_ = c.Close()
		}
	}()
	w.t.Cleanup(func() { _ = l.Close() })
	return s
}

func (s *web) set(reply string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reply = reply
}

func (s *web) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits
}

func page(status, body string, header ...string) string {
	return "HTTP/1.1 " + status + "\r\nConnection: close\r\n" + strings.Join(append(header, ""), "\r\n") + "\r\n" + body
}

// lastStatus is the newest report of the only device.
func (w *world) lastStatus() (deviceproto.Status, bool) {
	d := w.server.Devices()
	if len(d) != 1 || len(d[0].Statuses) == 0 {
		return deviceproto.Status{}, false
	}
	return d[0].Statuses[len(d[0].Statuses)-1], true
}

// tampered lists everything that was reported.
func (w *world) tampered() (kinds []deviceproto.TamperKind, gaps []deviceproto.Gap) {
	for _, d := range w.server.Devices() {
		for _, s := range d.Statuses {
			for _, t := range s.Tamper {
				kinds = append(kinds, t.Kind)
			}
			gaps = append(gaps, s.Gaps...)
		}
	}
	return kinds, gaps
}

func hasGap(gaps []deviceproto.Gap, r deviceproto.Reason) bool {
	return slices.ContainsFunc(gaps, func(g deviceproto.Gap) bool { return g.Reason == r })
}

func at(s string) netip.AddrPort { return netip.MustParseAddrPort(s) }

func hasFinding(list []platform.Finding, code string) bool {
	return slices.ContainsFunc(list, func(f platform.Finding) bool { return f.Code == code })
}
