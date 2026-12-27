// Package servinghttp binds HTTP authentication and read authorization to one
// complete serving lease. Canonical mutations must separately reauthorize the
// retained raw credential within the admitted command transaction.
package servinghttp

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/robertherbaugh/kudurru/internal/auth"
	"github.com/robertherbaugh/kudurru/internal/auth/oidccore"
	"github.com/robertherbaugh/kudurru/internal/auth/session"
	"github.com/robertherbaugh/kudurru/internal/rbac"
	"github.com/robertherbaugh/kudurru/internal/serving"
	"github.com/robertherbaugh/kudurru/internal/servingauth"
	"github.com/robertherbaugh/kudurru/internal/store/replication"
)

// Options pins the host's cookie template and CSRF policy. Cookie Secure mode
// comes from the original complete auth View. Provider and local-login endpoints
// use their own current command flows; Basic/password authentication is absent.
type Options struct {
	Publisher             *serving.Publisher
	Cookie                session.CookieConfig
	CrossOriginProtection *http.CrossOriginProtection
	MaxDuration           time.Duration
	// CaptureWait bounds waiting for the first eligible lease, before any
	// authentication or handler work. Zero retains immediate refusal, also
	// for a request marked with WithOwnCommit; any other value is replaced
	// by OwnCommitWait for such a request.
	CaptureWait time.Duration
	Now         func() time.Time
}

// Adapter owns no independent auth cache, Store reader or background watcher.
type Adapter struct{ options Options }

// New validates dependencies. Streams must reconnect at the finite request
// deadline; owners are released after the handler stops using the lease.
func New(options Options) (*Adapter, error) {
	if options.Publisher == nil {
		return nil, serving.ErrComponents
	}
	if err := options.Cookie.Validate(); err != nil {
		return nil, err
	}
	if options.MaxDuration == 0 {
		options.MaxDuration = 5 * time.Minute
	}
	if options.MaxDuration < time.Millisecond || options.MaxDuration > 24*time.Hour {
		return nil, serving.ErrComponents
	}
	if options.CaptureWait < 0 || options.CaptureWait > OwnCommitWait {
		return nil, serving.ErrComponents
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	return &Adapter{options: options}, nil
}

type leaseKey struct{}
type proofKey struct{}

// proof binds a verified raw credential to the request whose lease verified
// it. holder is the request's lease value (its requestCell in a mounted
// request), so the proof survives a pre-dispatch recapture (D399) of that
// same request and no other.
type proof struct {
	holder     any
	credential servingauth.Credential
}

func (proof) String() string     { return "private HTTP credential" }
func (p proof) GoString() string { return p.String() }

// Component returns a typed immutable owner from this request's held lease.
// Callers must not retain the result beyond the synchronous handler lifetime.
func Component[T any](ctx context.Context, name string) (T, error) {
	var zero T
	lease, ok := requestLease(ctx)
	if !ok || lease.Bundle() == nil || ctx.Err() != nil {
		return zero, serving.ErrReleased
	}
	value, found := lease.Bundle().Component(name)
	typed, ok := value.(T)
	if !found || !ok || nilValue(typed) {
		return zero, serving.ErrComponents
	}
	return typed, nil
}

func nilValue(value any) bool {
	if value == nil {
		return true
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	}
	return false
}

// Credential returns the original untrusted proof for current command
// reauthorization. Possession of this value conveys no mutation authority.
// Passwords are accepted only by explicit login command endpoints.
func Credential(ctx context.Context) (servingauth.Credential, error) {
	p, ok := ctx.Value(proofKey{}).(proof)
	if !ok {
		// The cookie was good and only its CSRF header was not: say so, as the routes
		// behind auth.RequireAuthenticated do.
		if e := auth.CSRFFailure(ctx); e != nil {
			return servingauth.Credential{}, e
		}
	}
	lease, _ := requestLease(ctx)
	if !ok || p.holder == nil || p.holder != ctx.Value(leaseKey{}) || lease == nil || lease.Bundle() == nil || ctx.Err() != nil {
		return servingauth.Credential{}, servingauth.ErrCredentials
	}
	return p.credential, nil
}

// Identity returns the actual served cut of this request, never an installed
// generation sampled independently from the credential or object readers.
func Identity(ctx context.Context) (serving.Identity, error) {
	lease, _ := requestLease(ctx)
	if lease == nil || lease.Bundle() == nil || ctx.Err() != nil {
		return serving.Identity{}, serving.ErrReleased
	}
	return lease.Bundle().Identity(), nil
}

// CheckWriter checks this request's ORIGINAL complete lease against the
// publisher and carried writer target. It neither captures a replacement lease
// nor grants transaction authority. Root retains the writer and dependency pins,
// reauthorizes the raw Credential in CommandTx, and calls this memory-only check
// again at final commit, including for deduplication and no-op commands.
func CheckWriter(ctx context.Context, publisher *serving.Publisher, target serving.TermActivation) error {
	if ctx == nil || publisher == nil {
		return serving.ErrComponents
	}
	lease, _ := requestLease(ctx)
	if lease == nil || lease.Bundle() == nil {
		return serving.ErrReleased
	}
	// A later publication of the same cut does not refuse the command
	// (serving.Publisher.CheckWriterCut, D399).
	return publisher.CheckWriterCut(ctx, lease, target)
}

// CheckWriterAdvanced checks a LATER item of one multi-item request against
// this request's ORIGINAL lease after the request's own commit retired it
// (D378). It is serving.Publisher.CheckWriterAdvanced for the held lease: the
// same writable incarnation, and the Store's authority equal to the original
// one but for an advanced installed revision. Root uses it only together with
// the coordinator's exact compare of the request's own command chain, keeps
// the original writer and dependency pins, and reauthorizes the raw Credential
// in CommandTx. It never captures a replacement lease.
func CheckWriterAdvanced(ctx context.Context, publisher *serving.Publisher, target serving.TermActivation) error {
	if ctx == nil || publisher == nil {
		return serving.ErrComponents
	}
	lease, _ := requestLease(ctx)
	if lease == nil || lease.Bundle() == nil {
		return serving.ErrReleased
	}
	return publisher.CheckWriterAdvanced(ctx, lease, target)
}

// Middleware captures BEFORE authentication and retains every owner through
// the entire handler, including streaming responses. An unavailable complete
// bundle returns 503 and never attempts independent live authentication.
func (a *Adapter) Middleware(next http.Handler) http.Handler {
	verify := auth.Middleware(auth.Options{Steps: []auth.Authenticator{auth.AuthenticatorFunc(a.authenticate)}})(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), a.options.MaxDuration)
		defer cancel()
		lease, err := a.capture(ctx, r.Method == http.MethodGet || r.Method == http.MethodHead)
		if err != nil {
			auth.WriteError(w, r, a.captureRefusal())
			return
		}
		cell := newRequestCell(lease)
		defer cell.release()
		r = r.WithContext(context.WithValue(ctx, leaseKey{}, cell))
		if _, err := Component[*servingauth.View](r.Context(), "auth"); err != nil {
			auth.WriteError(w, r, &auth.Error{Status: http.StatusServiceUnavailable, Key: "generation_pending", Message: "authentication generation unavailable", Hint: "this node is preparing its next configuration; send the request again after Retry-After", RetryAfter: time.Second})
			return
		}
		verify.ServeHTTP(w, r)
	})
}

