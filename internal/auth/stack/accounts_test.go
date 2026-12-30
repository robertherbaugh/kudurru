package stack

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"github.com/coreos/go-oidc/v3/oidc/oidctest"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	internalv1 "github.com/robertherbaugh/kudurru/api/internalkinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/auth"
	"github.com/robertherbaugh/kudurru/internal/auth/authtest"
	"github.com/robertherbaugh/kudurru/internal/auth/keys"
	"github.com/robertherbaugh/kudurru/internal/auth/users"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/store/kube"
)

// testOP is the smallest OpenID provider that a real code flow needs: it
// signs in the subject of the moment without asking.
type testOP struct {
	srv   *httptest.Server
	key   *rsa.PrivateKey
	sub   atomic.Value
	email atomic.Value
	nonce atomic.Value
	// stranger signs tokens of a person that no role binding names.
	stranger atomic.Bool
}

func newTestOP(t *testing.T) *testOP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	op := &testOP{key: key}
	op.sub.Store("sub-robin")
	op.email.Store("robin@example.com")
	disc := &oidctest.Server{PublicKeys: []oidctest.PublicKey{{PublicKey: key.Public(), KeyID: "k", Algorithm: gooidc.RS256}}}
	mux := http.NewServeMux()
	mux.Handle("/", disc)
	mux.HandleFunc("GET /auth", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		op.nonce.Store(q.Get("nonce"))
		http.Redirect(w, r, q.Get("redirect_uri")+"?code=c&state="+url.QueryEscape(q.Get("state")), http.StatusFound) //nolint:gosec // G710: a test provider, it returns to its test client
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "a", "token_type": "Bearer", "id_token": op.idToken()})
	})
	op.srv = httptest.NewServer(mux)
	disc.SetIssuer(op.srv.URL)
	t.Cleanup(op.srv.Close)
	return op
}

func (op *testOP) idToken() string { return op.idTokenAt(time.Now()) }

func (op *testOP) idTokenAt(now time.Time) string {
	nonce, _ := op.nonce.Load().(string)
	name, groups := "robin", []string{"staff"}
	if op.stranger.Load() {
		name, groups = "stranger", nil
	}
	raw, _ := json.Marshal(map[string]any{"iss": op.srv.URL, "sub": op.sub.Load(), "aud": "kudurru", "iat": now.Unix(), "exp": now.Add(10 * time.Minute).Unix(),
		"nonce": nonce, "email": op.email.Load(), "email_verified": true, "name": "Robin", "preferred_username": name, "groups": groups})
	return oidctest.SignIDToken(op.key, "k", gooidc.RS256, string(raw))
}

// noRedirect keeps every hop of the flow visible.
var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// oidcLogin runs the code flow against e and returns the callback's answer.
func (e *env) oidcLogin() resp {
	e.t.Helper()
	start, err := noRedirect.Get(e.srv.URL + "/api/v1/auth/oidc/corp/start")
	if err != nil {
		e.t.Fatal(err)
	}
	_ = start.Body.Close()
	at, err := noRedirect.Get(start.Header.Get("Location"))
	if err != nil {
		e.t.Fatal(err)
	}
	_ = at.Body.Close()
	back, err := url.Parse(at.Header.Get("Location"))
	if err != nil || back.Path == "" {
		e.t.Fatalf("provider answer %d %v", at.StatusCode, err)
	}
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+back.RequestURI(), nil)
	req.Header.Set("Accept", "application/json")
	for _, c := range start.Cookies() {
		req.AddCookie(c)
	}
	res, err := noRedirect.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	out := resp{code: res.StatusCode}
	_ = json.NewDecoder(res.Body).Decode(&out.body)
	for _, c := range res.Cookies() {
		if strings.HasSuffix(c.Name, "kudurru_session") {
			out.cookie = c
		}
	}
	return out
}

func (e *env) mustOIDC() *http.Cookie {
	e.t.Helper()
	r := e.oidcLogin()
	if r.code != http.StatusFound || r.cookie == nil {
		e.t.Fatalf("OIDC sign-in: %d %v", r.code, r.body)
	}
	return r.cookie
}

