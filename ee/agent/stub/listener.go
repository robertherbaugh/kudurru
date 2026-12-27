package stub

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"
)

// Limits of the listeners.
const (
	maxTCPConns = 64
	tcpIdle     = 10 * time.Second
	tcpAtOnce   = 16 // queries of one connection

	// A socket is broken after this many failures in a row. The first few cost no time.
	failuresAtMost = 100
	failuresFree   = 10
	failureRest    = 50 * time.Millisecond
)

// rest waits a moment after a failure that is not the first one: a socket that fails at
// once, for example because the process has too many files open, must not keep a processor
// busy. It returns false when ctx has ended.
func rest(ctx context.Context, failed int) bool {
	if failed <= failuresFree {
		return ctx.Err() == nil
	}
	t := time.NewTimer(failureRest)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// Serve answers on both sockets until ctx ends or one of them fails, and closes them.
func (s *Stub) Serve(ctx context.Context, pc net.PacketConn, l net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = pc.Close(); _ = l.Close() })
	defer stop()
	var servers, queries sync.WaitGroup
	errs := make(chan error, 2)
	servers.Go(func() { errs <- s.serveUDP(ctx, pc, &queries) })
	servers.Go(func() { errs <- s.serveTCP(ctx, l, &queries) })
	err := <-errs // the second one only follows the first
	cancel()
	servers.Wait()
	queries.Wait()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func (s *Stub) serveUDP(ctx context.Context, pc net.PacketConn, queries *sync.WaitGroup) error {
	buf := make([]byte, 4096)
	failed := 0
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			// Windows reports an ICMP error of an earlier answer here; only a socket that
			// keeps failing is broken.
			if failed++; errors.Is(err, net.ErrClosed) || failed > failuresAtMost || !rest(ctx, failed) {
				return err
			}
			continue
		}
		failed = 0
		wire := append([]byte(nil), buf[:n]...)
		queries.Go(func() {
			if out := s.Handle(ctx, wire, false); out != nil {
				_, _ = pc.WriteTo(out, from)
			}
		})
	}
}

func (s *Stub) serveTCP(ctx context.Context, l net.Listener, queries *sync.WaitGroup) error {
	conns := make(chan struct{}, maxTCPConns)
	failed := 0
	for {
		c, err := l.Accept()
		if err != nil {
			if failed++; errors.Is(err, net.ErrClosed) || failed > failuresAtMost || !rest(ctx, failed) {
				return err
			}
			continue
		}
		failed = 0
		select {
		case conns <- struct{}{}:
			queries.Go(func() {
				defer func() { <-conns }()
				s.serveConn(ctx, c)
			})
		default:
			_ = c.Close()
		}
	}
}

func (s *Stub) serveConn(ctx context.Context, c net.Conn) {
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	var pending sync.WaitGroup
	defer func() {
		pending.Wait()
		_ = c.Close()
	}()
	var writing sync.Mutex
	slots := make(chan struct{}, tcpAtOnce)
	for {
		_ = c.SetReadDeadline(time.Now().Add(tcpIdle))
		wire, err := readFramed(c)
		if err != nil {
			return
		}
		slots <- struct{}{}
		pending.Go(func() {
			defer func() { <-slots }()
			out := s.Handle(ctx, wire, true)
			if out == nil {
				return
			}
			writing.Lock()
			defer writing.Unlock()
			_ = c.SetWriteDeadline(time.Now().Add(tcpIdle))
			_ = writeFramed(c, out)
		})
	}
}
