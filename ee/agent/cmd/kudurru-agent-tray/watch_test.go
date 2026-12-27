package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// paper is a screen that writes down what it shows.
type paper struct {
	mu   sync.Mutex
	did  []string
	view view
	fail error
}

func (p *paper) note(s string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.did = append(p.did, s)
}

func (p *paper) take() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.did
	p.did = nil
	return out
}

func (p *paper) show(v view) {
	p.mu.Lock()
	p.view = v
	p.mu.Unlock()
	p.note("show " + v.tip)
}
func (p *paper) open()              { p.note("open") }
func (p *paper) notify(text string) { p.note("notify " + text) }
func (p *paper) tell(text string)   { p.note("tell " + text) }
func (p *paper) browse(a string) error {
	p.note("browse " + a)
	return p.fail
}
func (p *paper) connect() error {
	p.note("connect")
	return p.fail
}

// service answers as the real one does, with its own server of the protocol.
type service struct {
	mu     sync.Mutex
	status ipc.Status
	change chan struct{}
	asked  []ipc.Request
	refuse error
	down   bool
	open   []net.Conn
	conns  chan net.Conn
	ended  bool
}

func newService(t *testing.T) *service {
	s := &service{change: make(chan struct{}), conns: make(chan net.Conn)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = ipc.NewServer(s.handle).Serve(ctx, s, false, func(net.Conn) (string, error) { return "dana", nil })
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return s
}

// service is also the listener of its endpoint.
func (s *service) Accept() (net.Conn, error) {
	c, ok := <-s.conns
	if !ok {
		return nil, net.ErrClosed
	}
	return c, nil
}

func (s *service) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ended {
		s.ended = true
		close(s.conns)
	}
	return nil
}

func (s *service) Addr() net.Addr { return &net.UnixAddr{} }

func (s *service) set(f func(*ipc.Status)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.status)
	close(s.change)
	s.change = make(chan struct{})
}

func (s *service) handle(ctx context.Context, _ ipc.Caller, r ipc.Request, w func(ipc.Response) error) error {
	s.mu.Lock()
	s.asked = append(s.asked, r)
	refuse := s.refuse
	s.mu.Unlock()
	switch r.Op {
	case ipc.OpWatch:
		for {
			s.mu.Lock()
			now, change := s.status, s.change
			s.mu.Unlock()
			if err := w(ipc.Response{OK: true, Status: &now, More: true}); err != nil {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-change:
			}
		}
	case ipc.OpDoctor:
		return w(ipc.Response{OK: true, Findings: []platform.Finding{{Severity: platform.SeverityError, Message: "The clock is wrong.", Fix: "Set it."}}})
	}
	if refuse != nil {
		return refuse
	}
	return w(ipc.Response{OK: true})
}

func (s *service) dial(context.Context) (net.Conn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down {
		return nil, ipc.ErrNotRunning
	}
	a, b := net.Pipe()
	s.open = append(s.open, b)
	s.conns <- b
	return a, nil
}

func TestWatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newService(t)
		s.down = true
		p := &paper{}
		ctx, cancel := context.WithCancel(t.Context())
		i := &icon{screen: p, dial: s.dial, retry: 2 * time.Second}
		done := make(chan struct{})
		go func() {
			i.watch(ctx)
			close(done)
		}()
		expect := func(want ...string) {
			t.Helper()
			synctest.Wait()
			if got := p.take(); !slices.Equal(got, want) {
				t.Errorf("got %q, want %q", got, want)
			}
		}
		expect("show The Kudurru Agent service is not running.")
		s.mu.Lock()
		s.down = false
		s.status = ipc.Status{State: ipc.StateProtected, Message: "Protected by dns1.", Alert: &ipc.Alert{ID: 7, Text: "old"}}
		s.mu.Unlock()
		time.Sleep(3 * time.Second)
		expect("show Protected by dns1.")
		s.set(func(x *ipc.Status) {
			x.State, x.Message, x.Alert = ipc.StateDegraded, "Not protected.", &ipc.Alert{ID: 8, Text: "No\x1b[1m protection."}
		})
		expect("show Not protected.", "notify No protection.")
		s.set(func(*ipc.Status) {}) // nothing new
		expect()
		// The service starts again; its numbers begin again.
		s.mu.Lock()
		s.status.Alert = &ipc.Alert{ID: 1, Text: "back"}
		for _, c := range s.open {
			_ = c.Close()
		}
		s.mu.Unlock()
		expect("show The Kudurru Agent service does not answer.")
		time.Sleep(3 * time.Second)
		expect("show Not protected.", "notify back")
		// The policy hides the icon, also while the service is away.
		s.set(func(x *ipc.Status) { x.HideIcon, x.Alert = true, &ipc.Alert{ID: 2, Text: "quiet"} })
		expect("show Not protected.")
		s.mu.Lock()
		s.down = true
		for _, c := range s.open {
			_ = c.Close()
		}
		s.mu.Unlock()
		synctest.Wait()
		if !p.view.hidden {
			t.Error("the icon came back without the service")
		}
		cancel()
		<-done
	})
}

