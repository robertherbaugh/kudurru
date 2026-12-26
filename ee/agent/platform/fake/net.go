// Package fake is an operating system and a network in memory, for tests of the agent
// (dev-docs/device-agent.md 16.1). Nothing in it opens a socket or a system file, so a
// whole agent, its server and the DNS of a hotel run in one process, also inside a
// testing/synctest bubble, where hours pass in no time.
//
// A Net connects addresses. A Machine is a computer on it that survives the death of the
// agent's process: its DNS settings, its machine ID, its network. An OS is what one
// process sees of the machine; it implements platform.OS.
package fake

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Mode is how an address answers.
type Mode uint8

// The modes.
const (
	Up      Mode = iota
	Refuse       // new connections are refused and present ones are reset
	Drop         // nothing arrives any more; what was sent arrives after a return to Up
	NoRoute      // this network has no way to the address
)

// Net connects addresses in memory. Addresses that nobody listens on refuse TCP and
// swallow UDP. Its methods are safe for concurrent use.
type Net struct {
	mu        sync.Mutex
	listeners map[netip.AddrPort]*listener
	packets   map[netip.AddrPort]*packetConn
	conns     map[*conn]struct{}
	modes     map[netip.Addr]Mode
	delays    map[netip.Addr]time.Duration
	changed   chan struct{} // closed and replaced when a mode changes
	port      uint16
	dials     map[netip.AddrPort]int
}

// NewNet returns an empty network.
func NewNet() *Net {
	return &Net{
		listeners: map[netip.AddrPort]*listener{}, packets: map[netip.AddrPort]*packetConn{}, conns: map[*conn]struct{}{},
		modes: map[netip.Addr]Mode{}, delays: map[netip.Addr]time.Duration{}, changed: make(chan struct{}), port: 40000,
		dials: map[netip.AddrPort]int{},
	}
}

// Set changes how an address answers, also on present connections.
func (n *Net) Set(addr netip.Addr, m Mode) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.modes[addr] = m
	if m == Refuse {
		for c := range n.conns {
			if c.server == addr {
				c.in.fail(syscall.ECONNRESET)
				c.out.fail(syscall.ECONNRESET)
			}
		}
	}
	close(n.changed)
	n.changed = make(chan struct{})
}

// Sever silences the present TCP connections of an address for ever: the computer has
// moved to another network, and nobody tells the other end.
func (n *Net) Sever(addr netip.Addr) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for c := range n.conns {
		if c.local.Addr() == addr || c.remote.Addr() == addr {
			c.in.silent.Store(true)
			c.out.silent.Store(true)
		}
	}
}

// Delay makes everything that addr sends and receives arrive later by d.
func (n *Net) Delay(addr netip.Addr, d time.Duration) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.delays[addr] = d
}

// Dials counts the TCP connections that were tried to an address.
func (n *Net) Dials(to netip.AddrPort) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.dials[to]
}

func (n *Net) state(addr netip.Addr) (Mode, time.Duration, <-chan struct{}) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.modes[addr], n.delays[addr], n.changed
}

// Listen opens a TCP listener.
func (n *Net) Listen(at netip.AddrPort) (net.Listener, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.listeners[at] != nil {
		return nil, &net.OpError{Op: "listen", Net: "tcp", Addr: net.TCPAddrFromAddrPort(at), Err: syscall.EADDRINUSE}
	}
	l := &listener{net: n, at: at, queue: make(chan net.Conn, 128), done: make(chan struct{})}
	n.listeners[at] = l
	return l, nil
}

// ListenPacket opens a UDP socket.
func (n *Net) ListenPacket(at netip.AddrPort) (net.PacketConn, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.packets[at] != nil {
		return nil, &net.OpError{Op: "listen", Net: "udp", Addr: net.UDPAddrFromAddrPort(at), Err: syscall.EADDRINUSE}
	}
	return n.openPacket(at), nil
}

func (n *Net) openPacket(at netip.AddrPort) *packetConn {
	p := &packetConn{net: n, at: at, queue: make(chan packet, 1024), done: make(chan struct{})}
	n.packets[at] = p
	return p
}

