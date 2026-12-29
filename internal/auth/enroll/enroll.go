// Package enroll keeps the server-side records behind browser sessions and
// identity-provider accounts for the Stack runtime (the Kubernetes driver):
// Session and ExternalAccount objects in the store, mirrored in watch-fed
// caches like local users and API tokens.
//
// The sealed cookie still proves a session. The record makes it revocable: a
// cookie without a record is refused. An ExternalAccount is checked for each
// request of an OIDC user, whatever the credential is (cookie, API token or
// bearer ID token), so one write of the account ends them all. Deleting the
// records afterwards is only cleanup.
package enroll

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	internalv1 "github.com/robertherbaugh/kudurru/api/internalkinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/auth"
	"github.com/robertherbaugh/kudurru/internal/auth/objcache"
	"github.com/robertherbaugh/kudurru/internal/auth/session"
	"github.com/robertherbaugh/kudurru/internal/store"
)

const (
	// MaxSessions is the number of sessions one account can have. One more
	// sign-in ends the session that was idle the longest.
	MaxSessions = 100
	// reapInterval is how often dead records are deleted.
	reapInterval = 5 * time.Minute
	// maxIdleLag bounds how far the recorded idle deadline is behind the
	// cookie's: activity writes the record at most this often.
	maxIdleLag = 5 * time.Minute
	// storeTimeout bounds one read or write of a request.
	storeTimeout = 5 * time.Second
	// maxGroups and maxText bound the profile copied from the provider.
	maxGroups = 256
	maxText   = 512
)

var (
	// ErrDisabled refuses a sign-in to a disabled account.
	ErrDisabled = errors.New("enroll: account disabled")
	// ErrConflict means that the account is not the one that was reviewed.
	ErrConflict = errors.New("enroll: the account changed")
	// ErrNotFound means that there is no such account or session.
	ErrNotFound = errors.New("enroll: not found")
)

// Identity is a verified OIDC identity with the profile of this sign-in.
type Identity struct {
	Provider, Issuer, Subject    string
	Username, DisplayName, Email string
	Groups                       []string
}

// Options configures New.
type Options struct {
	// Store persists the records. Required.
	Store store.Store
	// Sealed seals and opens the cookies. Required.
	Sealed *session.Sealed
	// Parse splits an OIDC principal ID into its identity. Required.
	Parse func(principalID string) (Identity, error)
	// Format is the reverse of Parse. Required.
	Format func(Identity) string
	// HasAccess reports whether a principal has any grant. A person without
	// one gets no account from a bearer token. Nil means everybody has.
	HasAccess func(auth.Principal) bool
	// LocalValidAfter is the revocation floor of a local principal.
	LocalValidAfter func(principalID string) time.Time
	// RevokeTokens deletes the API tokens of an owner that were created at or
	// before the given time.
	RevokeTokens func(ctx context.Context, ownerID string, notAfter time.Time) error
	Logger       *slog.Logger
	Now          func() time.Time
}

// Enrollments is an auth.SessionStore with a record for each session, and the
// store of external accounts. It is safe for concurrent use.
type Enrollments struct {
	*session.Sealed
	opts     Options
	st       store.Store
	log      *slog.Logger
	now      func() time.Time
	idleLag  time.Duration
	sessions *objcache.Cache[*internalv1.Session]
	accounts *objcache.Cache[*internalv1.ExternalAccount]
	touch    chan touch

	mu      sync.Mutex
	touched map[string]time.Time
}

type touch struct {
	name string
	idle time.Time
}

var _ auth.SessionStore = (*Enrollments)(nil)

