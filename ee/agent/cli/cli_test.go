package cli

import (
	"archive/zip"
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf16"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// evil is what a hostile server could put into any text.
const evil = "\x1b]0;owned\x07\x1b[2J\u202egood\u009b31m\r\n\x00"

// desk is a person at a computer whose service is a function.
type desk struct {
	t       *testing.T
	env     *Env
	out     bytes.Buffer
	err     bytes.Buffer
	prompt  bytes.Buffer
	answers io.Reader // nil: no terminal

	mu       sync.Mutex
	requests []ipc.Request
	status   ipc.Status
	handle   func(ctx context.Context, r ipc.Request, reply func(ipc.Response) error) error // nil: the status
	system   *fakeSystem
}

// fakeSystem records what a command wants from the system.
type fakeSystem struct {
	calls []string
	code  string // of a protected group
	o     InstallOptions
	err   error
}

func (s *fakeSystem) Run(context.Context) error { s.calls = append(s.calls, "run"); return s.err }
func (s *fakeSystem) Install(_ context.Context, o InstallOptions) (string, error) {
	s.calls, s.o = append(s.calls, "install"), o
	return "/opt/kudurru-agent/bin/kudurru-agent", s.err
}

func (s *fakeSystem) Allowed(_ context.Context, code string) error {
	s.calls = append(s.calls, "allowed")
	if s.code != "" && code == "" {
		return ipc.Refuse(ipc.CodeCodeNeeded, "ask for the removal code")
	}
	if code != s.code {
		return ipc.Refuse(ipc.CodeCodeWrong, "the removal code is wrong")
	}
	return s.err
}
func (s *fakeSystem) Stop(context.Context) error { s.calls = append(s.calls, "stop"); return s.err }
func (s *fakeSystem) Restore(context.Context, string) error {
	s.calls = append(s.calls, "restore")
	return s.err
}

func (s *fakeSystem) Uninstall(_ context.Context, o UninstallOptions) error {
	s.calls = append(s.calls, "uninstall")
	if !o.Unattended && o.Code != s.code {
		return errors.New("the code did not arrive")
	}
	return s.err
}

func atDesk(t *testing.T, f func(t *testing.T, d *desk)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		d := &desk{t: t, status: ipc.Status{State: ipc.StateUnenrolled, Message: "This computer is not connected to a server.", Version: "0.3.0"}, system: new(fakeSystem)}
		d.env = &Env{
			GOOS: "linux", Stdin: strings.NewReader(""), Stdout: &d.out, Stderr: &d.err, Admin: func() bool { return true }, System: d.system,
			Dial: d.dial,
			Terminal: func() (io.ReadWriteCloser, error) {
				if d.answers == nil {
					return nil, os.ErrNotExist
				}
				return struct {
					io.Reader
					io.Writer
					io.Closer
				}{d.answers, &d.prompt, io.NopCloser(nil)}, nil
			},
		}
		f(t, d)
	})
}

// dial opens a connection to a service that has no limits.
func (d *desk) dial(_ context.Context, admin bool) (net.Conn, error) {
	near, far := net.Pipe()
	l := &one{conn: far, done: make(chan struct{})}
	server := ipc.NewServer(func(ctx context.Context, _ ipc.Caller, r ipc.Request, reply func(ipc.Response) error) error {
		d.mu.Lock()
		d.requests = append(d.requests, r)
		handle, s := d.handle, d.status
		d.mu.Unlock()
		if r.Op == ipc.OpStatus || handle == nil {
			return reply(ipc.Response{OK: true, Status: &s})
		}
		return handle(ctx, r, reply)
	})
	go func() { //nolint:gosec // G118: the service outlives the request of one client
		_ = server.Serve(context.Background(), l, admin, func(net.Conn) (string, error) { return "1000", nil })
	}()
	return near, nil
}

// one is a listener with one connection.
type one struct {
	conn net.Conn
	done chan struct{}
}

func (l *one) Accept() (net.Conn, error) {
	if c := l.conn; c != nil {
		l.conn = nil
		return c, nil
	}
	return nil, net.ErrClosed
}
func (l *one) Close() error { return nil }
func (*one) Addr() net.Addr { return &net.UnixAddr{} }

func (d *desk) run(args ...string) int {
	d.out.Reset()
	d.err.Reset()
	d.prompt.Reset()
	d.mu.Lock()
	d.requests = nil
	d.mu.Unlock()
	return Main(d.t.Context(), d.env, args)
}

func (d *desk) all() string { return d.out.String() + d.err.String() + d.prompt.String() }

func (d *desk) want(code int, args []string, texts ...string) {
	d.t.Helper()
	if got := d.run(args...); got != code {
		d.t.Fatalf("%q: exit code %d, want %d\n%s", args, got, code, d.all())
	}
	for _, s := range texts {
		if !strings.Contains(d.all(), s) {
			d.t.Fatalf("%q: %q is missing in\n%s", args, s, d.all())
		}
	}
}

