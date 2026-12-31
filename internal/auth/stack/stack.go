// Package stack assembles the identity layer of dev-docs/design-record.md §8 from
// the configuration and the store: the authenticator chain of §8.8 (bearer
// kdr_ → bearer JWT routed by iss → session cookie + CSRF → unix peer →
// internal token), LoadPrincipal, the authorizer (rbac.Engine over SAR for
// Kubernetes identities, config and RoleBinding-object bindings, and the
// implicit local admin), local users and the first-boot admin, API tokens
// and the bootstrap token, enrolled sessions, OIDC accounts and providers from the config
// file and IdentityProvider objects, the /api/v1/auth/* and /api/v1/iam/*
// routes and the admin socket.
//
// The API server builds one Stack at startup, installs Middleware in its
// chain, authorizes its own routes with Authorizer (auth.Authorize), mounts
// Routes, and runs Run for the lifetime of the process (every replica: the
// caches are per process).
package stack

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	authorizationv1client "k8s.io/client-go/kubernetes/typed/authorization/v1"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"

	internalv1 "github.com/robertherbaugh/kudurru/api/internalkinds/v1alpha1"
	publicv1 "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/ee/oidc"
	eerbac "github.com/robertherbaugh/kudurru/ee/rbac"
	"github.com/robertherbaugh/kudurru/internal/auth"
	"github.com/robertherbaugh/kudurru/internal/auth/adminsock"
	"github.com/robertherbaugh/kudurru/internal/auth/enroll"
	"github.com/robertherbaugh/kudurru/internal/auth/k8s"
	"github.com/robertherbaugh/kudurru/internal/auth/keys"
	"github.com/robertherbaugh/kudurru/internal/auth/loginlimit"
	"github.com/robertherbaugh/kudurru/internal/auth/objcache"
	"github.com/robertherbaugh/kudurru/internal/auth/requestlimit"
	"github.com/robertherbaugh/kudurru/internal/auth/session"
	"github.com/robertherbaugh/kudurru/internal/auth/tokens"
	"github.com/robertherbaugh/kudurru/internal/auth/users"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/credentials"
	"github.com/robertherbaugh/kudurru/internal/rbac"
	"github.com/robertherbaugh/kudurru/internal/store"
)

// DefaultAPIPrefix is the API base path.
const DefaultAPIPrefix = "/api/v1"

// InternalKinds returns the internal kinds as store kinds, the value of
// sqlite.Options.InternalKinds and kube.Options.InternalKinds. The store
// scheme must come from internalkinds.NewScheme().
func InternalKinds() []store.Kind {
	out := make([]store.Kind, 0, len(internalv1.Kinds))
	for _, k := range internalv1.Kinds {
		out = append(out, store.Kind(k))
	}
	return out
}

