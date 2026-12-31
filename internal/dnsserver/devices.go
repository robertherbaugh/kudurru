package dnsserver

import (
	"container/list"
	"context"
	"crypto/tls"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"

	"github.com/robertherbaugh/kudurru/internal/devicecred"
)

// This file is what a DoH and a DoH3 listener do for managed devices besides the
// handler (doh.go): the certificate function, the time to show a credential, and
// the logger (dev-docs/device-agent.md 5.6 and 7.1).

// tlsConfig returns the TLS configuration of a DoH or DoH3 listener: the files, which
// a shared reloader follows, or the certificate function.
func (s Spec) tlsConfig(e *env, nextProtos ...string) (*tls.Config, error) {
	if s.Certificates != nil {
		return &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: s.Certificates, NextProtos: nextProtos}, nil
	}
	r, err := e.certs.Get(s.CertFile, s.KeyFile)
	if err != nil {
		return nil, err
	}
	return r.TLSConfig(nextProtos...), nil
}

// earlyData reports whether the listener accepts TLS early data (0-RTT). Somebody on
// the way can send it again. That is harmless for a DNS query, but it would spend the
// rate limit of a device and repeat a request of the agent API.
func (s Spec) earlyData() bool { return s.Devices == DevicesOff && s.Fallback == nil }

// room holds the places of the connections of a DevicesOnly listener. When it is full, a
// new connection takes the place of the oldest one on which nobody has shown a valid
// credential. A stranger who holds all places open therefore keeps no device out: he
// would have to connect again as often as the room has places during one handshake. The
// source address plays no part, because all devices behind one router, or behind the
// port forwarding of a container, can have the same.
type room struct {
	places chan struct{}

	mu        sync.Mutex
	strangers list.List // of *stranger, the oldest first
}

// stranger is a connection without a credential so far.
type stranger struct {
	state *devicecred.Conn
	drop  func()
}

// newRoom returns a room for limit connections, or nil, which has no limit.
func newRoom(limit int) *room {
	if limit <= 0 {
		return nil
	}
	return &room{places: make(chan struct{}, limit)}
}

// enter takes a place. When every place belongs to a device it waits for one, or until
// done; without done it gives up at once. It reports whether there is a place.
func (r *room) enter(done <-chan struct{}) bool {
	if r == nil {
		return true
	}
	select {
	case r.places <- struct{}{}:
		return true
	default:
	}
	if !r.dropOldest() && done == nil {
		return false
	}
	select {
	case r.places <- struct{}{}:
		return true
	case <-done:
		return false
	}
}

// leave gives a place back.
func (r *room) leave() {
	if r != nil {
		<-r.places
	}
}

// watch adds a connection that entered to the strangers. The result takes it out again.
func (r *room) watch(state *devicecred.Conn, drop func()) (forget func()) {
	if r == nil {
		return func() {}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.strangers.PushBack(&stranger{state, drop})
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.strangers.Remove(e) // does nothing the second time
	}
}

// dropOldest closes the oldest connection without a credential and reports whether there
// was one.
func (r *room) dropOldest() bool {
	for {
		r.mu.Lock()
		e := r.strangers.Front()
		if e == nil {
			r.mu.Unlock()
			return false
		}
		s := r.strangers.Remove(e).(*stranger)
		r.mu.Unlock()
		if !s.state.Marked() {
			s.drop()
			return true
		}
	}
}

// deviceListener accepts the TCP connections of a DevicesOnly listener. Each one gets a
// place in the room and closes when nobody has shown a valid credential in time.
type deviceListener struct {
	net.Listener
	timeout time.Duration
	room    *room
	once    sync.Once
	done    chan struct{}
}

func (l *deviceListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if !l.room.enter(l.done) {
		_ = c.Close()
		return nil, net.ErrClosed
	}
	return &unprovenConn{Conn: c, timeout: l.timeout, room: l.room}, nil
}

func (l *deviceListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return l.Listener.Close()
}

// unprovenConn is one of these connections. It stops its timer when it is closed, so
// that a stranger who connects over and over leaves nothing behind.
type unprovenConn struct {
	net.Conn
	timeout time.Duration
	room    *room

	mu     sync.Mutex
	timer  *time.Timer
	forget func()
	closed bool
}

// connContext implements http.Server.ConnContext for a connection that a
// deviceListener accepted.
func connContext(ctx context.Context, c net.Conn) context.Context {
	if t, ok := c.(*tls.Conn); ok {
		c = t.NetConn()
	}
	u, ok := c.(*unprovenConn)
	if !ok {
		return ctx
	}
	ctx, state := devicecred.NewConn(ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.closed {
		u.forget = u.room.watch(state, func() { _ = u.Close() })
		u.timer = time.AfterFunc(u.timeout, func() {
			if !state.Marked() {
				_ = u.Close()
			}
		})
	}
	return ctx
}

func (u *unprovenConn) Close() error {
	u.mu.Lock()
	first := !u.closed
	u.closed = true
	if u.timer != nil {
		u.timer.Stop()
	}
	if u.forget != nil {
		u.forget()
	}
	u.mu.Unlock()
	err := u.Conn.Close()
	if first {
		u.room.leave()
	}
	return err
}

// quicConnContext returns the http3.Server.ConnContext that does the same for a QUIC
// connection of a limitQUICListener with this room.
func quicConnContext(timeout time.Duration, room *room) func(context.Context, *quic.Conn) context.Context {
	return func(ctx context.Context, c *quic.Conn) context.Context {
		ctx, state := devicecred.NewConn(ctx)
		timer := time.AfterFunc(timeout, func() {
			if !state.Marked() {
				_ = c.CloseWithError(quic.ApplicationErrorCode(http3.ErrCodeNoError), "no credential")
			}
		})
		forget := room.watch(state, func() {
			_ = c.CloseWithError(quic.ApplicationErrorCode(http3.ErrCodeExcessiveLoad), "too many connections")
		})
		context.AfterFunc(c.Context(), func() { timer.Stop(); forget() })
		return ctx
	}
}

// withoutURI is the logger of the HTTP/3 library without the request URI, which it
// logs at the debug level: a path can hold the credential of a device, and a GET
// request holds the whole question.
func withoutURI(l *slog.Logger) *slog.Logger { return slog.New(uriFilter{l.Handler()}) }

type uriFilter struct{ slog.Handler }

func (f uriFilter) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	r.Attrs(func(a slog.Attr) bool {
		if a.Key != "uri" {
			out.AddAttrs(a)
		}
		return true
	})
	return f.Handler.Handle(ctx, out)
}

func (f uriFilter) WithAttrs(attrs []slog.Attr) slog.Handler {
	return uriFilter{f.Handler.WithAttrs(attrs)}
}

func (f uriFilter) WithGroup(name string) slog.Handler { return uriFilter{f.Handler.WithGroup(name)} }
