package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// windowFor is the window for a status, as the icon makes it.
func windowFor(s ipc.Status, err error, r report) window {
	v := look(s, err, true)
	return compose(s, err, &v, r)
}

// print is the window as text: the pieces that arrange puts beside each other are on one line.
func (w window) print() string {
	at, _, _ := w.arrange(typewriter(&w), func(n int) int { return n }, endless)
	var b strings.Builder
	for p, text := range w {
		if text == "" {
			continue
		}
		if p > 0 {
			before := piece(p - 1) //nolint:gosec // G115: a few pieces
			for before > 0 && w[before] == "" {
				before--
			}
			if left, me := at[before], at[p]; me.x > left.x && me.y < left.y+left.height {
				b.WriteString(" | ")
			} else {
				b.WriteString("\n")
			}
		}
		text = strings.ReplaceAll(text, "\n", " / ")
		switch forms[p].kind {
		case kindPicture:
			text = "*"
		case kindLine:
			text = "--"
		case kindButton:
			text = "[" + text + "]"
		case kindChoice:
			text = "<" + text + ">"
		case kindField:
			text = "____"
		case kindArea:
			text = "{" + text + "}"
		}
		b.WriteString(text)
	}
	return b.String() + "\n"
}

// typewriter measures texts whose letters are all 7 wide and 16 high.
func typewriter(w *window) func(p piece, width int) (int, int) {
	return func(p piece, width int) (int, int) {
		if k := forms[p].kind; k == kindButton || k == kindChoice || k == kindField {
			return 7*len([]rune(w[p])) + 24, 28
		}
		wide, lines := 0, 0
		for l := range strings.SplitSeq(w[p], "\n") {
			n := 7 * len([]rune(l))
			wide, lines = max(wide, min(n, width)), lines+max(1, (n+width-1)/width)
		}
		return wide, 16 * lines
	}
}