// Dial opens a connection, "tcp" or "udp", from the given address.
func (n *Net) Dial(ctx context.Context, network string, from netip.Addr, to netip.AddrPort) (net.Conn, error) {
	if network[:3] == "udp" {
		n.mu.Lock()
		defer n.mu.Unlock()
		n.port++
		return &packetClient{packetConn: n.openPacket(netip.AddrPortFrom(from, n.port)), to: to}, nil
	}
	n.mu.Lock()
	n.dials[to]++
	n.mu.Unlock()
	fail := func(err error) error {
		return &net.OpError{Op: "dial", Net: network, Addr: net.TCPAddrFromAddrPort(to), Err: err}
	}
	for {
		mode, delay, changed := n.state(to.Addr())
		switch mode {
		case Drop:
			select {
			case <-changed:
				continue
			case <-ctx.Done():
				return nil, fail(ctx.Err())
			}
		case Refuse:
			return nil, fail(syscall.ECONNREFUSED)
		case NoRoute:
			return nil, fail(syscall.ENETUNREACH)
		}
		if err := sleep(ctx, 2*delay); err != nil {
			return nil, fail(err)
		}
		break
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	l := n.listeners[to]
	if l == nil {
		return nil, fail(syscall.ECONNREFUSED)
	}
	n.port++
	local := netip.AddrPortFrom(from, n.port)
	a, b := newHalf(n, to.Addr()), newHalf(n, to.Addr())
	client := &conn{net: n, server: to.Addr(), local: local, remote: to, in: a, out: b}
	server := &conn{net: n, server: to.Addr(), local: to, remote: local, in: b, out: a}
	n.conns[client], n.conns[server] = struct{}{}, struct{}{}
	l.queue <- server
	return client, nil
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type listener struct {
	net   *Net
	at    netip.AddrPort
	queue chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (l *listener) Accept() (net.Conn, error) {
	select {
	case c := <-l.queue:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *listener) Close() error {
	l.once.Do(func() {
		l.net.mu.Lock()
		defer l.net.mu.Unlock()
		delete(l.net.listeners, l.at)
		close(l.done)
	})
	return nil
}

func (l *listener) Addr() net.Addr { return net.TCPAddrFromAddrPort(l.at) }

// half is one direction of a connection.
type half struct {
	net    *Net
	server netip.Addr
	silent atomic.Bool

	mu     sync.Mutex
	chunks []chunk
	eof    bool
	err    error
	wake   chan struct{}
}

type chunk struct {
	at   time.Time
	data []byte
}

func newHalf(n *Net, server netip.Addr) *half {
	return &half{net: n, server: server, wake: make(chan struct{})}
}

func (h *half) signal() {
	close(h.wake)
	h.wake = make(chan struct{})
}

func (h *half) fail(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.err = err
	h.signal()
}

func (h *half) finish() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.eof = true
	h.signal()
}

func (h *half) write(p []byte, delay time.Duration) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return 0, h.err
	}
	if h.eof {
		return 0, syscall.EPIPE
	}
	h.chunks = append(h.chunks, chunk{at: time.Now().Add(delay), data: append([]byte(nil), p...)})
	h.signal()
	return len(p), nil
}

func (h *half) read(p []byte, deadline *deadline) (int, error) {
	for {
		if deadline.passed() {
			return 0, os.ErrDeadlineExceeded
		}
		mode, _, changed := h.net.state(h.server)
		h.mu.Lock()
		wake, wait := h.wake, time.Duration(0)
		switch {
		case h.err != nil:
			defer h.mu.Unlock()
			return 0, h.err
		case mode == Drop || h.silent.Load():
		case len(h.chunks) > 0:
			if wait = time.Until(h.chunks[0].at); wait <= 0 {
				defer h.mu.Unlock()
				n := copy(p, h.chunks[0].data)
				if h.chunks[0].data = h.chunks[0].data[n:]; len(h.chunks[0].data) == 0 {
					h.chunks = h.chunks[1:]
				}
				return n, nil
			}
		case h.eof:
			defer h.mu.Unlock()
			return 0, io.EOF
		}
		h.mu.Unlock()
		var timer <-chan time.Time
		if wait > 0 {
			t := time.NewTimer(wait)
			defer t.Stop()
			timer = t.C
		}
		select {
		case <-wake:
		case <-changed:
		case <-timer:
		case <-deadline.wait():
		}
	}
}

// conn is one end of a TCP connection.
type conn struct {
	net           *Net
	server        netip.Addr
	local, remote netip.AddrPort
	in, out       *half
	readBy        deadline
	once          sync.Once
}

func (c *conn) Read(p []byte) (int, error) { return c.in.read(p, &c.readBy) }

func (c *conn) Write(p []byte) (int, error) {
	_, delay, _ := c.net.state(c.server)
	return c.out.write(p, delay)
}

func (c *conn) Close() error {
	c.once.Do(func() {
		c.out.finish()
		c.in.fail(net.ErrClosed)
		c.readBy.set(time.Time{})
		c.net.mu.Lock()
		defer c.net.mu.Unlock()
		delete(c.net.conns, c)
	})
	return nil
}

func (c *conn) LocalAddr() net.Addr                { return net.TCPAddrFromAddrPort(c.local) }
func (c *conn) RemoteAddr() net.Addr               { return net.TCPAddrFromAddrPort(c.remote) }
func (c *conn) SetDeadline(t time.Time) error      { c.readBy.set(t); return nil }
func (c *conn) SetReadDeadline(t time.Time) error  { c.readBy.set(t); return nil }
func (c *conn) SetWriteDeadline(_ time.Time) error { return nil } // a write never waits

// deadline is a point in time that a waiting reader notices when it changes.
type deadline struct {
	mu    sync.Mutex
	at    time.Time
	timer *time.Timer
	ch    chan struct{}
}

func (d *deadline) set(t time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	if d.ch != nil {
		close(d.ch) // whoever waits looks again
		d.ch = nil
	}
	d.at = t
}

func (d *deadline) passed() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return !d.at.IsZero() && !time.Now().Before(d.at)
}

