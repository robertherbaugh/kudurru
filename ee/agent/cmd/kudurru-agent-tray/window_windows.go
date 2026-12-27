package main

import (
	"errors"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procCreateDialog      = user32.NewProc("CreateDialogIndirectParamW")
	procIsDialogMessage   = user32.NewProc("IsDialogMessageW")
	procDialogDPI         = user32.NewProc("SetDialogDpiChangeBehavior")
	procGetDpiForWindow   = user32.NewProc("GetDpiForWindow")
	procParametersForDpi  = user32.NewProc("SystemParametersInfoForDpi")
	procAdjustRectForDpi  = user32.NewProc("AdjustWindowRectExForDpi")
	procMonitorFromWindow = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfo    = user32.NewProc("GetMonitorInfoW")
	procGetWindowRect     = user32.NewProc("GetWindowRect")
	procSetWindowPos      = user32.NewProc("SetWindowPos")
	procShowWindow        = user32.NewProc("ShowWindow")
	procIsWindowVisible   = user32.NewProc("IsWindowVisible")
	procIsIconic          = user32.NewProc("IsIconic")
	procSendMessage       = user32.NewProc("SendMessageW")
	procSetWindowText     = user32.NewProc("SetWindowTextW")
	procGetWindowText     = user32.NewProc("GetWindowTextW")
	procGetFocus          = user32.NewProc("GetFocus")
	procShowScrollBar     = user32.NewProc("ShowScrollBar")
	procRedrawWindow      = user32.NewProc("RedrawWindow")
	procGetSysColor       = user32.NewProc("GetSysColor")
	procGetSysColorBrush  = user32.NewProc("GetSysColorBrush")
	procLoadImage         = user32.NewProc("LoadImageW")
	procGetDC             = user32.NewProc("GetDC")
	procReleaseDC         = user32.NewProc("ReleaseDC")
	procDrawText          = user32.NewProc("DrawTextW")
	procCreateFont        = gdi32.NewProc("CreateFontIndirectW")
	procSelectObject      = gdi32.NewProc("SelectObject")
	procSetTextColor      = gdi32.NewProc("SetTextColor")
	procSetBkColor        = gdi32.NewProc("SetBkColor")
	procMoveMemory        = kernel32.NewProc("RtlMoveMemory")
)

const (
	styleChild, styleVisible, styleTab, styleScroll = 0x40000000, 0x10000000, 0x10000, 0x200000
	// A caption with a menu of the system, and children that are drawn on their own.
	styleWindow = 0xc00000 | 0x80000 | 0x20000 | 0x2000000

	msgSize        = 0x0005
	msgSetFont     = 0x0030
	msgSetIcon     = 0x0080
	msgCommand     = 0x0111
	msgColorEdit   = 0x0133
	msgColorDialog = 0x0136
	msgColorStatic = 0x0138
	msgNextControl = 0x0028
	msgMark        = 0x00b1 // from a character to another one
	msgScrollTo    = 0x00b7 // to the mark
	msgLines       = 0x00ba
	msgLimitText   = 0x00c5
	msgMargins     = 0x00d3
	msgStaticIcon  = 0x0170
	msgAddLine     = 0x0143 // of a choice
	msgChosen      = 0x0147
	msgForget      = 0x014b
	msgChoose      = 0x014e

	colorWindow, colorText, colorLine, colorFaint = 5, 8, 16, 17

	firstControl = 100 // the number of the first piece; 1 and 2 are the keys Enter and Esc
	maxTyped     = 64
)

type rect struct{ left, top, right, bottom int32 }

type logFont struct {
	height, width, escapement, orientation, weight int32
	italic, underline, strikeOut, charSet          byte
	outPrecision, clipPrecision, quality, pitch    byte
	face                                           [32]uint16
}