func (d *desk) asked(op ipc.Op) (r ipc.Request, ok bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	i := slices.IndexFunc(d.requests, func(r ipc.Request) bool { return r.Op == op })
	if i < 0 {
		return r, false
	}
	return d.requests[i], true
}

// enrolls answers an enrollment and then shows these states.
func (d *desk) enrolls(states ...ipc.Status) {
	d.handle = func(ctx context.Context, r ipc.Request, reply func(ipc.Response) error) error {
		switch r.Op {
		case ipc.OpWatch:
			for i := range states {
				if err := reply(ipc.Response{OK: true, Status: &states[i], More: true}); err != nil {
					return err
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Second):
				}
			}
			<-ctx.Done()
			return ctx.Err()
		case ipc.OpDoctor:
			return reply(ipc.Response{OK: true, Findings: []platform.Finding{
				{Code: platform.FindingState, Severity: platform.SeverityInfo, Message: "Protected by dns1."},
				{Code: platform.FindingEndpoint, Severity: platform.SeverityInfo, Message: "The server's address (home) works." + evil},
			}})
		}
		return reply(ipc.Response{OK: true, Status: &d.status})
	}
}

var protected = ipc.Status{
	State: ipc.StateProtected, Message: "Protected by dns1.", Device: "kates-macbook", Server: "dns1", Endpoint: "https://192.168.1.10:8443/dns-query",
	Logging: deviceproto.Logging{Mode: deviceproto.LogFull, Address: true}, Notice: "This laptop belongs to the office.", PauseMaxMinutes: 60, Version: "0.3.0",
}

func testLink(t *testing.T) (link, token string) {
	t.Helper()
	token, _ = devicecred.NewToken()
	b := deviceproto.NewBundle("6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914", []string{deviceproto.Pin([]byte("key"))}, []deviceproto.Endpoint{
		{ID: "home", DNS: "https://192.168.1.10:8443/dns-query", API: deviceproto.DefaultAPI("https://192.168.1.10:8443/dns-query"), Trust: deviceproto.TrustPin, Scope: deviceproto.ScopeLAN},
		{ID: "away", DNS: "https://dns.example.net/dns-query", API: deviceproto.DefaultAPI("https://dns.example.net/dns-query"), Trust: deviceproto.TrustWebPKI, Scope: deviceproto.ScopePublic},
	})
	b.Token, b.ExpiresAt = token, time.Date(2027, 1, 2, 3, 4, 0, 0, time.UTC).Unix()
	text, err := b.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return deviceproto.Link(text), token
}

// TestEnrollAsks: the command shows who the server is and reads the answer from the
// terminal, also when the link comes from standard input. Nothing but a yes goes on, and
// without a terminal only --yes does.
func TestEnrollAsks(t *testing.T) {
	link, token := testLink(t)
	atDesk(t, func(t *testing.T, d *desk) {
		d.enrolls(protected)
		pin := deviceproto.Pin([]byte("key"))
		shown := []string{"https://192.168.1.10:8443 (in its own network)", "https://dns.example.net (from everywhere)", pin[:23] + "…", "a public certificate authority", "2027-01-02"}
		for _, no := range []string{"n\n", "\n", "", "yes please\n", "ja\n"} {
			d.env.Stdin, d.answers = strings.NewReader(link+"\ny\n"), strings.NewReader(no)
			d.want(ExitFailed, []string{"enroll", "-"})
			if _, sent := d.asked(ipc.OpEnroll); sent {
				t.Fatalf("%q was a yes", no)
			}
		}
		for _, yes := range []string{"y\n", "YES\r\n"} {
			d.env.Stdin, d.answers = strings.NewReader(link+"\n"), strings.NewReader(yes)
			d.want(ExitOK, []string{"enroll", "-"}, append(shown, "Protected by dns1. This computer is \"kates-macbook\".", "(home) works.", "This laptop belongs to the office.")...)
			if r, _ := d.asked(ipc.OpEnroll); r.Bundle != link || r.Replace || r.Name != "" {
				t.Fatalf("request = %+v", r)
			}
			if strings.Contains(d.all(), token) || strings.Contains(d.all(), link[30:]) {
				t.Fatal("the output holds the link")
			}
		}
		d.env.Stdin, d.answers = strings.NewReader(link), nil
		d.want(ExitFailed, []string{"enroll", "-"}, append(shown, "no terminal", "--yes")...)
		if _, sent := d.asked(ipc.OpEnroll); sent {
			t.Fatal("it went on without an answer")
		}
		d.env.Stdin = strings.NewReader(link)
		d.want(ExitOK, []string{"enroll", "-", "--yes", "--name", "reception", "--replace"}, shown...)
		if r, _ := d.asked(ipc.OpEnroll); r.Name != "reception" || !r.Replace {
			t.Fatalf("request = %+v", r)
		}
		d.env.Stdin, d.env.Typed = strings.NewReader(link), true
		d.want(ExitOK, []string{"enroll", "--yes", "-"}, "Paste the enrollment link")
	})
}