func (e *env) me(c *http.Cookie) resp {
	return e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(c))
}
func (e *env) csrf(c *http.Cookie) string {
	v, _ := e.me(c).body["csrf"].(string)
	return v
}

func (e *env) items(path string, c *http.Cookie) []map[string]any {
	e.t.Helper()
	r := e.do(http.MethodGet, "/api/v1"+path, nil, withCookie(c))
	if r.code != http.StatusOK {
		e.t.Fatalf("GET %s: %d %s", path, r.code, r.raw)
	}
	var out []map[string]any
	for _, i := range r.body["items"].([]any) {
		out = append(out, i.(map[string]any))
	}
	return out
}

// accountEnv is two replicas over one store, as two pods over one apiserver.
// Each replica has its own driver on Kubernetes; the others share one.
func accountEnv(t *testing.T, stores ...store.Store) (*testOP, *env, *env) {
	t.Helper()
	op := newTestOP(t)
	secret := filepath.Join(t.TempDir(), "client-secret")
	if err := os.WriteFile(secret, []byte("s3cret"), 0o600); err != nil {
		t.Fatal(err)
	}
	yaml := `
auth:
  session: { secure: never }
  identityProviders:
  - { id: corp, issuer: "` + op.srv.URL + `", clientID: kudurru, clientSecretFile: "` + secret + `", redirectURL: "https://dns.example/api/v1/auth/oidc/corp/callback" }
rbac:
  bindings:
  - { role: viewer, scope: { kind: cluster }, subjects: [{ kind: User, name: "corp:robin@example.com" }, { kind: User, name: "corp:robin" }, { kind: Group, name: "corp:staff" }] }
`
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	shared := func(o *Options) { o.Keys = keys.Keys{Current: key} }
	return op, newEnv(t, stores[0], yaml, shared), newEnv(t, stores[len(stores)-1], yaml, shared)
}

// replicas runs fn on each driver, and with KUBEBUILDER_ASSETS also on two
// Kubernetes drivers with their own watches over one real apiserver.
func replicas(t *testing.T, fn func(t *testing.T, stores ...store.Store)) {
	t.Helper()
	authtest.Drivers(t, func(t *testing.T, st store.Store) { fn(t, st) })
	t.Run("kube", func(t *testing.T) {
		assets := os.Getenv("KUBEBUILDER_ASSETS")
		if assets == "" {
			t.Skip("KUBEBUILDER_ASSETS is not set")
		}
		control := &envtest.Environment{BinaryAssetsDirectory: assets, CRDDirectoryPaths: []string{"../../../deploy/kustomize/crd/bases"}, ErrorIfCRDPathMissing: true}
		control.ControlPlane.GetAPIServer().Configure().Set("advertise-address", "127.0.0.1").Set("endpoint-reconciler-type", "none")
		cfg, err := control.Start()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := control.Stop(); err != nil {
				t.Error(err)
			}
		})
		scheme, err := internalv1.NewScheme()
		if err != nil {
			t.Fatal(err)
		}
		if err := corev1.AddToScheme(scheme); err != nil {
			t.Fatal(err)
		}
		admin, err := client.New(cfg, client.Options{Scheme: scheme})
		if err != nil {
			t.Fatal(err)
		}
		if err := admin.Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kudurru"}}); err != nil {
			t.Fatal(err)
		}
		var stores []store.Store
		for _, name := range []string{"pod-a", "pod-b"} {
			st, err := kube.New(cfg, kube.Options{Namespace: "kudurru", Identity: name, Scheme: scheme, InternalKinds: InternalKinds(), Logger: slog.New(slog.DiscardHandler)})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			stores = append(stores, st)
		}
		fn(t, stores...)
	})
}

