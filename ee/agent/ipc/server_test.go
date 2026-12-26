package ipc

import (
	"bufio"
	"context"
	"errors"
	"net"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode"
	"unicode/utf8"
)

// pipes is an endpoint in memory. user says who opened a connection.
type pipes struct {
	conns chan net.Conn
	once  sync.Once
	done  chan struct{}
}

type named struct {
	net.Conn
	user string
}

func newPipes() *pipes { return &pipes{conns: make(chan net.Conn), done: make(chan struct{})} }

func (p *pipes) Accept() (net.Conn, error) {
	select {
	case c := <-p.conns:
		return c, nil
	case <-p.done:
		return nil, net.ErrClosed
	}
}
func (p *pipes) Close() error   { p.once.Do(func() { close(p.done) }); return nil }
func (*pipes) Addr() net.Addr   { return &net.UnixAddr{} }
func (p *pipes) dial() net.Conn { return p.as("1000") }
func (p *pipes) as(user string) net.Conn {
	near, far := net.Pipe()
	p.conns <- named{far, user}
	return near
}

func userOf(c net.Conn) (string, error) {
	n, ok := c.(named)
	if !ok || n.user == "" {
		return "", errors.New("unknown")
	}
	return n.user, nil
}

// serving runs a server with both endpoints in a bubble.
func serving(t *testing.T, h Handler, f func(t *testing.T, status, admin *pipes)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		s, status, admin := NewServer(h), newPipes(), newPipes()
		ctx, cancel := context.WithCancel(t.Context())
		var ends sync.WaitGroup
		for l, isAdmin := range map[*pipes]bool{status: false, admin: true} {
			ends.Go(func() {
				if err := s.Serve(ctx, l, isAdmin, userOf); err != nil {
					t.Error(err)
				}
			})
		}
		defer ends.Wait()
		defer cancel()
		f(t, status, admin)
	})
}

func codeOf(err error) string {
	if r := (*Refusal)(nil); errors.As(err, &r) {
		return r.Code
	}
	return ""
}

// TestWhoAsks: the endpoint and the system say who the caller is, and nothing in a request
// does (11.10, rule 11).
func TestWhoAsks(t *testing.T) {
	var got []Caller
	serving(t, func(_ context.Context, c Caller, _ Request, reply func(Response) error) error {
		got = append(got, c)
		return reply(Response{OK: true, Status: &Status{State: StateProtected}})
	}, func(t *testing.T, status, admin *pipes) {
		for _, op := range []Op{OpEnroll, OpLeave, OpStop, OpBundle, OpTrace, "", "nonsense"} {
			if _, err := Do(t.Context(), status.dial(), Request{Op: op, Bundle: "kdl1_x"}); codeOf(err) != CodeAdminRequired {
				t.Errorf("%q over the status endpoint: %v", op, err)
			}
		}
		if len(got) != 0 {
			t.Fatalf("the handler saw %+v", got)
		}
		if a, err := Do(t.Context(), status.dial(), Request{Op: OpStatus}); err != nil || a.Status.State != StateProtected {
			t.Fatalf("%+v, %v", a, err)
		}
		if _, err := Do(t.Context(), admin.as("0"), Request{Op: OpLeave}); err != nil {
			t.Fatal(err)
		}
		if want := []Caller{{User: "1000"}, {User: "0", Admin: true}}; !slices.Equal(got, want) {
			t.Fatalf("callers = %+v", got)
		}
		if _, err := Do(t.Context(), status.as(""), Request{Op: OpStatus}); err == nil {
			t.Fatal("somebody whom the system does not know got an answer")
		}
	})
}