func TestWindow(t *testing.T) {
	since := time.Date(2026, 12, 26, 12, 32, 0, 0, time.Local)
	base := ipc.Status{
		State: ipc.StateProtected, Message: "Protected by dns1.", Since: since, Device: "danas-laptop", Endpoint: "https://192.168.1.10:8443/dns-query",
		PauseMaxMinutes: 30, Version: "1.2.3", Logging: deviceproto.Logging{Mode: deviceproto.LogHideDomainsClients},
	}
	with := func(f func(*ipc.Status)) ipc.Status { s := base; f(&s); return s }
	signIn := func(s *ipc.Status) {
		s.Enrolling, s.SignInURL, s.SignInCode = true, "https://dns.example.com/device", "ABCD-1234"
	}
	none := ipc.Status{State: ipc.StateUnenrolled, Message: "This computer is not connected to a server.", Since: since, Version: "1.2.3"}
	computer := `--
This computer | danas-laptop
Server | https://192.168.1.10:8443/dns-query
`
	facts := computer + `Records | The server records that something is looked up, without the names and without this computer.
`
	for name, c := range map[string]struct {
		s      ipc.Status
		err    error
		report report
		want   string
	}{
		"protected": {base, nil, report{}, `* | Protected by dns1.
Since 2026-12-26 12:32
` + facts + `--
Pause for | <5 minutes / 15 minutes / 30 minutes> | [Pause]
[Check the connection]
Kudurru Agent 1.2.3
`},
		"in a protected group": {with(func(s *ipc.Status) { s.Protected = true }), nil, report{}, `* | Protected by dns1.
Since 2026-12-26 12:32
` + facts + `--
Pause for | <5 minutes / 15 minutes / 30 minutes>
Removal code | ____ | [Pause]
[Check the connection]
Kudurru Agent 1.2.3
`},
		"no pause allowed, after a check": {with(func(s *ipc.Status) { s.PauseMaxMinutes = 0 }), nil, report{"2026-12-26 12:40: Everything works.", "OK: a\nOK: b"}, `* | Protected by dns1.
Since 2026-12-26 12:32
` + facts + `--
[Check the connection] | 2026-12-26 12:40: Everything works.
{OK: a / OK: b}
Kudurru Agent 1.2.3
`},
		"paused": {with(func(s *ipc.Status) { s.State, s.Message = ipc.StatePaused, "Paused until 14:30." }), nil, report{}, `* | Paused until 14:30.
Since 2026-12-26 12:32
[End the pause]
` + computer + `--
[Check the connection]
Kudurru Agent 1.2.3
`},
		"sign-in page of the network": {with(func(s *ipc.Status) { s.State, s.Message, s.PauseMaxMinutes = ipc.StatePortal, "Sign in.", 0 }), nil, report{}, `* | Sign in.
Since 2026-12-26 12:32
[Sign in to this network…]
` + computer + `--
[Check the connection]
Kudurru Agent 1.2.3
`},
		"no server": {none, nil, report{}, `* | This computer is not connected to a server.
` + strings.ReplaceAll(helpConnect, "\n", " / ") + `
[Connect to a server…]
Kudurru Agent 1.2.3
`},
		"a failed enrollment": {func() ipc.Status { s := none; s.EnrollError = "The link has expired."; return s }(), nil, report{}, `* | This computer is not connected to a server.
` + strings.ReplaceAll(helpConnect, "\n", " / ") + `
The link has expired.
[Connect to a server…]
Kudurru Agent 1.2.3
`},
		"enrolling": {func() ipc.Status { s := none; s.Enrolling = true; return s }(), nil, report{}, `* | This computer is not connected to a server.
Kudurru Agent 1.2.3
`},
		"a link that does not work": {func() ipc.Status {
			s := none
			s.Enrolling, s.EnrollError = true, "Another server answered. Ask for a new link."
			return s
		}(), nil, report{}, `* | This computer is not connected to a server.
` + strings.ReplaceAll(helpConnect, "\n", " / ") + `
Another server answered. Ask for a new link.
[Connect to a server…]
Kudurru Agent 1.2.3
`},
		"sign-in at another server": {with(func(s *ipc.Status) {
			signIn(s)
			s.State, s.Message, s.PauseMaxMinutes = ipc.StateBlocked, "Internet names are blocked.", 0
		}), nil, report{}, `* | Internet names are blocked.
Since 2026-12-26 12:32
To connect this computer to its new server, sign in with your browser on this page and enter the code there: / https://dns.example.com/device
Code | ABCD-1234
[Open the sign-in page…]
` + computer + `--
[Check the connection]
Kudurru Agent 1.2.3
`},
		"sign-in at the server": {func() ipc.Status {
			s := ipc.Status{State: ipc.StatePending, Message: "Sign in: https://dns.example.com/device, code ABCD-1234.", Version: "1.2.3"}
			signIn(&s)
			return s
		}(), nil, report{}, `* | Sign in to connect this computer.
Sign in with your browser on this page and enter the code there: / https://dns.example.com/device
Code | ABCD-1234
[Open the sign-in page…]
--
[Check the connection]
Kudurru Agent 1.2.3
`},
		"no service": {ipc.Status{}, ipc.ErrNotRunning, report{"old", "old"}, `* | The Kudurru Agent service is not running.
` + strings.ReplaceAll(helpService, "\n", " / ") + `
`},
		"sentences that are too long for the menu": {func() ipc.Status {
			s := none
			s.Message, s.EnrollError = strings.Repeat("Blocked. ", 30)+"The end.", strings.Repeat("Refused. ", 30)+"The end."
			return s
		}(), nil, report{}, "* | " + strings.Repeat("Blocked. ", 30) + "The end.\n" + strings.ReplaceAll(helpConnect, "\n", " / ") + "\n" + strings.Repeat("Refused. ", 30) + `The end.
[Connect to a server…]
Kudurru Agent 1.2.3
`},
		"a long address for the sign-in": {func() ipc.Status {
			s := ipc.Status{State: ipc.StatePending, Message: "Sign in.", Version: "1.2.3"}
			signIn(&s)
			s.SignInURL = "https://dns.example.com:8443/device?x=" + strings.Repeat("y", 400)
			return s
		}(), nil, report{}, `* | Sign in to connect this computer.
Sign in with your browser on this page and enter the code there: / https://dns.example.com:8443/… (too long to show; use the button)
Code | ABCD-1234
[Open the sign-in page…]
--
[Check the connection]
Kudurru Agent 1.2.3
`},
		"text of a stranger": {with(func(s *ipc.Status) {
			s.Message, s.Device, s.Notice, s.PauseMaxMinutes = "a\x1b[31mb\u202ec", "x\x00\ny", "Call\x07 5555.\r\nAsk for <b>Dana</b> & co.", 0
			s.Endpoint, s.Logging = "https://x/\u200b", deviceproto.Logging{}
		}), nil, report{}, `* | abc
Since 2026-12-26 12:32
--
This computer | x y
Server | https://x/
Notice | {Call 5555. / Ask for <b>Dana</b> & co.}
--
[Check the connection]
Kudurru Agent 1.2.3
`},
	} {
		if got := windowFor(c.s, c.err, c.report).print(); got != c.want {
			t.Errorf("%s:\n%s\nwant:\n%s", name, got, c.want)
		}
	}
}

