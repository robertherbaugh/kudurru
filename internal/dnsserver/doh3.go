package dnsserver

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
)

// doh3Listener serves DoH over HTTP/3 with quic-go/http3, sharing the RFC
// 8484 handler with the HTTP/1.1 and HTTP/2 listener. The setup follows
// CoreDNS core/dnsserver/server_https3.go and dnsproxy
// proxy/serverhttps.go (Apache-2.0; see NOTICE): ListenEarly with ALPN h3,
// 256 streams per connection, 16 KiB header cap, optional connection cap.
type doh3Listener struct {
	spec    Spec
	env     *env
	handler *dohHandler
	qcfg    *quic.Config
	room    *room

	mu    sync.Mutex
	ln    *quicSockets
	srv   *http3.Server
	ready atomic.Bool
}

func newDoH3Listener(spec Spec, e *env) (Listener, error) {
	if _, err := spec.tlsConfig(e); err != nil {
		return nil, err
	}
	lim := e.limits
	l := &doh3Listener{
		spec:    spec,
		env:     e,
		handler: newDoHHandler(spec, e),
		qcfg: &quic.Config{
			MaxIdleTimeout:     lim.QUICIdleTimeout,
			MaxIncomingStreams: lim.QUICMaxStreams,
			// HTTP/3 clients open three unidirectional streams (control and
			// two QPACK) plus the occasional GREASE stream.
			MaxIncomingUniStreams: 16,
			Allow0RTT:             spec.earlyData(),
		},
	}
	l.srv = &http3.Server{
		Handler:        l.handler,
		MaxHeaderBytes: lim.MaxHeaderBytes,
		IdleTimeout:    lim.QUICIdleTimeout,
		Logger:         withoutURI(e.logger),
	}
	l.room = newRoom(lim.QUICMaxConns)
	if spec.Devices == DevicesOnly {
		l.srv.ConnContext = quicConnContext(lim.CredentialTimeout, l.room)
	}
	return l, nil
}

func (l *doh3Listener) Spec() Spec  { return l.spec }
func (l *doh3Listener) Ready() bool { return l.ready.Load() }

func (l *doh3Listener) Addr() net.Addr {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ln == nil {
		return nil
	}
	return l.ln.Addr()
}

func (l *doh3Listener) Sockets() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ln == nil {
		return 0
	}
	return len(l.ln.packets)
}

func (l *doh3Listener) Bind() error {
	base, err := l.spec.tlsConfig(l.env)
	if err != nil {
		return err
	}
	// ConfigureTLSConfig sets ALPN h3; the clone keeps GetCertificate, so
	// rotations still flow through the shared reloader.
	tls := http3.ConfigureTLSConfig(base)
	ln, err := listenQUICSockets(l.spec.Address, l.env.sockets, func(tr *quic.Transport) (quicAcceptor, error) {
		return tr.ListenEarly(tls, l.qcfg)
	})
	if err != nil {
		return err
	}
	l.mu.Lock()
	l.ln = ln
	l.mu.Unlock()
	return nil
}

func (l *doh3Listener) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ln == nil {
		return nil
	}
	err := l.ln.closeSockets()
	l.ln = nil
	return err
}

func (l *doh3Listener) Serve(ctx context.Context) error {
	l.mu.Lock()
	ln := l.ln
	l.mu.Unlock()
	if ln == nil {
		return errors.New("dnsserver: Serve before Bind")
	}
	var qln http3.QUICListener = ln
	if l.room != nil {
		qln = &limitQUICListener{QUICListener: ln, room: l.room, code: quic.ApplicationErrorCode(http3.ErrCodeExcessiveLoad)}
	}
	errCh := make(chan error, 1)
	go func() { errCh <- l.srv.ServeListener(qln) }()
	l.ready.Store(true)
	defer l.ready.Store(false)

	select {
	case <-ctx.Done():
		l.ready.Store(false)
		sctx, cancel := context.WithTimeout(context.Background(), l.env.limits.ShutdownTimeout)
		defer cancel()
		_ = l.srv.Shutdown(sctx)
		_ = l.Close()
		if err := <-errCh; !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, quic.ErrServerClosed) {
			return err
		}
		return nil
	case err := <-errCh:
		_ = l.Close()
		if errors.Is(err, http.ErrServerClosed) || errors.Is(err, quic.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// limitQUICListener caps concurrent connections; excess connections are
// closed with code as soon as they are accepted. On a DevicesOnly listener the
// oldest one without a credential goes instead (see room).
type limitQUICListener struct {
	http3.QUICListener
	room *room
	code quic.ApplicationErrorCode
}

func (l *limitQUICListener) Accept(ctx context.Context) (*quic.Conn, error) {
	for {
		conn, err := l.QUICListener.Accept(ctx)
		if err != nil {
			return nil, err
		}
		if l.room.enter(nil) {
			context.AfterFunc(conn.Context(), l.room.leave)
			return conn, nil
		}
		_ = conn.CloseWithError(l.code, "too many connections")
	}
}