// TestLimits: one user cannot take the place of another (11.10, rule 11).
func TestLimits(t *testing.T) {
	serving(t, func(ctx context.Context, _ Caller, r Request, reply func(Response) error) error {
		if err := reply(Response{OK: true, Status: &Status{State: StateProtected}, More: r.Op == OpWatch}); err != nil || r.Op != OpWatch {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	}, func(t *testing.T, status, _ *pipes) {
		// Connections: 4 for one user, whatever he does with them.
		ctx, cancel := context.WithCancel(t.Context())
		var watching sync.WaitGroup
		for range MaxConnsPerUser {
			watching.Go(func() {
				if err := Stream(ctx, status.dial(), Request{Op: OpWatch}, func(Response) error { return nil }); !errors.Is(err, context.Canceled) {
					t.Errorf("watch: %v", err)
				}
			})
		}
		synctest.Wait()
		if _, err := Do(t.Context(), status.dial(), Request{Op: OpStatus}); err == nil {
			t.Fatal("a fifth connection was served")
		}
		if _, err := Do(t.Context(), status.as("1001"), Request{Op: OpStatus}); err != nil {
			t.Fatalf("another user: %v", err)
		}
		cancel()
		watching.Wait()
		synctest.Wait()
		if _, err := Do(t.Context(), status.dial(), Request{Op: OpStatus}); err != nil {
			t.Fatalf("after hanging up: %v", err)
		}

		// Changes: 10 a minute.
		for i := range ChangesPerMinute {
			if _, err := Do(t.Context(), status.dial(), Request{Op: OpPause}); err != nil {
				t.Fatalf("change %d: %v", i, err)
			}
		}
		if _, err := Do(t.Context(), status.dial(), Request{Op: OpRetry}); codeOf(err) != CodeBusy {
			t.Fatalf("change 11: %v", err)
		}
		if _, err := Do(t.Context(), status.dial(), Request{Op: OpStatus}); err != nil {
			t.Fatalf("the status is no change: %v", err)
		}
		if _, err := Do(t.Context(), status.as("1001"), Request{Op: OpPause}); err != nil {
			t.Fatalf("another user: %v", err)
		}
		time.Sleep(time.Minute)
		if _, err := Do(t.Context(), status.dial(), Request{Op: OpPause}); err != nil {
			t.Fatalf("a minute later: %v", err)
		}
	})
}

// TestCrowd: one user opens connection after connection. Those beyond his limit wait for a
// moment and are refused, and meanwhile there is room for everybody else.
func TestCrowd(t *testing.T) {
	serving(t, func(ctx context.Context, _ Caller, r Request, reply func(Response) error) error {
		if err := reply(Response{OK: true, Status: &Status{State: StateProtected}, More: r.Op == OpWatch}); err != nil || r.Op != OpWatch {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	}, func(t *testing.T, status, _ *pipes) {
		var open []net.Conn
		for range 3 * MaxConns {
			open = append(open, status.dial()) // he neither writes nor reads
		}
		synctest.Wait()
		if _, err := Do(t.Context(), status.as("1001"), Request{Op: OpStatus}); err != nil {
			t.Errorf("another user: %v", err)
		}
		for _, c := range open {
			_ = c.Close()
		}
		time.Sleep(Timeout)
		if _, err := Do(t.Context(), status.dial(), Request{Op: OpStatus}); err != nil {
			t.Errorf("the same user afterwards: %v", err)
		}
	})
}

// full is an endpoint that cannot accept for a while, as in a process that has too many
// files open.
type full struct {
	*pipes
	until time.Time
}

func (f *full) Accept() (net.Conn, error) {
	if time.Now().Before(f.until) {
		return nil, errors.New("too many open files")
	}
	return f.pipes.Accept()
}

// TestNoFiles: the endpoint cannot accept for two seconds. That ends neither the endpoint
// nor, with it, the service.
func TestNoFiles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewServer(func(_ context.Context, _ Caller, _ Request, reply func(Response) error) error {
			return reply(Response{OK: true})
		})
		l := &full{newPipes(), time.Now().Add(2 * time.Second)}
		ctx, cancel := context.WithCancel(t.Context())
		ended := make(chan error, 1)
		go func() { ended <- s.Serve(ctx, l, false, userOf) }()
		time.Sleep(3 * time.Second)
		select {
		case err := <-ended:
			t.Fatalf("the endpoint has ended: %v", err)
		default:
		}
		if _, err := Do(t.Context(), l.dial(), Request{Op: OpStatus}); err != nil {
			t.Error(err)
		}
		cancel()
		if err := <-ended; err != nil {
			t.Error(err)
		}
	})
}

// TestBadCallers: who sends nothing, too much or nonsense is hung up on, and the next one
// is served.
func TestBadCallers(t *testing.T) {
	asked := 0
	serving(t, func(_ context.Context, _ Caller, r Request, reply func(Response) error) error {
		asked++
		if r.Op == OpDoctor {
			return errors.New("open /secret/path: denied")
		}
		return reply(Response{OK: true})
	}, func(t *testing.T, status, _ *pipes) {
		silent := status.dial()
		start := time.Now()
		if _, err := silent.Read(make([]byte, 1)); err == nil || time.Since(start) != Timeout {
			t.Fatalf("a silent caller was kept for %v", time.Since(start))
		}
		long := status.dial()
		go func() {
			_, _ = long.Write([]byte(`{"op":"status","bundle":"` + strings.Repeat("x", MaxLine) + "\"}\n"))
		}()
		if b, err := bufio.NewReader(long).ReadString('\n'); err == nil {
			t.Fatalf("a line that is too long got %q", b)
		}
		_ = long.Close()
		for _, line := range []string{`{"op":"status","path":"/etc/shadow"}`, `{"op":"status"} {}`, `["status"]`, `{"op":7}`, `{"op":"status","op":"stop"}`, "\x00"} {
			c := status.dial()
			go func() { _, _ = c.Write([]byte(line + "\n")) }()
			b, err := bufio.NewReader(c).ReadString('\n')
			if err != nil || !strings.Contains(b, `"ok":false`) || !strings.Contains(b, CodeInvalid) || strings.Contains(b, "shadow") {
				t.Errorf("%s got %q, %v", line, b, err)
			}
			_ = c.Close()
		}
		if asked != 0 {
			t.Fatal("the handler was asked")
		}
		// An error inside the service is not for the caller's eyes.
		if _, err := Do(t.Context(), status.dial(), Request{Op: OpDoctor}); codeOf(err) != CodeInternal || strings.Contains(err.Error(), "secret") {
			t.Fatalf("err = %v", err)
		}
	})
}

