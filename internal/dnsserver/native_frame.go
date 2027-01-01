package dnsserver

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"time"

	"github.com/miekg/dns"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

// Raw carriers own at most one bounded frame per datagram/serial connection.
// They never acquire serving leases: rejected or ignored frames cannot leak one.
type nativeFrame struct {
	net.Addr
	wire             []byte
	received         time.Time
	deadline         time.Time
	setWriteDeadline func(time.Time) error
	writeCtx         context.Context
}

type nativeSession struct {
	net.Addr
	session *dns.SessionUDP
}

type sessionPacket struct {
	net.PacketConn
	udp *net.UDPConn
}

func (c *sessionPacket) ReadFrom(b []byte) (int, net.Addr, error) {
	n, session, err := dns.ReadFromSessionUDP(c.udp, b)
	if err != nil {
		return n, nil, err
	}
	return n, &nativeSession{Addr: session.RemoteAddr(), session: session}, nil
}
func (c *sessionPacket) WriteTo(b []byte, addr net.Addr) (int, error) {
	session, ok := addr.(*nativeSession)
	if !ok {
		return c.PacketConn.WriteTo(b, addr)
	}
	return dns.WriteToSessionUDP(c.udp, b, session.session)
}

// preserveUDPSession makes a reply leave from the address that the query was
// sent to, also below another carrier. miekg asks the kernel for that address
// only when it gets the *net.UDPConn itself. Without it, the kernel selects the
// source address, and a client of a VIP or of another address of the host
// ignores the reply.
func preserveUDPSession(pc net.PacketConn) (net.PacketConn, error) {
	udp, ok := pc.(*net.UDPConn)
	if !ok {
		return pc, nil
	}
	// A socket of one family refuses the option of the other.
	err6 := ipv6.NewPacketConn(udp).SetControlMessage(ipv6.FlagDst|ipv6.FlagInterface, true)
	err4 := ipv4.NewPacketConn(udp).SetControlMessage(ipv4.FlagDst|ipv4.FlagInterface, true)
	if err6 != nil && err4 != nil {
		return nil, fmt.Errorf("dnsserver: get the destination address of queries: %w", errors.Join(err6, err4))
	}
	return &sessionPacket{PacketConn: pc, udp: udp}, nil
}

type nativePacket struct {
	net.PacketConn
	writeGate chan struct{}
}

func (c *nativePacket) ReadFrom(b []byte) (int, net.Addr, error) {
	n, addr, err := c.PacketConn.ReadFrom(b)
	if err != nil {
		return n, addr, err
	}
	return n, &nativeFrame{Addr: addr, wire: bytes.Clone(b[:n]), received: time.Now()}, nil
}
func (c *nativePacket) WriteTo(b []byte, addr net.Addr) (int, error) {
	deadline := time.Now().Add(DefaultQueryTimeout)
	var ctx context.Context
	if frame, ok := addr.(*nativeFrame); ok {
		ctx = frame.writeCtx
		if !frame.deadline.IsZero() && frame.deadline.Before(deadline) {
			deadline = frame.deadline
		}
		addr = frame.Addr
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case c.writeGate <- struct{}{}:
		defer func() { <-c.writeGate }()
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-timer.C:
		return 0, context.DeadlineExceeded
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if !time.Now().Before(deadline) {
		return 0, context.DeadlineExceeded
	}
	if err := c.SetWriteDeadline(deadline); err != nil {
		return 0, err
	}
	return c.PacketConn.WriteTo(b, addr)
}

type nativeConn struct {
	net.Conn
	frame atomic.Pointer[nativeFrame]
}

func (c *nativeConn) RemoteAddr() net.Addr {
	if frame := c.frame.Load(); frame != nil {
		return frame
	}
	return c.Conn.RemoteAddr()
}
func (c *nativeConn) ConnectionState() tls.ConnectionState {
	if tlsConn, ok := c.Conn.(interface{ ConnectionState() tls.ConnectionState }); ok {
		return tlsConn.ConnectionState()
	}
	return tls.ConnectionState{}
}

type nativeListener struct{ net.Listener }

func (l nativeListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &nativeConn{Conn: conn}, nil
}

type nativeReader struct{ dns.Reader }

func (r nativeReader) ReadTCP(conn net.Conn, timeout time.Duration) ([]byte, error) {
	wire, err := r.Reader.ReadTCP(conn, timeout)
	if framed, ok := conn.(*nativeConn); ok {
		framed.frame.Store(nil)
		if err == nil {
			framed.frame.Store(&nativeFrame{Addr: framed.Conn.RemoteAddr(), wire: bytes.Clone(wire), received: time.Now(), setWriteDeadline: framed.SetWriteDeadline})
		}
	}
	return wire, err
}
func (r nativeReader) ReadPacketConn(pc net.PacketConn, timeout time.Duration) ([]byte, net.Addr, error) {
	return r.Reader.(dns.PacketConnReader).ReadPacketConn(pc, timeout)
}
