package main

import (
	"context"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
)

// first takes work for the first thread of the program, which AppKit needs.
var first = make(chan func())

func TestMain(m *testing.M) {
	ended := make(chan int)
	go func() { ended <- m.Run() }()
	for {
		select {
		case f := <-first:
			f()
		case code := <-ended:
			os.Exit(code)
		}
	}
}

// TestDesktop runs the whole program and uses its window as a person does.
func TestDesktop(t *testing.T) {
	s := newService(t)
	s.status = ipc.Status{
		State: ipc.StateProtected, Message: "Protected by dns1 & co.", Since: time.Now(), Device: "danas-laptop", Endpoint: "https://192.168.1.10:8443/dns-query",
		Notice: strings.Repeat("Call 5555.\n", 20), PauseMaxMinutes: 30, Protected: true, Version: "1.2.3",
	}
	asked := func() []ipc.Request {
		s.mu.Lock()
		defer s.mu.Unlock()
		out := slices.DeleteFunc(s.asked, func(r ipc.Request) bool { return r.Op == ipc.OpWatch })
		s.asked = nil
		return out
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m := &mac{wanted: true}
	started, ended, once := make(chan struct{}), make(chan error, 1), sync.Once{}
	first <- func() {
		ended <- m.run(ctx, func(ctx context.Context) (net.Conn, error) {
			once.Do(func() { close(started) }) // the program asks the service when it has its menu
			return s.dial(ctx)
		})
	}
	select {
	case <-started:
	case err := <-ended:
		t.Fatalf("the program has ended: %v", err)
	case <-time.After(20 * time.Second):
		t.Fatal("the program does not start")
	}
	// on does something in the program.
	on := func(f func()) {
		done := make(chan struct{})
		m.do(func() { f(); close(done) })
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatal("the program does not answer")
		}
	}
	eventually := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			good := false
			if on(func() { good = ok() }); good {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("not in time: %s", what)
			}
		}
	}
	text := func(id objc.ID) string { return objc.Send[string](id, objc.RegisterName("UTF8String")) }
	is := func(id objc.ID, what string) bool { return objc.Send[bool](id, objc.RegisterName(what)) }
	// These are for the first thread only.
	control := func(n piece) objc.ID { return m.pane.controls[n] }
	shown := func(n piece) bool { return !is(control(n), "isHidden") }
	read := func(n piece) string { return text(call(control(n), "stringValue")) }
	press := func(n piece) { on(func() { call(control(n), "performClick:", objc.ID(0)) }) }

	eventually("the window opens", func() bool { return m.pane != nil && is(m.pane.window, "isVisible") })
	on(func() {
		if got := text(call(m.pane.window, "title")); got != productName {
			t.Errorf("the window %q", got)
		}
		for n, want := range map[piece]string{
			pieceTitle: "Protected by dns1 & co.", pieceDevice: "danas-laptop", pieceAddress: "https://192.168.1.10:8443/dns-query", pieceVersion: "Kudurru Agent 1.2.3", pieceRemoval: "",
		} {
			if got := read(n); got != want || !shown(n) {
				t.Errorf("piece %d: %q, visible: %v", n, got, shown(n))
			}
		}
		if got := text(call(m.pane.texts[pieceNotice], "string")); got != strings.TrimSuffix(strings.Repeat("Call 5555.\n", 20), "\n") || !shown(pieceNotice) {
			t.Errorf("the notice: %q", got)
		}
		if got := text(call(control(pieceTime), "titleOfSelectedItem")); got != "5 minutes" {
			t.Errorf("the time: %q", got)
		}
		for _, n := range []piece{pieceProblem, pieceConnect, pieceResume, pieceSignIn, pieceFindings} {
			if shown(n) {
				t.Errorf("piece %d is visible", n)
			}
		}
		// The menu bar has the same state.
		if got := text(call(m.entries[slotState], "title")); got != "Protected by dns1 & co." || m.item == 0 || is(m.entries[slotOpen], "isHidden") || !is(m.entries[slotResume], "isHidden") {
			t.Errorf("the menu: %q", got)
		}
		call(control(pieceTime), "selectItemAtIndex:", 1)
		call(control(pieceRemoval), "setStringValue:", str(" AAAA-BBBB-CCCC "))
	})

	press(piecePause)
	var got []ipc.Request
	eventually("a pause", func() bool { got = append(got, asked()...); return len(got) > 0 })
	on(func() {
		if got[0] != (ipc.Request{Op: ipc.OpPause, Minutes: 15, Code: "AAAA-BBBB-CCCC"}) || read(pieceRemoval) != "" {
			t.Errorf("%+v, and the field has %q", got, read(pieceRemoval))
		}
	})
	s.set(func(x *ipc.Status) { x.State, x.Message = ipc.StatePaused, "Paused until 14:30." })
	eventually("the pause is shown", func() bool { return shown(pieceResume) && !shown(piecePause) })
	s.set(func(x *ipc.Status) { x.State, x.Message = ipc.StateProtected, "Protected again." })
	eventually("the end of the pause is shown", func() bool { return read(pieceTitle) == "Protected again." && shown(piecePause) })

	press(pieceCheck)
	eventually("the result of a check", func() bool {
		return strings.HasPrefix(text(call(m.pane.texts[pieceFindings], "string")), "Problem: The clock is wrong.\nSet it.") && shown(pieceFindings)
	})

	// The icon stays when the window is closed, and a second start opens it again.
	on(func() {
		call(control(pieceRemoval), "setStringValue:", str("AAAA"))
		call(m.pane.window, "close")
	})
	eventually("the window closes", func() bool { return !is(m.pane.window, "isVisible") && read(pieceRemoval) == "" && m.item != 0 })
	on(func() {
		call(m.target, "applicationShouldHandleReopen:hasVisibleWindows:", m.app, false)
	})
	eventually("the window opens again", func() bool { return is(m.pane.window, "isVisible") })

	// A policy hides the icon, but not the window that somebody has opened.
	s.set(func(x *ipc.Status) { x.HideIcon = true })
	eventually("the icon goes", func() bool { return m.item == 0 && is(m.pane.window, "isVisible") })

	cancel()
	select {
	case err := <-ended:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(20 * time.Second):
		t.Error("the program did not end")
	}
}