// TestHangUp: a caller who goes away ends the work for him.
func TestHangUp(t *testing.T) {
	ended := make(chan error, 1)
	serving(t, func(ctx context.Context, _ Caller, _ Request, reply func(Response) error) error {
		if err := reply(Response{OK: true, More: true}); err != nil {
			return err
		}
		<-ctx.Done()
		ended <- ctx.Err()
		return ctx.Err()
	}, func(t *testing.T, status, _ *pipes) {
		enough := errors.New("enough")
		if err := Stream(t.Context(), status.dial(), Request{Op: OpWatch}, func(Response) error { return enough }); !errors.Is(err, enough) {
			t.Fatal(err)
		}
		if err := <-ended; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}

// TestNoPathCrosses: the service never sees a path of a caller (11.10, rule 3). A new field
// needs a look at that rule first.
func TestNoPathCrosses(t *testing.T) {
	var fields []string
	for f := range reflect.TypeFor[Request]().Fields() {
		fields = append(fields, f.Name)
	}
	if want := []string{"Op", "Minutes", "Bundle", "Name", "Replace", "Code"}; !slices.Equal(fields, want) {
		t.Fatalf("Request has the fields %q", fields)
	}
}

func TestPlainText(t *testing.T) {
	for _, c := range []struct {
		in    string
		limit int
		lines bool
		want  string
	}{
		{"Protected by dns1.", 100, false, "Protected by dns1."},
		{"Grüße, 世界 👋", 100, false, "Grüße, 世界 👋"},
		{"a\x1b[31mred\x1b[0m b", 100, false, "ared b"},
		{"a\x1b]0;title\x07b\x1b]8;;https://evil.example\x1b\\link\x1b]8;;\x1b\\", 100, false, "ablink"},
		{"a\x1b]0;never ends", 100, false, "a"},
		{"a\u009b2Jb\u009dtitle\u009cc", 100, false, "abc"},
		{"a\x1bcb\x1b(0d", 100, false, "abd"},
		{"user\u202egnp.exe\u2066x\u200b\ufeff", 100, false, "usergnp.exex"},
		{"one\ntwo\r\n\tthree\x00\x7f", 100, false, "one two three"},
		{"one\r\ntwo\n\n", 100, true, "one\ntwo"},
		{"  a \u00a0\u2028 b  ", 100, false, "a b"},
		{"\xff\xfeabc", 100, false, "\ufffd\ufffdabc"},
		{"äöüß", 3, false, "äöü"},
		{"ab   cd", 3, false, "ab"},
	} {
		if c.in == "\xff\xfeabc" {
			c.want = "\ufffdabc" // a run of bytes becomes one mark
		}
		if got := PlainText(c.in, c.limit, c.lines); got != c.want {
			t.Errorf("PlainText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// FuzzPlainText: whatever comes in, nothing goes out that a terminal obeys or that turns
// the direction of a text.
func FuzzPlainText(f *testing.F) {
	f.Add("a\x1b[31mb\x1b]0;t\x07\u202e", 10, true)
	f.Add("\x1b\x1b[[m\u009b\u009bm", 100, false)
	f.Fuzz(func(t *testing.T, s string, limit int, lines bool) {
		limit = max(0, min(limit, 1000))
		out := PlainText(s, limit, lines)
		if !utf8.ValidString(out) || utf8.RuneCountInString(out) > limit {
			t.Fatalf("%q has %d characters", out, utf8.RuneCountInString(out))
		}
		for _, r := range out {
			if (unicode.IsControl(r) || unicode.In(r, unicode.Cf)) && (!lines || r != '\n') {
				t.Fatalf("%U in %q", r, out)
			}
		}
	})
}

// FuzzParseRequest: a line of a caller never crashes the service, an accepted one means the
// same when it is written again, and an error quotes nothing.
func FuzzParseRequest(f *testing.F) {
	for _, s := range []string{`{"op":"status"}`, `{"op":"enroll","bundle":"kdl1_x","replace":true,"name":"n","code":"c"}`, `{"op":"pause","minutes":-1}`, `{}`, `{"op":"status","x":1}`, ``} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, line []byte) {
		r, err := ParseRequest(line)
		if err != nil {
			if codeOf(err) != CodeInvalid || r != (Request{}) {
				t.Fatalf("%+v, %v", r, err)
			}
			return
		}
		near, far := net.Pipe()
		go func() { _ = writeLine(near, r); _ = near.Close() }()
		again, err := readLine(bufio.NewReader(far))
		if err != nil {
			return // longer than a line may be
		}
		if r2, err := ParseRequest(again); err != nil || r2 != r {
			t.Fatalf("%+v became %+v, %v", r, r2, err)
		}
	})
}