func (d *deadline) wait() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ch == nil {
		ch := make(chan struct{})
		d.ch = ch
		if !d.at.IsZero() {
			d.timer = time.AfterFunc(time.Until(d.at), func() {
				d.mu.Lock()
				defer d.mu.Unlock()
				if d.ch == ch {
					close(ch)
					d.ch = nil
				}
			})
		}
	}
	return d.ch
}

type packet struct {
	from netip.AddrPort
	data []byte
}

// packetConn is a UDP socket.
type packetConn struct {
	net    *Net
	at     netip.AddrPort
	queue  chan packet
	done   chan struct{}
	once   sync.Once
	readBy deadline
}

func (p *packetConn) send(to netip.AddrPort, data []byte) {
	p.net.mu.Lock()
	defer p.net.mu.Unlock()
	target := p.net.packets[to]
	if target == nil || p.net.modes[to.Addr()] != Up || p.net.modes[p.at.Addr()] != Up {
		return
	}
	deliver := func() {
		select {
		case target.queue <- packet{from: p.at, data: append([]byte(nil), data...)}:
		default: // a full socket loses packets
		}
	}
	if delay := p.net.delays[to.Addr()] + p.net.delays[p.at.Addr()]; delay > 0 {
		data = append([]byte(nil), data...)
		time.AfterFunc(delay, deliver)
		return
	}
	deliver()
}

func (p *packetConn) receive(b []byte) (int, netip.AddrPort, error) {
	for {
		if p.readBy.passed() {
			return 0, netip.AddrPort{}, os.ErrDeadlineExceeded
		}
		select {
		case <-p.done:
			return 0, netip.AddrPort{}, net.ErrClosed
		case got := <-p.queue:
			return copy(b, got.data), got.from, nil
		case <-p.readBy.wait():
		}
	}
}

func (p *packetConn) ReadFrom(b []byte) (int, net.Addr, error) {
	n, from, err := p.receive(b)
	if err != nil {
		return 0, nil, err
	}
	return n, net.UDPAddrFromAddrPort(from), nil
}

func (p *packetConn) WriteTo(b []byte, to net.Addr) (int, error) {
	addr, ok := to.(*net.UDPAddr)
	if !ok {
		return 0, errors.New("fake: not a UDP address")
	}
	p.send(addr.AddrPort(), b)
	return len(b), nil
}

func (p *packetConn) Close() error {
	p.once.Do(func() {
		p.net.mu.Lock()
		defer p.net.mu.Unlock()
		delete(p.net.packets, p.at)
		close(p.done)
		p.readBy.set(time.Time{})
	})
	return nil
}

func (p *packetConn) LocalAddr() net.Addr                { return net.UDPAddrFromAddrPort(p.at) }
func (p *packetConn) SetDeadline(t time.Time) error      { p.readBy.set(t); return nil }
func (p *packetConn) SetReadDeadline(t time.Time) error  { p.readBy.set(t); return nil }
func (p *packetConn) SetWriteDeadline(_ time.Time) error { return nil }

// packetClient is a UDP socket that talks to one address.
type packetClient struct {
	*packetConn
	to netip.AddrPort
}

func (p *packetClient) Read(b []byte) (int, error) {
	for {
		n, from, err := p.receive(b)
		if err != nil || from == p.to {
			return n, err
		}
	}
}
func (p *packetClient) Write(b []byte) (int, error) { p.send(p.to, b); return len(b), nil }
func (p *packetClient) RemoteAddr() net.Addr        { return net.UDPAddrFromAddrPort(p.to) }