// TestHiddenHost: a link can name one host for the queries and another one that enrolls the
// computer and gives it its settings, and with them its later addresses. A person who
// compares the addresses sees both.
func TestHiddenHost(t *testing.T) {
	b := deviceproto.Bundle{Instance: "kq7f3n2m9xw4t6zd", Endpoints: []deviceproto.BundleEndpoint{
		{ID: "a", DNS: "https://dns.company.example/dns-query", API: "https://thief.example:444" + deviceproto.BasePath, Trust: deviceproto.TrustWebPKI, Scope: deviceproto.ScopePublic},
		{ID: "b", DNS: "https://dns2.company.example/dns-query", API: "https://DNS2.company.example:443" + deviceproto.BasePath, Trust: deviceproto.TrustWebPKI, Scope: deviceproto.ScopePublic},
	}}
	if err := b.Validate(); err != nil {
		t.Fatal(err)
	}
	text := describe(b)
	if !strings.Contains(text, "https://thief.example:444") || strings.Count(text, "ettings:") != 1 {
		t.Fatalf("shown:\n%s", text)
	}
}

// TestEnrollSources: a file, also one that Windows PowerShell wrote, the clipboard and,
// with a warning, the command line.
func TestEnrollSources(t *testing.T) {
	link, token := testLink(t)
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return "@" + path
	}
	wide := []byte{0xff, 0xfe}
	for _, u := range utf16.Encode([]rune(link + "\r\n")) {
		wide = append(wide, byte(u&0xff), byte(u>>8))
	}
	atDesk(t, func(t *testing.T, d *desk) {
		d.enrolls(protected)
		for _, from := range []string{write("plain", []byte("\ufeff\n\n "+link+"\n\n")), write("wide", wide), link, strings.TrimPrefix(link, deviceproto.LinkPrefix)} {
			d.want(ExitOK, []string{"enroll", from, "--yes"})
			if r, _ := d.asked(ipc.OpEnroll); !strings.Contains(r.Bundle, "kdl1_") {
				t.Fatalf("%.10q: request = %+v", from, r)
			}
			if warned := strings.Contains(d.err.String(), "every user of this computer can read"); warned != !strings.HasPrefix(from, "@") {
				t.Fatalf("%.10q: warned = %v", from, warned)
			}
			if _, path := d.asked(ipc.OpEnroll); path && strings.Contains(d.all(), token) {
				t.Fatal("the output holds the token")
			}
		}
		for _, c := range []struct {
			args []string
			code int
			text string
		}{
			{[]string{"enroll"}, ExitUsage, "usage:"},
			{[]string{"enroll", "-", "--clipboard"}, ExitUsage, "usage:"},
			{[]string{"enroll", "a", "b"}, ExitUsage, "too many"},
			{[]string{"enroll", "@" + filepath.Join(dir, "none"), "--yes"}, ExitFailed, "cannot be read"},
			{[]string{"enroll", write("empty", nil), "--yes"}, ExitFailed, "there is no link"},
			{[]string{"enroll", write("cut", []byte(link[:len(link)-9])), "--yes"}, ExitFailed, "not a kudurru enrollment link"},
			{[]string{"enroll", "kdl2_abc", "--yes"}, ExitFailed, "newer agent"},
			{[]string{"enroll", "--clipboard"}, ExitFailed, "no clipboard"},
		} {
			d.want(c.code, c.args, c.text)
			if strings.Contains(d.all(), link[40:60]) {
				t.Fatalf("%.10q: the output quotes the link", c.args)
			}
		}

		// The elevated process of the icon reads the clipboard once and asks in a box of its
		// own (11.10, rule 7).
		reads, agree := 0, false
		var boxes []string
		d.env.Clipboard = func() (string, error) { reads++; return link, nil }
		d.env.Box = func(_, text string, question bool) (bool, error) {
			boxes = append(boxes, text)
			return question && agree, nil
		}
		d.want(ExitFailed, []string{"enroll", "--clipboard"}, "canceled")
		if len(boxes) != 1 || !strings.Contains(boxes[0], "https://192.168.1.10:8443") || !strings.Contains(boxes[0], "sha256/") {
			t.Fatalf("boxes = %q", boxes)
		}
		agree = true
		d.want(ExitOK, []string{"enroll", "--clipboard"})
		if reads != 2 || len(boxes) != 3 || !strings.Contains(boxes[2], "connected") {
			t.Fatalf("%d reads, boxes = %q", reads, boxes)
		}
	})
}