// New builds the store. Call Prime before serving, and Run.
func New(opts Options) (*Enrollments, error) {
	if opts.Store == nil || opts.Sealed == nil || opts.Parse == nil || opts.Format == nil {
		return nil, errors.New("enroll: Store, Sealed, Parse and Format are required")
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.HasAccess == nil {
		opts.HasAccess = func(auth.Principal) bool { return true }
	}
	if opts.LocalValidAfter == nil {
		opts.LocalValidAfter = func(string) time.Time { return time.Time{} }
	}
	if opts.RevokeTokens == nil {
		opts.RevokeTokens = func(context.Context, string, time.Time) error { return nil }
	}
	return &Enrollments{
		Sealed: opts.Sealed, opts: opts, st: opts.Store, log: opts.Logger, now: opts.Now,
		idleLag:  min(maxIdleLag, opts.Sealed.IdleTimeout()/4),
		sessions: objcache.New[*internalv1.Session](opts.Store, internalv1.KindSession, objcache.Options{Logger: opts.Logger}),
		accounts: objcache.New[*internalv1.ExternalAccount](opts.Store, internalv1.KindExternalAccount, objcache.Options{Logger: opts.Logger}),
		touch:    make(chan touch, 256),
		touched:  map[string]time.Time{},
	}, nil
}

// Prime loads both kinds.
func (e *Enrollments) Prime(ctx context.Context) error {
	if err := e.accounts.Prime(ctx); err != nil {
		return err
	}
	return e.sessions.Prime(ctx)
}

// Run keeps the caches current, records activity and deletes dead records
// until ctx is done. Every replica runs it; the deletions are idempotent.
func (e *Enrollments) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	wg.Go(func() { _ = e.sessions.Run(ctx) })
	wg.Go(func() { _ = e.accounts.Run(ctx) })
	defer wg.Wait()
	tick := time.NewTicker(reapInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case t := <-e.touch:
			e.recordTouch(ctx, t)
		case <-tick.C:
			e.reap(ctx)
		}
	}
}

func sessionKey(name string) store.Key { return store.Key{Kind: internalv1.KindSession, Name: name} }
func accountKey(name string) store.Key {
	return store.Key{Kind: internalv1.KindExternalAccount, Name: name}
}

// second returns t with the resolution of a cookie and of a stored time.
func second(t time.Time) metav1.Time { return metav1.NewTime(t.UTC().Truncate(time.Second)) }

func unavailable(what string, err error) error {
	return fmt.Errorf("%w: %s: %w", session.ErrUnavailable, what, err)
}

// PrincipalID is the principal ID of the account's owner.
func (e *Enrollments) PrincipalID(a *internalv1.ExternalAccount) string {
	return e.opts.Format(Identity{Provider: a.Spec.Provider, Issuer: a.Spec.Issuer, Subject: a.Spec.Subject})
}

// --- sessions ---

// Issue implements auth.SessionStore: it enrolls s and then seals its cookie.
// A sign-in without a record is never handed out.
func (e *Enrollments) Issue(ctx context.Context, s auth.Session) (string, error) {
	s = e.Fill(s)
	value, err := e.Sealed.Issue(ctx, s)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	rec := &internalv1.Session{ObjectMeta: metav1.ObjectMeta{Name: internalv1.SessionName(s.ID)}, Spec: internalv1.SessionSpec{
		OwnerID: s.Principal.ID, AccountUID: s.Principal.AccountUID, IssuedAt: second(s.IssuedAt), ExpiresAt: second(s.ExpiresAt),
	}}
	out, err := e.st.Apply(ctx, rec, store.ApplyOptions{Manager: store.ManagerSystem, CreateOnly: true})
	if err != nil {
		return "", unavailable("enroll the session", err)
	}
	e.sessions.Upsert(out.(*internalv1.Session))
	e.trim(ctx, s.Principal.ID)
	return value, nil
}

// trim ends the longest idle sessions of an account above MaxSessions.
func (e *Enrollments) trim(ctx context.Context, ownerID string) {
	own := e.owned(ownerID)
	if len(own) <= MaxSessions {
		return
	}
	slices.SortFunc(own, func(a, b *internalv1.Session) int { return e.idleDeadline(a).Compare(e.idleDeadline(b)) })
	for _, rec := range own[:len(own)-MaxSessions] {
		if err := e.drop(ctx, rec.Name); err != nil {
			e.log.WarnContext(ctx, "ending a surplus session failed", "session", rec.Name, "err", err)
		}
	}
}