func TestSessionsAreListedAndRevokedAcrossReplicas(t *testing.T) {
	replicas(t, func(t *testing.T, stores ...store.Store) {
		_, a, b := accountEnv(t, stores...)
		laptop, laptopCSRF := a.login("admin", "admin-password-1")
		// The other replica has not seen the new session yet; it must not
		// refuse it.
		if r := b.me(laptop); r.code != http.StatusOK {
			t.Fatalf("the other replica refused a new session: %d %s", r.code, r.raw)
		}
		phone, _ := b.login("admin", "admin-password-1")
		var rows []map[string]any
		eventually(t, "both sessions in the list of each replica", func() bool {
			rows = a.items("/auth/sessions", laptop)
			return len(rows) == 2 && len(b.items("/auth/sessions", laptop)) == 2
		})
		target := ""
		for _, r := range rows {
			if r["current"] == false {
				target, _ = r["id"].(string)
			}
		}
		if target == "" || rows[0]["current"] == rows[1]["current"] {
			t.Fatalf("not exactly one current session: %v", rows)
		}

		del := func(e *env, c *http.Cookie, csrf, id string) resp {
			return e.do(http.MethodDelete, "/api/v1/auth/sessions/"+id, nil, withCookie(c), withHeader(auth.CSRFHeader, csrf))
		}
		if r := del(a, laptop, "", target); r.code != http.StatusForbidden || r.errKey() != "csrf" {
			t.Fatalf("revocation without CSRF: %d %s", r.code, r.raw)
		}
		// A different account can neither see nor end it.
		if _, err := a.s.Users().Create(a.ctx, users.CreateOptions{Name: "alice", Password: "alice-password"}); err != nil {
			t.Fatal(err)
		}
		alice, aliceCSRF := a.login("alice", "alice-password")
		if n := len(a.items("/auth/sessions", alice)); n != 1 {
			t.Fatalf("alice sees %d sessions", n)
		}
		if r := del(a, alice, aliceCSRF, target); r.code != http.StatusNotFound {
			t.Fatalf("alice ended a session of admin: %d", r.code)
		}

		if r := del(a, laptop, laptopCSRF, target); r.code != http.StatusNoContent {
			t.Fatalf("revoke: %d %s", r.code, r.raw)
		}
		if r := a.me(phone); r.code != http.StatusUnauthorized {
			t.Fatalf("revoked session on the same replica: %d", r.code)
		}
		eventually(t, "the other replica to refuse the revoked session", func() bool { return b.me(phone).code == http.StatusUnauthorized })
		if r := a.me(laptop); r.code != http.StatusOK {
			t.Fatalf("the session that revoked: %d", r.code)
		}

		// Sign-out ends the session, not only the cookie of this browser.
		if r := a.do(http.MethodPost, "/api/v1/auth/logout", nil, withCookie(laptop), withHeader(auth.CSRFHeader, laptopCSRF)); r.code != http.StatusNoContent {
			t.Fatalf("logout: %d %s", r.code, r.raw)
		}
		if r := a.me(laptop); r.code != http.StatusUnauthorized {
			t.Fatalf("a copy of the cookie works after the sign-out: %d", r.code)
		}
	})
}

func TestPasswordChangeLeavesOneSession(t *testing.T) {
	e := newEnv(t, authtest.Memory(t), testConfig)
	old, csrf := e.login("admin", "admin-password-1")
	e.login("admin", "admin-password-1")
	r := e.do(http.MethodPost, "/api/v1/auth/password", PasswordRequest{CurrentPassword: "admin-password-1", NewPassword: "admin-password-2"}, withCookie(old), withHeader(auth.CSRFHeader, csrf))
	if r.code != http.StatusOK || r.cookie == nil {
		t.Fatalf("password: %d %s", r.code, r.raw)
	}
	if rows := e.items("/auth/sessions", r.cookie); len(rows) != 1 || rows[0]["current"] != true {
		t.Fatalf("sessions after the change: %v", rows)
	}
	if got := e.me(old); got.code != http.StatusUnauthorized {
		t.Fatalf("old session: %d", got.code)
	}
}