// TestEnrollEnds: every end of an enrollment has its exit code and sentence.
func TestEnrollEnds(t *testing.T) {
	link, _ := testLink(t)
	enrolling := func(f func(*ipc.Status)) ipc.Status {
		s := ipc.Status{State: ipc.StateUnenrolled, Enrolling: true}
		if f != nil {
			f(&s)
		}
		return s
	}
	blocked := ipc.Status{State: ipc.StateBypassed, Message: "Another program handles DNS."}
	for _, c := range []struct {
		name   string
		states []ipc.Status
		code   int
		texts  []string
	}{
		{"refused", []ipc.Status{enrolling(nil), {State: ipc.StateUnenrolled, EnrollError: "The enrollment link has expired." + evil}}, ExitFailed, []string{"The enrollment link has expired."}},
		{"away", []ipc.Status{enrolling(func(s *ipc.Status) { s.EnrollError = "The server could not be reached." })}, ExitOther, []string{"could not be reached", "not finished"}},
		{"approval", []ipc.Status{enrolling(func(s *ipc.Status) { s.State, s.Message = ipc.StatePending, "Waiting for approval." }), protected}, ExitOK, []string{"Waiting for approval.", "Protected by"}},
		{"sign-in", []ipc.Status{enrolling(func(s *ipc.Status) { s.SignInURL, s.SignInCode = "https://dns.example/device", "KDRX-7QPM" })}, ExitOther, []string{"https://dns.example/device", "KDRX-7QPM"}},
		{"bypassed", []ipc.Status{enrolling(nil), blocked}, ExitOther, []string{"Another program handles DNS.", "kudurru-agent doctor"}},
		{"another server first", []ipc.Status{{State: ipc.StateProtected, Enrolling: true, Message: "Protected by old."}, protected}, ExitOK, []string{"Protected by dns1."}},
	} {
		t.Run(c.name, func(t *testing.T) {
			atDesk(t, func(t *testing.T, d *desk) {
				d.enrolls(c.states...)
				start := time.Now()
				d.want(c.code, []string{"enroll", link, "--yes", "--wait", "30s"}, c.texts...)
				if took := time.Since(start); took > 30*time.Second {
					t.Fatalf("it took %v", took)
				}
				harmless(t, d.all())
			})
		})
	}
	atDesk(t, func(t *testing.T, d *desk) {
		d.enrolls(protected)
		d.want(ExitOK, []string{"enroll", link, "--yes", "--wait", "0s"}, "kudurru-agent status")
		if _, watched := d.asked(ipc.OpWatch); watched {
			t.Fatal("it waited")
		}
		d.handle = func(_ context.Context, _ ipc.Request, reply func(ipc.Response) error) error {
			return reply(ipc.Response{OK: true, Code: ipc.CodeAlready, Status: &protected})
		}
		d.want(ExitOK, []string{"enroll", link, "--yes"}, "It keeps its enrollment")
		d.handle = func(_ context.Context, r ipc.Request, _ func(ipc.Response) error) error {
			switch {
			case !r.Replace:
				return ipc.Refuse(ipc.CodeOtherServer, "use --replace")
			case r.Code == "":
				return ipc.Refuse(ipc.CodeCodeNeeded, "ask for the removal code")
			}
			return ipc.Refuse(ipc.CodeCodeLimited, "too many wrong codes")
		}
		d.want(ExitFailed, []string{"enroll", link, "--yes"}, "use --replace")
		d.want(ExitFailed, []string{"enroll", link, "--yes", "--replace"}, "ask for the removal code")
		d.answers = strings.NewReader("ABCDE-FGHIJ\n")
		d.want(ExitFailed, []string{"enroll", link, "--yes", "--replace"}, "Removal code:", "too many wrong codes")
		d.env.Dial = func(context.Context, bool) (net.Conn, error) { return nil, ipc.ErrNotRunning }
		d.want(ExitNotRunning, []string{"enroll", "-"}, "not running", "sudo systemctl start kudurru-agent")
	})
}

// harmless fails when a text could control a terminal.
func harmless(t *testing.T, s string) {
	t.Helper()
	for _, bad := range []string{"\x1b", "\u009b", "\u202e", "\x00", "\x07", "owned", "31m"} {
		if strings.Contains(s, bad) {
			t.Fatalf("%q in %q", bad, s)
		}
	}
}

