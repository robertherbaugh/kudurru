package main

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"fyne.io/systray"
	"github.com/godbus/dbus/v5"
)

const (
	busName       = "io.kudurru.AgentTray"
	notifications = "org.freedesktop.Notifications"
	opener        = "/usr/bin/xdg-open"
	portalPage    = "http://nmcheck.gnome.org/"
	iconSize      = 64 // the desktop makes it smaller

	helpRestore = "In a terminal:\nsudo kudurru-agent restore" // for a window, which is not on Linux
)

// linux is a desktop with status icons by the StatusNotifierItem protocol, through D-Bus.
type linux struct {
	bus    *dbus.Conn
	click  func(slot)
	shown  chan struct{} // closed at the first view that is not hidden
	once   sync.Once
	mu     sync.Mutex
	items  [slots]*systray.MenuItem
	last   view
	over   bool
	marked bool // the service for notifications reads markup
}

// show ignores its last argument: there is no window here, only the icon and its menu.
func show(ctx context.Context, dial dialer, _ bool) error {
	bus, err := dbus.ConnectSessionBus()
	if err != nil {
		return errors.New("there is no session of a desktop here; the icon is only for one")
	}
	defer func() { _ = bus.Close() }()
	if r, err := bus.RequestName(busName, dbus.NameFlagDoNotQueue); err != nil || r != dbus.RequestNameReplyPrimaryOwner {
		return nil // the icon is there already
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	l := &linux{bus: bus, shown: make(chan struct{})}
	var able []string
	if bus.Object(notifications, "/org/freedesktop/Notifications").CallWithContext(ctx, notifications+".GetCapabilities", 0).Store(&able) == nil {
		l.marked = slices.Contains(able, "body-markup")
	}
	i := &icon{screen: l, dial: dial, portal: portalPage, retry: 2 * time.Second, browsers: ownBrowsers}
	l.click = func(s slot) { i.click(ctx, s) }
	go i.watch(ctx)
	// The desktop closes the connection at the end of the session.
	go func() {
		select {
		case <-bus.Context().Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	select {
	case <-l.shown:
	case <-ctx.Done():
		return nil
	}
	stop := context.AfterFunc(ctx, func() {
		l.mu.Lock() // the library cannot be closed while it draws
		l.over = true
		l.mu.Unlock()
		systray.Quit()
	})
	defer stop()
	systray.Run(func() { l.ready(ctx) }, func() {})
	return nil
}

// ready makes the menu once and later only changes its entries.
func (l *linux) ready(ctx context.Context) {
	l.mu.Lock()
	defer l.mu.Unlock()
	systray.SetTitle(productName)
	for s := range slots {
		item := systray.AddMenuItem("", "")
		l.items[s] = item
		if !s.acts() {
			item.Disable()
		}
		go func() {
			for {
				select {
				case <-item.ClickedCh:
					l.click(s)
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	l.draw(l.last)
}

func (l *linux) show(v view) {
	l.mu.Lock()
	l.last = v
	if l.items[0] != nil {
		l.draw(v)
	}
	l.mu.Unlock()
	if !v.hidden {
		l.once.Do(func() { close(l.shown) })
	}
}

// draw needs l.mu. A policy that hides the icon while it is there leaves an empty menu:
// the protocol cannot take an icon back, and the next session has none.
func (l *linux) draw(v view) {
	if l.over {
		return
	}
	// The library panics when the bus ends in the middle, which is the end of the session.
	defer func() {
		if recover() != nil {
			l.over = true
		}
	}()
	var b bytes.Buffer
	if err := png.Encode(&b, draw(v.mood, iconSize)); err == nil {
		systray.SetIcon(b.Bytes())
	}
	systray.SetTooltip(v.tip)
	for s, item := range l.items {
		text := v.menu[s]
		if text == "" || v.hidden && slot(s) != slotState { //nolint:gosec // G115: a few entries
			item.Hide()
			continue
		}
		if slot(s).line() { //nolint:gosec // G115: a few entries
			text = strings.Repeat("─", 12)
		}
		item.SetTitle(label(text))
		item.Show()
	}
}

// label keeps an underscore, which would otherwise mark the letter behind it as a key.
func label(s string) string { return strings.ReplaceAll(s, "_", "__") }

func (l *linux) notify(text string) { l.message(text) }
func (l *linux) tell(text string)   { l.message(text) }

func (l *linux) message(text string) {
	if l.marked {
		text = escape(text)
	}
	const byDesktop = int32(-1)
	l.bus.Object(notifications, "/org/freedesktop/Notifications").Call(notifications+".Notify", 0,
		productName, uint32(0), "", productName, text, []string{}, map[string]dbus.Variant{}, byDesktop)
}

// escape makes text of others safe where a part of HTML is read (11.10, rule 9).
func escape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func (l *linux) browse(address string) error {
	if address != portalPage && webAddress(address) != address || address == "" {
		return errors.New("the address cannot be opened")
	}
	// It needs the session of the user, so it keeps the environment; this program has no
	// more rights than he has.
	cmd := exec.Command(opener, address) //nolint:gosec,noctx // G204: one argument that was checked; the browser outlives this program
	if err := cmd.Start(); err != nil {
		return errors.New("no browser could be started; open this address yourself: " + address)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func (l *linux) open() {} // the menu has no entry for it

func (l *linux) connect() error { return errors.New("use: sudo kudurru-agent enroll -") }
