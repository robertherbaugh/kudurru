package main

import (
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/robertherbaugh/kudurru/ee/agent/cli"
	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// mood is the color of the icon (11.3 of dev-docs/device-agent.md). Each one also has a
// sign of its own, for those who cannot tell the colors apart.
type mood uint8

const (
	gray   mood = iota // nothing to say, or paused
	green              // protected
	yellow             // the DNS of the network is in use
	red                // names are refused
)

// slot is one place of the menu. The menu always has the same order.
type slot uint8

const (
	slotState slot = iota
	slotDevice
	slotProblem
	slotCode
	slotLine1
	slotOpen
	slotSignIn
	slotPortal
	slotPause
	slotResume
	slotCheck
	slotConnect
	slotRecords
	slotLine2
	slotVersion
	slots
)

// line reports whether the slot is a line between two groups.
func (s slot) line() bool { return s == slotLine1 || s == slotLine2 }

// acts reports whether a click on the slot does something; the others only say something.
func (s slot) acts() bool { return s >= slotOpen && s <= slotRecords }

// view is what the icon and the window show. A slot without a text is not in the menu.
type view struct {
	mood   mood
	tip    string
	menu   [slots]string
	hidden bool // the managed policy wants no icon
	window window

	signIn  string // the address behind slotSignIn
	minutes int    // behind slotPause
	most    int    // the longest pause that is allowed now, also with the removal code
	records string // behind slotRecords
}

const (
	productName  = "Kudurru Agent"
	pauseMinutes = 5
	maxText      = 200 // of a menu entry, in characters
)

// moods sorts the states of 11.3.
var moods = map[ipc.State]mood{
	ipc.StateProtected: green, ipc.StateTrusted: green, ipc.StateDegraded: yellow, ipc.StatePortal: yellow, ipc.StateBypassed: yellow, ipc.StateBlocked: red,
}

// enrolled reports whether the computer has a server, or waits for the word of one.
func enrolled(s ipc.State) bool { return s != ipc.StateUnenrolled && s != ipc.StateRevoked }

// look makes the menu for a status. err is why there is none. window says that this
// program has a window and can start an enrollment (11.10, rule 7), as on Windows and
// macOS.
func look(s ipc.Status, err error, window bool) view {
	v := view{hidden: s.HideIcon}
	v.menu[slotLine1], v.menu[slotLine2] = "-", "-"
	if window {
		v.menu[slotOpen] = "Open " + productName
	}
	if err != nil {
		v.tip = "The Kudurru Agent service is not running."
		if !errors.Is(err, ipc.ErrNotRunning) {
			v.tip = "The Kudurru Agent service does not answer."
		}
		v.menu[slotState], v.menu[slotLine2] = v.tip, ""
		if !window {
			v.menu[slotLine1] = ""
		}
		return v
	}
	v.mood = moods[s.State]
	// The service has cleaned its texts already; this program has other rights and trusts
	// nobody (rule 9).
	v.tip = ipc.PlainText(s.Message, maxText, false)
	v.menu[slotState] = v.tip
	if d := ipc.PlainText(s.Device, 64, false); d != "" {
		v.menu[slotDevice] = "This computer: " + d
	}
	v.menu[slotProblem] = ipc.PlainText(s.EnrollError, maxText, false)
	has := enrolled(s.State)
	if u := webAddress(s.SignInURL); u != "" {
		v.signIn = u
		v.menu[slotSignIn] = "Sign in at " + ipc.PlainText(host(u), 80, false) + "…"
		if c := ipc.PlainText(s.SignInCode, 32, false); c != "" {
			v.menu[slotCode] = "Code: " + c
		}
	}
	if s.State == ipc.StatePortal {
		v.menu[slotPortal] = "Sign in to this network…"
	}
	switch {
	case s.State == ipc.StatePaused:
		v.menu[slotResume] = "End the pause"
	case s.PauseMaxMinutes > 0 && has && s.State != ipc.StatePending:
		v.most, v.minutes = s.PauseMaxMinutes, min(pauseMinutes, s.PauseMaxMinutes)
		// In a protected group a pause needs the removal code. This menu has no place for
		// one; the window and the command line do.
		if !s.Protected {
			v.menu[slotPause] = "Pause for " + minutes(v.minutes)
		}
	}
	if has {
		v.menu[slotCheck] = "Check the connection"
	} else if window && (!s.Enrolling || s.EnrollError != "") { // another link takes the place of one that does not work
		v.menu[slotConnect] = "Connect to a server…"
	}
	v.records = ipc.Records(s.Logging)
	if n := ipc.PlainText(s.Notice, 1000, true); n != "" {
		v.records = strings.TrimSpace(v.records + "\n\nNotice of the administrator:\n" + n)
	}
	if v.records != "" && !window { // the window has it in full
		v.menu[slotRecords] = "What your server records"
	}
	if s.Version != "" {
		v.menu[slotVersion] = productName + " " + ipc.PlainText(s.Version, 64, false)
	} else {
		v.menu[slotLine2] = ""
	}
	if !slices.ContainsFunc(v.menu[slotOpen:slotLine2], func(s string) bool { return s != "" }) {
		v.menu[slotLine1] = ""
	}
	return v
}

// webAddress returns an address that a browser may open, or "" (11.10, rule 8): https,
// with a host, without a user name, and with nothing in it that a program could take for
// something else.
func webAddress(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || len(s) > 2048 {
		return ""
	}
	out := u.String()
	if strings.ContainsFunc(out, func(r rune) bool { return r <= ' ' || r > '~' || strings.ContainsRune("\"'`<>\\^{}|", r) }) {
		return ""
	}
	return out
}

func host(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return u.Host
}

// diagnosis is what "Check the connection" says without a window: the worst that was found
// and what to do about it.
func diagnosis(all []platform.Finding) string {
	result, fix, _ := cli.Verdict(all)
	return strings.TrimSpace(ipc.PlainText(result, 500, false) + "\n" + ipc.PlainText(fix, 500, false))
}
