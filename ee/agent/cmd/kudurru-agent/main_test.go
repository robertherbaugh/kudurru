package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/ee/agent/agenttest"
	"github.com/robertherbaugh/kudurru/ee/agent/cli"
	"github.com/robertherbaugh/kudurru/ee/agent/engine"
	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/fake"
	"github.com/robertherbaugh/kudurru/ee/agent/store"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

const serverURL = "https://203.0.113.10:8443/dns-query"

// computer is a machine with the complete program on it: the commands, the service, its
// control endpoints and a service manager, all in memory inside one synctest bubble.
type computer struct {
	t      *testing.T
	fake   *fake.Machine
	server *agenttest.Server
	dir    string
	home   string
	logs   string // the log of the service
	sys    *machine

	mu        sync.Mutex
	listening map[bool]*pipes
	events    []string // what the service manager was asked for
	cancel    context.CancelFunc
	ended     chan struct{}
	runErr    error
	refuse    error // for an installation on a system that must not have the agent
}

// pipes is a control endpoint of the service in memory.
type pipes struct {
	conns chan net.Conn
	once  sync.Once
	done  chan struct{}
	close func()
}

func (p *pipes) Accept() (net.Conn, error) {
	select {
	case c := <-p.conns:
		return c, nil
	case <-p.done:
		return nil, net.ErrClosed
	}
}
func (p *pipes) Close() error   { p.once.Do(func() { p.close(); close(p.done) }); return nil } // free before anybody hears of it
func (p *pipes) Addr() net.Addr { return &net.UnixAddr{Name: "test"} }

func (c *computer) listen(admin bool) (net.Listener, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.listening[admin] != nil {
		return nil, ipc.ErrRunning
	}
	p := &pipes{conns: make(chan net.Conn), done: make(chan struct{})}
	p.close = func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.listening[admin] == p {
			delete(c.listening, admin)
		}
	}
	c.listening[admin] = p
	return p, nil
}

func (c *computer) dial(_ context.Context, admin bool) (net.Conn, error) {
	c.mu.Lock()
	p := c.listening[admin]
	c.mu.Unlock()
	if p == nil {
		return nil, ipc.ErrNotRunning
	}
	near, far := net.Pipe()
	select {
	case p.conns <- far:
		return near, nil
	case <-p.done:
		return nil, ipc.ErrNotRunning
	}
}

// The service manager.
func (c *computer) host(ctx context.Context, serve func(context.Context, func(func(context.Context) error)) error) error {
	return serve(ctx, func(healthy func(context.Context) error) {
		if err := healthy(ctx); err != nil {
			c.t.Errorf("healthy: %v", err)
		}
	})
}

func (c *computer) allowed(cli.InstallOptions) error { return c.refuse }

func (c *computer) register(_ context.Context, program string, o cli.InstallOptions) error {
	c.event("register " + program)
	if !o.Packaged {
		c.start()
	}
	return nil
}

func (c *computer) stop(context.Context) error {
	c.event("stop")
	if c.cancel != nil {
		c.cancel()
		<-c.ended
		c.cancel = nil
	}
	return nil
}

func (c *computer) unregister(context.Context) error { c.event("unregister"); return nil }

func (c *computer) event(s string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, s)
}

// start runs "kudurru-agent run" as the system does.
func (c *computer) start() {
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel, c.ended = cancel, make(chan struct{})
	go func() {
		defer close(c.ended)
		c.runErr = c.sys.Run(ctx)
	}()
	synctest.Wait()
}

// typing is a terminal at which somebody answers.
type typing struct {
	io.Reader
	shown *strings.Builder
}

func (t typing) Write(p []byte) (int, error) { return t.shown.Write(p) }
func (typing) Close() error                  { return nil }

// result is what one command did.
type result struct {
	code             int
	out, err, prompt string
}

func (r result) all() string { return r.out + r.err + r.prompt }