// Load implements auth.SessionStore. A session that another replica enrolled
// a moment ago can be absent from the cache, so a miss reads the store. If the
// store does not answer, the error is session.ErrUnavailable and the cookie
// stays: nobody is signed out by an outage.
func (e *Enrollments) Load(ctx context.Context, cookie string) (auth.Session, error) {
	s, err := e.Sealed.Load(ctx, cookie)
	if err != nil {
		return auth.Session{}, err
	}
	name := internalv1.SessionName(s.ID)
	rec, ok := e.sessions.Get(sessionKey(name))
	if !ok {
		ctx, cancel := context.WithTimeout(ctx, storeTimeout)
		defer cancel()
		rec = &internalv1.Session{}
		if err := e.st.Get(ctx, sessionKey(name), rec); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return auth.Session{}, session.ErrRevoked
			}
			return auth.Session{}, unavailable("read the session", err)
		}
		e.sessions.Upsert(rec)
	}
	if rec.Spec.OwnerID != s.Principal.ID || rec.Spec.AccountUID != s.Principal.AccountUID {
		return auth.Session{}, session.ErrRevoked
	}
	return s, nil
}

// Touch implements auth.SessionStore: the cookie slides as before, and the
// record follows it some minutes later, for the list and the cleanup.
func (e *Enrollments) Touch(ctx context.Context, s *auth.Session) (string, bool, error) {
	value, changed, err := e.Sealed.Touch(ctx, s)
	if err != nil {
		return value, changed, err
	}
	name := internalv1.SessionName(s.ID)
	rec, ok := e.sessions.Get(sessionKey(name))
	if !ok || s.IdleExpiresAt.Sub(e.idleDeadline(rec)) < e.idleLag {
		return value, changed, nil
	}
	e.mu.Lock()
	due := s.IdleExpiresAt.Sub(e.touched[name]) >= e.idleLag
	if due {
		e.touched[name] = s.IdleExpiresAt
	}
	e.mu.Unlock()
	if due {
		select {
		case e.touch <- touch{name, s.IdleExpiresAt}:
		default: // the next request after idleLag tries again
		}
	}
	return value, changed, nil
}

// recordTouch writes the status only, which never creates an object, so it
// cannot bring back a session that was revoked in the meantime.
func (e *Enrollments) recordTouch(ctx context.Context, t touch) {
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	var cur internalv1.Session
	if err := e.st.Get(ctx, sessionKey(t.name), &cur); err != nil {
		return
	}
	if at := cur.Status.IdleExpiresAt; at != nil && !t.idle.After(at.Time) {
		return
	}
	idle := second(t.idle)
	cur.Status.IdleExpiresAt = &idle
	cur.ResourceVersion = ""
	if err := e.st.UpdateStatus(ctx, &cur); err != nil {
		e.log.DebugContext(ctx, "recording session activity failed", "session", t.name, "err", err)
	}
}

// Revoke implements auth.SessionStore for the cookie's identifier (sign-out).
func (e *Enrollments) Revoke(ctx context.Context, sid string) error {
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	if err := e.drop(ctx, internalv1.SessionName(sid)); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
}

// RevokeOwn ends the session that Sessions lists as name, if ownerID owns it.
func (e *Enrollments) RevokeOwn(ctx context.Context, ownerID, name string) error {
	rec, ok := e.sessions.Get(sessionKey(name))
	if !ok || rec.Spec.OwnerID != ownerID {
		return ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	return e.drop(ctx, name)
}

func (e *Enrollments) drop(ctx context.Context, name string) error {
	err := e.st.Delete(ctx, sessionKey(name), store.DeleteOptions{Manager: store.ManagerSystem, Force: true})
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return unavailable("end the session", err)
	}
	e.sessions.Remove(sessionKey(name))
	e.mu.Lock()
	delete(e.touched, name)
	e.mu.Unlock()
	if err != nil {
		return ErrNotFound
	}
	return nil
}

func (e *Enrollments) owned(ownerID string) []*internalv1.Session {
	var out []*internalv1.Session
	for _, rec := range e.sessions.List() {
		if rec.Spec.OwnerID == ownerID {
			out = append(out, rec)
		}
	}
	return out
}

