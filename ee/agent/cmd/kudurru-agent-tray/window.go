package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/cli"
	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// The window of Windows and macOS (11.3 of dev-docs/device-agent.md) shows what the
// command "kudurru-agent status" prints, and has a button for everything that a person
// without administrator rights may do. Each system draws it with its own controls. What is
// in it, and where, is decided here: so both look the same, and a test needs no desktop.

// piece is one control of the window. The order is also the one of the Tab key and of a
// screen reader. A piece without a text is not shown.
type piece uint8

const (
	pieceSign piece = iota
	pieceTitle
	pieceSince
	pieceHelp
	pieceProblem
	pieceCodeName
	pieceCode
	pieceSignIn
	piecePortal
	pieceConnect
	pieceResume
	pieceLine1
	pieceDeviceName
	pieceDevice
	pieceAddressName
	pieceAddress
	pieceRecordsName
	pieceRecords
	pieceNoticeName
	pieceNotice
	pieceLine2
	pieceTimeName
	pieceTime
	pieceRemovalName
	pieceRemoval
	piecePause
	pieceCheck
	pieceResult
	pieceFindings
	pieceVersion
	pieces
)

// kind is what a piece is made of.
type kind uint8

const (
	kindText    kind = iota // of one or more lines
	kindPicture             // the icon
	kindLine                // between two groups
	kindButton
	kindChoice // one of several lines of the text
	kindField  // where a person types; the text is the name of the field
	kindArea   // a longer text that can be scrolled and copied
)

// font is how a text looks. The sizes and colors are those of the system.
type font uint8

const (
	fontNormal font = iota
	fontLarge       // the sentence about the state
	fontFaint       // less important
	fontCode        // to compare or to type
)

// form is how a piece is made. The lengths are in units, of which a normal screen has 96
// in an inch; 0 means as large as the text needs.
type form struct {
	kind   kind
	font   font
	width  int
	height int // of an area: at most
}

const (
	windowWidth = 460
	signSize    = 40
	nameWidth   = 104
)

var forms = [pieces]form{
	pieceSign:        {kind: kindPicture, width: signSize, height: signSize},
	pieceTitle:       {font: fontLarge},
	pieceSince:       {font: fontFaint},
	pieceCodeName:    {font: fontFaint, width: nameWidth},
	pieceCode:        {font: fontCode},
	pieceSignIn:      {kind: kindButton},
	piecePortal:      {kind: kindButton},
	pieceConnect:     {kind: kindButton},
	pieceResume:      {kind: kindButton},
	pieceLine1:       {kind: kindLine, height: 1},
	pieceDeviceName:  {font: fontFaint, width: nameWidth},
	pieceAddressName: {font: fontFaint, width: nameWidth},
	pieceRecordsName: {font: fontFaint, width: nameWidth},
	pieceNoticeName:  {font: fontFaint, width: nameWidth},
	pieceNotice:      {kind: kindArea, height: 76},
	pieceLine2:       {kind: kindLine, height: 1},
	pieceTimeName:    {font: fontFaint, width: nameWidth},
	pieceTime:        {kind: kindChoice, width: 136},
	pieceRemovalName: {font: fontFaint, width: nameWidth},
	pieceRemoval:     {kind: kindField, width: 136},
	piecePause:       {kind: kindButton},
	pieceCheck:       {kind: kindButton},
	pieceFindings:    {kind: kindArea, height: 132},
	pieceVersion:     {font: fontFaint},
}

// buttons are the places of the menu that do the same.
var buttons = map[piece]slot{
	pieceSignIn: slotSignIn, piecePortal: slotPortal, pieceConnect: slotConnect, pieceResume: slotResume, piecePause: slotPause, pieceCheck: slotCheck,
}

// window is what the window shows: the text of each piece.
type window [pieces]string

// report is the last result of "Check the connection".
type report struct {
	result, findings string
}

// longest are the pauses to choose from, up to the one that is allowed.
var longest = []int{5, 15, 30, 60, 2 * 60, 4 * 60, 8 * 60}

func pauses(most int) []int {
	var out []int
	for _, m := range longest {
		if m < most {
			out = append(out, m)
		}
	}
	if most > 0 {
		out = append(out, most)
	}
	return out
}

func minutes(n int) string {
	switch {
	case n == 1:
		return "1 minute"
	case n == 60:
		return "1 hour"
	case n%60 == 0:
		return fmt.Sprintf("%d hours", n/60)
	default:
		return fmt.Sprintf("%d minutes", n)
	}
}

