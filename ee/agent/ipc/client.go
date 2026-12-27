package ipc

import (
	"bufio"
	"context"
	json "encoding/json/v2"
	"errors"
	"net"
	"time"
)

// Errors of Dial and Listen.
var (
	// ErrNotRunning: nobody listens on the endpoint.
	ErrNotRunning = errors.New("the Kudurru Agent service is not running")
	// ErrRunning: another process answers there already.
	ErrRunning = errors.New("the Kudurru Agent service is running already")
	// ErrDenied: the operating system does not let this user open the endpoint.
	ErrDenied = errors.New("this needs administrator rights")
)

// Stream sends one request and gives each line of the answer to f, until the service
// ends it, f returns an error or ctx ends. It closes the connection. A refusal of the
// service is returned as a *Refusal and not given to f.
func Stream(ctx context.Context, c net.Conn, r Request, f func(Response) error) error {
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer func() {
		stop()
		_ = c.Close()
	}()
	sent := writeLine(c, r) // a refusal may have come first; the answer says so
	in := bufio.NewReaderSize(c, 4096)
	for {
		line, err := readLine(in)
		if err != nil {
			return errors.Join(ctx.Err(), sent, err)
		}
		var a Response
		if err := json.Unmarshal(line, &a); err != nil {
			return errors.New("the answer of the service is not valid; the command and the service may have different versions")
		}
		if !a.OK {
			return &Refusal{Code: a.Code, Message: PlainText(a.Error, 500, false)}
		}
		if err := f(a); err != nil {
			return err
		}
		if !a.More {
			return nil
		}
	}
}

// Do sends one request and returns the one answer.
func Do(ctx context.Context, c net.Conn, r Request) (Response, error) {
	var out Response
	err := Stream(ctx, c, r, func(a Response) error { out = a; return nil })
	return out, err
}

// dialTimeout is how long a program waits for the service to accept.
const dialTimeout = 3 * time.Second