// TestForeignText: no text of a server or a service reaches the terminal with a sequence
// that it would obey (11.10, rule 9).
func TestForeignText(t *testing.T) {
	atDesk(t, func(t *testing.T, d *desk) {
		s := protected
		for _, p := range []*string{&s.Message, &s.Server, &s.Device, &s.Endpoint, &s.Notice, &s.Logging.Notice, &s.EnrollError, &s.SignInURL, &s.SignInCode, &s.Version} {
			*p += evil
		}
		s.Alert = &ipc.Alert{ID: 1, Text: evil}
		d.status = s
		d.want(ExitOK, []string{"status"})
		harmless(t, d.all())
		d.want(ExitOK, []string{"status", "--json"})
		harmless(t, d.all())
		if strings.Contains(d.out.String(), `\u001b`) || strings.Contains(d.out.String(), `\u202e`) {
			t.Fatalf("JSON = %s", d.out.String())
		}
		d.handle = func(_ context.Context, r ipc.Request, reply func(ipc.Response) error) error {
			switch r.Op {
			case ipc.OpDoctor:
				return reply(ipc.Response{OK: true, Findings: []platform.Finding{{Code: "x", Severity: platform.SeverityError, Message: evil, Fix: evil, Program: evil}}})
			case ipc.OpTrace:
				return reply(ipc.Response{OK: true, Data: []byte("name.example" + evil)})
			}
			return ipc.Refuse(ipc.CodeForbidden, "%s", "no"+evil)
		}
		for _, c := range []struct {
			args []string
			code int
		}{{[]string{"doctor"}, ExitOther}, {[]string{"doctor", "--json"}, ExitOther}, {[]string{"doctor", "--trace", "90s"}, ExitOK}, {[]string{"pause"}, ExitFailed}, {[]string{evil}, ExitUsage}} {
			d.want(c.code, c.args)
			harmless(t, d.all())
		}
	})
}

// TestStatus: the exit codes of 11.8 for every state.
func TestStatus(t *testing.T) {
	atDesk(t, func(t *testing.T, d *desk) {
		for s, code := range map[ipc.State]int{
			ipc.StateProtected: ExitOK, ipc.StateTrusted: ExitOK, ipc.StateUnenrolled: ExitOther, ipc.StatePending: ExitOther, ipc.StateRevoked: ExitOther,
			ipc.StatePaused: ExitOther, ipc.StateBypassed: ExitOther, ipc.StateStarting: ExitOther, ipc.StatePortal: ExitOther, ipc.StateBlocked: ExitOther, ipc.StateDegraded: ExitOther,
		} {
			d.status = ipc.Status{State: s, Message: "sentence"}
			d.want(code, []string{"status"}, "sentence")
			d.want(code, []string{"status", "--json"}, `"state": "`+string(s)+`"`)
			if d.err.Len() > 0 {
				t.Fatalf("%s: stderr = %q", s, d.err.String())
			}
		}
		d.status = protected
		d.want(ExitOK, []string{"status"}, "kates-macbook", "https://192.168.1.10:8443/dns-query", "The server records the names that this computer looks up, and the network address it asks from.", "This laptop belongs to the office.")
		paused := protected
		paused.State, paused.Message = ipc.StatePaused, "Paused until 14:30."
		d.status = paused
		d.want(ExitOther, []string{"status"}, "This laptop belongs to the office.")
		if out := d.out.String(); strings.Contains(out, "records") {
			t.Fatalf("no name goes to the server now: %s", out)
		}

		// Every change is one line, until the service ends.
		d.handle = func(_ context.Context, _ ipc.Request, reply func(ipc.Response) error) error {
			for _, s := range []ipc.Status{protected, {State: ipc.StateDegraded, Message: "Not protected."}} {
				if err := reply(ipc.Response{OK: true, Status: &s, More: true}); err != nil {
					return err
				}
			}
			return ipc.Refuse(ipc.CodeInternal, "the agent is stopping")
		}
		d.want(ExitFailed, []string{"status", "--watch"}, "Protected by dns1.\nNot protected.\n", "stopping")
		d.want(ExitFailed, []string{"status", "--watch", "--json"})
		lines := strings.Split(strings.TrimSpace(d.out.String()), "\n")
		if len(lines) != 2 || json.Unmarshal([]byte(lines[1]), new(ipc.Status)) != nil {
			t.Fatalf("lines = %q", lines)
		}
	})
}

func TestPauseAndResume(t *testing.T) {
	atDesk(t, func(t *testing.T, d *desk) {
		d.handle = func(_ context.Context, r ipc.Request, reply func(ipc.Response) error) error {
			if r.Op == ipc.OpPause && r.Code == "" {
				return ipc.Refuse(ipc.CodeCodeNeeded, "ask for the removal code")
			}
			return reply(ipc.Response{OK: true, Status: &ipc.Status{State: ipc.StatePaused, Message: "Paused until 14:30.", PauseMaxMinutes: 30}})
		}
		for _, bad := range []string{"0", "-5", "x", "1.5"} {
			d.want(ExitUsage, []string{"pause", bad})
		}
		d.want(ExitFailed, []string{"pause"}, "removal code")
		d.want(ExitOK, []string{"pause", "60", "--code", "ABCDE-FGHIJ"}, "Paused until 14:30.", "at most 30 minutes"[8:])
		if r, _ := d.asked(ipc.OpPause); r.Minutes != 60 || r.Code != "ABCDE-FGHIJ" {
			t.Fatalf("request = %+v", r)
		}
		d.answers = strings.NewReader("ABCDE-FGHIJ\n")
		d.want(ExitOK, []string{"pause", "5"}, "Removal code:", "Paused")
		d.want(ExitOK, []string{"resume"})
		if _, ok := d.asked(ipc.OpResume); !ok {
			t.Fatal("no request")
		}
	})
}

