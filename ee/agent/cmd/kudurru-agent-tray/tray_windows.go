package main

import (
	"cmp"
	"context"
	"errors"
	"image"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Icon and window use the interface of Windows directly; a library for windows would be larger
// than the agent. Every library comes from the system folder (11.10, rule 4 of
// dev-docs/device-agent.md).
var (
	user32                  = windows.NewLazySystemDLL("user32.dll")
	procRegisterClassEx     = user32.NewProc("RegisterClassExW")
	procCreateWindowEx      = user32.NewProc("CreateWindowExW")
	procDefWindowProc       = user32.NewProc("DefWindowProcW")
	procDestroyWindow       = user32.NewProc("DestroyWindow")
	procPostQuitMessage     = user32.NewProc("PostQuitMessage")
	procGetMessage          = user32.NewProc("GetMessageW")
	procTranslateMessage    = user32.NewProc("TranslateMessage")
	procDispatchMessage     = user32.NewProc("DispatchMessageW")
	procPostMessage         = user32.NewProc("PostMessageW")
	procRegisterMessage     = user32.NewProc("RegisterWindowMessageW")
	procCreatePopupMenu     = user32.NewProc("CreatePopupMenu")
	procAppendMenu          = user32.NewProc("AppendMenuW")
	procTrackPopupMenu      = user32.NewProc("TrackPopupMenu")
	procDestroyMenu         = user32.NewProc("DestroyMenu")
	procSetForeground       = user32.NewProc("SetForegroundWindow")
	procGetCursorPos        = user32.NewProc("GetCursorPos")
	procGetSystemMetrics    = user32.NewProc("GetSystemMetrics")
	procCreateIconIndirect  = user32.NewProc("CreateIconIndirect")
	procSetMenuDefault      = user32.NewProc("SetMenuDefaultItem")
	procFindWindow          = user32.NewProc("FindWindowW")
	procAllowForeground     = user32.NewProc("AllowSetForegroundWindow")
	procDestroyIcon         = user32.NewProc("DestroyIcon")
	shell32                 = windows.NewLazySystemDLL("shell32.dll")
	procNotifyIcon          = shell32.NewProc("Shell_NotifyIconW")
	gdi32                   = windows.NewLazySystemDLL("gdi32.dll")
	procCreateBitmap        = gdi32.NewProc("CreateBitmap")
	procCreateDIBSection    = gdi32.NewProc("CreateDIBSection")
	procDeleteObject        = gdi32.NewProc("DeleteObject")
	kernel32                = windows.NewLazySystemDLL("kernel32.dll")
	procRegisterRestart     = kernel32.NewProc("RegisterApplicationRestart")
	errAlready              = windows.ERROR_ALREADY_EXISTS
	portalPage              = "http://www.msftconnecttest.com/redirect"
	windowClass, windowName = "KudurruAgentTray", productName
)

// Messages of the hidden window behind the icon. The first three are the program's own.
const (
	msgIcon   = 0x8001 // from the icon
	msgUpdate = 0x8002 // the view has changed
	msgOpen   = 0x8003 // somebody wants to see the window, also from a second start of the program

	msgDestroy     = 0x0002
	msgClose       = 0x0010
	msgQueryEnd    = 0x0011
	msgEndSession  = 0x0016
	msgContextMenu = 0x007b
	msgDPIChanged  = 0x02e0
	iconSelect     = 0x0400 // NIN_SELECT
	iconKeySelect  = 0x0401 // NIN_KEYSELECT
	iconNoteSelect = 0x0405 // NIN_BALLOONUSERCLICK
)

// desktop is the taskbar of Windows, and the window.
type desktop struct {
	window  uintptr
	created uintptr // the message of a new taskbar
	click   func(slot)
	press   func(p piece, choice int, code string)
	front   atomic.Uintptr // the window while it is open, 0 otherwise

	mu     sync.Mutex
	view   view
	alerts []string

	// Only the thread of the window uses these.
	pane   *pane // nil before somebody opens it
	wanted bool  // it opens with the first view
	added  bool
	handle uintptr
	mood   mood
	size   int
}

// helpRestore ends a sentence of the window. The folder of the program is not in the search
// path. The quotation marks and the percent signs are for a Command Prompt.
const helpRestore = "In a Command Prompt that runs as administrator:\n\"%ProgramFiles%\\Kudurru Agent\\kudurru-agent.exe\" restore"

// tray is the one desktop of this program: Windows calls a function and not a method.
var tray *desktop

func show(ctx context.Context, dial dialer, open bool) error {
	name, err := windows.UTF16PtrFromString(`Local\KudurruAgentTray`)
	if err != nil {
		return err
	}
	if _, err := windows.CreateMutex(nil, false, name); errors.Is(err, errAlready) {
		if open {
			openOther()
		}
		return nil // this session has the icon already
	}
	// An upgrade closes this program and starts it again afterwards.
	if procRegisterRestart.Find() == nil {
		const notAfterCrash, notAfterHang, notAfterReboot = 1, 2, 8
		_, _, _ = procRegisterRestart.Call(uintptr(unsafe.Pointer(wide("icon"))), notAfterCrash|notAfterHang|notAfterReboot) //nolint:gosec // G103: a structure of the system
	}
	runtime.LockOSThread() // a window belongs to the thread that made it
	defer runtime.UnlockOSThread()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	d := &desktop{wanted: open}
	i := &icon{screen: d, dial: dial, window: true, portal: portalPage, retry: 2 * time.Second, browsers: ownBrowsers}
	d.click = func(s slot) { go i.click(ctx, s) }
	d.press = func(p piece, choice int, code string) { go i.press(ctx, p, choice, code) }
	if err := d.start(); err != nil {
		return err
	}
	go i.watch(ctx)
	defer context.AfterFunc(ctx, func() { d.post(msgClose) })()
	return loop()
}

// openOther asks the program that has the icon to open its window. Windows lets it come to
// the front only with the leave of this one, which the person has just started.
func openOther() {
	window, _, _ := procFindWindow.Call(uintptr(unsafe.Pointer(wide(windowClass))), 0) //nolint:gosec // G103: a structure of the system
	if window == 0 {
		return
	}
	var process uint32
	if _, err := windows.GetWindowThreadProcessId(windows.HWND(window), &process); err == nil {
		_, _, _ = procAllowForeground.Call(uintptr(process))
	}
	_, _, _ = procPostMessage.Call(window, msgOpen, 0, 0)
}

// wide makes a text for Windows. A zero byte cannot be in one.
func wide(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(strings.ReplaceAll(s, "\x00", ""))
	if err != nil {
		return new(uint16)
	}
	return p
}

// fill copies a text into a field of fixed length, without half a character at the end.
func fill(field []uint16, s string) {
	n := 0
	for _, r := range s {
		u := utf16.AppendRune(nil, r)
		if n+len(u) >= len(field) || r == 0 {
			break
		}
		n += copy(field[n:], u)
	}
	clear(field[n:])
}

type windowClassEx struct {
	size, style                        uint32
	procedure                          uintptr
	classExtra, windowExtra            int32
	instance, icon, cursor, background uintptr
	menuName, className                *uint16
	smallIcon                          uintptr
}

type point struct{ x, y int32 }

type message struct {
	window  uintptr
	message uint32
	w, l    uintptr
	time    uint32
	at      point
	private uint32
}

func (d *desktop) start() error {
	tray = d
	r, _, _ := procRegisterMessage.Call(uintptr(unsafe.Pointer(wide("TaskbarCreated")))) //nolint:gosec // G103: a structure of the system
	d.created = r
	var instance windows.Handle
	if err := windows.GetModuleHandleEx(0, nil, &instance); err != nil {
		return err
	}
	class := windowClassEx{procedure: windows.NewCallback(windowProcedure), instance: uintptr(instance), className: wide(windowClass)}
	class.size = uint32(unsafe.Sizeof(class))
	if r, _, err := procRegisterClassEx.Call(uintptr(unsafe.Pointer(&class))); r == 0 { //nolint:gosec // G103: a structure of the system
		return err
	}
	// Never shown, but not one that only gets messages: those are not told of a new taskbar
	// and of the end of the session.
	r, _, err := procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(wide(windowClass))), uintptr(unsafe.Pointer(wide(windowName))), 0, 0, 0, 0, 0, 0, 0, uintptr(instance), 0) //nolint:gosec // G103: a structure of the system
	if r == 0 {
		return err
	}
	d.window = r
	return nil
}

