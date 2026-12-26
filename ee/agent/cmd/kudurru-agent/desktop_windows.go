package main

import (
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/robertherbaugh/kudurru/ee/agent/cli"
)

func setDesktop(env *cli.Env) { env.Clipboard, env.Box = clipboard, box }

func isAdmin() bool { return windows.GetCurrentProcessToken().IsElevated() }

func homes() []string {
	if h, err := os.UserHomeDir(); err == nil {
		return []string{h}
	}
	return nil
}

// console is the window of the person, also when the standard input is a pipe.
type console struct{ in, out *os.File }

func terminal() (io.ReadWriteCloser, error) {
	in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		return nil, errors.Join(err, in.Close())
	}
	return console{in, out}, nil
}

func (c console) Read(p []byte) (int, error)  { return c.in.Read(p) }
func (c console) Write(p []byte) (int, error) { return c.out.Write(p) }
func (c console) Close() error                { return errors.Join(c.in.Close(), c.out.Close()) }

// Both libraries are loaded from the system folder only (11.10, rule 4).
var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	openClipboard    = user32.NewProc("OpenClipboard")
	closeClipboard   = user32.NewProc("CloseClipboard")
	getClipboardData = user32.NewProc("GetClipboardData")
	kernel32         = windows.NewLazySystemDLL("kernel32.dll")
	globalLock       = kernel32.NewProc("GlobalLock")
	globalUnlock     = kernel32.NewProc("GlobalUnlock")
	globalSize       = kernel32.NewProc("GlobalSize")
	moveMemory       = kernel32.NewProc("RtlMoveMemory")
)

const (
	unicodeText  = 13 // CF_UNICODETEXT
	maxClipboard = 64 << 10
)

var errClipboard = errors.New("the clipboard holds no text, or it cannot be read")

// clipboard reads the text of the clipboard once.
func clipboard() (string, error) {
	runtime.LockOSThread() // the clipboard belongs to the thread that opened it
	defer runtime.UnlockOSThread()
	opened := uintptr(0)
	for range 10 { // another program may hold it for a moment
		if opened, _, _ = openClipboard.Call(0); opened != 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if opened == 0 {
		return "", errClipboard
	}
	defer func() { _, _, _ = closeClipboard.Call() }()
	handle, _, _ := getClipboardData.Call(unicodeText)
	if handle == 0 {
		return "", errClipboard
	}
	size, _, _ := globalSize.Call(handle)
	address, _, _ := globalLock.Call(handle)
	if address == 0 || size < 2 {
		return "", errClipboard
	}
	defer func() { _, _, _ = globalUnlock.Call(handle) }()
	text := make([]uint16, min(size, maxClipboard)/2)
	_, _, _ = moveMemory.Call(uintptr(unsafe.Pointer(&text[0])), address, uintptr(len(text)*2)) //nolint:gosec // G103: the buffer has that length
	return windows.UTF16ToString(text), nil
}

// box shows a message box of this process in front of the other windows. The first choice
// of a question is No.
func box(title, text string, question bool) (bool, error) {
	caption, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return false, err
	}
	content, err := windows.UTF16PtrFromString(strings.ReplaceAll(text, "\n", "\r\n"))
	if err != nil {
		return false, err
	}
	kind := uint32(windows.MB_OK | windows.MB_ICONINFORMATION)
	if question {
		kind = windows.MB_YESNO | windows.MB_ICONWARNING | windows.MB_DEFBUTTON2
	}
	const yes = 6 // IDYES
	answer, err := windows.MessageBox(0, content, caption, kind|windows.MB_SETFOREGROUND|windows.MB_TOPMOST)
	if answer == 0 {
		return false, err
	}
	return answer == yes, nil
}