// endless is a screen on which everything has a place.
const endless = 1 << 20

// TestArrange: no piece lies on another one or outside of the window, whatever is shown and
// however long it is.
func TestArrange(t *testing.T) {
	long := strings.Repeat("A long sentence without an end. ", 40)
	for shown := range 1 << 9 {
		has := func(n int) bool { return shown>>n&1 == 1 }
		s := ipc.Status{State: ipc.StateDegraded, Message: "Short.", Since: time.Now(), Version: "1", PauseMaxMinutes: 60}
		if has(0) {
			s.Message = long
		}
		if has(1) {
			s.State = ipc.StateUnenrolled
		}
		if has(2) {
			s.Device, s.Endpoint = strings.Repeat("w", 128), "https://"+strings.Repeat("x", 280)
		}
		if has(3) {
			s.Notice = strings.Repeat("line\n", 100)
		}
		s.Protected = has(4)
		if has(5) {
			s.SignInURL, s.SignInCode = "https://"+strings.Repeat("y", 200)+".example/", "ABCD-1234"
		}
		if has(6) {
			s.EnrollError = long
		}
		var r report
		if has(7) {
			r = report{long, strings.Repeat(long+"\n", 9)}
		}
		if has(8) {
			s.State = ipc.StatePaused
		}
		w := windowFor(s, nil, r)
		for _, scale := range []int{4, 5, 6, 8, 12} { // quarters: 100 % to 300 %
			unit := func(n int) int { return n * scale / 4 }
			at, width, height := w.arrange(typewriter(&w), unit, endless)
			for p, a := range at {
				if w[p] == "" {
					if a != (box{}) {
						t.Fatalf("%b: piece %d is not shown and has a place", shown, p)
					}
					continue
				}
				if a.width <= 0 || a.height <= 0 || a.x < 0 || a.y < 0 || a.x+a.width > width || a.y+a.height > height {
					t.Fatalf("%b at %d: piece %d at %+v is not in the window of %d by %d", shown, scale, p, a, width, height)
				}
				for q, b := range at[:p] {
					if w[q] != "" && a.x < b.x+b.width && b.x < a.x+a.width && a.y < b.y+b.height && b.y < a.y+a.height {
						t.Fatalf("%b at %d: piece %d at %+v lies on piece %d at %+v", shown, scale, p, a, q, b)
					}
				}
			}
		}
	}
}

// TestSmallScreen: the texts that can be scrolled make room for what is below them.
func TestSmallScreen(t *testing.T) {
	s := ipc.Status{State: ipc.StateProtected, Message: "Protected.", Device: "laptop", Notice: strings.Repeat("line\n", 100), Version: "1", PauseMaxMinutes: 60, Protected: true}
	w := windowFor(s, nil, report{"All is well.", strings.Repeat("OK\n", 50)})
	unit := func(n int) int { return n }
	at, _, all := w.arrange(typewriter(&w), unit, endless)
	if at[pieceNotice].height != forms[pieceNotice].height || at[pieceFindings].height != forms[pieceFindings].height {
		t.Errorf("%+v, %+v", at[pieceNotice], at[pieceFindings])
	}
	at, _, height := w.arrange(typewriter(&w), unit, all-1)
	if height >= all || at[pieceNotice].height >= forms[pieceNotice].height || at[pieceFindings].height >= forms[pieceFindings].height {
		t.Errorf("%d of %d: %+v, %+v", height, all, at[pieceNotice], at[pieceFindings])
	}
	// There is an end to it: a line has to stay.
	if at, _, _ := w.arrange(typewriter(&w), unit, 0); at[pieceNotice].height < 16 || at[pieceFindings].height < 16 {
		t.Errorf("%+v, %+v", at[pieceNotice], at[pieceFindings])
	}
}

func TestPauses(t *testing.T) {
	for most, want := range map[int][]string{
		-1: nil, 0: nil, 1: {"1 minute"}, 5: {"5 minutes"}, 20: {"5 minutes", "15 minutes", "20 minutes"}, 60: {"5 minutes", "15 minutes", "30 minutes", "1 hour"},
		1440: {"5 minutes", "15 minutes", "30 minutes", "1 hour", "2 hours", "4 hours", "8 hours", "24 hours"},
	} {
		var got []string
		for _, m := range pauses(most) {
			got = append(got, minutes(m))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%d: %q", most, got)
		}
	}
}