func loop() error {
	var m message
	for {
		r, _, err := procGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0) //nolint:gosec // G103: a structure of the system
		switch int32(r) {                                                      //nolint:gosec // G115: it fits
		case 0:
			return nil
		case -1:
			return err
		}
		if tray.pane != nil {
			if keys, _, _ := procIsDialogMessage.Call(tray.pane.handle, uintptr(unsafe.Pointer(&m))); keys != 0 { //nolint:gosec // G103: a structure of the system
				continue
			}
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m))) //nolint:gosec // G103: a structure of the system
		_, _, _ = procDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))  //nolint:gosec // G103: a structure of the system
	}
}

func windowProcedure(window uintptr, msg uint32, w, l uintptr) uintptr {
	d := tray
	switch {
	case d == nil:
	case msg == msgUpdate:
		d.update()
		return 0
	case msg == msgOpen:
		d.reveal()
		return 0
	case msg == msgIcon:
		switch l & 0xffff { // the version 4 of the interface
		case iconSelect, iconKeySelect, iconNoteSelect:
			d.reveal()
		case msgContextMenu:
			d.popup(int32(int16(w)), int32(int16(w>>16))) //nolint:gosec // G115: it fits
		}
		return 0
	case uintptr(msg) == d.created && d.created != 0: // the taskbar has started again
		d.added = false
		d.update()
		return 0
	case msg == msgDPIChanged:
		d.size = 0
		d.update()
	case msg == msgQueryEnd:
		return 1
	case msg == msgEndSession:
		if w != 0 {
			d.remove()
			_, _, _ = procDestroyWindow.Call(window)
		}
		return 0
	case msg == msgClose:
		d.remove()
		_, _, _ = procDestroyWindow.Call(window)
		return 0
	case msg == msgDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProc.Call(window, uintptr(msg), w, l)
	return r
}

func (d *desktop) post(msg uintptr) { _, _, _ = procPostMessage.Call(d.window, msg, 0, 0) }

func (d *desktop) open() { d.post(msgOpen) }

func (d *desktop) show(v view) {
	d.mu.Lock()
	d.view = v
	d.mu.Unlock()
	d.post(msgUpdate)
}

func (d *desktop) notify(text string) {
	d.mu.Lock()
	d.alerts = append(d.alerts, text)
	d.mu.Unlock()
	d.post(msgUpdate)
}

// iconData is NOTIFYICONDATAW.
type iconData struct {
	size                uint32
	window              uintptr
	id, flags, callback uint32
	icon                uintptr
	tip                 [128]uint16
	state, stateMask    uint32
	info                [256]uint16
	version             uint32
	title               [64]uint16
	infoFlags           uint32
	guid                windows.GUID
	balloon             uintptr
}

const (
	addIcon, changeIcon, removeIcon, setVersion       = 0, 1, 2, 4
	hasCallback, hasIcon, hasTip, hasInfo, hasShowTip = 0x1, 0x2, 0x4, 0x10, 0x80
)

func (d *desktop) data() *iconData {
	n := &iconData{window: d.window, id: 1, callback: msgIcon, icon: d.handle}
	n.size = uint32(unsafe.Sizeof(*n))
	return n
}

func (n *iconData) send(what uintptr) bool {
	ok, _, _ := procNotifyIcon.Call(what, uintptr(unsafe.Pointer(n))) //nolint:gosec // G103: a structure of the system
	return ok != 0
}

// update brings the taskbar up to date.
func (d *desktop) update() {
	d.mu.Lock()
	v, alerts := d.view, d.alerts
	d.alerts = nil
	d.mu.Unlock()
	if v.tip == "" {
		return // nothing is known yet
	}
	if d.pane != nil {
		d.pane.renew(v)
	}
	if d.wanted {
		d.reveal()
	}
	if v.hidden {
		d.remove()
		return
	}
	const smallIcon = 49 // SM_CXSMICON
	size, _, _ := procGetSystemMetrics.Call(smallIcon)
	if size == 0 || size > 256 {
		size = 16
	}
	if d.handle == 0 || d.mood != v.mood || d.size != int(size) {
		if h := makeIcon(draw(v.mood, int(size))); h != 0 {
			if d.handle != 0 {
				defer func(old uintptr) { _, _, _ = procDestroyIcon.Call(old) }(d.handle)
			}
			d.handle, d.mood, d.size = h, v.mood, int(size)
		}
	}
	n := d.data()
	n.flags = hasCallback | hasIcon | hasTip | hasShowTip
	fill(n.tip[:], v.tip)
	if !d.added {
		if !n.send(addIcon) {
			return // no taskbar yet; it tells when it is there
		}
		n.version = 4
		n.send(setVersion)
		d.added = true
	} else {
		n.send(changeIcon)
	}
	for _, text := range alerts {
		const quietTime = 0x80 // NIIF_RESPECT_QUIET_TIME
		n := d.data()
		n.flags, n.infoFlags = hasInfo, quietTime
		fill(n.title[:], productName)
		fill(n.info[:], text)
		n.send(changeIcon)
	}
}

// reveal opens the window, as soon as there is something to show in it.
func (d *desktop) reveal() {
	d.mu.Lock()
	v := d.view
	d.mu.Unlock()
	if d.wanted = v.tip == ""; d.wanted {
		return
	}
	if d.pane == nil {
		p, err := openPane(d.press)
		if err != nil {
			go d.tell("The window cannot be opened: " + err.Error())
			return
		}
		d.pane = p
		p.renew(v)
	}
	d.pane.open()
	d.front.Store(d.pane.handle)
}

func (d *desktop) remove() {
	if d.added {
		d.data().send(removeIcon)
		d.added = false
	}
}

// makeIcon turns a picture into an icon.
func makeIcon(p *image.NRGBA) uintptr {
	size := p.Rect.Dx()
	header := struct {
		size          uint32
		width, height int32
		planes, bits  uint16
		compression   uint32
		imageSize     uint32
		x, y          int32
		used, needed  uint32
	}{width: int32(size), height: int32(-size), planes: 1, bits: 32} //nolint:gosec // G115: a small size; from the top down
	header.size = uint32(unsafe.Sizeof(header))
	var bits unsafe.Pointer
	picture, _, _ := procCreateDIBSection.Call(0, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0) //nolint:gosec // G103: a structure of the system
	if picture == 0 || bits == nil {
		return 0
	}
	defer func() { _, _, _ = procDeleteObject.Call(picture) }()
	to := unsafe.Slice((*byte)(bits), 4*size*size) //nolint:gosec // G103: a structure of the system
	for i := 0; i < len(to); i += 4 {
		// Blue first, and each color times the opacity.
		a := int(p.Pix[i+3])
		to[i], to[i+1], to[i+2], to[i+3] = byte(int(p.Pix[i+2])*a/255), byte(int(p.Pix[i+1])*a/255), byte(int(p.Pix[i])*a/255), byte(a) //nolint:gosec // G115: it fits
	}
	mask, _, _ := procCreateBitmap.Call(uintptr(size), uintptr(size), 1, 1, 0)
	if mask == 0 {
		return 0
	}
	defer func() { _, _, _ = procDeleteObject.Call(mask) }()
	info := struct {
		isIcon        uint32
		x, y          uint32
		mask, picture uintptr
	}{isIcon: 1, mask: mask, picture: picture}
	h, _, _ := procCreateIconIndirect.Call(uintptr(unsafe.Pointer(&info))) //nolint:gosec // G103: a structure of the system
	return h
}

// popup shows the menu at a point and carries out what was clicked.
func (d *desktop) popup(x, y int32) {
	d.mu.Lock()
	v := d.view
	d.mu.Unlock()
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer func() { _, _, _ = procDestroyMenu.Call(menu) }()
	const grayed, separator = 0x1, 0x800
	for s := range slots {
		text := v.menu[s]
		switch {
		case text == "":
		case s.line():
			_, _, _ = procAppendMenu.Call(menu, separator, 0, 0)
		case s.acts():
			_, _, _ = procAppendMenu.Call(menu, 0, uintptr(s)+1, uintptr(unsafe.Pointer(wide(label(text))))) //nolint:gosec // G103: a structure of the system
			if s == slotOpen {
				_, _, _ = procSetMenuDefault.Call(menu, uintptr(s)+1, 0) // bold: what a click on the icon does
			}
		default:
			_, _, _ = procAppendMenu.Call(menu, grayed, 0, uintptr(unsafe.Pointer(wide(label(text))))) //nolint:gosec // G103: a structure of the system
		}
	}
	if x == 0 && y == 0 {
		var at point
		_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&at))) //nolint:gosec // G103: a structure of the system
		x, y = at.x, at.y
	}
	// Without this a click beside the menu does not close it.
	_, _, _ = procSetForeground.Call(d.window)
	const returnsCommand, rightButton = 0x100, 0x2
	chosen, _, _ := procTrackPopupMenu.Call(menu, returnsCommand|rightButton, uintptr(x), uintptr(y), 0, d.window, 0) //nolint:gosec // G115: it fits
	d.post(0)
	if chosen > 0 && chosen <= uintptr(slots) {
		d.click(slot(chosen - 1))
	}
}