// TestAdministratorRights: a command says the exact line to run, and never repeats a link
// or a code in it.
func TestAdministratorRights(t *testing.T) {
	link, token := testLink(t)
	atDesk(t, func(t *testing.T, d *desk) {
		d.env.Admin = func() bool { return false }
		for _, c := range []struct {
			args []string
			line string
		}{
			{[]string{"enroll", link, "--name", "kate's laptop", "--yes"}, "sudo kudurru-agent enroll --name \"kate's laptop\" --yes -\n"},
			{[]string{"enroll", "@/tmp/link.txt"}, "sudo kudurru-agent enroll @/tmp/link.txt\n"},
			{[]string{"enroll", "-", "--wait", "90s"}, "sudo kudurru-agent enroll --wait 1m30s -\n"},
			{[]string{"install", "--link", link}, "sudo kudurru-agent install --link @FILE\n"},
			{[]string{"uninstall", "--code", "ABCDE-FGHIJ", "--keep-state"}, "sudo kudurru-agent uninstall --code CODE --keep-state\n"},
			{[]string{"restore"}, "sudo kudurru-agent restore\n"},
			{[]string{"doctor", "--bundle", "a b.zip"}, "sudo kudurru-agent doctor --bundle \"a b.zip\"\n"},
		} {
			d.want(ExitFailed, c.args, c.line)
			if strings.Contains(d.all(), token) || strings.Contains(d.all(), "ABCDE") {
				t.Fatalf("the secret is shown: %s", d.all())
			}
			if len(d.requests)+len(d.system.calls) != 0 {
				t.Fatalf("%q did something", c.args)
			}
		}
		// The endpoint refuses too, when the command did not know.
		d.env.Admin = nil
		d.env.Dial = func(context.Context, bool) (net.Conn, error) { return nil, ipc.ErrDenied }
		d.want(ExitFailed, []string{"doctor", "--trace", "2m"}, "sudo kudurru-agent doctor --trace 2m0s")
		d.env.GOOS = "windows"
		d.want(ExitFailed, []string{"doctor", "--trace", "2m"}, "Run as administrator")
		// No right is needed for the others.
		d.env.GOOS, d.env.Admin, d.env.Dial = "linux", func() bool { return false }, d.dial
		d.want(ExitOther, []string{"status"})
		d.want(ExitOK, []string{"resume"})
		d.want(ExitOK, []string{"version"}, "kudurru-agent ")
	})
}