const (
	helpConnect = "1. Open the dashboard of your server, go to Devices and click \"Add a device\".\n2. Click \"Create link\", then \"Copy link\".\n3. Click the button below. It needs administrator rights, and shows the server before it connects."
	helpService = "The service starts together with this computer, so restart the computer first. If names still do not resolve after that, an administrator can put the DNS settings back. " + helpRestore
	helpSignIn  = "Sign in with your browser on this page and enter the code there:\n"
	helpMove    = "To connect this computer to its new server, sign in with your browser on this page and enter the code there:\n"
)

const (
	maxSentence = 500 // of the state or a failed enrollment, in characters; the window breaks lines
	maxAddress  = 300 // that a person can still read and type
)

// compose makes the content of the window. v is the menu for the same status, whose texts
// are clean already.
func compose(s ipc.Status, err error, v *view, r report) (w window) {
	row := func(name, p piece, title, text string) {
		if text != "" {
			w[name], w[p] = title, text
		}
	}
	w[pieceSign], w[pieceTitle] = "-", v.tip
	if err != nil {
		w[pieceHelp] = helpService
		return w
	}
	// The menu cuts these two earlier.
	w[pieceTitle], w[pieceProblem] = ipc.PlainText(s.Message, maxSentence, false), ipc.PlainText(s.EnrollError, maxSentence, false)
	w[pieceVersion] = v.menu[slotVersion]
	for p, s := range buttons {
		w[p] = v.menu[s]
	}
	if v.menu[slotConnect] != "" {
		w[pieceHelp] = helpConnect
	}
	if v.signIn != "" {
		// The button has no place for the address (11.10, rule 8). Of a very long one the
		// person sees at least whose page it is.
		address := v.signIn
		if len(address) > maxAddress {
			address = "https://" + ipc.PlainText(host(address), maxAddress, false) + "/… (too long to show; use the button)"
		}
		if s.State == ipc.StatePending || !enrolled(s.State) {
			// The sentence of the service has the address and the code in it.
			w[pieceTitle], w[pieceHelp] = "Sign in to connect this computer.", helpSignIn+address
		} else {
			// The server from before is in use until the new one works.
			w[pieceHelp] = helpMove + address
		}
		row(pieceCodeName, pieceCode, "Code", ipc.PlainText(s.SignInCode, 32, false))
		w[pieceSignIn] = "Open the sign-in page…"
	}
	if enrolled(s.State) {
		if !s.Since.IsZero() {
			w[pieceSince] = "Since " + s.Since.Local().Format("2006-01-02 15:04")
		}
		row(pieceDeviceName, pieceDevice, "This computer", ipc.PlainText(s.Device, 128, false))
		row(pieceAddressName, pieceAddress, "Server", ipc.PlainText(s.Endpoint, 300, false))
	}
	if s.State == ipc.StateProtected { // in the others no name goes to the server
		row(pieceRecordsName, pieceRecords, "Records", ipc.Records(s.Logging))
	}
	row(pieceNoticeName, pieceNotice, "Notice", ipc.PlainText(s.Notice, 1000, true))
	if w.any(pieceDeviceName, pieceNotice) {
		w[pieceLine1] = "-"
	}
	if w[piecePause] = ""; v.most > 0 {
		var times []string
		for _, m := range pauses(v.most) {
			times = append(times, minutes(m))
		}
		w[piecePause] = "Pause"
		row(pieceTimeName, pieceTime, "Pause for", strings.Join(times, "\n"))
		if s.Protected {
			row(pieceRemovalName, pieceRemoval, "Removal code", "Removal code")
		}
	}
	if w[pieceCheck] != "" {
		w[pieceLine2], w[pieceResult], w[pieceFindings] = "-", r.result, r.findings
	}
	return w
}

// any reports whether one of the pieces from first to last is shown.
func (w *window) any(first, last piece) bool {
	return slices.ContainsFunc(w[first:last+1], func(s string) bool { return s != "" })
}