// CaptureMiddleware gives a request the publication that this node serves now, and nothing
// else: no credential is looked at and no principal is set. It is for the agent API of
// managed devices (dev-docs/device-agent.md 5.9), which authenticates a machine by its own
// credential and whose commands prove theirs again in the transaction. Such a request has
// no proof, so Credential and Authorize refuse it.
//
// Unlike Middleware it does not wait until the publication has caught up with the last
// commit: the machine is served as its DNS queries are, by the last good publication, and a
// row of enrollments, each of them a commit, does not hold up the config of the others.
//
// Without any publication next runs all the same and finds no lease in the context: the
// agent API answers a stranger with an empty 404 whatever state the node is in, and only a
// machine that shows a credential learns that the node is not ready.
func (a *Adapter) CaptureMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), a.options.MaxDuration)
		defer cancel()
		lease, err := a.options.Publisher.Capture()
		if err != nil {
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		cell := newRequestCell(lease)
		defer cell.release()
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, leaseKey{}, cell)))
	})
}

// Error keys of a member whose API is closed by its durable authority.
const (
	KeyClusterFenced   = "cluster_fenced"
	KeyClusterConflict = "cluster_conflict"
)

// captureRefusal explains why this request got no complete lease. A fenced or
// conflicted member closes its API until its authority changes, which a
// retry a second later does not bring about: those answers name the state
// and what ends it, and carry no Retry-After (AuthorityRefusal). Every other
// cause is a publication that is still being prepared. The authority is a
// local observation that selects the text only; the request is refused
// either way.
func (a *Adapter) captureRefusal() *auth.Error {
	if refusal := AuthorityRefusal(a.options.Publisher.Status().Authority); refusal != nil {
		return refusal
	}
	return &auth.Error{Status: http.StatusServiceUnavailable, Key: "generation_pending", Message: "complete serving generation unavailable", Hint: "this node is preparing its next configuration; send the request again after Retry-After", RetryAfter: time.Second}
}

