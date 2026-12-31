package main

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
)

func TestFill(t *testing.T) {
	for in, want := range map[string]string{"abc": "abc", "abcdefgh": "abcdefg", "abcdef😀": "abcdef", "abcde😀": "abcde😀", "a\x00b": "a", "": ""} {
		field := [8]uint16{1, 2, 3, 4, 5, 6, 7, 8}
		fill(field[:], in)
		n := 0
		for n < len(field) && field[n] != 0 {
			n++
		}
		if got := string(utf16.Decode(field[:n])); got != want || n == len(field) {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestStructures(t *testing.T) {
	var n iconData
	var c windowClassEx
	if m := (metrics{}); unsafe.Sizeof(m) != 504 || unsafe.Offsetof(m.message) != 408 || unsafe.Sizeof(m.message) != 92 {
		t.Errorf("%d %d %d", unsafe.Sizeof(m), unsafe.Offsetof(m.message), unsafe.Sizeof(m.message))
	}
	if unsafe.Sizeof(n) != 976 || unsafe.Offsetof(n.info) != 304 || unsafe.Offsetof(n.title) != 820 || unsafe.Offsetof(n.balloon) != 968 || unsafe.Sizeof(c) != 80 {
		t.Errorf("%d %d %d %d %d", unsafe.Sizeof(n), unsafe.Offsetof(n.info), unsafe.Offsetof(n.title), unsafe.Offsetof(n.balloon), unsafe.Sizeof(c))
	}
	for m := range colors {
		h := makeIcon(draw(m, 16))
		if h == 0 {
			t.Fatalf("no icon for mood %d", m)
		}
		_, _, _ = procDestroyIcon.Call(h)
	}
}

// eventually waits for the thread of the window.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not in time: %s", what)
		}
	}
}

// read returns the text of a control as Windows has it, also a long one.
func read(window uintptr) string {
	const getText, getLength = 0x000d, 0x000e
	b := make([]uint16, send(window, getLength, 0, 0)+1)
	send(window, getText, uintptr(len(b)), uintptr(unsafe.Pointer(&b[0]))) //nolint:gosec // G103: a structure of the system
	return windows.UTF16ToString(b)
}

// TestDesktop runs the whole program and uses its window as a person does. Nobody looks at
// it here.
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
	ended := make(chan error, 1)
	go func() { ended <- show(ctx, s.dial, true) }()
	// The thread of the window writes these before it opens it, and they stay.
	eventually(t, "the window opens", func() bool { return tray != nil && tray.front.Load() != 0 })
	p := tray.pane
	control := func(n piece) uintptr { return p.controls[n] }
	press := func(n piece) {
		const click = 0x00f5
		_, _, _ = procPostMessage.Call(control(n), click, 0, 0)
	}
	if got := read(p.handle); got != productName || !visible(p.handle) {
		t.Errorf("the window %q, visible: %v", got, visible(p.handle))
	}
	for n, want := range map[piece]string{
		pieceTitle: "Protected by dns1 & co.", pieceDevice: "danas-laptop", pieceAddress: "https://192.168.1.10:8443/dns-query", pieceTime: "5 minutes",
		piecePause: "Pause", pieceNotice: strings.TrimSuffix(strings.Repeat("Call 5555.\r\n", 20), "\r\n"), pieceVersion: "Kudurru Agent 1.2.3", pieceRemoval: "",
	} {
		if got := read(control(n)); got != want || !visible(control(n)) {
			t.Errorf("piece %d: %q, visible: %v", n, got, visible(control(n)))
		}
	}
	for _, n := range []piece{pieceProblem, pieceConnect, pieceResume, pieceSignIn, pieceFindings} {
		if visible(control(n)) {
			t.Errorf("piece %d is visible", n)
		}
	}

	send(control(pieceTime), msgChoose, 1, 0)
	setText(control(pieceRemoval), " AAAA-BBBB-CCCC ")
	press(piecePause)
	var got []ipc.Request
	eventually(t, "a pause", func() bool { got = append(got, asked()...); return len(got) > 0 })
	if got[0] != (ipc.Request{Op: ipc.OpPause, Minutes: 15, Code: "AAAA-BBBB-CCCC"}) || read(control(pieceRemoval)) != "" {
		t.Errorf("%+v, and the field has %q", got, read(control(pieceRemoval)))
	}
	s.set(func(x *ipc.Status) { x.State, x.Message = ipc.StatePaused, "Paused until 14:30." })
	eventually(t, "the pause is shown", func() bool { return visible(control(pieceResume)) && !visible(control(piecePause)) })
	s.set(func(x *ipc.Status) { x.State, x.Message = ipc.StateProtected, "Protected again." })
	eventually(t, "the end of the pause is shown", func() bool { return read(control(pieceTitle)) == "Protected again." && visible(control(piecePause)) })

	press(pieceCheck)
	eventually(t, "the result of a check", func() bool {
		return strings.HasPrefix(read(control(pieceFindings)), "Problem: The clock is wrong.\r\nSet it.") && visible(control(pieceFindings))
	})

	// The keys of a dialog.
	const keyDown, escape = 0x0100, 0x1b
	_, _, _ = procPostMessage.Call(control(pieceCheck), keyDown, escape, 0)
	eventually(t, "Esc closes the window", func() bool { return !visible(p.handle) && tray.front.Load() == 0 })
	// A second start of the program opens the window of the first one, unless it is the
	// start of the desktop.
	no := func(context.Context) (net.Conn, error) { return nil, errors.New("the second one asks") }
	if err := show(ctx, no, false); err != nil {
		t.Errorf("a second icon: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	if visible(p.handle) {
		t.Error("the window opened without a wish")
	}
	if err := show(ctx, no, true); err != nil {
		t.Errorf("a second icon: %v", err)
	}
	eventually(t, "the window opens again", func() bool { return visible(p.handle) })

	tray.notify("Protection is back.")
	_, _, _ = procPostMessage.Call(p.handle, msgClose, 0, 0)
	eventually(t, "the window closes", func() bool { return !visible(p.handle) })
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
	d := &desktop{}
	for _, a := range []string{"", "http://dns.example.com/", `C:\Windows\System32\calc.exe`, "calc.exe", "file:///C:/x", "https://a.example/ x"} {
		if d.browse(a) == nil {
			t.Errorf("%q was opened", a)
		}
	}
}