// idleDeadline is the recorded idle deadline; before the first activity
// record it follows from the sign-in.
func (e *Enrollments) idleDeadline(rec *internalv1.Session) time.Time {
	at := rec.Spec.IssuedAt.Add(e.IdleTimeout())
	if rec.Status.IdleExpiresAt != nil {
		at = rec.Status.IdleExpiresAt.Time
	}
	if at.After(rec.Spec.ExpiresAt.Time) {
		return rec.Spec.ExpiresAt.Time
	}
	return at
}

// dead reports whether no cookie of rec can still be accepted. grace is added
// to the recorded idle deadline, which is behind the cookie's.
func (e *Enrollments) dead(rec *internalv1.Session, now time.Time, grace time.Duration) bool {
	if !now.Before(rec.Spec.ExpiresAt.Time) || !now.Before(e.idleDeadline(rec).Add(grace)) {
		return true
	}
	if id, err := e.opts.Parse(rec.Spec.OwnerID); err == nil {
		acct, ok := e.accounts.Get(accountKey(internalv1.ExternalAccountName(id.Provider, id.Issuer, id.Subject)))
		return ok && check(acct, rec.Spec.AccountUID, rec.Spec.IssuedAt.Time) != nil
	}
	floor := e.opts.LocalValidAfter(rec.Spec.OwnerID)
	return !floor.IsZero() && !rec.Spec.IssuedAt.After(floor)
}

// Info is a session as its owner sees it. ID is the digest of the cookie's
// identifier.
type Info struct {
	ID                                 string
	IssuedAt, ExpiresAt, IdleExpiresAt time.Time
}