// AuthorityRefusal is the answer of a member whose durable authority closed
// its API: cluster_conflict or cluster_fenced, with a hint and without
// Retry-After. It is nil for every other authority. Routes that refuse
// before the lease adapter (provider login admission) use it so that they
// name the same state.
func AuthorityRefusal(authority replication.Authority) *auth.Error {
	switch {
	case conflicted(authority):
		// A divergence (an image of this node's revision with other data) is
		// ended by the same offline review as a conflicting promotion; only
		// the sentence that says what the node recorded differs.
		recorded := "conflicting promotions"
		if authority.Divergence != nil && authority.Conflict == nil && authority.Mode != replication.Conflict {
			recorded = "data that diverges from its primary's at the same revision"
		}
		return &auth.Error{Status: http.StatusServiceUnavailable, Key: KeyClusterConflict, NoRetryAfter: true,
			Message: "this node recorded " + recorded + " and closed its API; it keeps answering DNS from its last valid data",
			Hint:    "decide which member's data to keep, stop that member and run `kudurru cluster resolution --offline` and then `kudurru cluster resolve --offline` on it; the other members follow it at their next peer exchange"}
	case authority.Mode == replication.Fenced:
		// A fenced member's term is the newer one that it observed.
		newer := "a newer primary"
		if name := authority.Term.PrimaryName; name != "" {
			newer = "the newer primary " + name
		}
		return &auth.Error{Status: http.StatusServiceUnavailable, Key: KeyClusterFenced, NoRetryAfter: true,
			Message: "this node observed " + newer + " and closed its API until it follows that primary; it keeps answering DNS from its last valid data",
			Hint:    "send requests to the current primary; this node becomes a follower after its next successful pull, so check that it reaches the primary's internal listener if this answer persists"}
	}
	return nil
}

// conflicted reports a recorded promotion conflict or divergence, which only
// an operator's offline resolution ends.
func conflicted(authority replication.Authority) bool {
	return authority.Mode == replication.Conflict || authority.Conflict != nil || authority.Divergence != nil
}

type ownCommitKey struct{}

// OwnCommitWait bounds the capture of a request marked with WithOwnCommit:
// the largest CaptureWait New accepts, and the bound of a command's wait
// for a newer publication (D399).
const OwnCommitWait = 5 * time.Second

// WithOwnCommit marks a request that committed before the adapter captures
// for it: provider sign-in admission charges the request's lane in a command
// of its own (D309). No publication served before that commit is eligible
// for the request, so its capture always waits for the publication of its
// own commit. With only CaptureWait for that, a node whose preparation
// outlasted it refused every such request with generation_pending, and each
// resend charged, committed and was refused again (#275). The capture of a
// marked request waits up to OwnCommitWait instead, unless the adapter's
// CaptureWait is zero (immediate refusal).
func WithOwnCommit(ctx context.Context) context.Context {
	return context.WithValue(ctx, ownCommitKey{}, true)
}

// captureWait is the capture bound of the request whose context is ctx.
func (a *Adapter) captureWait(ctx context.Context) time.Duration {
	if own, _ := ctx.Value(ownCommitKey{}).(bool); own && a.options.CaptureWait != 0 {
		return OwnCommitWait
	}
	return a.options.CaptureWait
}

// capture waits only before the request owns a lease or authenticates. It never
// replaces a held proof, invokes a handler twice, or wakes/cancels preparation.
// A waiting read is marked on the publisher (Publisher.AwaitHTTP), so that a
// request of several items lets the node publish for it between two items
// (D378). Other methods are not marked: such a caller would usually commit in
// that pause and so stop the rest of the request.
func (a *Adapter) capture(ctx context.Context, read bool) (*serving.Lease, error) {
	bound := a.captureWait(ctx)
	if bound == 0 {
		return a.options.Publisher.CaptureHTTP(ctx)
	}
	wait, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	var done func()
	defer func() {
		if done != nil {
			done()
		}
	}()
	for {
		changed := a.options.Publisher.Subscribe()
		authority := a.options.Publisher.AuthorityChanges()
		lease, err := a.options.Publisher.CaptureHTTP(wait)
		if !errors.Is(err, serving.ErrPending) {
			return lease, err
		}
		// A follower without its first installed image has no publication to
		// catch up to. Refuse immediately so health/status probes can observe
		// the unavailable state without exhausting their own shorter deadlines.
		// A fenced or conflicted member also keeps this bounded wait. Refusing
		// a conflicted member at once was tried and reverted: the enrolled
		// conflict scenario then reached its DNS check while the DNS-only
		// publication was still being prepared (SERVFAIL), a gap that the wait
		// had hidden and that needs its own fix first.
		if a.options.Publisher.Status().Authority.Installed.Revision == 0 {
			return nil, err
		}
		if read && done == nil {
			done = a.options.Publisher.AwaitHTTP()
		}
		select {
		case <-wait.Done():
			return nil, wait.Err()
		case <-changed:
		case <-authority:
		}
	}
}