// examined turns the findings of a check into its report. The day and the time are part of
// it, because the state goes on to change while the window has the report.
func examined(all []platform.Finding, at time.Time) report {
	result, _, _ := cli.Verdict(all)
	r := report{result: at.Local().Format("2006-01-02 15:04") + ": " + ipc.PlainText(result, 500, false)}
	var found []string
	for _, f := range all {
		word := map[platform.Severity]string{platform.SeverityWarning: "Warning", platform.SeverityError: "Problem"}[f.Severity]
		switch {
		case word != "":
		case f.Fix != "":
			word = "Note"
		default:
			word = "OK"
		}
		text := word + ": " + ipc.PlainText(f.Message, 500, false)
		if fix := ipc.PlainText(f.Fix, 500, false); fix != "" {
			text += "\n" + fix
		}
		found = append(found, text)
	}
	r.findings = strings.Join(found, "\n\n")
	return r
}

// box is the place of a piece, from the upper left corner of the window.
type box struct{ x, y, width, height int }

// arrange finds the places of all pieces that are shown, and the size of the window.
// measure says how large a piece is when it may be width wide; unit turns a length of
// forms into one of the screen. most is the height that the screen has: the longer texts,
// which can be scrolled, get less of it where it is too little for all.
func (w *window) arrange(measure func(p piece, width int) (int, int), unit func(int) int, most int) (at [pieces]box, width, height int) {
	const all = 4
	for part := all; ; part-- {
		at, width, height = w.layout(measure, unit, func(area int) int { return unit(area) * part / all })
		if height <= most || part == 1 {
			return at, width, height
		}
	}
}

func (w *window) layout(measure func(p piece, width int) (int, int), unit, limit func(int) int) (at [pieces]box, width, height int) {
	margin, gap, group := unit(20), unit(8), unit(16)
	width = unit(windowWidth)
	y := margin
	size := func(p piece, most int) (int, int) {
		f := forms[p]
		if f.width > 0 {
			most = min(most, unit(f.width))
		}
		var wide, high int
		switch f.kind {
		case kindLine, kindPicture:
			wide, high = most, max(1, unit(f.height))
		case kindArea:
			_, high = measure(p, most)
			wide, high = most, min(high, limit(f.height))
		default:
			wide, high = measure(p, most)
			wide = min(wide, most)
		}
		if f.width > 0 {
			wide = most
		}
		return wide, high
	}
	// put places pieces beside each other and goes on below them.
	put := func(center bool, row ...piece) {
		x, tallest := margin, 0
		for _, p := range row {
			if w[p] == "" {
				continue
			}
			wide, high := size(p, width-margin-x)
			at[p] = box{x, y, wide, high}
			x, tallest = x+wide+gap, max(tallest, high)
		}
		if tallest == 0 {
			return
		}
		for _, p := range row {
			if center && w[p] != "" {
				at[p].y += (tallest - at[p].height) / 2
			}
		}
		y += tallest + gap
	}
	// The sentence stands beside the icon, in its middle when it is short.
	put(false, pieceSign)
	x := margin + unit(signSize) + unit(12)
	_, high := size(pieceTitle, width-margin-x)
	small := 0
	if w[pieceSince] != "" {
		_, small = size(pieceSince, width-margin-x)
	}
	top := margin + max(0, unit(signSize)-high-small)/2
	at[pieceTitle] = box{x, top, width - margin - x, high}
	if small > 0 {
		at[pieceSince] = box{x, top + high, width - margin - x, small}
	}
	high += small
	y = margin + max(unit(signSize), high) + unit(12)

	put(false, pieceHelp)
	put(false, pieceProblem)
	put(true, pieceCodeName, pieceCode)
	for _, p := range []piece{pieceSignIn, piecePortal, pieceConnect, pieceResume} {
		put(false, p)
	}
	line := func(p piece) {
		if w[p] != "" {
			y += group - gap
			put(false, p)
			y += group - gap
		}
	}
	line(pieceLine1)
	put(false, pieceDeviceName, pieceDevice)
	put(false, pieceAddressName, pieceAddress)
	put(false, pieceRecordsName, pieceRecords)
	put(false, pieceNoticeName, pieceNotice)
	line(pieceLine2)
	if w[pieceRemoval] == "" {
		put(true, pieceTimeName, pieceTime, piecePause)
	} else {
		put(true, pieceTimeName, pieceTime)
		put(true, pieceRemovalName, pieceRemoval, piecePause)
	}
	put(true, pieceCheck, pieceResult)
	put(false, pieceFindings)
	if w[pieceVersion] != "" {
		y += group - gap
		put(false, pieceVersion)
	}
	return at, width, y - gap + margin
}