// metrics is NONCLIENTMETRICSW.
type metrics struct {
	size                                  uint32
	border, scrollWidth, scrollHeight     int32
	captionWidth, captionHeight           int32
	caption                               logFont
	smallCaptionWidth, smallCaptionHeight int32
	smallCaption                          logFont
	menuWidth, menuHeight                 int32
	menu, status, message                 logFont
	paddedBorder                          int32
}

// pane is the window. Only its thread uses it. It is a dialog of the system, so the keys
// Tab, Enter and Esc work as everywhere.
type pane struct {
	handle   uintptr
	press    func(p piece, choice int, code string)
	controls [pieces]uintptr
	fonts    [fontCode + 1]uintptr
	picture  uintptr // the icon in the window
	mood     mood
	dpi      int
	scale    int    // of the lengths in forms: the DPI, or more when the person wants larger text
	content  window // what the controls show
	areas    map[area]int
	placed   bool // it was on the screen before
	late     bool // it was minimized when its size had to change
}

// area is what the height of a longer text depends on, beside the font.
type area struct {
	text  string
	width int
}

// openPane makes the window, which is not visible yet. There is one in the program, because
// Windows calls a function and not a method.
func openPane(press func(piece, int, string)) (*pane, error) {
	if err := errors.Join(procGetDpiForWindow.Find(), procParametersForDpi.Find(), procAdjustRectForDpi.Find()); err != nil {
		return nil, err // older than the first Windows that the agent supports
	}
	var instance windows.Handle
	if err := windows.GetModuleHandleEx(0, nil, &instance); err != nil {
		return nil, err
	}
	// DLGTEMPLATE without a menu, a class, a title and controls.
	template := struct {
		style, extended     uint32
		items               uint16
		x, y, width, height int16
		menu, class, title  uint16
	}{style: styleWindow}
	p := &pane{press: press}
	r, _, err := procCreateDialog.Call(uintptr(instance), uintptr(unsafe.Pointer(&template)), 0, windows.NewCallback(paneProcedure), 0) //nolint:gosec // G103: a structure of the system
	if r == 0 {
		return nil, err
	}
	p.handle = r
	setText(p.handle, productName)
	if procDialogDPI.Find() == nil {
		const byProgram = 1 // DDC_DISABLE_ALL: this program moves its controls itself
		_, _, _ = procDialogDPI.Call(p.handle, byProgram, byProgram)
	}
	for size, metric := range map[uintptr]uintptr{0: 49, 1: 11} { // the small and the large icon: SM_CXSMICON, SM_CXICON
		side, _, _ := procGetSystemMetrics.Call(metric)
		const icon = 1
		if h, _, _ := procLoadImage.Call(uintptr(instance), 1, icon, side, side, 0); h != 0 {
			send(p.handle, msgSetIcon, size, h)
		}
	}
	for n := range pieces {
		c := controlFor(forms[n].kind)
		h, _, err := procCreateWindowEx.Call(c.extended, uintptr(unsafe.Pointer(wide(c.class))), 0, styleChild|c.style, 0, 0, 0, 0, p.handle, uintptr(n)+firstControl, uintptr(instance), 0) //nolint:gosec // G103: a structure of the system
		if h == 0 {
			_, _, _ = procDestroyWindow.Call(p.handle)
			return nil, err
		}
		p.controls[n] = h
	}
	send(p.controls[pieceRemoval], msgLimitText, maxTyped, 0)
	p.dress()
	return p, nil
}

type control struct {
	class    string
	style    uintptr
	extended uintptr
}