func (a *Adapter) selectCredential(r *http.Request) (servingauth.Credential, error) {
	headers := r.Header.Values("Authorization")
	if len(headers) != 0 {
		if len(headers) != 1 || len(headers[0]) > oidccore.MaxTokenBytes+len("Bearer ") {
			return servingauth.Credential{}, servingauth.ErrCredentials
		}
		parts := strings.Fields(headers[0])
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			return servingauth.Credential{}, servingauth.ErrUnsupported
		}
		if strings.HasPrefix(parts[1], "kdr_") {
			if len(headers[0]) > 1024 {
				return servingauth.Credential{}, servingauth.ErrCredentials
			}
			return servingauth.Credential{Kind: servingauth.APIToken, Value: parts[1]}, nil
		}
		if len(parts[1]) > oidccore.MaxTokenBytes || strings.Count(parts[1], ".") != 2 {
			return servingauth.Credential{}, servingauth.ErrUnsupported
		}
		// Shape selects a verifier, never an identity or authority. The exact
		// captured auth owner verifies signature, issuer, audience and policy.
		return servingauth.Credential{Kind: servingauth.OIDCJWT, Value: parts[1]}, nil
	}
	policy, err := CookiePolicy(r.Context(), a.options.Cookie)
	if err != nil {
		return servingauth.Credential{}, err
	}
	cookies := r.CookiesNamed(policy.NameFor(r))
	if len(cookies) == 0 {
		return servingauth.Credential{}, auth.ErrNoCredentials
	}
	if len(cookies) != 1 || cookies[0].Value == "" || len(cookies[0].Value) > session.MaxCookieBytes {
		return servingauth.Credential{}, auth.ErrNoCredentials // see authenticate
	}
	return servingauth.Credential{Kind: servingauth.Cookie, Value: cookies[0].Value}, nil
}

// authenticate looks at the one credential of a request. A wrong bearer credential is
// refused at once. A session cookie that gives no session, because it is over, revoked or
// damaged or comes without its CSRF header, counts as none: a browser sends its cookie with
// every request, also with those of the sign-in page, and nobody could sign in again before
// the cookie itself expires. Routes that need a principal still refuse such a request. The
// cookie stays where it is, because a follower may only not know a new session yet.
func (a *Adapter) authenticate(_ http.ResponseWriter, r *http.Request) (auth.Principal, *http.Request, error) {
	credential, err := a.selectCredential(r)
	if err != nil {
		return auth.Principal{}, nil, err
	}
	view, err := Component[*servingauth.View](r.Context(), "auth")
	if err != nil {
		return auth.Principal{}, nil, err
	}
	now := a.options.Now()
	var principal auth.Principal
	if credential.Kind == servingauth.Cookie {
		sess, err := view.CookieSession(credential.Value, now)
		if err != nil {
			return auth.Principal{}, nil, auth.ErrNoCredentials
		}
		if err := auth.CheckCSRF(r, sess.CSRF, a.options.CrossOriginProtection); err != nil {
			return auth.Principal{}, r.WithContext(auth.WithCSRFFailure(r.Context(), auth.AsError(err))), auth.ErrNoCredentials
		}
		principal = sess.Principal
		r = r.WithContext(auth.WithSession(r.Context(), sess))
	} else {
		principal, err = view.Authenticate(r.Context(), credential, now)
		if err != nil {
			return auth.Principal{}, nil, err
		}
	}
	r = r.WithContext(context.WithValue(r.Context(), proofKey{}, proof{r.Context().Value(leaseKey{}), credential}))
	return principal, r, nil
}

// Authorize implements rbac.Authorizer for reads. It rechecks the retained raw
// credential against the SAME view and current time; the caller's Principal
// cannot replace the one derived from the private request proof. Mutations and
// dedup responses still require servingauth.ReauthorizeCurrent in CommandTx.
func (a *Adapter) Authorize(ctx context.Context, _ rbac.Principal, attrs rbac.Attributes) (rbac.Decision, error) {
	credential, err := Credential(ctx)
	if err != nil {
		return rbac.Decision{}, err
	}
	view, err := Component[*servingauth.View](ctx, "auth")
	if err != nil {
		return rbac.Decision{}, err
	}
	now := a.options.Now()
	principal, err := view.Authenticate(ctx, credential, now)
	if err != nil {
		return rbac.Decision{}, err
	}
	d, err := view.Authorize(principal, attrs, now)
	if errors.Is(err, servingauth.ErrDenied) {
		return d, nil // auth.Require renders the established 403 contract.
	}
	return d, err
}

var _ rbac.Authorizer = (*Adapter)(nil)