func TestExternalAccountsAreStoredAndStopped(t *testing.T) {
	replicas(t, func(t *testing.T, stores ...store.Store) {
		op, a, b := accountEnv(t, stores...)
		robin := a.mustOIDC()
		if r := b.me(robin); r.code != http.StatusOK {
			t.Fatalf("OIDC session on the other replica: %d %s", r.code, r.raw)
		}
		tok := a.do(http.MethodPost, "/api/v1/auth/tokens", CreateTokenRequest{Description: "ci"}, withCookie(robin), withHeader(auth.CSRFHeader, a.csrf(robin)))
		token, _ := tok.body["token"].(string)
		if tok.code != http.StatusCreated {
			t.Fatalf("token: %d %s", tok.code, tok.raw)
		}
		bearerID := op.idToken()
		all := func(e *env) map[string]int {
			return map[string]int{"cookie": e.me(robin).code,
				"token":    e.do(http.MethodGet, "/api/v1/auth/me", nil, bearer(token)).code,
				"id token": e.do(http.MethodGet, "/api/v1/auth/me", nil, bearer(bearerID)).code}
		}
		same := func(m map[string]int, want int) bool {
			for _, c := range m {
				if c != want {
					return false
				}
			}
			return true
		}
		eventually(t, "every credential to work on both replicas", func() bool { return same(all(a), 200) && same(all(b), 200) })

		// A viewer cannot administer accounts; nobody can anonymously.
		if r := a.do(http.MethodGet, "/api/v1/iam/external-users", nil); r.code != http.StatusUnauthorized {
			t.Fatalf("anonymous list: %d", r.code)
		}
		admin, csrf := a.login("admin", "admin-password-1")
		rows := a.items("/iam/external-users", admin)
		if len(rows) != 1 {
			t.Fatalf("accounts: %v", rows)
		}
		row := rows[0]
		if row["provider"] != "corp" || row["subject"] != "sub-robin" || row["email"] != "robin@example.com" || row["disabled"] != false || row["origin"] != "config" || row["displayName"] != "Robin" {
			t.Fatalf("account: %v", row)
		}
		name, _ := row["name"].(string)
		act := func(e *env, c *http.Cookie, csrf, action string, row map[string]any) resp {
			return e.do(http.MethodPost, "/api/v1/iam/external-users/"+name+"/"+action, map[string]any{"uid": row["uid"], "revision": row["revision"]}, withCookie(c), withHeader(auth.CSRFHeader, csrf))
		}
		get := func() map[string]any {
			return a.do(http.MethodGet, "/api/v1/iam/external-users/"+name, nil, withCookie(admin)).body
		}
		if r := act(a, robin, a.csrf(robin), "disable", row); r.code != http.StatusForbidden {
			t.Fatalf("a viewer disabled an account: %d", r.code)
		}
		stale := map[string]any{"uid": row["uid"], "revision": strings.Repeat("0", 64)}
		if r := act(a, admin, csrf, "disable", stale); r.code != http.StatusConflict {
			t.Fatalf("stale review: %d %s", r.code, r.raw)
		}

		if r := act(a, admin, csrf, "disable", row); r.code != http.StatusNoContent {
			t.Fatalf("disable: %d %s", r.code, r.raw)
		}
		if got := all(a); !same(got, 401) {
			t.Fatalf("credentials of a disabled account: %v", got)
		}
		eventually(t, "the other replica to refuse the disabled account", func() bool { return same(all(b), 401) })
		for _, e := range []*env{a, b} {
			if r := e.oidcLogin(); r.code != http.StatusForbidden || r.cookie != nil || r.body["error"] != "account_disabled" {
				t.Fatalf("sign-in to a disabled account: %d %v", r.code, r.body)
			}
		}
		// The provider still knows the person and issues new ID tokens.
		if r := a.do(http.MethodGet, "/api/v1/auth/me", nil, bearer(op.idTokenAt(time.Now().Add(5*time.Second)))); r.code != http.StatusUnauthorized {
			t.Fatalf("a new ID token of a disabled account: %d", r.code)
		}
		// The same review cannot be used twice.
		if r := act(a, admin, csrf, "enable", row); r.code != http.StatusConflict {
			t.Fatalf("second use of a review: %d", r.code)
		}

		// Enable lets the person sign in, but brings nothing back.
		if r := act(a, admin, csrf, "enable", get()); r.code != http.StatusNoContent {
			t.Fatalf("enable: %d %s", r.code, r.raw)
		}
		if got := all(a); !same(got, 401) {
			t.Fatalf("enable restored a credential: %v", got)
		}
		robin = a.mustOIDC()
		if r := a.me(robin); r.code != http.StatusOK {
			t.Fatalf("sign-in after enable: %d %s", r.code, r.raw)
		}
		if after := get(); after["uid"] != row["uid"] || after["disabled"] != false {
			t.Fatalf("account after enable: %v", after)
		}

		// Log out everywhere ends the session; the account stays active.
		if r := act(a, admin, csrf, "logout", get()); r.code != http.StatusNoContent {
			t.Fatalf("logout: %d %s", r.code, r.raw)
		}
		if r := a.me(robin); r.code != http.StatusUnauthorized {
			t.Fatalf("session after log out everywhere: %d", r.code)
		}
		if r := a.me(a.mustOIDC()); r.code != http.StatusOK {
			t.Fatalf("sign-in after log out everywhere: %d", r.code)
		}
		if r := a.me(admin); r.code != http.StatusOK {
			t.Fatalf("the administrator was signed out: %d", r.code)
		}
	})
}