func controlFor(k kind) control {
	const sunken = 0x200 // WS_EX_CLIENTEDGE
	switch k {
	case kindPicture:
		return control{class: "STATIC", style: 0x3 | 0x200} // SS_ICON | SS_CENTERIMAGE
	case kindLine:
		return control{class: "STATIC"} // all of it in one color
	case kindButton:
		return control{class: "BUTTON", style: styleTab}
	case kindChoice:
		return control{class: "COMBOBOX", style: styleTab | styleScroll | 0x3} // CBS_DROPDOWNLIST
	case kindField:
		return control{class: "EDIT", style: styleTab | 0x80, extended: sunken} // ES_AUTOHSCROLL
	case kindArea:
		return control{class: "EDIT", style: styleTab | styleScroll | 0x4 | 0x40 | 0x800} // ES_MULTILINE | ES_AUTOVSCROLL | ES_READONLY
	default:
		return control{class: "STATIC", style: 0x80 | 0x2000} // SS_NOPREFIX | SS_EDITCONTROL, which also breaks a long address
	}
}

func send(window uintptr, msg, w, l uintptr) uintptr {
	r, _, _ := procSendMessage.Call(window, msg, w, l)
	return r
}

func setText(window uintptr, text string) {
	_, _, _ = procSetWindowText.Call(window, uintptr(unsafe.Pointer(wide(text)))) //nolint:gosec // G103: a structure of the system
}

// text returns what a person has typed.
func text(window uintptr) string {
	b := make([]uint16, maxTyped+1)
	_, _, _ = procGetWindowText.Call(window, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b))) //nolint:gosec // G103: a structure of the system
	return windows.UTF16ToString(b)
}

func visible(window uintptr) bool {
	r, _, _ := procIsWindowVisible.Call(window)
	return r != 0
}

// unit turns a length of forms into pixels.
func (p *pane) unit(n int) int { return (n*p.scale + 48) / 96 }

// dress gives the window the fonts of the system in the size for its screen.
func (p *pane) dress() {
	dpi, _, _ := procGetDpiForWindow.Call(p.handle)
	if p.dpi = int(dpi); p.dpi == 0 {
		p.dpi = 96
	}
	p.scale = p.dpi
	m := metrics{message: logFont{height: int32(-p.unit(12))}} //nolint:gosec // G115: a small size
	m.size = uint32(unsafe.Sizeof(m))
	const nonClientMetrics = 0x29
	_, _, _ = procParametersForDpi.Call(nonClientMetrics, uintptr(m.size), uintptr(unsafe.Pointer(&m)), 0, uintptr(p.dpi)) //nolint:gosec // G103: a structure of the system
	// Windows can make all text larger. The columns and the choice have to grow with it.
	p.scale = min(max(p.dpi, p.dpi*int(max(m.message.height, -m.message.height))/p.unit(12)), p.dpi*3/2)
	large, code := m.message, m.message
	const halfBold = 600
	large.height, large.weight = large.height*3/2, halfBold
	code.height = code.height * 3 / 2
	fill(code.face[:], "Consolas")
	p.areas = map[area]int{}
	old := p.fonts
	for f, l := range [...]*logFont{fontNormal: &m.message, fontLarge: &large, fontFaint: &m.message, fontCode: &code} {
		p.fonts[f], _, _ = procCreateFont.Call(uintptr(unsafe.Pointer(l))) //nolint:gosec // G103: a structure of the system
	}
	for n, h := range p.controls {
		send(h, msgSetFont, p.fonts[forms[n].font], 0)
		if forms[n].kind == kindArea {
			const left, right = 1, 2
			send(h, msgMargins, left|right, 0) // in line with the other texts
		}
	}
	for _, h := range old {
		if h != 0 {
			_, _, _ = procDeleteObject.Call(h)
		}
	}
	if p.picture != 0 {
		send(p.controls[pieceSign], msgStaticIcon, 0, 0)
		_, _, _ = procDestroyIcon.Call(p.picture)
		p.picture = 0 // renew makes it in the new size
	}
}

