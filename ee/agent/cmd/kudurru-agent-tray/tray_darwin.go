package main

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/robertherbaugh/kudurru/ee/agent/cli"
)

// The programs of macOS that the icon runs, by absolute path (11.10, rule 4 of
// dev-docs/device-agent.md), and the one that it starts with administrator rights.
const (
	opener    = "/usr/bin/open"
	osascript = "/usr/bin/osascript"
	installed = "/Library/Kudurru Agent/kudurru-agent"

	portalPage = "http://captive.apple.com/hotspot-detect.html"

	// helpRestore ends a sentence of the window. The folder of the program is not in the
	// search path.
	helpRestore = "In a terminal:\nsudo \"" + installed + "\" restore"

	// enrollment is AppleScript. It has no value in it.
	enrollment = `do shell script "'` + installed + `' enroll --clipboard" with prompt "Kudurru Agent connects this computer to a server." with administrator privileges`
)

const (
	appKit    = "/System/Library/Frameworks/AppKit.framework/AppKit"
	iconPoint = 18 // the side of the icon in the menu bar
	perPoint  = 2  // pixels, for a sharp screen
)

// AppKit belongs to the first thread of the program, on which main begins.
func init() { runtime.LockOSThread() }

// mac is the menu bar of macOS, and the window.
type mac struct {
	click func(slot)
	press func(p piece, choice int, code string)

	mu   sync.Mutex
	view view
	jobs []func() // for the main thread

	// Only the main thread uses these.
	app, target objc.ID
	item, menu  objc.ID // item is 0 while a policy hides the icon
	shown       view    // what the icon in the menu bar shows
	entries     [slots]objc.ID
	pane        *pane // nil before somebody opens it
	wanted      bool  // it opens with the first view
	ended       bool
}

// call sends a message to an object or a class.
func call(to objc.ID, selector string, args ...any) objc.ID {
	return to.Send(objc.RegisterName(selector), args...)
}

func class(name string) objc.ID { return objc.ID(objc.GetClass(name)) }

// str makes an NSString.
func str(s string) objc.ID { return call(class("NSString"), "stringWithUTF8String:", s) }

func show(ctx context.Context, dial dialer, open bool) error {
	return (&mac{wanted: open}).run(ctx, dial)
}

// run belongs on the first thread.
func (m *mac) run(ctx context.Context, dial dialer) error {
	if _, err := purego.Dlopen(appKit, purego.RTLD_GLOBAL|purego.RTLD_LAZY); err != nil {
		return err
	}
	call(class("NSAutoreleasePool"), "new") // for what is made before the program runs
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	i := &icon{screen: m, dial: dial, window: true, portal: portalPage, retry: 2 * time.Second, browsers: ownBrowsers}
	m.click = func(s slot) { go i.click(ctx, s) }
	m.press = func(p piece, choice int, code string) { go i.press(ctx, p, choice, code) }
	if err := m.start(); err != nil {
		return err
	}
	go i.watch(ctx)
	defer context.AfterFunc(ctx, func() { m.do(m.finish) })()
	call(m.app, "run")
	return nil
}

func (m *mac) start() error {
	c, err := objc.RegisterClass("KudurruAgentTarget", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: objc.RegisterName("work:"), Fn: func(objc.ID, objc.SEL, objc.ID) { m.work() }},
		{Cmd: objc.RegisterName("clicked:"), Fn: func(_ objc.ID, _ objc.SEL, sender objc.ID) {
			m.click(slot(objc.Send[int](sender, objc.RegisterName("tag")))) //nolint:gosec // G115: from this program
		}},
		{Cmd: objc.RegisterName("pressed:"), Fn: func(_ objc.ID, _ objc.SEL, sender objc.ID) {
			m.pane.pressed(piece(objc.Send[int](sender, objc.RegisterName("tag")))) //nolint:gosec // G115: from this program
		}},
		{Cmd: objc.RegisterName("windowWillClose:"), Fn: func(objc.ID, objc.SEL, objc.ID) { m.pane.forget() }},
		// Somebody opens the application a second time.
		{Cmd: objc.RegisterName("applicationShouldHandleReopen:hasVisibleWindows:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID, _ bool) bool {
			m.reveal()
			return false
		}},
	})
	if err != nil {
		return err
	}
	m.app = call(class("NSApplication"), "sharedApplication")
	call(m.app, "disableRelaunchOnLogin") // launchd starts it at a login, and without the window
	const accessory = 1                   // no icon in the Dock and no menu bar of its own
	call(m.app, "setActivationPolicy:", accessory)
	m.target = call(objc.ID(c), "new")
	call(m.app, "setDelegate:", m.target)
	m.keys()
	m.build()
	return nil
}