// Options configures New.
type Options struct {
	// Config is the loaded configuration: auth.*, rbac.bindings,
	// node.name. Required.
	Config *config.Config
	// Store serves the internal kinds (InternalKinds). Required.
	Store store.Store
	// Keys are the encryption keys (keys.Load). Current is required.
	Keys keys.Keys
	// LoginLimit is the actual shared password-admission owner, when mounted.
	LoginLimit *loginlimit.Limiter
	// GrantFloors persists RoleBinding revocation floors across replicas and
	// restarts (Kubernetes). With it, pre-resolved session grants are refused
	// until the floors first load.
	GrantFloors GrantFloorStore
	// RequestLimit charges browser requests before provider selection; mounted
	// by the Kubernetes root. A failed shared charge never uses local fallback.
	RequestLimit *requestlimit.Limiter
	// TokenMigration resolves completed offline cutover provenance, captured
	// with current identities. Nil never guesses a legacy credential binding.
	TokenMigration tokens.MigrationResolver
	// DisableBootstrap keeps incomplete Kubernetes migration state untouched.
	// Admission and current write gates must be supplied by the runtime too.
	DisableBootstrap bool
	// DisableProviderDiscovery leaves this legacy stack's provider registry
	// explicitly empty. The complete SQLite runtime uses it only for bootstrap
	// and local administration; its separate captured provider owner performs
	// bounded discovery and current authentication.
	DisableProviderDiscovery bool
	// Kube is the pod's apiserver configuration with the kube driver: it
	// enables Kubernetes ServiceAccount tokens, SubjectAccessReview and
	// IdentityProvider clientSecretRef. nil in Docker mode.
	Kube *rest.Config
	// Namespace holds kudurru's own service accounts (bootstrap,
	// break-glass) and, with Kube, the Secrets of clientSecretRef: the
	// release namespace. Default tokens.DefaultNamespace.
	Namespace string
	// InternalToken validates the internal-listener token
	// (internalapi.Credentials.ValidToken); nil disables that step.
	InternalToken func(string) bool
	// CrossOrigin is the API server's CrossOriginProtection (with its
	// trusted origins); nil uses a default instance.
	CrossOrigin *http.CrossOriginProtection
	// TrustForwardedProto lets auth.session.secure=auto honour
	// X-Forwarded-Proto from a trusted proxy (only when the API server's
	// RealIP step guarantees the header's origin).
	TrustForwardedProto bool
	// APIPrefix is the external API base path, including the deployment's
	// path prefix, for OIDC redirect validation; default /api/v1.
	APIPrefix string
	// RoutePrefix is the base path seen by the route mux; default APIPrefix.
	// Set /api/v1 when the API server strips the deployment's path prefix.
	RoutePrefix string
	// ClientIP returns the client address of a request after the
	// RealIP(trustedProxies) step (login lockouts, token lastUsedIP);
	// default the RemoteAddr host.
	ClientIP func(*http.Request) string
	// HTTPClient talks to identity providers; default 15 s timeout.
	HTTPClient *http.Client
	// Getenv reads the environment; default os.Getenv.
	Getenv func(string) string
	// Out receives the generated first-boot admin password; default
	// os.Stderr.
	Out io.Writer
	// RBACAllowed reports whether role bindings, scoped roles and Kubernetes
	// RBAC delegation are licensed (ee/rbac, license.FeatureRBAC). While it
	// is false the built-in administrator is the only role: bindings stay
	// configured but grant nothing, and no principal gets roles from them.
	// nil allows RBAC (tests).
	RBACAllowed func() bool
	// OIDCAllowed reports whether OIDC single sign-on is licensed
	// (ee/oidc, license.FeatureOIDC). While it is false the identity
	// providers are configured but disabled: no OIDC login and no bearer
	// ID tokens; local users, tokens and the admin socket are unaffected.
	// nil allows OIDC (tests).
	OIDCAllowed func() bool
	// Logger; default slog.Default().
	Logger *slog.Logger
	// Now is the clock; default time.Now.
	Now func() time.Time
	// RetryUnavailable allows kube API availability errors to defer identity
	// loading to Run. Empty caches deny local credentials until recovery.
	// nil preserves synchronous startup, including sqlite error handling.
	RetryUnavailable func(error) bool
	// InitializationTimeout bounds each attempt when RetryUnavailable is set.
	InitializationTimeout time.Duration
	// InitializationAdmission checks current migration/bootstrap eligibility on
	// every unfinished initialization attempt. A retryable outage must not be
	// converted to a permanent DisableBootstrap decision from a startup sample.
	InitializationAdmission func(context.Context) error
}

