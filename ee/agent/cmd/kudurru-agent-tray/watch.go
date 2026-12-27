package main

import (
	"context"
	"errors"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/robertherbaugh/kudurru/ee/agent/cli"
	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// screen is the part of a desktop that this program needs. No method waits for the person,
// but connect.
type screen interface {
	// show changes the icon, its menu and the window.
	show(view)
	// open brings the window to the front. Only a screen of an icon with a window has one.
	open()
	// notify shows a notification.
	notify(text string)
	// tell shows a text that somebody asked for.
	tell(text string)
	// browse opens an address in the browser of the user.
	browse(address string) error
	// connect starts the enrollment with administrator rights.
	connect() error
}

// icon connects a screen with the service.
type icon struct {
	screen   screen
	dial     dialer
	window   bool   // the screen has a window and can start an enrollment
	portal   string // a page that every sign-in page of a network takes the place of
	retry    time.Duration
	browsers func() []platform.Finding // what the service cannot see

	drawing sync.Mutex // the screen gets the views in their order

	mu     sync.Mutex
	view   view
	status ipc.Status
	err    error       // why there is no status
	busy   [slots]bool // work that a person has started
	report report
}

const (
	askLimit   = 30 * time.Second // for one question; the diagnosis asks all endpoints
	retryLimit = 30 * time.Second
)

// dialer opens the status endpoint of the service.
type dialer func(context.Context) (net.Conn, error)

func dialStatus(ctx context.Context) (net.Conn, error) { return ipc.Dial(ctx, false) }

// ownBrowsers looks at the browsers of the person who sees the icon.
func ownBrowsers() []platform.Finding {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return cli.Browsers(runtime.GOOS, []string{home})
}

// watch follows the service until ctx ends.
func (i *icon) watch(ctx context.Context) {
	wait := i.retry
	seen, known := uint64(0), false
	for ctx.Err() == nil {
		err := i.follow(ctx, func(s ipc.Status) {
			wait = i.retry
			i.renew(func() { i.status, i.err = s, nil })
			id := uint64(0)
			if s.Alert != nil {
				id = s.Alert.ID
			}
			// The first one is from before this program ran.
			if known && id != seen && id != 0 && !s.HideIcon {
				if text := ipc.PlainText(s.Alert.Text, maxText, false); text != "" {
					i.screen.notify(text)
				}
			}
			seen, known = id, true
		})
		if ctx.Err() != nil {
			return
		}
		// The policy still holds.
		i.renew(func() { i.status, i.err, i.report = ipc.Status{HideIcon: i.status.HideIcon}, err, report{} })
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(2*wait, retryLimit)
	}
}

func (i *icon) follow(ctx context.Context, f func(ipc.Status)) error {
	c, err := i.dial(ctx)
	if err != nil {
		return err
	}
	err = ipc.Stream(ctx, c, ipc.Request{Op: ipc.OpWatch}, func(a ipc.Response) error {
		if a.Status != nil {
			f(*a.Status)
		}
		return nil
	})
	return errors.Join(errors.New("the service has ended the connection"), err)
}

// renew lets f change what the view is made of, and shows the view if it is another one.
func (i *icon) renew(f func()) {
	i.drawing.Lock()
	defer i.drawing.Unlock()
	i.mu.Lock()
	f()
	v := look(i.status, i.err, i.window)
	if i.window {
		v.window = compose(i.status, i.err, &v, i.report)
	}
	same := i.view == v
	i.view = v
	i.mu.Unlock()
	if !same {
		i.screen.show(v)
	}
}

func (i *icon) now() view {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.view
}

func (i *icon) ask(ctx context.Context, r ipc.Request) (ipc.Response, error) {
	ctx, cancel := context.WithTimeout(ctx, askLimit)
	defer cancel()
	c, err := i.dial(ctx)
	if err != nil {
		return ipc.Response{}, err
	}
	return ipc.Do(ctx, c, r)
}

// work does f and says why it failed. A second click while the work is under way does
// nothing.
func (i *icon) work(s slot, f func() error) {
	i.mu.Lock()
	again := i.busy[s]
	i.busy[s] = true
	i.mu.Unlock()
	if again {
		return
	}
	err := f()
	i.mu.Lock()
	i.busy[s] = false
	i.mu.Unlock()
	if err != nil {
		i.screen.tell(failure(err))
	}
}

// click does what an entry of the menu says. It takes a while, so a screen does not call
// it in the loop that draws.
func (i *icon) click(ctx context.Context, s slot) {
	v := i.now()
	if v.menu[s] == "" || !s.acts() {
		return // the menu was older than the state
	}
	i.work(s, func() error {
		switch s {
		case slotOpen:
			i.screen.open()
		case slotSignIn:
			return i.screen.browse(v.signIn)
		case slotPortal:
			if _, err := i.ask(ctx, ipc.Request{Op: ipc.OpPortal}); err != nil {
				return err
			}
			return i.screen.browse(i.portal)
		case slotPause:
			return i.pause(ctx, v.minutes, "")
		case slotResume:
			_, err := i.ask(ctx, ipc.Request{Op: ipc.OpResume})
			return err
		case slotCheck:
			return i.check(ctx)
		case slotConnect:
			return i.screen.connect()
		case slotRecords:
			i.screen.tell(v.records)
		}
		return nil
	})
}

// press does what a button of the window says. choice is the number of the time that the
// person chose, and code the removal code that stands in the field.
func (i *icon) press(ctx context.Context, p piece, choice int, code string) {
	v := i.now()
	s, known := buttons[p]
	if !known || v.window[p] == "" {
		return // the window was older than the state
	}
	if p != piecePause {
		i.click(ctx, s)
		return
	}
	if times := pauses(v.most); choice >= 0 && choice < len(times) {
		i.work(s, func() error { return i.pause(ctx, times[choice], code) })
	}
}

func (i *icon) pause(ctx context.Context, minutes int, code string) error {
	_, err := i.ask(ctx, ipc.Request{Op: ipc.OpPause, Minutes: minutes, Code: code})
	return err
}

// check tries the server again and shows what is wrong: all of it in the window, or the
// worst in a message.
func (i *icon) check(ctx context.Context) error {
	if i.window {
		i.screen.open()
		i.renew(func() { i.report = report{result: "Checking…"} })
	}
	all, err := i.diagnose(ctx)
	switch {
	case !i.window && err == nil:
		i.screen.tell(diagnosis(all))
	case i.window && err != nil:
		i.renew(func() { i.report = report{} })
	case i.window:
		r := examined(all, time.Now())
		i.renew(func() { i.report = r })
	}
	return err
}

func (i *icon) diagnose(ctx context.Context) ([]platform.Finding, error) {
	if _, err := i.ask(ctx, ipc.Request{Op: ipc.OpRetry}); err != nil {
		return nil, err
	}
	a, err := i.ask(ctx, ipc.Request{Op: ipc.OpDoctor})
	if err == nil && i.browsers != nil {
		a.Findings = append(a.Findings, i.browsers()...)
	}
	return a.Findings, err
}

// failure is a sentence about an error.
func failure(err error) string {
	var refusal *ipc.Refusal
	switch {
	case errors.As(err, &refusal):
		// The service writes for a line that begins with "error:".
		s := ipc.PlainText(refusal.Message, 500, false)
		first, size := utf8.DecodeRuneInString(s)
		return string(unicode.ToUpper(first)) + strings.TrimSuffix(s[size:], ".") + "."
	case errors.Is(err, ipc.ErrNotRunning):
		return "The Kudurru Agent service is not running."
	default:
		return "That did not work: " + ipc.PlainText(err.Error(), 500, false)
	}
}
