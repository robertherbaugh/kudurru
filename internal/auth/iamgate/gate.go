// Package iamgate keeps Kubernetes migration admission separate from DNS.
// Every management capture checks uncached private provenance; no stale success
// survives an API outage, changed journal or incomplete offline cutover.
package iamgate

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	internalv1 "github.com/robertherbaugh/kudurru/api/internalkinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/auth"
	"github.com/robertherbaugh/kudurru/internal/auth/tokens"
	"github.com/robertherbaugh/kudurru/internal/iammigrate"
	"github.com/robertherbaugh/kudurru/internal/store"
)

// ErrClosed is intentionally free of credential, document and API error details.
var ErrClosed = errors.New("IAM admission requires a verified native installation or completed offline migration")

// Source returns status and immutable credential mappings from one verified
// private journal. Native installations have no mappings.
type Source interface {
	Capture(context.Context) (iammigrate.Status, *iammigrate.Bindings, error)
}

// maxChecks bounds the admission checks that run at the same time.
const maxChecks = 8

// checkTimeout bounds one check, and how long a caller waits for its own.
const checkTimeout = 5 * time.Second

// Gate bounds uncached admission work independently of API traffic and DNS.
// One page of the dashboard sends more requests at once than maxChecks. The
// callers above the limit wait for one shared check instead of a refusal.
type Gate struct {
	source Source

	mu     sync.Mutex
	active int
	// queued is the next shared check. It has not started, so each caller that
	// joins it gets a result that is newer than its own request.
	queued *sharedCheck
}

// sharedCheck is one check for all callers that arrived before it started.
// The result is immutable after done closes.
type sharedCheck struct {
	done chan struct{}
	result
}

type result struct {
	status   iammigrate.Status
	bindings *iammigrate.Bindings
	err      error
}

// New constructs a bounded gate; a nil source keeps admission closed.
func New(source Source) *Gate { return &Gate{source: source} }

// check runs a check of its own, or waits for the next shared one while
// maxChecks run. It never returns the result of a check that started before
// the call.
func (g *Gate) check(ctx context.Context) result {
	g.mu.Lock()
	if g.active < maxChecks {
		g.active++
		g.mu.Unlock()
		defer g.release()
		return g.capture(ctx)
	}
	if g.queued == nil {
		g.queued = &sharedCheck{done: make(chan struct{})}
	}
	c := g.queued
	g.mu.Unlock()
	select {
	case <-c.done:
		return c.result
	case <-ctx.Done():
		return result{err: ctx.Err()}
	}
}

func (g *Gate) capture(ctx context.Context) result {
	status, bindings, err := g.source.Capture(ctx)
	return result{status, bindings, err}
}

// release ends one check. A queued check takes over its place.
func (g *Gate) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	next := g.queued
	if next == nil {
		g.active--
		return
	}
	g.queued = nil
	go g.runShared(next)
}

// runShared has its own deadline: no caller's cancellation ends the check of
// the others.
func (g *Gate) runShared(c *sharedCheck) {
	defer g.release()
	defer close(c.done)
	defer func() {
		// The HTTP recovery does not reach this goroutine, and a panic must not
		// stop DNS. Admission stays closed.
		if recover() != nil {
			c.result = result{err: ErrClosed}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	c.result = g.capture(ctx)
}

type viewKey struct{}
type view struct{ bindings *iammigrate.Bindings }

// Capture never reuses an older admission result, including one in ctx.
// The returned context inherits the caller's lifetime, not the check deadline.
func (g *Gate) Capture(ctx context.Context) (context.Context, iammigrate.Status, error) {
	closed := iammigrate.Status{State: iammigrate.Blocked}
	if g == nil || g.source == nil {
		return ctx, closed, ErrClosed
	}
	check, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	res := g.check(check)
	status, bindings, err := res.status, res.bindings, res.err
	if err != nil || check.Err() != nil || !status.RemoteAllowed {
		status.RemoteAllowed = false
		return ctx, status, ErrClosed
	}
	switch status.State {
	case iammigrate.Native:
		if bindings != nil || status.JournalResourceVersion != "" || status.MigrationID != "" {
			return ctx, closed, ErrClosed
		}
	case iammigrate.Complete:
		if bindings == nil || status.JournalResourceVersion == "" || status.MigrationID == "" {
			return ctx, closed, ErrClosed
		}
	default:
		return ctx, closed, ErrClosed
	}
	return context.WithValue(ctx, viewKey{}, view{bindings}), status, nil
}

// ResolveToken uses only the exact migration proof captured for this request.
// It does not load accounts, tokens, roles or an alternative live journal.
func ResolveToken(ctx context.Context, token *internalv1.APIToken, account store.Object) (tokens.MigratedIdentity, bool) {
	v, ok := ctx.Value(viewKey{}).(view)
	if !ok || v.bindings == nil {
		return tokens.MigratedIdentity{}, false
	}
	binding, ok := v.bindings.ResolveToken(token, account)
	if !ok {
		return tokens.MigratedIdentity{}, false
	}
	return tokens.MigratedIdentity{AccountUID: string(binding.Owner.UID), TokenUID: string(binding.TokenUID), OriginalCreatedAt: binding.OriginalAccountCreatedAt}, true
}

// Middleware belongs outside authentication so login, callbacks, sessions,
// tokens and public auth routes all share the same admission boundary.
func (g *Gate) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, _, err := g.Capture(r.Context())
		if err != nil {
			w.Header().Set("Cache-Control", "no-store")
			auth.WriteError(w, r, &auth.Error{Status: http.StatusServiceUnavailable, Key: "iam_migration_required", Message: "identity admission is unavailable", Hint: "inspect kudurru iam migrate status using the release namespace", RetryAfter: 5 * time.Second})
			return
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
