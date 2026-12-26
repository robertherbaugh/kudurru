package main

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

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

// TestDesktop opens the window and closes it again. Nobody looks at the icon here.
func TestDesktop(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	dialed := make(chan struct{}, 1)
	ended := make(chan error, 1)
	go func() {
		ended <- show(ctx, func(context.Context) (net.Conn, error) {
			select {
			case dialed <- struct{}{}:
			default:
			}
			return nil, ipc.ErrNotRunning
		})
	}()
	select {
	case <-dialed:
	case err := <-ended:
		t.Fatalf("ended too early: %v", err)
	case <-time.After(20 * time.Second):
		t.Fatal("the program does not ask the service")
	}
	time.Sleep(time.Second)
	tray.show(look(ipc.Status{State: ipc.StateProtected, Message: "Protected by dns1 & co."}, nil, true))
	tray.notify("Protection is back.")
	time.Sleep(time.Second)
	if err := show(ctx, func(context.Context) (net.Conn, error) { return nil, errors.New("the second one asks") }); err != nil {
		t.Errorf("a second icon: %v", err)
	}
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