// A person who never uses the browser is stored at the first request, so an
// administrator can stop them too.
func TestBearerOnlyUserGetsAnAccount(t *testing.T) {
	op, a, _ := accountEnv(t, authtest.Memory(t))
	raw := op.idToken()
	if r := a.do(http.MethodGet, "/api/v1/auth/me", nil, bearer(raw)); r.code != http.StatusOK {
		t.Fatalf("bearer: %d %s", r.code, r.raw)
	}
	admin, csrf := a.login("admin", "admin-password-1")
	rows := a.items("/iam/external-users", admin)
	if len(rows) != 1 || rows[0]["subject"] != "sub-robin" {
		t.Fatalf("accounts: %v", rows)
	}
	name, _ := rows[0]["name"].(string)
	if r := a.do(http.MethodPost, "/api/v1/iam/external-users/"+name+"/disable", map[string]any{"uid": rows[0]["uid"], "revision": rows[0]["revision"]}, withCookie(admin), withHeader(auth.CSRFHeader, csrf)); r.code != http.StatusNoContent {
		t.Fatalf("disable: %d %s", r.code, r.raw)
	}
	if r := a.do(http.MethodGet, "/api/v1/auth/me", nil, bearer(raw)); r.code != http.StatusUnauthorized {
		t.Fatalf("bearer of a disabled account: %d", r.code)
	}
}

// Whoever can get a token of the provider must not fill the store: a person
// without a grant passes without an account, as the browser sign-in does.
func TestBearerWithoutAGrantLeavesNoAccount(t *testing.T) {
	op, a, _ := accountEnv(t, authtest.Memory(t))
	op.stranger.Store(true)
	op.sub.Store("sub-stranger")
	op.email.Store("stranger@example.com")
	if r := a.do(http.MethodGet, "/api/v1/auth/me", nil, bearer(op.idToken())); r.code != http.StatusOK {
		t.Fatalf("bearer: %d %s", r.code, r.raw)
	}
	if r := a.oidcLogin(); r.cookie != nil {
		t.Fatalf("the browser sign-in of a person without a grant: %d", r.code)
	}
	admin, _ := a.login("admin", "admin-password-1")
	if rows := a.items("/iam/external-users", admin); len(rows) != 0 {
		t.Fatalf("accounts: %v, want none", rows)
	}
}