// renew shows a view. Controls whose text is the same are left alone, so that a mark in a
// text, a choice and the place of the keyboard stay.
func (p *pane) renew(v view) {
	if p.picture == 0 || p.mood != v.mood {
		if h := makeIcon(draw(v.mood, p.unit(signSize))); h != 0 {
			send(p.controls[pieceSign], msgStaticIcon, h, 0)
			if p.picture != 0 {
				_, _, _ = procDestroyIcon.Call(p.picture)
			}
			p.picture, p.mood = h, v.mood
		}
	}
	for n, h := range p.controls {
		if text := v.window[n]; text != p.content[n] && text != "" {
			p.say(h, forms[n].kind, text)
		}
	}
	p.content = v.window
	p.place()
}

func (p *pane) say(control uintptr, k kind, text string) {
	switch k {
	case kindPicture, kindLine, kindField: // the text is only a name
	case kindButton:
		setText(control, label(text))
	case kindChoice:
		chosen := send(control, msgChosen, 0, 0)
		send(control, msgForget, 0, 0)
		lines := strings.Split(text, "\n")
		for _, l := range lines {
			_, _, _ = procSendMessage.Call(control, msgAddLine, 0, uintptr(unsafe.Pointer(wide(l)))) //nolint:gosec // G103: a structure of the system
		}
		if chosen >= uintptr(len(lines)) {
			chosen = 0
		}
		send(control, msgChoose, chosen, 0)
	default:
		setText(control, strings.ReplaceAll(text, "\n", "\r\n"))
	}
}

// scrollBar shows or hides the one of an area.
func scrollBar(control uintptr, needed bool) {
	const vertical = 1
	show := uintptr(0)
	if needed {
		show = 1
	}
	_, _, _ = procShowScrollBar.Call(control, vertical, show)
}

// lines is the height of a longer text. Only its control knows where it breaks the lines.
func (p *pane) lines(n piece, width int) int {
	key := area{p.content[n], width}
	if tall, known := p.areas[key]; known {
		return tall
	}
	h := p.controls[n]
	const noOrder, noActivation, noMove = 0x4, 0x10, 0x2
	_, _, _ = procSetWindowPos.Call(h, 0, 0, 0, uintptr(width), uintptr(p.unit(forms[n].height)), noOrder|noActivation|noMove) //nolint:gosec // G115: a constant
	scrollBar(h, false)                                                                                                        // after the size, which may bring it back
	_, one := p.extent("X", forms[n].font, width)
	tall := int(send(h, msgLines, 0, 0))*one + p.unit(4) //nolint:gosec // G115: a few lines
	p.areas[key] = tall
	return tall
}

// place moves the controls and gives the window its size. The upper left corner stays,
// unless the window would then leave the screen.
func (p *pane) place() {
	screen, known := p.workArea()
	var frame rect
	_, _, _ = procAdjustRectForDpi.Call(uintptr(unsafe.Pointer(&frame)), styleWindow, 0, 0, uintptr(p.dpi)) //nolint:gosec // G103: a structure of the system
	most := 1 << 14
	if known {
		most = int(screen.bottom - screen.top - (frame.bottom - frame.top))
	}
	at, width, height := p.content.arrange(p.measure, p.unit, most)
	const noOrder, noActivation, noMove, noSize = 0x4, 0x10, 0x2, 0x1
	focus, _, _ := procGetFocus.Call()
	for n, h := range p.controls {
		show := p.content[n] != ""
		if !show && h == focus {
			send(p.handle, msgNextControl, 0, 0) // the keyboard must not stay where nobody sees it
		}
		if !show {
			if n == int(pieceRemoval) {
				setText(h, "")
			}
			_, _, _ = procShowWindow.Call(h, windows.SW_HIDE)
			continue
		}
		a := at[n]
		tall := a.height
		if forms[n].kind == kindChoice {
			tall += p.unit(200) // the list counts too, where the system does not choose its length
		}
		_, _, _ = procSetWindowPos.Call(h, 0, uintptr(a.x), uintptr(a.y), uintptr(a.width), uintptr(tall), noOrder|noActivation)
		if forms[n].kind == kindArea {
			scrollBar(h, p.lines(piece(n), a.width) > a.height) //nolint:gosec // G115: a few pieces
		}
		_, _, _ = procShowWindow.Call(h, windows.SW_SHOWNA)
	}
	if iconic, _, _ := procIsIconic.Call(p.handle); iconic != 0 {
		p.late = true // a minimized window keeps the size from before for later
		return
	}
	w, h := int32(width)+frame.right-frame.left, int32(height)+frame.bottom-frame.top //nolint:gosec // G115: smaller than a screen
	var now rect
	_, _, _ = procGetWindowRect.Call(p.handle, uintptr(unsafe.Pointer(&now))) //nolint:gosec // G103: a structure of the system
	x, y, flags := now.left, now.top, uintptr(noOrder|noActivation)
	if known {
		if !p.placed {
			x, y = (screen.left+screen.right-w)/2, (screen.top+screen.bottom-h)/2
		}
		if now != (rect{}) {
			y = max(screen.top, min(y, screen.bottom-h))
		}
	} else {
		flags |= noMove
	}
	if now.right-now.left == w && now.bottom-now.top == h {
		flags |= noSize
	}
	_, _, _ = procSetWindowPos.Call(p.handle, 0, uintptr(x), uintptr(y), uintptr(w), uintptr(h), flags) //nolint:gosec // G115: a place left of the first screen is negative
	// Everything, because Windows moves the picture of a control together with what lay on it.
	const invalidate, erase, children, frames = 0x1, 0x4, 0x80, 0x400
	_, _, _ = procRedrawWindow.Call(p.handle, 0, 0, invalidate|erase|children|frames)
}