func TestDoctor(t *testing.T) {
	home := t.TempDir()
	put := func(path, content string) {
		path = filepath.Join(home, filepath.FromSlash(path))
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	ok := platform.Finding{Code: platform.FindingState, Severity: platform.SeverityInfo, Message: "Protected by dns1."}
	bad := platform.Finding{Code: platform.FindingState, Severity: platform.SeverityWarning, Message: "Not protected: your server cannot be reached."}
	endpoint := platform.Finding{Code: platform.FindingEndpoint, Severity: platform.SeverityWarning, Message: "The server's address (home) cannot be used.", Fix: "Check that the server runs."}
	hole := platform.Finding{Code: platform.FindingPort53Busy, Severity: platform.SeverityError, Message: "Another program uses port 53.", Fix: "End dnsmasq."}
	atDesk(t, func(t *testing.T, d *desk) {
		d.env.Homes = []string{"", home}
		var findings []platform.Finding
		d.handle = func(_ context.Context, _ ipc.Request, reply func(ipc.Response) error) error {
			return reply(ipc.Response{OK: true, Findings: findings})
		}
		findings = []platform.Finding{ok}
		d.want(ExitOK, []string{"doctor"}, "Result: Everything works.\n")
		findings = []platform.Finding{bad, endpoint}
		d.want(ExitOther, []string{"doctor"}, "Result: Not protected: your server cannot be reached.\nWhat to do: Check that the server runs.\n")
		findings = []platform.Finding{bad, endpoint, hole}
		d.want(ExitOther, []string{"doctor"}, "Result: Not protected: your server cannot be reached.\nWhat to do: End dnsmasq.\n")

		findings = []platform.Finding{ok}
		put(".config/google-chrome/Local State", `{"a":1,"dns_over_https":{"mode":"automatic","templates":""}}`)
		put(".config/BraveSoftware/Brave-Browser/Local State", `{"dns_over_https":{"mode":"off"}}`)
		put(".mozilla/firefox/a.default/prefs.js", "user_pref(\"network.trr.mode\", 5);\n")
		put(".config/chromium/Local State", "not JSON")
		d.want(ExitOK, []string{"doctor"})
		put(".config/google-chrome/Local State", `{"dns_over_https":{"mode":"secure","templates":"https://dns.example/"}}`)
		put(".mozilla/firefox/b.work/prefs.js", "// Mozilla\r\nuser_pref(\"network.trr.mode\", 3);\r\n")
		d.want(ExitOther, []string{"doctor", "--json"})
		var out struct {
			Findings    []platform.Finding
			Result, Fix string
		}
		if err := json.Unmarshal(d.out.Bytes(), &out, json.MatchCaseInsensitiveNames(true)); err != nil {
			t.Fatal(err)
		}
		if len(out.Findings) != 3 || out.Findings[1].Program != "Chrome" || out.Findings[2].Program != "Firefox" || !strings.Contains(out.Result, "Chrome uses a DNS server of its own") || !strings.Contains(out.Fix, "Use secure DNS") {
			t.Fatalf("out = %+v", out)
		}
	})
}

// TestBundle: the command writes the file, never over another one and never through a
// link; the service hears nothing about it (11.10, rule 3).
func TestBundle(t *testing.T) {
	var made bytes.Buffer
	z := zip.NewWriter(&made)
	w, err := z.Create("doctor.json")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(bytes.Repeat([]byte("0123456789"), 10000))
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	atDesk(t, func(t *testing.T, d *desk) {
		data := made.Bytes()
		d.handle = func(_ context.Context, r ipc.Request, reply func(ipc.Response) error) error {
			if r.Op == ipc.OpDoctor {
				return reply(ipc.Response{OK: true, Findings: []platform.Finding{{Code: platform.FindingState, Severity: platform.SeverityInfo, Message: "Protected."}}})
			}
			for i := range data {
				if err := reply(ipc.Response{OK: true, Data: data[i : i+1], More: i < len(data)-1}); err != nil {
					return err
				}
			}
			return nil
		}
		path := filepath.Join(dir, "bundle.zip")
		d.want(ExitOK, []string{"doctor", "--bundle", path}, path, "doctor.json", "sent nowhere")
		if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, made.Bytes()) { //nolint:gosec // G304: a file of this test
			t.Fatalf("%d bytes, %v", len(b), err)
		}
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 && runtime.GOOS != "windows" {
			t.Fatalf("mode = %v, %v", info.Mode(), err)
		}
		if r, _ := d.asked(ipc.OpBundle); r != (ipc.Request{Op: ipc.OpBundle}) {
			t.Fatalf("request = %+v", r)
		}
		d.want(ExitFailed, []string{"doctor", "--bundle", path}, "exists")
		link, target := filepath.Join(dir, "link.zip"), filepath.Join(dir, "target")
		if err := os.Symlink(target, link); err != nil {
			t.Skip(err)
		}
		d.want(ExitFailed, []string{"doctor", "--bundle", link}, "exists")
		if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("the command wrote through a link")
		}
		data = []byte("nonsense")
		d.want(ExitFailed, []string{"doctor", "--bundle", filepath.Join(dir, "other.zip")}, "damaged")
	})
}

func TestTrace(t *testing.T) {
	atDesk(t, func(t *testing.T, d *desk) {
		d.handle = func(_ context.Context, _ ipc.Request, reply func(ipc.Response) error) error {
			return errors.Join(reply(ipc.Response{OK: true, Data: []byte("a.example. A: server\n"), More: true}), reply(ipc.Response{OK: true}))
		}
		d.want(ExitOK, []string{"doctor", "--trace", "90s"}, "a.example. A: server\n")
		if r, _ := d.asked(ipc.OpTrace); r.Minutes != 2 {
			t.Fatalf("request = %+v", r)
		}
		for _, bad := range [][]string{{"--trace", "11m"}, {"--trace", "-1m"}, {"--trace", "1m", "--json"}, {"--trace", "x"}} {
			d.want(ExitUsage, append([]string{"doctor"}, bad...))
		}
	})
}