func TestBrowse(t *testing.T) {
	m := &mac{}
	for _, a := range []string{"", "http://dns.example.com/", "/System/Applications/Calculator.app", "Calculator", "file:///etc/hosts", "https://a.example/ x", "-a"} {
		if m.browse(a) == nil {
			t.Errorf("%q was opened", a)
		}
	}
}

func TestRefused(t *testing.T) {
	for said, want := range map[string]string{
		"0:95: execution error: User canceled. (-128)\n":                                                           "",
		"0:95: Ausführungsfehler: Benutzer hat abgebrochen. (-128)\n":                                              "",
		"0:95: execution error: error: canceled; nothing was changed (1)\n":                                        "",
		"0:95: execution error: error: The enrollment is not finished. (3)\n":                                      "",
		"0:95: execution error: error: the service does not run.\rTo start it: sudo launchctl (4)\n":               "",
		"0:95: execution error: error: there is no link (1)\n":                                                     "there is no link",
		"0:95: execution error: Warning: x.\rerror: The server at a:1 (LAN) refused this computer (code 4). (1)\n": "Warning: x. error: The server at a:1 (LAN) refused this computer (code 4).",
		"0:95: execution error: The administrator user name or password was incorrect. (-60007)\n":                 "The administrator user name or password was incorrect.",
		"something else": "macOS did not start the agent with administrator rights",
	} {
		got := ""
		if err := refused(said); err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("%q: %q, not %q", said, got, want)
		}
	}
}