// Stack is the assembled identity layer.
type Stack struct {
	opts     Options
	cfg      *config.Config
	log      *slog.Logger
	perms    *rbac.Permissions
	bindings *eerbac.BindingSource
	engine   *rbac.Engine
	users    *users.Users
	tokens   *tokens.Tokens
	sealed   *session.Sealed
	enrolled *enroll.Enrollments
	cookie   session.CookieConfig
	sessAuth *session.Authenticator
	k8s      *k8s.Authenticator
	secrets  oidc.SecretResolver
	cop      *http.CrossOriginProtection
	admin    *adminsock.Server

	floors       *grantFloors
	roleBindings *objcache.Cache[*internalv1.RoleBinding]
	idps         *objcache.Cache[*internalv1.IdentityProvider]
	configIDPs   []*internalv1.IdentityProvider

	registry        atomic.Pointer[oidc.Registry]
	regMu           sync.Mutex
	regDiag         []string
	registryPending bool

	middleware         func(http.Handler) http.Handler
	initializePending  bool
	usersBootstrapped  bool
	tokensBootstrapped bool
}

// New builds the stack: it validates the configuration, primes the
// identity caches from the store, creates the first-boot admin and the
// bootstrap token when configured, and builds the OIDC providers. It does
// not start watches; call Run.
func New(ctx context.Context, opts Options) (*Stack, error) {
	if opts.Config == nil || opts.Store == nil {
		return nil, errors.New("stack: Config and Store are required")
	}
	if len(opts.Keys.Current) == 0 {
		return nil, errors.New("stack: an encryption key is required (keys.Load)")
	}
	if opts.APIPrefix == "" {
		opts.APIPrefix = DefaultAPIPrefix
	}
	if opts.RoutePrefix == "" {
		opts.RoutePrefix = opts.APIPrefix
	}
	if opts.Namespace == "" {
		opts.Namespace = tokens.DefaultNamespace
	}
	if opts.Getenv == nil {
		opts.Getenv = os.Getenv
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.ClientIP == nil {
		opts.ClientIP = remoteHost
	}
	if opts.CrossOrigin == nil {
		opts.CrossOrigin = http.NewCrossOriginProtection()
	}
	cfg := opts.Config
	log := opts.Logger.With("component", "auth")
	switch m := cfg.Auth.Kubernetes.Mode; m {
	case "", config.KubernetesModeSAR:
	case config.KubernetesModeImpersonate:
		// The store driver sends the writes as the principal (D386); the
		// stack authorizes exactly as in sar mode.
		if opts.Kube == nil {
			return nil, errors.New("auth.kubernetes.mode impersonate requires the kube store driver")
		}
	default:
		return nil, fmt.Errorf("auth.kubernetes.mode %q: want sar or impersonate", m)
	}
	s := &Stack{opts: opts, cfg: cfg, log: log, cop: opts.CrossOrigin}

	var err error
	if s.perms, err = rbac.LoadPermissions(); err != nil {
		return nil, err
	}
	static, err := rbac.ParseBindings(cfg.RBAC.Bindings)
	if err != nil {
		return nil, err
	}
	if s.bindings, err = eerbac.NewBindingSource(s.perms, static, eerbac.SourceOptions{Logger: log, Now: opts.Now, DurableFloors: opts.GrantFloors != nil}); err != nil {
		return nil, err
	}
	if opts.GrantFloors != nil {
		s.floors = newGrantFloors(opts.GrantFloors, s.bindings)
	}

	// Kubernetes identities (kube driver only).
	var sar rbac.Authorizer
	if opts.Kube != nil {
		if s.k8s, err = k8s.New(k8s.Options{Config: opts.Kube, Logger: log, Now: opts.Now}); err != nil {
			return nil, err
		}
		hc, err := rest.HTTPClientFor(opts.Kube)
		if err != nil {
			return nil, err
		}
		az, err := authorizationv1client.NewForConfigAndClient(opts.Kube, hc)
		if err != nil {
			return nil, err
		}
		if sar, err = eerbac.NewSARAuthorizer(eerbac.SAROptions{Client: az, Logger: log, Now: opts.Now}); err != nil {
			return nil, err
		}
		core, err := corev1client.NewForConfigAndClient(opts.Kube, hc)
		if err != nil {
			return nil, err
		}
		s.secrets = k8s.SecretResolver(core, opts.Namespace)
	}
	if s.engine, err = rbac.NewEngine(rbac.EngineOptions{Permissions: s.perms, Bindings: s.bindings, SAR: sar, Licensed: opts.RBACAllowed}); err != nil {
		return nil, err
	}

	// Stores and caches.
	if s.users, err = users.New(users.Options{Store: opts.Store, Logger: log, Now: opts.Now, SharedLimit: opts.LoginLimit}); err != nil {
		return nil, err
	}
	if s.tokens, err = tokens.New(tokens.Options{Store: opts.Store, MaxLifetime: cfg.Auth.Tokens.MaxLifetime.Std(), Namespace: opts.Namespace,
		ClientIP: opts.ClientIP, Logger: log, Now: opts.Now, Migration: opts.TokenMigration,
		LocalUser: func(_ context.Context, name string) (*internalv1.LocalUser, bool) { return s.users.Get(name) }}); err != nil {
		return nil, err
	}
	s.roleBindings = objcache.New[*internalv1.RoleBinding](opts.Store, internalv1.KindRoleBinding, objcache.Options{Logger: log})
	s.roleBindings.OnChange(s.syncRoleBindings)
	s.idps = objcache.New[*internalv1.IdentityProvider](opts.Store, internalv1.KindIdentityProvider, objcache.Options{Logger: log})

	// Sessions, and the accounts of OIDC users.
	s.cookie = session.CookieConfig{Secure: session.SecureMode(cfg.Auth.Session.Secure), TrustForwardedProto: opts.TrustForwardedProto, HostPrefix: true}
	if err := s.cookie.Validate(); err != nil {
		return nil, err
	}
	if s.sealed, err = session.NewSealed(session.Options{
		Key: opts.Keys.Current, PreviousKey: opts.Keys.Previous,
		CookieName:  session.HostCookiePrefix + s.cookie.Name, // the 4 KiB guard counts the longer name
		IdleTimeout: cfg.Auth.Session.IdleTimeout.Std(), Lifetime: cfg.Auth.Session.Lifetime.Std(),
		ValidAfter: s.users.ValidAfter, Now: opts.Now,
	}); err != nil {
		return nil, err
	}
	if s.enrolled, err = enroll.New(enroll.Options{Store: opts.Store, Sealed: s.sealed, Parse: parseIdentity, Format: formatIdentity, LocalValidAfter: s.users.ValidAfter,
		HasAccess:    func(p auth.Principal) bool { return len(s.effectiveGrants(p)) > 0 },
		RevokeTokens: s.tokens.RevokeOwnerUntil, Logger: log, Now: opts.Now}); err != nil {
		return nil, err
	}
	if s.sessAuth, err = session.NewAuthenticator(session.AuthenticatorOptions{Store: s.enrolled, Cookie: s.cookie, CrossOrigin: s.cop, Logger: log, Now: opts.Now}); err != nil {
		return nil, err
	}

	if err := s.initialize(ctx); err != nil {
		if ctx.Err() != nil || opts.RetryUnavailable == nil || !opts.RetryUnavailable(err) {
			return nil, err
		}
		s.initializePending = true
		log.Warn("identity initialization deferred until the apiserver is available", "error", err)
	}

	// OIDC providers: config entries now, objects on every change.
	for i, m := range cfg.Auth.IdentityProviders {
		idp, err := oidc.ParseConfigEntry(m)
		if err != nil {
			return nil, fmt.Errorf("auth.identityProviders[%d]: %w", i, err)
		}
		s.configIDPs = append(s.configIDPs, idp)
	}
	if err := s.rebuildRegistry(ctx, true); err != nil {
		return nil, err
	}
	s.initializePending = s.initializePending || s.registryPending
	// Later IdentityProvider changes (the watch started by Run) rebuild the
	// registry; failures then only produce diagnoses.
	bg := context.WithoutCancel(ctx)
	s.idps.OnChange(func() { _ = s.rebuildRegistry(bg, true) })

	if s.admin, err = adminsock.New(adminsock.Options{
		Policy: auth.PeerPolicy{GID: cfg.Auth.AdminSocket.Group}, Users: s.users, Tokens: s.tokens,
		MaxTokenLifetime: cfg.Auth.Tokens.MaxLifetime.Std(), Logger: log,
	}); err != nil {
		return nil, err
	}
	s.middleware = auth.Middleware(auth.Options{Steps: s.Steps(), Load: s.load, OnError: s.onAuthError})
	return s, nil
}

// Steps returns the authenticator chain in §8.8 order.
func (s *Stack) Steps() []auth.Authenticator {
	jwt := auth.BearerJWT{Verifiers: []auth.JWTVerifier{registryVerifier{s}}}
	if s.k8s != nil {
		jwt.Verifiers = append(jwt.Verifiers, s.k8s)
		jwt.Fallback = s.k8s.Fallback()
	}
	steps := []auth.Authenticator{s.tokens, jwt, s.sessAuth, auth.UnixPeer{Policy: auth.PeerPolicy{GID: s.cfg.Auth.AdminSocket.Group}}}
	if s.opts.InternalToken != nil {
		steps = append(steps, auth.InternalToken{Valid: s.opts.InternalToken})
	}
	return steps
}

// load is the LoadPrincipal step: local users are re-read from the user
// cache (deleted or disabled → 401; live groups and flags), and the account of
// an OIDC user is checked (disabled or logged out → 401).
func (s *Stack) load(ctx context.Context, p auth.Principal) (auth.Principal, error) {
	p, err := s.users.LoadPrincipal(ctx, p)
	if err != nil {
		return p, err
	}
	return s.enrolled.LoadPrincipal(ctx, p)
}

// parseIdentity splits the principal ID of an OIDC user.
func parseIdentity(principalID string) (enroll.Identity, error) {
	k, err := oidc.ParseIdentityKey(principalID)
	return enroll.Identity{Provider: k.Provider, Issuer: k.Issuer, Subject: k.Subject}, err
}

func formatIdentity(id enroll.Identity) string {
	return oidc.IdentityKey{Provider: id.Provider, Issuer: id.Issuer, Subject: id.Subject}.String()
}

// signIn records the account of a permitted OIDC sign-in.
func (s *Stack) signIn(ctx context.Context, id oidc.Identity) (string, time.Time, error) {
	uid, notBefore, err := s.enrolled.SignIn(ctx, enroll.Identity{Provider: id.Key.Provider, Issuer: id.Key.Issuer, Subject: id.Key.Subject,
		Username: id.Username, DisplayName: id.DisplayName, Email: id.Email, Groups: id.Groups})
	if errors.Is(err, enroll.ErrDisabled) {
		err = oidc.ErrAccountDisabled
	}
	return uid, notBefore, err
}

func (s *Stack) onAuthError(r *http.Request, e *auth.Error) {
	s.log.DebugContext(r.Context(), "request credentials rejected", "key", e.Key, "status", e.Status, "path", r.URL.Path,
		"client", s.opts.ClientIP(r), "cause", errString(e.Err))
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// Middleware returns the Authenticate + LoadPrincipal steps for the API
// server's chain (after CrossOriginProtection and the auth-route rate
// limit, before Authorize).
func (s *Stack) Middleware() func(http.Handler) http.Handler { return s.middleware }

// Authorizer returns the Authorize step's authorizer: token scopes, then
// the implicit local admin, then SAR (Kubernetes identities) and bindings;
// Decision.Path names the path that granted (D22).
func (s *Stack) Authorizer() rbac.Authorizer { return s.engine }

// Permissions returns the permissions table.
func (s *Stack) Permissions() *rbac.Permissions { return s.perms }

// Bindings returns the live binding source.
func (s *Stack) Bindings() *eerbac.BindingSource { return s.bindings }

// Users returns the local user store.
func (s *Stack) Users() *users.Users { return s.users }

// Tokens returns the token store.
func (s *Stack) Tokens() *tokens.Tokens { return s.tokens }

// Sessions returns the session store: sealed cookies with a server-side record.
func (s *Stack) Sessions() *enroll.Enrollments { return s.enrolled }

// Cookie returns the session cookie configuration.
func (s *Stack) Cookie() session.CookieConfig { return s.cookie }

// AdminSocket returns the admin socket server (serve it with
// ListenAndServe on auth.adminSocket.path).
func (s *Stack) AdminSocket() *adminsock.Server { return s.admin }

// grantsFor resolves the grants of p from the bindings, none while RBAC is
// not licensed.
func (s *Stack) grantsFor(p rbac.Principal) []rbac.Grant {
	if !s.engine.Licensed() {
		return nil
	}
	return s.bindings.GrantsFor(p)
}

// validGrants filters a session's frozen grants, none while RBAC is not
// licensed.
func (s *Stack) validGrants(grants []rbac.Grant, issuedAt time.Time) []rbac.Grant {
	if !s.engine.Licensed() {
		return nil
	}
	return s.bindings.ValidGrants(grants, issuedAt)
}

// Registry returns the OIDC provider registry in force: nil while OIDC is
// not licensed (the providers stay configured and come back with a key).
func (s *Stack) Registry() *oidc.Registry { return s.activeRegistry() }

// activeRegistry is the registry the routes and the bearer verifier use.
func (s *Stack) activeRegistry() *oidc.Registry {
	if s.opts.OIDCAllowed != nil && !s.opts.OIDCAllowed() {
		return nil
	}
	return s.registry.Load()
}

// Run keeps the identity caches current until ctx is done.
func (s *Stack) Run(ctx context.Context) error {
	if s.initializePending {
		for {
			if err := s.initialize(ctx); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				if !s.opts.RetryUnavailable(err) {
					return err
				}
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(time.Second):
				}
				continue
			}
			break
		}
	}
	var wg sync.WaitGroup
	wg.Go(func() { _ = s.users.Run(ctx) })
	wg.Go(func() { _ = s.tokens.Run(ctx) })
	wg.Go(func() { _ = s.roleBindings.Run(ctx) })
	wg.Go(func() { _ = s.idps.Run(ctx) })
	wg.Go(func() { _ = s.enrolled.Run(ctx) })
	if s.floors != nil {
		wg.Go(func() { s.floors.run(ctx) })
	}
	wg.Wait()
	return nil
}