// keys makes the main menu. Nobody sees it, but AppKit looks there for what a key such as
// Command-V does.
func (m *mac) keys() {
	main, sub := m.newMenu(), m.newMenu()
	for _, k := range [][3]string{
		{"Cut", "cut:", "x"}, {"Copy", "copy:", "c"}, {"Paste", "paste:", "v"}, {"Select All", "selectAll:", "a"},
		{"Close", "performClose:", "w"}, {"Close", "performClose:", "q"}, // the icon stays
	} {
		call(sub, "addItem:", m.newItem(k[0], k[1], k[2]))
	}
	holder := m.newItem("", "", "")
	call(holder, "setSubmenu:", sub)
	call(main, "addItem:", holder)
	call(m.app, "setMainMenu:", main)
}

func (m *mac) newMenu() objc.ID { return call(call(class("NSMenu"), "alloc"), "init") }

func (m *mac) newItem(title, action, key string) objc.ID {
	var selector objc.SEL
	if action != "" {
		selector = objc.RegisterName(action)
	}
	return call(call(class("NSMenuItem"), "alloc"), "initWithTitle:action:keyEquivalent:", str(title), selector, str(key))
}

// build makes the menu of the icon once; update only changes its entries.
func (m *mac) build() {
	m.menu = m.newMenu()
	call(m.menu, "setAutoenablesItems:", false)
	for s := range slots {
		e := objc.ID(0)
		switch {
		case s.line():
			e = call(class("NSMenuItem"), "separatorItem")
		case s.acts():
			e = m.newItem("", "clicked:", "")
			call(e, "setTarget:", m.target)
			call(e, "setTag:", int(s))
		default:
			e = m.newItem("", "", "")
			call(e, "setEnabled:", false)
		}
		call(e, "setHidden:", true)
		call(m.menu, "addItem:", e)
		m.entries[s] = e
	}
}

// do lets the main thread do something, also while a menu or a message is open.
func (m *mac) do(job func()) {
	m.mu.Lock()
	m.jobs = append(m.jobs, job)
	m.mu.Unlock()
	call(m.target, "performSelectorOnMainThread:withObject:waitUntilDone:", objc.RegisterName("work:"), objc.ID(0), false)
}

func (m *mac) work() {
	m.mu.Lock()
	job := m.jobs[0] // there is one for each call
	m.jobs = m.jobs[1:]
	m.mu.Unlock()
	job()
}

func (m *mac) show(v view) {
	m.mu.Lock()
	m.view = v
	m.mu.Unlock()
	m.do(m.update)
}

func (m *mac) open() { m.do(m.reveal) }

func (m *mac) now() view {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.view
}

// update brings the menu bar and the window up to date.
func (m *mac) update() {
	v := m.now()
	if v.tip == "" {
		return // nothing is known yet
	}
	for s, e := range m.entries {
		if text := v.menu[s]; text == "" {
			call(e, "setHidden:", true)
		} else {
			if !slot(s).line() { //nolint:gosec // G115: a few entries
				call(e, "setTitle:", str(text))
			}
			call(e, "setHidden:", false)
		}
	}
	m.sign(v)
	if m.pane != nil {
		m.pane.renew(v)
	}
	if m.wanted {
		m.reveal()
	}
}

// sign shows the icon, or takes it away when a policy hides it.
func (m *mac) sign(v view) {
	status := call(class("NSStatusBar"), "systemStatusBar")
	if v.hidden {
		if m.item != 0 {
			call(status, "removeStatusItem:", m.item)
			call(m.item, "release")
			m.item, m.shown = 0, view{}
		}
		return
	}
	if m.item == 0 {
		const asLongAsNeeded = -1.0
		m.item = call(call(status, "statusItemWithLength:", asLongAsNeeded), "retain")
		call(m.item, "setMenu:", m.menu)
	}
	if m.shown.tip == v.tip && m.shown.mood == v.mood {
		return
	}
	m.shown = v
	button := call(m.item, "button")
	picture := pictureOf(v.mood, iconPoint)
	call(picture, "setAccessibilityDescription:", str(v.tip))
	call(button, "setImage:", picture)
	call(button, "setToolTip:", str(v.tip))
}