// workArea is the part of the screen of the window that no taskbar covers.
func (p *pane) workArea() (rect, bool) {
	const nearest = 2
	monitor, _, _ := procMonitorFromWindow.Call(p.handle, nearest)
	info := struct {
		size         uint32
		screen, work rect
		flags        uint32
	}{}
	info.size = uint32(unsafe.Sizeof(info))
	ok, _, _ := procGetMonitorInfo.Call(monitor, uintptr(unsafe.Pointer(&info))) //nolint:gosec // G103: a structure of the system
	return info.work, ok != 0
}

// extent is the size of a text that may be width wide.
func (p *pane) extent(text string, f font, width int) (int, int) {
	dc, _, _ := procGetDC.Call(p.handle)
	defer func() { _, _, _ = procReleaseDC.Call(p.handle, dc) }()
	before, _, _ := procSelectObject.Call(dc, p.fonts[f])
	defer func() { _, _, _ = procSelectObject.Call(dc, before) }()
	const calculate, wrap, noPrefix, likeEdit = 0x400, 0x10, 0x800, 0x2000
	const wholeText = ^uintptr(0)
	r := rect{right: int32(width)}                                                                                                                                                   //nolint:gosec // G115: smaller than a screen
	_, _, _ = procDrawText.Call(dc, uintptr(unsafe.Pointer(wide(strings.ReplaceAll(text, "\n", "\r\n")))), wholeText, uintptr(unsafe.Pointer(&r)), calculate|wrap|noPrefix|likeEdit) //nolint:gosec // G103: a structure of the system
	return int(r.right - r.left), int(r.bottom - r.top)
}

// measure is for window.arrange.
func (p *pane) measure(n piece, width int) (int, int) {
	const oneLine = 1 << 14
	text, f := p.content[n], forms[n]
	switch f.kind {
	case kindChoice:
		var r rect
		_, _, _ = procGetWindowRect.Call(p.controls[n], uintptr(unsafe.Pointer(&r))) //nolint:gosec // G103: a structure of the system
		return width, int(r.bottom - r.top)
	case kindArea:
		return width, p.lines(n, width)
	case kindButton:
		w, tall := p.extent(text, f.font, oneLine)
		return max(w+p.unit(28), p.unit(88)), tall + p.unit(8)
	case kindField:
		w, tall := p.extent(text, f.font, oneLine)
		return w, tall + p.unit(8)
	default:
		w, tall := p.extent(text, f.font, width)
		return w + 1, tall
	}
}

