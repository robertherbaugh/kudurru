package main

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
)

// screen is the part of a desktop that this program needs.
type screen interface {
	// show changes the icon and its menu.
	show(view)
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
	screen  screen
	dial    dialer
	connect bool   // the screen can start an enrollment
	portal  string // a page that every sign-in page of a network takes the place of
	retry   time.Duration

	mu   sync.Mutex
	view view
}

const (
	askLimit   = 30 * time.Second // for one question; the diagnosis asks all endpoints
	retryLimit = 30 * time.Second
)

// dialer opens the status endpoint of the service.
type dialer func(context.Context) (net.Conn, error)

func dialStatus(ctx context.Context) (net.Conn, error) { return ipc.Dial(ctx, false) }

// watch follows the service until ctx ends.
func (i *icon) watch(ctx context.Context) {
	wait := i.retry
	seen, known := uint64(0), false
	for ctx.Err() == nil {
		err := i.follow(ctx, func(s ipc.Status) {
			wait = i.retry
			i.set(look(s, nil, i.connect))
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
		hidden := i.now().hidden
		v := look(ipc.Status{}, err, i.connect)
		v.hidden = hidden // the policy still holds
		i.set(v)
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

func (i *icon) set(v view) {
	i.mu.Lock()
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

// click does what an entry of the menu says. It takes a while, so a screen does not call
// it in the loop that draws.
func (i *icon) click(ctx context.Context, s slot) {
	v := i.now()
	if v.menu[s] == "" || !s.acts() {
		return // the menu was older than the state
	}
	var err error
	switch s {
	case slotSignIn:
		err = i.screen.browse(v.signIn)
	case slotPortal:
		if _, err = i.ask(ctx, ipc.Request{Op: ipc.OpPortal}); err == nil {
			err = i.screen.browse(i.portal)
		}
	case slotPause:
		_, err = i.ask(ctx, ipc.Request{Op: ipc.OpPause, Minutes: v.minutes})
	case slotResume:
		_, err = i.ask(ctx, ipc.Request{Op: ipc.OpResume})
	case slotCheck:
		var a ipc.Response
		if _, err = i.ask(ctx, ipc.Request{Op: ipc.OpRetry}); err == nil {
			if a, err = i.ask(ctx, ipc.Request{Op: ipc.OpDoctor}); err == nil {
				i.screen.tell(diagnosis(a.Findings))
			}
		}
	case slotConnect:
		err = i.screen.connect()
	case slotRecords:
		i.screen.tell(v.records)
	}
	if err != nil {
		i.screen.tell(failure(err))
	}
}

// failure is a sentence about an error.
func failure(err error) string {
	var refusal *ipc.Refusal
	switch {
	case errors.As(err, &refusal):
		return ipc.PlainText(refusal.Message, 500, false)
	case errors.Is(err, ipc.ErrNotRunning):
		return "The Kudurru Agent service is not running."
	default:
		return "That did not work: " + ipc.PlainText(err.Error(), 500, false)
	}
}