// label keeps an ampersand, which would otherwise mark the letter behind it as a key.
func label(s string) string { return strings.ReplaceAll(s, "&", "&&") }

// tell shows a message box, in front of the window when that is open. click runs in a
// goroutine of its own, so nothing waits for it.
func (d *desktop) tell(text string) {
	_, _ = windows.MessageBox(windows.HWND(d.front.Load()), wide(strings.ReplaceAll(text, "\n", "\r\n")), wide(productName), windows.MB_OK|windows.MB_ICONINFORMATION|windows.MB_SETFOREGROUND)
}

func (d *desktop) browse(address string) error {
	if address != portalPage && webAddress(address) != address || address == "" {
		return errors.New("the address cannot be opened")
	}
	if err := d.execute("open", address, nil, nil, windows.SW_SHOWNORMAL); err != nil {
		return errors.New("no browser could be started; open this address yourself: " + address)
	}
	return nil
}

// connect starts the installed agent, and no other program, with administrator rights. It
// gets no link from here: it reads the clipboard itself, shows what it found and asks
// (11.10, rule 7).
func (d *desktop) connect() error {
	base, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return err
	}
	folder := filepath.Join(base, productName)
	err = d.execute("runas", filepath.Join(folder, "kudurru-agent.exe"), wide("enroll --clipboard"), wide(folder), windows.SW_HIDE)
	if errors.Is(err, windows.ERROR_CANCELLED) {
		return nil
	}
	return err
}

// execute asks the shell of Windows, which may need COM for it.
func (d *desktop) execute(verb, file string, args, folder *uint16, window int32) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); err == nil {
		defer windows.CoUninitialize()
	}
	return windows.ShellExecute(windows.Handle(cmp.Or(d.front.Load(), d.window)), wide(verb), wide(file), args, folder, window)
}