// Sessions lists the live sessions of ownerID, newest first.
func (e *Enrollments) Sessions(ownerID string) []Info {
	now := e.now()
	var out []Info
	for _, rec := range e.owned(ownerID) {
		if !e.dead(rec, now, e.idleLag) {
			out = append(out, Info{rec.Name, rec.Spec.IssuedAt.UTC(), rec.Spec.ExpiresAt.UTC(), e.idleDeadline(rec).UTC()})
		}
	}
	slices.SortFunc(out, func(a, b Info) int {
		if c := b.IssuedAt.Compare(a.IssuedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// List implements auth.SessionStore.
func (e *Enrollments) List(_ context.Context, ownerID string) ([]auth.SessionInfo, error) {
	var out []auth.SessionInfo
	for _, s := range e.Sessions(ownerID) {
		out = append(out, auth.SessionInfo{ID: s.ID, IssuedAt: s.IssuedAt, ExpiresAt: s.ExpiresAt, LastSeen: s.IdleExpiresAt.Add(-e.IdleTimeout())})
	}
	return out, nil
}

// reap deletes the records that no credential can use anymore. The grace is a
// full idle time, so a replica that could not record activity does not end a
// session in use.
func (e *Enrollments) reap(ctx context.Context) {
	now := e.now()
	for _, rec := range e.sessions.List() {
		if ctx.Err() != nil {
			return
		}
		if e.dead(rec, now, e.IdleTimeout()) {
			dctx, cancel := context.WithTimeout(ctx, storeTimeout)
			if err := e.drop(dctx, rec.Name); err != nil && !errors.Is(err, ErrNotFound) {
				e.log.DebugContext(ctx, "deleting an ended session failed", "session", rec.Name, "err", err)
			}
			cancel()
		}
	}
	for _, acct := range e.accounts.List() {
		if acct.Spec.ValidAfter == nil {
			continue
		}
		if err := e.opts.RevokeTokens(ctx, e.PrincipalID(acct), acct.Spec.ValidAfter.Time); err != nil {
			e.log.DebugContext(ctx, "deleting revoked API tokens failed", "account", acct.Name, "err", err)
		}
	}
	e.mu.Lock()
	for name := range e.touched {
		if _, ok := e.sessions.Get(sessionKey(name)); !ok {
			delete(e.touched, name)
		}
	}
	e.mu.Unlock()
}

// --- external accounts ---

// check refuses a credential of acct: the account is disabled or not the same
// one, or the credential was issued at or before the floor (whole seconds,
// fail closed). An empty uid is a credential from before accounts had records.
func check(acct *internalv1.ExternalAccount, uid string, issuedAt time.Time) error {
	switch floor := acct.Spec.ValidAfter; {
	case acct.Spec.Disabled:
		return ErrDisabled
	case uid != "" && uid != acct.Spec.UID:
		return errors.New("enroll: credential of a different account")
	case floor != nil && !issuedAt.Truncate(time.Second).After(floor.Time):
		return session.ErrRevoked
	}
	return nil
}

// LoadPrincipal is the LoadPrincipal step for OIDC users: every credential of
// a disabled account, or from before its floor, is refused. A person who is
// known only from a bearer ID token or an older API token gets an account now,
// so that an administrator can find and stop it. Without a grant there is
// nothing to stop, and whoever can get a token of the provider could fill the
// store, so such a person passes without an account and without permissions.
func (e *Enrollments) LoadPrincipal(ctx context.Context, p auth.Principal) (auth.Principal, error) {
	if p.Kind != auth.KindUser {
		return p, nil
	}
	id, err := e.opts.Parse(p.ID)
	if err != nil {
		return p, nil // not an OIDC user
	}
	acct, ok := e.accounts.Get(accountKey(internalv1.ExternalAccountName(id.Provider, id.Issuer, id.Subject)))
	if !ok {
		if p.AccountUID == "" && !e.opts.HasAccess(p) {
			return p, nil
		}
		id.Username, id.Groups = p.Name, p.Groups
		ctx, cancel := context.WithTimeout(ctx, storeTimeout)
		defer cancel()
		if acct, err = e.ensure(ctx, id, false); err != nil {
			return auth.Principal{}, &auth.Error{Status: 503, Key: "unavailable", Message: "the account could not be checked; try again", Err: err}
		}
	}
	if err := check(acct, p.AccountUID, p.CredentialIssuedAt); err != nil {
		return auth.Principal{}, auth.Unauthenticated(err)
	}
	p.AccountUID = acct.Spec.UID
	return p, nil
}

// SignIn records a verified and permitted sign-in. It returns the account UID
// and the first instant at which a session is newer than the account's floor.
func (e *Enrollments) SignIn(ctx context.Context, id Identity) (uid string, notBefore time.Time, err error) {
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	acct, err := e.ensure(ctx, id, true)
	if err != nil {
		return "", time.Time{}, err
	}
	if acct.Spec.Disabled {
		return "", time.Time{}, ErrDisabled
	}
	if at := acct.Spec.ValidAfter; at != nil {
		notBefore = at.Add(time.Second)
	}
	return acct.Spec.UID, notBefore, nil
}

func clip(s string) string {
	if len(s) > maxText {
		return strings.ToValidUTF8(s[:maxText], "")
	}
	return s
}

// ensure reads the account of id from the store and creates it when it is
// absent. With refresh it also stores the profile of this sign-in.
func (e *Enrollments) ensure(ctx context.Context, id Identity, refresh bool) (*internalv1.ExternalAccount, error) {
	name := internalv1.ExternalAccountName(id.Provider, id.Issuer, id.Subject)
	groups := slices.Clone(id.Groups[:min(len(id.Groups), maxGroups)])
	for i := range groups {
		groups[i] = clip(groups[i])
	}
	if len(groups) == 0 {
		groups = nil
	}
	for attempt := 0; ; attempt++ {
		var cur internalv1.ExternalAccount
		opts := store.ApplyOptions{Manager: store.ManagerSystem, Force: true}
		next := &internalv1.ExternalAccount{}
		switch err := e.st.Get(ctx, accountKey(name), &cur); {
		case errors.Is(err, store.ErrNotFound):
			raw := make([]byte, 16)
			_, _ = rand.Read(raw)
			next.Name, opts.CreateOnly = name, true
			next.Spec = internalv1.ExternalAccountSpec{UID: hex.EncodeToString(raw), Provider: id.Provider, Issuer: id.Issuer, Subject: id.Subject, CreatedAt: second(e.now())}
		case err != nil:
			return nil, err
		default:
			if cur.Spec.Disabled || !refresh {
				e.accounts.Upsert(&cur)
				return &cur, nil
			}
			next, opts.ExpectedResourceVersion = cur.DeepCopy(), cur.ResourceVersion
		}
		next.Spec.Username, next.Spec.DisplayName, next.Spec.Email, next.Spec.Groups = clip(id.Username), clip(id.DisplayName), clip(id.Email), groups
		out, err := e.st.Apply(ctx, next, opts)
		if errors.Is(err, store.ErrConflict) && attempt < 5 {
			continue // another replica created or changed it
		}
		if err != nil {
			return nil, err
		}
		acct := out.(*internalv1.ExternalAccount)
		e.accounts.Upsert(acct)
		return acct, nil
	}
}

// Accounts lists the external accounts by name. The objects are shared.
func (e *Enrollments) Accounts() []*internalv1.ExternalAccount {
	out := e.accounts.List()
	slices.SortFunc(out, func(a, b *internalv1.ExternalAccount) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Account returns one account by its digest.
func (e *Enrollments) Account(digest string) (*internalv1.ExternalAccount, bool) {
	return e.accounts.Get(accountKey(internalv1.ExternalAccountObject(digest)))
}

// Revision identifies what an administrator reviewed: a change of the profile,
// the state or the floor gives a different one.
func Revision(a *internalv1.ExternalAccount) string {
	raw, _ := json.Marshal(a.Spec)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Administer disables, enables or logs out the reviewed account. Disable and
// logout raise the floor in the same write that decides, so every credential
// is refused from then on; the records are deleted afterwards, and by the
// cleanup if that fails. Enable keeps the floor and restores no credential.
func (e *Enrollments) Administer(ctx context.Context, digest, uid, revision, action string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*storeTimeout)
	defer cancel()
	var cur internalv1.ExternalAccount
	if err := e.st.Get(ctx, accountKey(internalv1.ExternalAccountObject(digest)), &cur); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		return unavailable("read the account", err)
	}
	if cur.Spec.UID != uid || Revision(&cur) != revision {
		e.accounts.Upsert(&cur)
		return ErrConflict
	}
	next := cur.DeepCopy()
	switch action {
	case "enable":
		next.Spec.Disabled = false
	case "disable", "logout":
		next.Spec.Disabled = next.Spec.Disabled || action == "disable"
		floor := second(e.now())
		// A session issued in the second after an earlier floor carries a
		// time in the future; the new floor must cover it.
		if old := cur.Spec.ValidAfter; old != nil && !floor.After(old.Add(time.Second)) {
			floor = second(old.Add(time.Second))
		}
		next.Spec.ValidAfter = &floor
	default:
		return fmt.Errorf("enroll: unknown action %q", action)
	}
	out, err := e.st.Apply(ctx, next, store.ApplyOptions{Manager: store.ManagerSystem, Force: true, ExpectedResourceVersion: cur.ResourceVersion})
	if errors.Is(err, store.ErrConflict) {
		return ErrConflict
	}
	if err != nil {
		return unavailable("change the account", err)
	}
	acct := out.(*internalv1.ExternalAccount)
	e.accounts.Upsert(acct)
	e.log.InfoContext(ctx, "external account changed", "action", action, "account", digest, "provider", acct.Spec.Provider)
	if action == "enable" {
		return nil
	}
	owner := e.PrincipalID(acct)
	for _, rec := range e.owned(owner) {
		if err := e.drop(ctx, rec.Name); err != nil && !errors.Is(err, ErrNotFound) {
			e.log.WarnContext(ctx, "deleting a revoked session failed; the cleanup tries again", "err", err)
			break
		}
	}
	if err := e.opts.RevokeTokens(ctx, owner, acct.Spec.ValidAfter.Time); err != nil {
		e.log.WarnContext(ctx, "deleting revoked API tokens failed; the cleanup tries again", "err", err)
	}
	return nil
}