// initialize runs before watches so Prime cannot overwrite a concurrent
// watch update. Bootstrap is retried against the store, never inferred from
// an empty offline cache (which must not create replacement credentials).
// Keep priming until recovery completes, but never replay successful
// bootstrap steps: a later retry must preserve credential revocations.
func (s *Stack) initialize(ctx context.Context) error {
	if s.opts.RetryUnavailable != nil {
		timeout := s.opts.InitializationTimeout
		if timeout <= 0 {
			timeout = 5 * time.Second
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if s.opts.InitializationAdmission != nil {
		if err := s.opts.InitializationAdmission(ctx); err != nil {
			return err
		}
	}
	for _, prime := range []func(context.Context) error{s.users.Prime, s.tokens.Prime, s.roleBindings.Prime, s.idps.Prime, s.enrolled.Prime} {
		if err := prime(ctx); err != nil {
			return fmt.Errorf("stack: loading identity objects: %w", err)
		}
	}
	if !s.opts.DisableBootstrap && !s.usersBootstrapped {
		if _, err := s.users.Bootstrap(ctx, users.BootstrapOptions{Getenv: s.opts.Getenv, PasswordFile: s.cfg.Auth.Bootstrap.AdminPasswordFile, Out: s.opts.Out, Identity: s.cfg.Node.Name}); err != nil {
			return err
		}
		s.usersBootstrapped = true
	}
	if !s.opts.DisableBootstrap && !s.tokensBootstrapped {
		if _, err := s.tokens.Bootstrap(ctx, s.opts.Getenv); err != nil {
			return err
		}
		s.tokensBootstrapped = true
	}
	if s.registry.Load() != nil {
		// A configured clientSecretRef may also have been unavailable on
		// startup. Retry it without discarding config validation failures.
		return s.rebuildRegistry(ctx, false)
	}
	return nil
}

// Diagnoses lists configuration problems for GET /info/messages: ignored
// RoleBinding objects and identity providers that could not be built.
func (s *Stack) Diagnoses() []string {
	out := s.bindings.Diagnoses()
	s.regMu.Lock()
	out = append(out, s.regDiag...)
	s.regMu.Unlock()
	if !s.engine.Licensed() && len(s.bindings.Bindings()) > 0 {
		out = append(out, "role bindings: roles other than the built-in administrator need a license key; the bindings are configured but grant nothing")
	}
	if s.opts.OIDCAllowed != nil && !s.opts.OIDCAllowed() && len(s.configIDPs)+len(s.idps.List()) > 0 {
		out = append(out, "identity providers: OIDC single sign-on needs a license key; the providers are configured but disabled (local login still works)")
	}
	sort.Strings(out)
	return out
}

func (s *Stack) syncRoleBindings() {
	s.bindings.SetObjects(rbac.RoleBindingObjects(s.roleBindings.List()))
}

// rebuildRegistry builds the OIDC registry from the config entries and the
// IdentityProvider objects. Config entries win over objects with the same
// id; providers that fail to build are skipped and reported by Diagnoses.
// At startup (first build) a broken config entry is an error.
func (s *Stack) rebuildRegistry(ctx context.Context, deferUnavailable bool) error {
	s.regMu.Lock()
	defer s.regMu.Unlock()
	if s.opts.DisableProviderDiscovery {
		empty, err := oidc.NewRegistry()
		if err != nil {
			return err
		}
		s.registry.Store(empty)
		return nil
	}
	first := s.registry.Load() == nil || s.registryPending
	if s.opts.RetryUnavailable != nil {
		timeout := s.opts.InitializationTimeout
		if timeout <= 0 {
			timeout = 5 * time.Second
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	var pendingErr error
	var (
		providers []*oidc.Provider
		diag      []string
		seen      = map[string]bool{}
	)
	objs := s.idps.List()
	slices.SortFunc(objs, func(a, b *internalv1.IdentityProvider) int { return compareStrings(a.Name, b.Name) })
	type src struct {
		idp    *internalv1.IdentityProvider
		origin string
	}
	var all []src
	for _, idp := range s.configIDPs {
		all = append(all, src{idp, "auth.identityProviders"})
	}
	for _, idp := range objs {
		all = append(all, src{idp, "IdentityProvider/" + idp.Name})
	}
	for _, e := range all {
		if seen[e.idp.Name] {
			diag = append(diag, fmt.Sprintf("%s: id %q is already defined in the config file (ignored)", e.origin, e.idp.Name))
			continue
		}
		// Config entries own their IDs even while construction is deferred.
		// Never replace unavailable configured trust with a stored provider.
		seen[e.idp.Name] = true
		p, err := s.buildProvider(ctx, e.idp, e.origin == "auth.identityProviders")
		if err != nil {
			if first && e.origin == "auth.identityProviders" {
				if s.opts.RetryUnavailable == nil || !s.opts.RetryUnavailable(err) {
					return err
				}
				pendingErr = err
			}
			diag = append(diag, fmt.Sprintf("%s: %v (ignored)", e.origin, err))
			continue
		}
		providers = append(providers, p)
	}
	reg, err := oidc.NewRegistry(providers...)
	if err != nil {
		if first {
			return err
		}
		diag = append(diag, err.Error()+" (identity providers unchanged)")
		s.regDiag = diag
		return nil
	}
	if err := reg.CheckRedirects(s.opts.APIPrefix); err != nil {
		if first {
			return err
		}
		diag = append(diag, err.Error()+" (identity providers unchanged)")
		s.regDiag = diag
		return nil
	}
	s.registry.Store(reg)
	s.regDiag = diag
	s.registryPending = pendingErr != nil
	if pendingErr != nil && !deferUnavailable {
		// Run must keep retrying until configured providers can be built.
		return fmt.Errorf("stack: identity provider initialization: %w", pendingErr)
	}
	return nil
}

func (s *Stack) buildProvider(ctx context.Context, idp *internalv1.IdentityProvider, trustedConfig bool) (*oidc.Provider, error) {
	files := slices.Clone(s.cfg.Credentials.AllowedFiles)
	if trustedConfig && idp.Spec.ClientSecretRef != nil && idp.Spec.ClientSecretRef.File != "" {
		// This separate capability comes only from the host-owned config
		// entry. Stored objects do not inherit its access to the same path.
		path, err := filepath.Abs(idp.Spec.ClientSecretRef.File)
		if err != nil {
			return nil, fmt.Errorf("oidc provider %q: invalid configured credential path", idp.Name)
		}
		idp = idp.DeepCopy()
		idp.Spec.ClientSecretRef.File = path
		files = append(files, path)
	}
	options := credentials.Options{Files: files, Environment: s.cfg.Credentials.AllowedEnvironment, Namespace: s.opts.Namespace, FingerprintKey: s.opts.Keys.Current}
	if s.secrets != nil {
		options.Secret = func(ctx context.Context, _, name, key string) ([]byte, error) {
			value, err := s.secrets(ctx, name, key)
			return []byte(value), err
		}
	}
	grants, err := credentials.New(options)
	if err != nil {
		return nil, err
	}
	pc, err := oidc.FromIdentityProvider(ctx, idp, func(ctx context.Context, ref publicv1.CredentialReference) (string, error) {
		value, err := grants.Resolve(ctx, ref)
		return string(value.Bytes), err
	})
	if err != nil {
		return nil, err
	}
	if pc.Provisioning.AutoProvision == oidc.AutoProvisionNever {
		return nil, fmt.Errorf("oidc provider %q: autoProvision: never needs the v0.2 user store; use mapped-only", pc.ID)
	}
	p, err := oidc.NewProvider(pc, oidc.Options{
		Key: s.opts.Keys.Current, PreviousKey: s.opts.Keys.Previous,
		Sessions: s.enrolled, SignIn: s.signIn, SessionLifetime: s.sealed.Lifetime(), Cookie: s.cookie,
		Resolver:    oidc.BindingResolver{Bindings: s.bindings.Bindings},
		Permissions: s.perms, HTTPClient: s.opts.HTTPClient, Logger: s.log, Now: s.opts.Now,
	})
	if err != nil {
		return nil, err
	}
	if dr := p.Config().Provisioning.DefaultRole; dr != "" {
		s.bindings.AllowGrant(rbac.Grant{Role: dr, Scope: rbac.Scope{Kind: rbac.ScopeCluster}})
	}
	return p, nil
}

// registryVerifier routes bearer ID tokens to the current registry's
// providers by issuer.
type registryVerifier struct{ s *Stack }

func (v registryVerifier) provider(iss string) *oidc.Provider {
	reg := v.s.activeRegistry()
	if reg == nil {
		return nil
	}
	return reg.ByIssuer(iss)
}

func (v registryVerifier) AcceptsIssuer(_ context.Context, iss string) bool {
	return v.provider(iss) != nil
}

func (v registryVerifier) VerifyJWT(ctx context.Context, raw string) (auth.Principal, error) {
	iss, _ := auth.UnverifiedIssuer(raw)
	p := v.provider(iss)
	if p == nil {
		return auth.Principal{}, auth.Unauthenticated(auth.ErrUnknownIssuer)
	}
	return p.VerifyJWT(ctx, raw)
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
