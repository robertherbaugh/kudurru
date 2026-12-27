package devicecred

import (
	"context"
	"sync/atomic"
)

// Conn is the state of one client connection of the devices listener: whether a
// request on it has shown a valid device credential, enrollment token or check
// header. A listener that faces the Internet closes a connection that has not
// done so within 30 seconds (dev-docs/device-agent.md 7.1), which bounds what
// idle strangers cost.
//
// The three parties meet here because they do not import one another:
//
//   - the listener calls NewConn from http.Server.ConnContext and
//     http3.Server.ConnContext, keeps the *Conn, and asks Marked when its timer
//     fires;
//   - the DNS over HTTPS handler calls MarkConn after a device was verified;
//   - the agent API handler calls MarkConn after a device credential, a token or
//     the check header was verified.
//
// A mark is never taken back: a device that is revoked while its connection is
// open is refused per query.
type Conn struct{ marked atomic.Bool }

type connKey struct{}

// NewConn returns a context that carries a new, unmarked Conn, and the Conn.
func NewConn(ctx context.Context) (context.Context, *Conn) {
	c := &Conn{}
	return context.WithValue(ctx, connKey{}, c), c
}

// MarkConn marks the connection that ctx belongs to. It does nothing for a
// context without one, which is every listener except the devices listener, so a
// handler calls it without knowing where it is mounted.
func MarkConn(ctx context.Context) {
	if c, ok := ctx.Value(connKey{}).(*Conn); ok {
		c.marked.Store(true)
	}
}

// Marked reports whether a request on the connection was marked. It is safe to
// call while requests run.
func (c *Conn) Marked() bool { return c != nil && c.marked.Load() }