// open shows the window in front of the others.
func (p *pane) open() {
	again := visible(p.handle)
	p.placed = true
	_, _, _ = procShowWindow.Call(p.handle, windows.SW_SHOWNORMAL)
	_, _, _ = procSetForeground.Call(p.handle)
	if again {
		return
	}
	// The keyboard begins at a button. In a longer text the system marks all of it and goes
	// to its end.
	for _, n := range []piece{pieceSignIn, piecePortal, pieceConnect, pieceResume, pieceCheck} {
		if p.content[n] != "" {
			send(p.handle, msgNextControl, p.controls[n], 1)
			break
		}
	}
	for n, h := range p.controls {
		if forms[n].kind == kindArea {
			send(h, msgMark, 0, 0)
			send(h, msgScrollTo, 0, 0)
		}
	}
}

func (p *pane) hide() {
	setText(p.controls[pieceRemoval], "")
	_, _, _ = procShowWindow.Call(p.handle, windows.SW_HIDE)
	tray.front.Store(0)
}

// clicked hands a button on. The code leaves the field with it.
func (p *pane) clicked(n piece) {
	choice := int(int32(send(p.controls[pieceTime], msgChosen, 0, 0))) //nolint:gosec // G115: -1 when nothing is chosen
	code := ""
	if n == piecePause && p.content[pieceRemoval] != "" {
		code = strings.TrimSpace(text(p.controls[pieceRemoval]))
		setText(p.controls[pieceRemoval], "")
	}
	p.press(n, choice, code)
}

// paneProcedure returns 0 for what it leaves to the system.
func paneProcedure(window uintptr, msg uint32, w, l uintptr) uintptr {
	if tray == nil || tray.pane == nil {
		return 0
	}
	p := tray.pane
	switch msg {
	case msgClose:
		p.hide()
		return 1
	case msgSize:
		const restored = 0
		if w == restored && p.late {
			p.late = false
			p.place()
		}
	case msgCommand:
		id, event := int(w&0xffff), w>>16&0xffff
		switch {
		case id == 2: // Esc
			p.hide()
		case id == 1: // Enter, which no button has taken
			if focus, _, _ := procGetFocus.Call(); focus == p.controls[pieceRemoval] {
				p.clicked(piecePause)
			}
		case id >= firstControl && id < firstControl+int(pieces) && event == 0 && forms[id-firstControl].kind == kindButton:
			p.clicked(piece(id - firstControl)) //nolint:gosec // G115: checked above
		}
		return 1
	case msgColorDialog, msgColorStatic:
		color, behind := uintptr(colorText), uintptr(colorWindow)
		for n, h := range p.controls {
			switch {
			case h != l:
			case forms[n].kind == kindLine:
				behind = colorLine
			case forms[n].font == fontFaint:
				color = colorFaint
			}
		}
		if msg == msgColorStatic {
			front, _, _ := procGetSysColor.Call(color)
			back, _, _ := procGetSysColor.Call(behind)
			_, _, _ = procSetTextColor.Call(w, front)
			_, _, _ = procSetBkColor.Call(w, back)
		}
		brush, _, _ := procGetSysColorBrush.Call(behind)
		return brush
	case msgDPIChanged:
		// The new size comes from the controls; Windows says only where the window goes.
		var r rect
		_, _, _ = procMoveMemory.Call(uintptr(unsafe.Pointer(&r)), l, unsafe.Sizeof(r)) //nolint:gosec // G103: a structure of the system
		const noSize, noOrder, noActivation = 0x1, 0x4, 0x10
		_, _, _ = procSetWindowPos.Call(window, 0, uintptr(r.left), uintptr(r.top), 0, 0, noSize|noOrder|noActivation) //nolint:gosec // G115: as in place
		p.dress()
		tray.update()
		return 1
	}
	return 0
}