func TestExternalAccountPagesAndTargets(t *testing.T) {
	op, a, _ := accountEnv(t, authtest.Memory(t))
	for _, sub := range []string{"one", "two", "three"} {
		op.sub.Store(sub)
		a.mustOIDC()
	}
	admin, csrf := a.login("admin", "admin-password-1")
	seen, cursor := map[string]bool{}, ""
	for range 3 {
		r := a.do(http.MethodGet, "/api/v1/iam/external-users?limit=2&continue="+cursor, nil, withCookie(admin))
		for _, i := range r.body["items"].([]any) {
			seen[i.(map[string]any)["subject"].(string)] = true
		}
		if cursor, _ = r.body["continue"].(string); cursor == "" {
			break
		}
	}
	if len(seen) != 3 || cursor != "" {
		t.Fatalf("pages gave %v, cursor %q", seen, cursor)
	}
	for _, q := range []string{"limit=0", "limit=101", "limit=x", "continue=x", "other=1", "limit=1&limit=2"} {
		if r := a.do(http.MethodGet, "/api/v1/iam/external-users?"+q, nil, withCookie(admin)); r.code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, r.code)
		}
	}
	none := strings.Repeat("a", 64)
	if r := a.do(http.MethodGet, "/api/v1/iam/external-users/"+none, nil, withCookie(admin)); r.code != http.StatusNotFound {
		t.Errorf("unknown account: %d", r.code)
	}
	for body, want := range map[string]int{none: http.StatusNotFound, "short": http.StatusBadRequest} {
		r := a.do(http.MethodPost, "/api/v1/iam/external-users/"+none+"/logout", map[string]any{"uid": none[:32], "revision": body}, withCookie(admin), withHeader(auth.CSRFHeader, csrf))
		if r.code != want {
			t.Errorf("revision %q: %d, want %d", body, r.code, want)
		}
	}
}

// failingStore refuses the reads and writes of one kind on demand.
type failingStore struct {
	store.Store
	kind store.Kind
	down atomic.Bool
}

var errDown = errors.New("apiserver down")

func (s *failingStore) Get(ctx context.Context, k store.Key, into store.Object) error {
	if s.down.Load() && k.Kind == s.kind {
		return errDown
	}
	return s.Store.Get(ctx, k, into)
}

func (s *failingStore) Apply(ctx context.Context, o store.Object, opts store.ApplyOptions) (store.Object, error) {
	if s.down.Load() && store.KeyOf(o).Kind == s.kind {
		return nil, errDown
	}
	return s.Store.Apply(ctx, o, opts)
}

func (s *failingStore) Watch(ctx context.Context, k store.Kind, o store.WatchOptions) (store.Watcher, error) {
	if k == s.kind {
		return nil, errDown // the cache of this replica never learns of others
	}
	return s.Store.Watch(ctx, k, o)
}

func TestStoreOutageNeitherAdmitsNorSignsOut(t *testing.T) {
	st := authtest.Memory(t)
	key := make([]byte, 32)
	shared := func(o *Options) { o.Keys = keys.Keys{Current: key} }
	a := newEnv(t, st, testConfig, shared)
	bad := &failingStore{Store: st, kind: internalv1.KindSession}
	b := newEnv(t, bad, testConfig, shared)
	cookie, _ := a.login("admin", "admin-password-1")
	bad.down.Store(true)
	r := b.me(cookie)
	if r.code != http.StatusServiceUnavailable || r.cookie != nil || r.header.Get("Retry-After") == "" {
		t.Fatalf("unknown session during an outage: %d %v %s", r.code, r.cookie, r.raw)
	}
	if r := b.do(http.MethodPost, "/api/v1/auth/login", LoginRequest{Username: "admin", Password: "admin-password-1"}); r.code != http.StatusServiceUnavailable || r.cookie != nil {
		t.Fatalf("sign-in without a record: %d %v", r.code, r.cookie)
	}
	bad.down.Store(false)
	if r := b.me(cookie); r.code != http.StatusOK {
		t.Fatalf("after the outage: %d", r.code)
	}
}

// A cookie of a release without records proves nothing that can be revoked.
func TestCookieWithoutARecordIsRefused(t *testing.T) {
	e := newEnv(t, authtest.Memory(t), testConfig)
	admin, _ := e.s.Users().Get("admin")
	value, err := e.s.sealed.Issue(e.ctx, e.s.sealed.NewSession(users.Principal(admin), nil, users.Provider))
	if err != nil {
		t.Fatal(err)
	}
	r := e.me(&http.Cookie{Name: "kudurru_session", Value: value}) //nolint:gosec // G124: a request cookie in a test
	if r.code != http.StatusUnauthorized || r.cookie == nil || r.cookie.MaxAge >= 0 {
		t.Fatalf("cookie without a record: %d %+v", r.code, r.cookie)
	}
}