func TestClick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newService(t)
		p := &paper{}
		i := &icon{screen: p, dial: s.dial, portal: "http://portal.example/", retry: time.Second}
		full := view{signIn: "https://dns.example.com/", minutes: 5, records: "Everything."}
		for n := range full.menu {
			full.menu[n] = "x"
		}
		i.view = full
		for _, c := range []struct {
			slot  slot
			asked []ipc.Op
			did   string
		}{
			{slotState, nil, ""},
			{slotVersion, nil, ""},
			{slotOpen, nil, "open"},
			{slotSignIn, nil, "browse https://dns.example.com/"},
			{slotPortal, []ipc.Op{ipc.OpPortal}, "browse http://portal.example/"},
			{slotPause, []ipc.Op{ipc.OpPause}, ""},
			{slotResume, []ipc.Op{ipc.OpResume}, ""},
			{slotCheck, []ipc.Op{ipc.OpRetry, ipc.OpDoctor}, "tell The clock is wrong.\nSet it."},
			{slotConnect, nil, "connect"},
			{slotRecords, nil, "tell Everything."},
		} {
			i.click(t.Context(), c.slot)
			var ops []ipc.Op
			s.mu.Lock()
			asked := s.asked
			s.asked = nil
			s.mu.Unlock()
			for _, r := range asked {
				ops = append(ops, r.Op)
				if r.Op == ipc.OpPause && r.Minutes != 5 {
					t.Errorf("a pause of %d minutes", r.Minutes)
				}
			}
			if did := strings.Join(p.take(), "|"); !slices.Equal(ops, c.asked) || did != c.did {
				t.Errorf("slot %d: %q, %q", c.slot, ops, did)
			}
		}
		s.refuse = &ipc.Refusal{Code: ipc.CodeForbidden, Message: "Your group allows no pause."}
		i.click(t.Context(), slotPause)
		if got := p.take(); !slices.Equal(got, []string{"tell Your group allows no pause."}) {
			t.Errorf("%q", got)
		}
		s.down = true
		i.click(t.Context(), slotResume)
		p.fail = errors.New("no\x07 browser")
		i.click(t.Context(), slotSignIn)
		if got := p.take(); !slices.Equal(got, []string{"tell The Kudurru Agent service is not running.", "browse https://dns.example.com/", "tell That did not work: no browser"}) {
			t.Errorf("%q", got)
		}
		i.view = view{}
		i.click(t.Context(), slotConnect) // the menu was older than the state
		if got := p.take(); got != nil {
			t.Errorf("%q", got)
		}
	})
}

func TestRun(t *testing.T) {
	var b bytes.Buffer
	if err := run(t.Context(), []string{"version"}, &b); err != nil || !strings.HasPrefix(b.String(), "kudurru-agent-tray ") {
		t.Errorf("%q, %v", b.String(), err)
	}
	b.Reset()
	if err := run(t.Context(), []string{"--link", "x"}, &b); err != nil || !strings.HasPrefix(b.String(), "Usage: ") {
		t.Errorf("%q, %v", b.String(), err)
	}
}
