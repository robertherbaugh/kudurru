package main

import (
	"errors"
	"fmt"
	"image"
	"strings"
	"testing"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// menu is the menu as text, one entry on each line.
func menu(v view) string {
	var b strings.Builder
	for s, text := range v.menu {
		switch {
		case text == "":
		case slot(s).line(): //nolint:gosec // G115: a few entries
			b.WriteString("--\n")
		case slot(s).acts(): //nolint:gosec // G115: a few entries
			fmt.Fprintf(&b, "[%s]\n", text)
		default:
			b.WriteString(text + "\n")
		}
	}
	return b.String()
}

func TestLook(t *testing.T) {
	base := ipc.Status{State: ipc.StateProtected, Message: "Protected by dns1.", Device: "Danas Laptop", PauseMaxMinutes: 30, Version: "1.2.3", Logging: deviceproto.Logging{Mode: deviceproto.LogFull}}
	with := func(f func(*ipc.Status)) ipc.Status { s := base; f(&s); return s }
	for name, c := range map[string]struct {
		s      ipc.Status
		err    error
		window bool
		mood   mood
		menu   string
	}{
		"protected": {base, nil, false, green, `Protected by dns1.
This computer: Danas Laptop
--
[Pause for 5 minutes]
[Check the connection]
[What your server records]
--
Kudurru Agent 1.2.3
`},
		"a short pause is the longest": {with(func(s *ipc.Status) { s.PauseMaxMinutes, s.Logging = 2, deviceproto.Logging{} }), nil, false, green, `Protected by dns1.
This computer: Danas Laptop
--
[Pause for 2 minutes]
[Check the connection]
--
Kudurru Agent 1.2.3
`},
		"no pause allowed": {with(func(s *ipc.Status) { s.PauseMaxMinutes, s.Logging = 0, deviceproto.Logging{} }), nil, false, green, `Protected by dns1.
This computer: Danas Laptop
--
[Check the connection]
--
Kudurru Agent 1.2.3
`},
		"protected group": {with(func(s *ipc.Status) { s.Protected, s.Logging = true, deviceproto.Logging{} }), nil, false, green, `Protected by dns1.
This computer: Danas Laptop
--
[Check the connection]
--
Kudurru Agent 1.2.3
`},
		"paused": {with(func(s *ipc.Status) {
			s.State, s.Message, s.Logging = ipc.StatePaused, "Paused until 14:30.", deviceproto.Logging{}
		}), nil, false, gray, `Paused until 14:30.
This computer: Danas Laptop
--
[End the pause]
[Check the connection]
--
Kudurru Agent 1.2.3
`},
		"sign-in page of the network": {with(func(s *ipc.Status) {
			s.State, s.Message, s.PauseMaxMinutes, s.Logging = ipc.StatePortal, "Sign in.", 0, deviceproto.Logging{}
		}), nil, false, yellow, `Sign in.
This computer: Danas Laptop
--
[Sign in to this network…]
[Check the connection]
--
Kudurru Agent 1.2.3
`},
		"with a window": {base, nil, true, green, `Protected by dns1.
This computer: Danas Laptop
--
[Open Kudurru Agent]
[Pause for 5 minutes]
[Check the connection]
--
Kudurru Agent 1.2.3
`},
		"no server on Windows": {ipc.Status{State: ipc.StateUnenrolled, Message: "This computer is not connected to a server.", PauseMaxMinutes: 30, Version: "1"}, nil, true, gray, `This computer is not connected to a server.
--
[Open Kudurru Agent]
[Connect to a server…]
--
Kudurru Agent 1
`},
		"no server on Linux": {ipc.Status{State: ipc.StateUnenrolled, Message: "This computer is not connected to a server.", EnrollError: "The link has expired.", Version: "1"}, nil, false, gray, `This computer is not connected to a server.
The link has expired.
--
Kudurru Agent 1
`},
		"sign-in at the server": {ipc.Status{State: ipc.StatePending, Message: "Sign in.", Enrolling: true, SignInURL: "https://dns.example.com:8443/device?x=1", SignInCode: "ABCD-1234", PauseMaxMinutes: 5, Version: "1"}, nil, false, gray, `Sign in.
Code: ABCD-1234
--
[Sign in at dns.example.com:8443…]
[Check the connection]
--
Kudurru Agent 1
`},
		"no service":         {ipc.Status{}, errors.Join(errors.New("x"), ipc.ErrNotRunning), false, gray, "The Kudurru Agent service is not running.\n"},
		"no service, window": {ipc.Status{}, ipc.ErrNotRunning, true, gray, "The Kudurru Agent service is not running.\n--\n[Open Kudurru Agent]\n"},
		"a strange service":  {ipc.Status{}, errors.New("x"), false, gray, "The Kudurru Agent service does not answer.\n"},
		"names are refused":  {ipc.Status{State: ipc.StateBlocked, Message: "Internet names are blocked until your server can be reached."}, nil, false, red, "Internet names are blocked until your server can be reached.\n--\n[Check the connection]\n"},
		"text of a stranger": {ipc.Status{State: ipc.StateDegraded, Message: "\x1b[31mred\x07 & <b>bold</b>\u202e\ntwo"}, nil, false, yellow, "red & <b>bold</b> two\n--\n[Check the connection]\n"},
	} {
		v := look(c.s, c.err, c.window)
		if v.mood != c.mood || menu(v) != c.menu {
			t.Errorf("%s: %d\n%s", name, v.mood, menu(v))
		}
		if v.tip != strings.SplitN(c.menu, "\n", 2)[0] {
			t.Errorf("%s: tip %q", name, v.tip)
		}
	}
	if !look(ipc.Status{HideIcon: true}, nil, true).hidden {
		t.Error("the policy that hides the icon is not kept")
	}
}

func TestRecords(t *testing.T) {
	v := look(ipc.Status{State: ipc.StateProtected, Notice: "Call 5555.\nAsk for Dana.\x1b]0;x\x07", Logging: deviceproto.Logging{Mode: deviceproto.LogFull, Address: true}}, nil, false)
	want := "The server records the names that this computer looks up, and the network address it asks from.\n\nNotice of the administrator:\nCall 5555.\nAsk for Dana."
	if v.records != want {
		t.Errorf("%q", v.records)
	}
	if v := look(ipc.Status{State: ipc.StateUnenrolled}, nil, false); v.menu[slotRecords] != "" {
		t.Error("nothing is known about a server")
	}
}

// TestWebAddress is rule 8 of 11.10: only https reaches the browser.
func TestWebAddress(t *testing.T) {
	for in, want := range map[string]string{
		"https://dns.example.com/device?code=A%20B": "https://dns.example.com/device?code=A%20B",
		"https://dns.example.com:8443":              "https://dns.example.com:8443",
		"HTTPS://dns.example.com/":                  "https://dns.example.com/",
		"http://dns.example.com/":                   "",
		"file:///etc/passwd":                        "",
		"javascript:alert(1)":                       "",
		"https:dns.example.com":                     "",
		"https:///x":                                "",
		"https://user@dns.example.com/":             "",
		"-https://dns.example.com/":                 "",
		"calc.exe":                                  "",
		`\\server\share\x.exe`:                      "",
		"":                                          "",
		"https://dns.example.com/" + strings.Repeat("a", 3000): "",
	} {
		if got := webAddress(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	for _, in := range []string{"https://a.example/\" & calc", "https://a.example/$(reboot)`x`", "https://a.example/a b", "https://a.example/\n", "https://a.example/ü"} {
		if got := webAddress(in); strings.ContainsAny(got, " \"`<>\n\x00") || strings.ContainsFunc(got, func(r rune) bool { return r > '~' }) {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestDiagnosis(t *testing.T) {
	f := func(s platform.Severity, m, fix string) platform.Finding {
		return platform.Finding{Severity: s, Message: m, Fix: fix}
	}
	if got := diagnosis([]platform.Finding{f(platform.SeverityInfo, "ok", ""), f(platform.SeverityWarning, "w", "a"), f(platform.SeverityError, "e\x1b[1m", "b")}); got != "e\nb" {
		t.Errorf("%q", got)
	}
	if got := diagnosis([]platform.Finding{f(platform.SeverityInfo, "ok", ""), f(platform.SeverityWarning, "w", "")}); got != "w" {
		t.Errorf("%q", got)
	}
	if got := diagnosis(nil); got != "Everything works." {
		t.Errorf("%q", got)
	}
}

func TestDraw(t *testing.T) {
	seen := map[string]mood{}
	for m := range colors {
		for _, size := range []int{16, 20, 32, 64} {
			p := draw(m, size)
			if p.Rect != image.Rect(0, 0, size, size) || p.NRGBAAt(0, 0).A != 0 || p.NRGBAAt(size/2, 2).A < 0x80 {
				t.Errorf("mood %d size %d: no disk", m, size)
			}
			white := 0
			for y := range size {
				for x := range size {
					if c := p.NRGBAAt(x, y); c.R > 0xf0 && c.G > 0xf0 && c.B > 0xf0 && c.A == 0xff {
						white++
					}
				}
			}
			if white == 0 {
				t.Errorf("mood %d size %d: no sign", m, size)
			}
			if old, twice := seen[string(p.Pix)]; twice {
				t.Errorf("moods %d and %d look the same", old, m)
			}
			seen[string(p.Pix)] = m
		}
	}
}