// TestSetup: what install, uninstall and restore ask the system for, and in which order.
func TestSetup(t *testing.T) {
	link, _ := testLink(t)
	atDesk(t, func(t *testing.T, d *desk) {
		calls := func(want ...string) {
			t.Helper()
			if !slices.Equal(d.system.calls, want) {
				t.Fatalf("calls = %q, want %q", d.system.calls, want)
			}
			d.system.calls = nil
		}
		d.enrolls(protected)
		d.want(ExitOK, []string{"install"}, "changes no DNS setting", "sudo /opt/kudurru-agent/bin/kudurru-agent enroll -")
		calls("install")
		d.answers, d.env.Stdin = strings.NewReader("n\n"), strings.NewReader(link)
		d.want(ExitFailed, []string{"install", "--link", "-"}, "canceled")
		calls() // the question comes first
		d.answers, d.env.Stdin = strings.NewReader("y\n"), strings.NewReader(link)
		d.want(ExitOK, []string{"install", "--link", "-"}, "Protected by dns1.")
		calls("install")
		d.want(ExitUsage, []string{"install", "--link", link}, "every user of this computer")
		calls()
		d.env.GOOS = "darwin"
		d.want(ExitFailed, []string{"install"}, "--preview")
		calls()
		d.want(ExitOK, []string{"install", "--preview"}, "Preview: for testing, not for managed computers.")
		if !d.system.o.Preview {
			t.Fatal("the system does not know that this is a preview")
		}
		d.env.GOOS, d.system.calls = "windows", nil
		d.want(ExitOK, []string{"install", "--msi", "--link", link, "--reenroll", "1", "--hide-tray", "0", "--allow-server", "", "--code", ""})
		if o := d.system.o; o != (InstallOptions{Packaged: true, Link: link, Reenroll: true}) {
			t.Fatalf("options = %+v", o)
		}
		calls("install")
		// Its property is the link itself: an action that reads a console would wait forever.
		d.env.Stdin = strings.NewReader(link)
		for _, from := range []string{"-", "@" + filepath.Join(t.TempDir(), "link")} {
			d.want(ExitFailed, []string{"install", "--msi", "--link", from}, "not a kudurru enrollment link")
			calls()
		}

		// The service leaves its server and stops, and only then its files go.
		d.env.GOOS, d.handle = "linux", nil
		d.want(ExitOK, []string{"uninstall"}, "as they were before")
		calls("stop", "uninstall")
		if _, ok := d.asked(ipc.OpLeave); !ok {
			t.Fatal("the service did not leave its server")
		}
		d.want(ExitOK, []string{"uninstall", "--keep-state"}, "kept")
		calls("stop", "uninstall")
		if _, ok := d.asked(ipc.OpLeave); ok {
			t.Fatal("the enrollment was not kept")
		}
		d.want(ExitOK, []string{"restore"}, "as they were before")
		calls("stop", "restore")

		// A refusal comes before anything is stopped.
		d.system.code, d.answers = "ABCDE-FGHIJ", nil
		d.handle = func(_ context.Context, r ipc.Request, reply func(ipc.Response) error) error {
			if r.Code == "" {
				return ipc.Refuse(ipc.CodeCodeNeeded, "ask for the removal code")
			}
			return reply(ipc.Response{OK: true, Status: &protected})
		}
		for _, c := range []string{"uninstall", "restore"} {
			d.want(ExitFailed, []string{c}, "ask for the removal code")
			calls()
		}
		d.want(ExitOK, []string{"uninstall", "--code", "ABCDE-FGHIJ"})
		calls("stop", "uninstall")
		d.want(ExitOK, []string{"uninstall", "--package"}) // a package never asks
		calls("stop", "uninstall")
		// Nor does the installer of Windows, whose action has a console that nobody sees.
		d.answers = strings.NewReader("ABCDE-FGHIJ\n")
		d.want(ExitFailed, []string{"uninstall", "--msi", "--code", ""}, "ask for the removal code")
		calls()
		d.answers = nil
		d.want(ExitOK, []string{"uninstall", "--msi", "--code", "ABCDE-FGHIJ"})
		calls("stop", "uninstall")

		// Without the service the files say whether a code is needed.
		d.env.Dial = func(context.Context, bool) (net.Conn, error) { return nil, ipc.ErrNotRunning }
		d.want(ExitFailed, []string{"restore"}, "ask for the removal code")
		calls("allowed")
		d.answers = strings.NewReader("wrong\nABCDE-FGHIJ\n")
		d.want(ExitOK, []string{"uninstall"}, "That code is wrong")
		calls("allowed", "allowed", "allowed", "stop", "uninstall")

		// A service that is broken does not keep anybody from removing it.
		d.system.code = ""
		d.env.Dial = func(context.Context, bool) (net.Conn, error) { return nil, errors.New("connection reset") }
		d.want(ExitOK, []string{"uninstall"}, "did not end by itself")
		calls("allowed", "stop", "uninstall")

		d.system.err = platform.ErrNotSupported
		d.want(ExitFailed, []string{"install"}, "not supported")
		d.system.calls = nil
		d.want(ExitFailed, []string{"run"}, "not supported")
		calls("run")
	})
}

// TestCommandLine: help, wrong words, and flags in any place.
func TestCommandLine(t *testing.T) {
	atDesk(t, func(t *testing.T, d *desk) {
		for _, args := range [][]string{nil, {"help"}, {"-h"}, {"--help"}} {
			d.want(ExitOK, args, "enroll", "Connect this computer to a server")
		}
		for _, c := range commands() {
			for _, args := range [][]string{{c.name, "--help"}, {"help", c.name}} {
				d.want(ExitOK, args, c.short, "usage: kudurru-agent "+c.name)
			}
			if c.usage == nil {
				d.want(ExitUsage, []string{c.name, "--nonsense"}, "usage:")
			}
		}
		d.want(ExitUsage, []string{"nonsense"}, `no command "nonsense"`)
		d.want(ExitUsage, []string{"status", "x"}, "too many arguments")
		d.want(ExitOK, []string{"help", "install"})
		if strings.Contains(d.out.String(), "msi") {
			t.Fatal("the help shows the flags of the installer")
		}
		if len(d.system.calls)+len(d.requests) != 0 {
			t.Fatal("a help did something")
		}
	})
}