// pictureOf makes an NSImage of the icon, which somebody has to keep.
func pictureOf(mood mood, side int) objc.ID {
	var b bytes.Buffer
	if err := png.Encode(&b, draw(mood, side*perPoint)); err != nil {
		return 0
	}
	data := call(class("NSData"), "dataWithBytes:length:", b.Bytes(), uint(b.Len()))
	picture := call(call(call(class("NSImage"), "alloc"), "initWithData:", data), "autorelease")
	call(picture, "setSize:", size{float64(side), float64(side)})
	return picture
}

// reveal opens the window, as soon as there is something to show in it.
func (m *mac) reveal() {
	v := m.now()
	if m.wanted = v.tip == ""; m.wanted {
		return
	}
	if m.pane == nil {
		m.pane = openPane(m.target, m.press)
		m.pane.renew(v)
	}
	m.front()
	m.pane.open()
}

// front brings the program before the others. A program without an icon in the Dock does
// not come there by itself.
func (m *mac) front() { call(m.app, "activateIgnoringOtherApps:", true) }

// tell shows a message. The caller does not wait until somebody has read it.
func (m *mac) tell(text string) {
	m.do(func() {
		a := call(class("NSAlert"), "new")
		call(a, "setMessageText:", str(productName))
		call(a, "setInformativeText:", str(text))
		m.front()
		call(a, "runModal")
		call(a, "release")
		if m.ended { // that has only ended the message
			m.finish()
		}
	})
}

// finish ends the loop of AppKit. It looks whether it should end only after an event, so
// there is one more.
func (m *mac) finish() {
	m.ended = true
	call(m.app, "stop:", objc.ID(0))
	const byProgram = 15 // NSEventTypeApplicationDefined
	event := call(class("NSEvent"), "otherEventWithType:location:modifierFlags:timestamp:windowNumber:context:subtype:data1:data2:",
		uint(byProgram), point{}, uint(0), 0.0, 0, objc.ID(0), int16(0), 0, 0)
	call(m.app, "postEvent:atStart:", event, true)
}

// notify does nothing. macOS asks for the permission with an Objective-C block, which the
// library cannot make safely yet (17 of dev-docs/device-agent.md). The icon and the window
// say the same.
func (m *mac) notify(string) {}

func (m *mac) browse(address string) error {
	switch {
	case address == portalPage:
		// Every answer may be kept for a year, also the one from before.
		address += "?" + strconv.FormatInt(time.Now().Unix(), 10)
	case address == "" || webAddress(address) != address:
		return errors.New("the address cannot be opened")
	}
	if err := exec.Command(opener, address).Run(); err != nil { //nolint:gosec,noctx // G204: one argument that was checked
		return errors.New("no browser could be started; open this address yourself: " + address)
	}
	return nil
}

// connect starts the installed agent, and no other program, with administrator rights, and
// waits for its end. It gets no link from here: it reads the clipboard itself, shows what
// it found and asks (11.10, rule 7).
func (m *mac) connect() error {
	if _, err := os.Stat(installed); err != nil {
		return errors.New("the agent is not installed in " + installed)
	}
	cmd := exec.Command(osascript, "-e", enrollment) //nolint:gosec,noctx // G204: a constant; a person may take a long time
	cmd.Env = []string{}                             // the agent would get it, with its rights
	_, err := cmd.Output()
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) {
		return refused(string(exit.Stderr))
	}
	return err
}

// scriptError is what osascript says about an error: a place, some words in the language of
// the person, what the command wrote, and its exit code or a number of AppleScript.
var scriptError = regexp.MustCompile(`(?s)^\d+:\d+: [^:]*: (.*) \((-?\d+)\)\s*$`)

// refused turns that into what the person has to know, or nil.
func refused(said string) error {
	m := scriptError.FindStringSubmatch(said)
	switch {
	case m == nil:
		return errors.New("macOS did not start the agent with administrator rights")
	case m[2] == "-128", strings.Contains(m[1], cli.Declined):
		return nil // it was the person who ended it
	case m[2] == strconv.Itoa(cli.ExitOther), m[2] == strconv.Itoa(cli.ExitNotRunning):
		return nil // the service goes on, or it does not run: the window shows both
	}
	return errors.New(strings.TrimPrefix(strings.ReplaceAll(m[1], "\r", " "), "error: "))
}