func TestExamined(t *testing.T) {
	r := examined([]platform.Finding{
		{Severity: platform.SeverityInfo, Message: "Protected\x07 by dns1."},
		{Severity: platform.SeverityInfo, Message: "At home.", Fix: "This is normal."},
		{Severity: platform.SeverityWarning, Message: "Firefox.", Fix: "Turn it off."},
		{Severity: platform.SeverityError, Message: "The clock."},
	}, time.Date(2026, 1, 2, 9, 5, 0, 0, time.Local))
	if r.result != "2026-01-02 09:05: The clock." || r.findings != "OK: Protected by dns1.\n\nNote: At home.\nThis is normal.\n\nWarning: Firefox.\nTurn it off.\n\nProblem: The clock." {
		t.Errorf("%q", r)
	}
	if r := examined([]platform.Finding{{Severity: platform.SeverityInfo, Message: "x"}}, time.Time{}); !strings.HasSuffix(r.result, ": Everything works.") {
		t.Errorf("%q", r)
	}
}

// TestPress uses the window as a person does, with a real server of the protocol.
func TestPress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newService(t)
		s.status = ipc.Status{State: ipc.StateProtected, Message: "Protected by dns1.", PauseMaxMinutes: 30, Protected: true, Version: "1"}
		p := &paper{}
		i := &icon{screen: p, dial: s.dial, window: true, retry: time.Second, browsers: func() []platform.Finding {
			return []platform.Finding{{Severity: platform.SeverityWarning, Message: "Firefox."}}
		}}
		go i.watch(t.Context())
		take := func() (did []string, asked []ipc.Request) {
			synctest.Wait()
			s.mu.Lock()
			defer s.mu.Unlock()
			asked, s.asked = s.asked, nil
			return p.take(), asked
		}
		take()
		i.press(t.Context(), piecePause, 1, "AAAA-BBBB-CCCC")
		if did, asked := take(); did != nil || len(asked) != 1 || asked[0] != (ipc.Request{Op: ipc.OpPause, Minutes: 15, Code: "AAAA-BBBB-CCCC"}) {
			t.Errorf("%q, %+v", did, asked)
		}
		// Nothing is chosen, or the window was older than the state.
		for _, n := range []int{-1, 3} {
			i.press(t.Context(), piecePause, n, "")
		}
		i.press(t.Context(), pieceResume, 0, "")
		i.press(t.Context(), pieceConnect, 0, "")
		i.press(t.Context(), pieceTitle, 0, "")
		if did, asked := take(); did != nil || asked != nil {
			t.Errorf("%q, %+v", did, asked)
		}
		s.refuse = &ipc.Refusal{Code: ipc.CodeCodeWrong, Message: "the removal code is wrong"}
		i.press(t.Context(), piecePause, 0, "x")
		if did, _ := take(); !slices.Equal(did, []string{"tell The removal code is wrong."}) {
			t.Errorf("%q", did)
		}
		s.refuse = nil
		i.press(t.Context(), pieceCheck, 0, "")
		did, asked := take()
		if !slices.Equal(did, []string{"open", "show Protected by dns1.", "show Protected by dns1."}) || len(asked) != 2 {
			t.Errorf("%q, %+v", did, asked)
		}
		if w := p.view.window; !strings.HasSuffix(w[pieceResult], ": The clock is wrong.") || w[pieceFindings] != "Problem: The clock is wrong.\nSet it.\n\nWarning: Firefox." {
			t.Errorf("%q", w)
		}
		// A check that fails leaves no old result.
		s.refuse = errors.New("x")
		i.press(t.Context(), pieceCheck, 0, "")
		if did, _ := take(); len(did) != 4 || !strings.HasPrefix(did[3], "tell ") || p.view.window[pieceResult] != "" || p.view.window[pieceFindings] != "" {
			t.Errorf("%q, %q", did, p.view.window)
		}
	})
}

// TestWorkOnce: a second click does not start the same work again.
func TestWorkOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		i, n, wait := &icon{screen: &paper{}}, 0, make(chan struct{})
		f := func() error { n++; <-wait; return nil }
		go i.work(slotConnect, f)
		synctest.Wait()
		i.work(slotConnect, f)
		close(wait)
		synctest.Wait()
		i.work(slotConnect, f)
		if n != 2 {
			t.Errorf("done %d times", n)
		}
	})
}