// command runs one command. answers is what is typed at the terminal; without any there is
// no terminal.
func (c *computer) command(stdin, answers string, args ...string) result {
	c.t.Helper()
	var out, errs, prompt strings.Builder
	c.sys.stderr = &errs
	env := &cli.Env{
		GOOS: "linux", Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errs,
		Dial: c.dial, Admin: func() bool { return true }, Homes: []string{c.home}, System: c.sys,
	}
	if answers != "" {
		lines := strings.NewReader(answers)
		env.Terminal = func() (io.ReadWriteCloser, error) { return typing{lines, &prompt}, nil }
	}
	code := cli.Main(context.Background(), env, args)
	return result{code, out.String(), errs.String(), prompt.String()}
}

func (c *computer) want(r result, code int, texts ...string) {
	c.t.Helper()
	if r.code != code {
		c.t.Fatalf("exit code %d, want %d\n%s\nlog:\n%s", r.code, code, r.all(), c.tail())
	}
	for _, s := range texts {
		if !strings.Contains(r.all(), s) {
			c.t.Fatalf("%q is missing in\n%s", s, r.all())
		}
	}
}

func (c *computer) tail() string {
	b, _ := os.ReadFile(c.logs)
	return string(b)
}

func onComputer(t *testing.T, f func(t *testing.T, c *computer)) {
	t.Helper()
	dir, home := filepath.Join(t.TempDir(), "state"), t.TempDir()
	logs := filepath.Join(t.TempDir(), "service.log")
	synctest.Test(t, func(t *testing.T) {
		network := fake.NewNet()
		c := &computer{t: t, fake: fake.NewMachine(network), server: agenttest.New(serverURL), dir: dir, home: home, logs: logs, listening: map[bool]*pipes{}}
		router := netip.MustParseAddrPort("192.0.2.1:53")
		dnsServer, err := network.ServeDNS(router, "*. 60 IN A 192.0.2.77")
		if err != nil {
			t.Fatal(err)
		}
		l, err := network.Listen(netip.MustParseAddrPort("203.0.113.10:8443"))
		if err != nil {
			t.Fatal(err)
		}
		stop := c.server.Serve(l)
		c.fake.SetNetwork(platform.Network{ID: "home", Links: []platform.Link{{Index: 2, Name: "eth0", Default: true, Resolvers: []netip.AddrPort{router}}}})
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		c.sys = &machine{
			newOS: func(o platform.Options) (platform.OS, error) { return c.fake.New(o) },
			dir:   func() (string, error) { return dir, nil }, managed: func() (store.Managed, store.Problem, error) { return store.Managed{}, store.NoProblem, nil },
			listen: c.listen, dial: c.dial, user: func(net.Conn) (string, error) { return "0", nil },
			log: func(*store.Store) (io.Writer, func(), error) {
				f, err := os.OpenFile(logs, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // G304: a file of this test
				return f, func() { _ = f.Close() }, err
			},
			service: c, tune: func(o *engine.Options) { o.Lookup, o.Roots = c.fake.Lookup, c.server.Roots() },
		}
		defer func() {
			_ = c.stop(context.Background())
			stop()
			_ = dnsServer.Close()
		}()
		f(t, c)
	})
}

// who says who answers the queries of the machine.
func (c *computer) who() string {
	m, err := c.fake.Query(context.Background(), "secret-name.example", dns.TypeA)
	if err != nil || len(m.Answer) != 1 {
		return "nobody"
	}
	if a, ok := m.Answer[0].(*dns.A); ok && a.A.String() == agenttest.Answer {
		return "server"
	}
	return "network"
}

// TestProgram is the life of the complete program as its commands show it.
func TestProgram(t *testing.T) {
	onComputer(t, func(t *testing.T, c *computer) {
		c.want(c.command("", "", "status"), cli.ExitNotRunning, "not running", "sudo systemctl start kudurru-agent")
		c.want(c.command("", "", "status", "--json"), cli.ExitNotRunning, `"state": "not_running"`)
		c.want(c.command("", "", "doctor"), cli.ExitNotRunning, "Result: The Kudurru Agent service is not running.", "sudo kudurru-agent restore")
		c.want(c.command("", "", "install"), cli.ExitOK, "enroll -")
		c.want(c.command("", "", "status"), cli.ExitOther, "This computer is not connected to a server.")
		if got := c.fake.Settings()[fake.SettingDNS]; got != "network" {
			t.Fatalf("an installation changed DNS to %q", got)
		}
		if err := c.sys.Run(t.Context()); !errors.Is(err, ipc.ErrRunning) {
			t.Fatalf("a second service: %v", err)
		}

		token := c.server.Token(agenttest.TokenOptions{MaxUses: 5})
		link := c.server.Link(token)
		r := c.command("\ufeff  "+link+"\r\n", "", "enroll", "-")
		c.want(r, cli.ExitFailed, "https://203.0.113.10:8443", "Key:     sha256/"+c.server.Pins()[0][7:23]+"…", "--yes")
		c.want(c.command(link, "n\n", "enroll", "-"), cli.ExitFailed, "canceled")
		if n := len(c.server.Requests()); n != 0 {
			t.Fatalf("%d requests before anybody agreed", n)
		}
		r = c.command(link+"\n", "yes\n", "enroll", "-", "--name", "reception")
		c.want(r, cli.ExitOK, "Protected by dns1.", `This computer is "reception".`, "The server's address (e1, 203.0.113.10:8443) works.", "The server records the names")
		if strings.Contains(r.all(), token) || strings.Contains(r.all(), link) {
			t.Fatalf("the output shows the link:\n%s", r.all())
		}
		if got := c.who(); got != "server" {
			t.Fatalf("%s answers", got)
		}
		c.want(c.command(link, "", "enroll", "--yes", "-"), cli.ExitOK, "It keeps its enrollment")
		c.want(c.command("", "", "status"), cli.ExitOK, "Protected by dns1.", "reception")
		c.want(c.command("", "", "pause", "10"), cli.ExitOK, "Paused until")
		c.want(c.command("", "", "status"), cli.ExitOther, "Paused until")
		c.want(c.command("", "", "resume"), cli.ExitOK, "Protected by dns1.")
		c.want(c.command("", "", "doctor"), cli.ExitOK, "Result: Everything works.")

		c.server.SetPolicy(func(p *deviceproto.Policy, _ *deviceproto.Logging) {
			p.FailMode, p.Protected = deviceproto.FailClosed, true
		})
		for range 8 {
			_ = c.who()
			time.Sleep(10 * time.Second)
		}
		c.want(c.command("", "", "uninstall"), cli.ExitFailed, "removal code")
		if got := c.who(); got != "server" {
			t.Fatalf("after a refused removal %s answers", got)
		}
		file := filepath.Join(c.home, "bundle.zip")
		c.want(c.command("", "", "doctor", "--bundle", file), cli.ExitOK, "agent.log", "sent nowhere")
		c.noSecrets(file, token, link)

		code := c.server.RemovalCode(c.server.Devices()[0].ID)
		c.want(c.command("", "nonsense\n"+strings.ToLower(code)+"\n", "uninstall"), cli.ExitOK, "Removal code:", "That code is wrong", "is removed")
		if !slices.Equal(c.events, []string{"register /opt/kudurru-agent/bin/kudurru-agent", "stop", "unregister"}) {
			t.Fatalf("the service manager was asked for %q", c.events)
		}
		if got := c.fake.Settings(); got[fake.SettingDNS] != "network" || got[fake.SettingSticky] != "no" {
			t.Fatalf("settings = %v", got)
		}
		if _, err := os.Lstat(c.dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the state folder is still there: %v", err)
		}
		if c.runErr != nil || c.server.Count("DELETE /device") != 1 {
			t.Fatalf("run = %v, %d devices", c.runErr, len(c.server.Devices()))
		}
	})
}

// noSecrets looks into the diagnosis bundle and the log of the service.
func (c *computer) noSecrets(file string, secrets ...string) {
	c.t.Helper()
	z, err := zip.OpenReader(file)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = z.Close() }()
	secrets = append(secrets, "secret-name", "kdd_", "kde_", "v1$")
	check := func(name string, b []byte) {
		for _, s := range secrets {
			if bytes.Contains(b, []byte(s)) {
				c.t.Errorf("%s holds %q", name, s)
			}
		}
	}
	var names []string
	for _, f := range z.File {
		names = append(names, f.Name)
		r, err := f.Open()
		if err != nil {
			c.t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		if err != nil {
			c.t.Fatal(err)
		}
		check(f.Name, b)
		if f.Name == "agent.log" && !bytes.Contains(b, []byte("203.0.113.10")) {
			c.t.Error("the log in the bundle names no server")
		}
	}
	if !slices.Equal(names, []string{"doctor.json", "status.json", "config.json", "network.json", "agent.json", "agent.log"}) {
		c.t.Errorf("files = %q", names)
	}
}

// TestRestoreCommand: the service of a closed group is broken, and an administrator gets
// the DNS of the network back. The enrollment stays.
func TestRestoreCommand(t *testing.T) {
	onComputer(t, func(t *testing.T, c *computer) {
		c.server.SetPolicy(func(p *deviceproto.Policy, _ *deviceproto.Logging) { p.FailMode = deviceproto.FailClosed })
		c.start()
		c.want(c.command(c.server.Link(c.server.Token(agenttest.TokenOptions{})), "", "enroll", "-", "--yes"), cli.ExitOK)
		// The process ends without a word; a closed group stays steered.
		c.cancel()
		<-c.ended
		c.cancel = nil
		if got := c.fake.Settings()[fake.SettingDNS]; got == "network" {
			t.Fatal("a closed group was released")
		}
		c.want(c.command("", "", "restore"), cli.ExitOK, "as they were before", "sudo systemctl start kudurru-agent")
		if got := c.who(); got != "network" {
			t.Fatalf("%s answers", got)
		}
		c.start()
		time.Sleep(5 * time.Second)
		c.want(c.command("", "", "status"), cli.ExitOK)

		// It also ends a service that runs.
		c.want(c.command("", "", "restore"), cli.ExitOK)
		if got := c.who(); got != "network" {
			t.Fatalf("%s answers", got)
		}
		c.want(c.command("", "", "uninstall", "--keep-state"), cli.ExitOK, "kept")
		if left, _ := filepath.Glob(filepath.Join(c.dir, "secret.bin")); len(left) != 1 {
			t.Fatal("the enrollment was not kept")
		}
	})
}

// TestInstaller: the MSI package hands the link over without the network, an upgrade keeps
// the enrollment, and a package is removed without the code.
func TestInstaller(t *testing.T) {
	onComputer(t, func(t *testing.T, c *computer) {
		c.server.SetPolicy(func(p *deviceproto.Policy, _ *deviceproto.Logging) { p.Protected = true })
		link := c.server.Link(c.server.Token(agenttest.TokenOptions{MaxUses: 9}))
		c.want(c.command("", "", "install", "--msi", "--link", link, "--reenroll", "", "--hide-tray", ""), cli.ExitOK)
		if n := len(c.server.Requests()); n != 0 {
			t.Fatalf("the installer sent %d requests", n)
		}
		c.start()
		time.Sleep(5 * time.Second)
		c.want(c.command("", "", "status"), cli.ExitOK)
		_ = c.stop(t.Context())
		c.want(c.command("", "", "install", "--msi", "--link", ""), cli.ExitOK)
		c.start()
		time.Sleep(5 * time.Second)
		c.want(c.command("", "", "status"), cli.ExitOK)
		if n := len(c.server.Devices()); n != 1 {
			t.Fatalf("%d devices after an upgrade", n)
		}
		c.want(c.command("", "", "uninstall", "--msi"), cli.ExitFailed, "removal code")
		c.events = nil
		c.want(c.command("", "", "uninstall", "--package"), cli.ExitOK, "is removed")
		if !slices.Equal(c.events, []string{"stop"}) {
			t.Fatalf("the service manager was asked for %q", c.events)
		}
		if got := c.fake.Settings()[fake.SettingDNS]; got != "network" {
			t.Fatalf("DNS is %q", got)
		}
	})
}

// slow takes its time to put the settings of the system back.
type slow struct{ platform.OS }

func (s slow) Release(ctx context.Context) error {
	time.Sleep(3 * time.Second)
	return s.OS.Release(ctx)
}

// TestStopWaits: a command does not touch the files while the service still ends, also when
// no service manager waits for it.
func TestStopWaits(t *testing.T) {
	onComputer(t, func(t *testing.T, c *computer) {
		tune, newOS := c.sys.tune, c.sys.newOS
		c.sys.tune = func(o *engine.Options) { tune(o); o.OS = slow{o.OS} }
		c.start()
		c.want(c.command(c.server.Link(c.server.Token(agenttest.TokenOptions{})), "", "enroll", "-", "--yes"), cli.ExitOK)
		c.cancel = nil // nobody else ends it
		c.sys.newOS = func(o platform.Options) (platform.OS, error) {
			c.mu.Lock()
			defer c.mu.Unlock()
			if len(c.listening) != 0 {
				t.Error("the service has not ended yet")
			}
			return newOS(o)
		}
		c.want(c.command("", "", "restore"), cli.ExitOK)
		<-c.ended
		if got := c.who(); got != "network" {
			t.Fatalf("%s answers", got)
		}
	})
}

// TestRefusedInstallation leaves nothing on a computer that must not have the agent.
func TestRefusedInstallation(t *testing.T) {
	onComputer(t, func(t *testing.T, c *computer) {
		c.refuse = errors.New("this is a Windows Server")
		if err := os.Remove(c.dir); err != nil {
			t.Fatal(err)
		}
		c.want(c.command("", "", "install"), cli.ExitFailed, "this is a Windows Server")
		if _, err := os.Lstat(c.dir); !errors.Is(err, os.ErrNotExist) || len(c.events) != 0 {
			t.Fatalf("the state folder: %v, the service manager was asked for %q", err, c.events)
		}
	})
}

// TestBrokenEndpoint: a control endpoint fails while the service runs. The process ends with
// an error, because some service managers start only a program again that has failed.
func TestBrokenEndpoint(t *testing.T) {
	onComputer(t, func(t *testing.T, c *computer) {
		c.start()
		c.mu.Lock()
		p := c.listening[false]
		c.mu.Unlock()
		_ = p.Close()
		<-c.ended
		c.cancel = nil
		if c.runErr == nil {
			t.Fatal("the process ended as if somebody had asked for it")
		}
		if m, found, err := store.New(c.dir).State(); err != nil || !found || !m.Running {
			t.Errorf("the next start will take this for a clean end: %+v, %v", m, err)
		}
	})
}

// TestNoLogFile: the disk is full or the log cannot be opened. The service runs all the
// same: a machine whose system asks the stub would have no DNS without it.
func TestNoLogFile(t *testing.T) {
	onComputer(t, func(_ *testing.T, c *computer) {
		c.sys.log = func(*store.Store) (io.Writer, func(), error) { return nil, nil, errors.New("no space left on device") }
		c.start()
		c.want(c.command(c.server.Link(c.server.Token(agenttest.TokenOptions{})), "", "enroll", "-", "--yes"), cli.ExitOK, "Protected by dns1.")
	})
}

// TestUnsupported: a system without its adapter gets a sentence and no crash.
func TestUnsupported(t *testing.T) {
	m := &machine{
		newOS:  func(platform.Options) (platform.OS, error) { return nil, platform.ErrNotSupported },
		dir:    func() (string, error) { return t.TempDir(), nil },
		stderr: io.Discard, service: systemService{},
	}
	if err := m.serve(t.Context(), func(func(context.Context) error) {}); !errors.Is(err, platform.ErrNotSupported) {
		t.Errorf("run: %v", err)
	}
	if _, err := m.Install(t.Context(), cli.InstallOptions{AllowServer: true}); !errors.Is(err, platform.ErrNotSupported) {
		t.Errorf("install: %v", err)
	}
}

// TestEnvironment: the real environment holds together.
func TestEnvironment(t *testing.T) {
	env := environment()
	var out strings.Builder
	env.Stdout = &out
	if code := cli.Main(t.Context(), env, []string{"version"}); code != cli.ExitOK || !strings.HasPrefix(out.String(), "kudurru-agent ") {
		t.Errorf("version: %d, %q", code, out.String())
	}
	if env.Dial == nil || env.Terminal == nil || env.Admin == nil || env.System == nil {
		t.Error("the environment is not complete")
	}
}
