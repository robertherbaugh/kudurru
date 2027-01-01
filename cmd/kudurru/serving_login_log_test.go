package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	internalv1 "github.com/robertherbaugh/kudurru/api/internalkinds/v1alpha1"
	publicv1 "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/auth/session"
	"github.com/robertherbaugh/kudurru/internal/auth/users"
	"github.com/robertherbaugh/kudurru/internal/servingauth"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/store/sqlite"
)

const (
	loginLogFailed   = "WARN local login failed"
	loginLogRefused  = "WARN local login refused by the login limit"
	loginLogDisabled = "WARN local login to a disabled account"
	loginLogPolicy   = "WARN local login refused by the admins-only setting"
	loginLogSuccess  = "INFO local login"
)

// loginLogLine is how takeLoginLog renders one sign-in line.
func loginLogLine(kind, username, client string, known bool) string {
	return fmt.Sprintf("%s username=%s client=%s known=%t", kind, username, client, known)
}

// takeLoginLog returns the sign-in lines of a JSON log and fails for a line
// with other keys.
func takeLoginLog(t *testing.T, raw string) []string {
	t.Helper()
	var out []string
	for line := range strings.Lines(raw) {
		var entry map[string]any
		if json.Unmarshal([]byte(line), &entry) != nil {
			continue
		}
		msg, _ := entry["msg"].(string)
		if !strings.HasPrefix(msg, "local login") {
			continue
		}
		out = append(out, fmt.Sprintf("%v %s username=%v client=%v known=%v", entry["level"], msg, entry["username"], entry["client"], entry["known"]))
		if len(entry) != 6 { // time, level, msg and the three keys
			t.Errorf("sign-in line with other keys: %s", line)
		}
	}
	return out
}

func expectLoginLog(t *testing.T, raw string, want ...string) {
	t.Helper()
	if got := takeLoginLog(t, raw); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("sign-in lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

type loginLogFixture struct {
	*servingHTTPFixture
	log    lockedBuffer
	server http.Handler
}

func newLoginLogFixture(t *testing.T) *loginLogFixture {
	t.Helper()
	f := &loginLogFixture{servingHTTPFixture: newServingHTTPFixture(t, false)}
	h, err := newServingHTTP(servingHTTPOptions{Runtime: f.s, Hasher: users.NewHasher(1), Cookie: session.CookieConfig{Secure: session.SecureNever},
		Logger: slog.New(slog.NewJSONHandler(&f.log, nil))})
	if err != nil {
		t.Fatal(err)
	}
	f.h, f.server = h, h.Middleware(h.Handler())
	return f
}

// signIn sends one sign-in and returns the error of its answer and its log output.
func (f *loginLogFixture) signIn(t *testing.T, remote string, req api.LoginRequest, want int) (string, string) {
	t.Helper()
	current, err := f.s.opts.Store.ReadGeneration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	awaitServingHTTPView(t, f.s, func(v *servingauth.View) bool { return v.Base().Same(current.Generation()) })
	body, err := json.Marshal(req) //nolint:gosec // G117: disposable fixture password
	if err != nil {
		t.Fatal(err)
	}
	before := len(f.log.String())
	r := httptest.NewRequest(http.MethodPost, "http://kudurru.test"+api.BasePath+"/auth/login", bytes.NewReader(body))
	r.RemoteAddr = remote
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.server.ServeHTTP(w, r)
	expectServingHTTPStatus(t, w, want)
	var answer struct{ Error json.RawMessage }
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	return string(answer.Error), f.log.String()[before:]
}

// TestServingHTTPLoginLog: on the SQLite route each answered sign-in writes one
// line, with the message and the keys of the Kubernetes route (#349).
func TestServingHTTPLoginLog(t *testing.T) {
	f := newLoginLogFixture(t)
	const wrong, code = "wrong-secret-password", "918273"
	known, line := f.signIn(t, "[2001:db8::21]:1234", api.LoginRequest{Username: " Root-Command ", Password: wrong}, http.StatusUnauthorized)
	expectLoginLog(t, line, loginLogLine(loginLogFailed, "root-command", "2001:db8::21", true)) // not the /64 of the limit
	unknown, line := f.signIn(t, "192.0.2.1:1", api.LoginRequest{Username: "nobody", Password: wrong}, http.StatusUnauthorized)
	expectLoginLog(t, line, loginLogLine(loginLogFailed, "nobody", "192.0.2.1", false))
	if known != unknown {
		t.Errorf("the answer tells if the account exists:\n%s\n%s", known, unknown)
	}
	_, line = f.signIn(t, "192.0.2.1:1", api.LoginRequest{Username: "root-command", Password: "initial-password"}, http.StatusOK)
	expectLoginLog(t, line, loginLogLine(loginLogSuccess, "root-command", "192.0.2.1", true))

	// An authenticator code: wrong, then too soon after the first one.
	frozen := time.Now()
	restore := f.clock.Set(func() time.Time { return frozen })
	_, line = f.signIn(t, "192.0.2.2:1", api.LoginRequest{Username: "root-command", Password: "initial-password", TOTPCode: code}, http.StatusUnauthorized)
	expectLoginLog(t, line, loginLogLine(loginLogFailed, "root-command", "192.0.2.2", true))
	_, line = f.signIn(t, "192.0.2.2:1", api.LoginRequest{Username: "root-command", Password: "initial-password", TOTPCode: code}, http.StatusTooManyRequests)
	expectLoginLog(t, line, loginLogLine(loginLogRefused, "root-command", "192.0.2.2", true))
	f.clock.Set(restore)

	all := f.log.String()
	for _, secret := range []string{wrong, "initial-password", code} {
		if strings.Contains(all, secret) {
			t.Errorf("the log contains %q", secret)
		}
	}
}

// adminsOnlyWithBob sets auth.localLogin to admins-only and adds the account bob,
// who is no administrator, with password.
func adminsOnlyWithBob(ctx context.Context, tx *sqlite.CommandTx, password string) error {
	hash, err := users.NewHasher(1).Hash(ctx, password)
	if err != nil {
		return err
	}
	bob := &internalv1.LocalUser{ObjectMeta: metav1.ObjectMeta{Name: "bob", CreationTimestamp: metav1.NewTime(time.Now().Add(-time.Minute))}, Spec: internalv1.LocalUserSpec{PasswordHash: hash}}
	if _, err := tx.Apply(ctx, bob, store.ApplyOptions{Manager: store.ManagerSystem}); err != nil {
		return err
	}
	var settings publicv1.Kudurru
	if err := tx.Get(ctx, store.Key{Kind: "Kudurru", Name: "default"}, &settings); err != nil {
		return err
	}
	if settings.Spec.Settings == nil {
		settings.Spec.Settings = map[string]apiextensionsv1.JSON{}
	}
	settings.Spec.Settings["auth"] = apiextensionsv1.JSON{Raw: []byte(`{"localLogin":"admins-only"}`)}
	_, err = tx.Apply(ctx, &settings, store.ApplyOptions{Manager: store.ManagerSystem})
	return err
}

func TestServingHTTPLoginLogAdminsOnly(t *testing.T) {
	f := newLoginLogFixture(t)
	if err := f.s.opts.Store.Command(t.Context(), f.s.opts.Store.Authority().Term, func(ctx context.Context, tx *sqlite.CommandTx) error {
		return adminsOnlyWithBob(ctx, tx, "bob-password-1")
	}); err != nil {
		t.Fatal(err)
	}
	// More attempts than the limit of an address: the refusal counts no failure.
	for range 6 {
		_, line := f.signIn(t, "192.0.2.5:1", api.LoginRequest{Username: "bob", Password: "bob-password-1"}, http.StatusForbidden)
		expectLoginLog(t, line, loginLogLine(loginLogPolicy, "bob", "192.0.2.5", true))
	}
	_, line := f.signIn(t, "192.0.2.5:1", api.LoginRequest{Username: "bob", Password: "wrong"}, http.StatusUnauthorized)
	expectLoginLog(t, line, loginLogLine(loginLogFailed, "bob", "192.0.2.5", true))
}

func TestServingHTTPLoginLogDisabledAccount(t *testing.T) {
	f := newLoginLogFixture(t)
	if err := f.s.opts.Store.Command(t.Context(), f.s.opts.Store.Authority().Term, func(ctx context.Context, tx *sqlite.CommandTx) error {
		var u internalv1.LocalUser
		if err := tx.Get(ctx, store.Key{Kind: "LocalUser", Name: "root-command"}, &u); err != nil {
			return err
		}
		u.Spec.Disabled = true
		_, err := tx.Apply(ctx, &u, store.ApplyOptions{Manager: store.ManagerSystem})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	right, line := f.signIn(t, "192.0.2.3:1", api.LoginRequest{Username: "root-command", Password: "initial-password"}, http.StatusUnauthorized)
	expectLoginLog(t, line, loginLogLine(loginLogDisabled, "root-command", "192.0.2.3", true))
	wrong, line := f.signIn(t, "192.0.2.3:1", api.LoginRequest{Username: "root-command", Password: "wrong"}, http.StatusUnauthorized)
	expectLoginLog(t, line, loginLogLine(loginLogFailed, "root-command", "192.0.2.3", true))
	if right != wrong {
		t.Errorf("the answer tells that the password of a disabled account is right:\n%s\n%s", right, wrong)
	}
}

// TestServingHTTPLoginLogLockouts covers both places that refuse a sign-in: the
// counters of this process, and the shared counters in the command.
func TestServingHTTPLoginLogLockouts(t *testing.T) {
	for _, tc := range []struct {
		name     string
		failures int
		attempt  func(i int) (remote, username string)
	}{
		{"address", 5, func(i int) (string, string) { return "192.0.2.4:1", fmt.Sprintf("guess-%d", i) }},
		{"username", 10, func(i int) (string, string) { return fmt.Sprintf("203.0.113.%d:1", i+1), "root-command" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLoginLogFixture(t)
			for i := range tc.failures {
				remote, username := tc.attempt(i)
				_, line := f.signIn(t, remote, api.LoginRequest{Username: username, Password: "wrong"}, http.StatusUnauthorized)
				expectLoginLog(t, line, loginLogLine(loginLogFailed, username, strings.TrimSuffix(remote, ":1"), username == "root-command"))
			}
			remote, _ := tc.attempt(tc.failures)
			want := loginLogLine(loginLogRefused, "root-command", strings.TrimSuffix(remote, ":1"), true)
			refused := func() {
				t.Helper()
				_, line := f.signIn(t, remote, api.LoginRequest{Username: "root-command", Password: "initial-password"}, http.StatusTooManyRequests)
				expectLoginLog(t, line, want)
			}
			refused() // the counters of this process
			f.h.ipLimit = users.NewLimiter(users.DefaultIPLimit, f.s.opts.Now)
			f.h.userLimit = users.NewLimiter(users.DefaultUserLimit, f.s.opts.Now)
			refused() // the shared counters
		})
	}
}

// TestRootMemberLoginLog: a sign-in through a follower writes one line in
// total: on the follower, or on the primary for an admins-only refusal.
func TestRootMemberLoginLog(t *testing.T) {
	const password = "follower-login-log-password-1" // #nosec G101 -- disposable fixture credential
	// Every line of the process that does not go to the follower's logger,
	// thus also one that the primary writes, lands in rest.
	var log, rest lockedBuffer
	original := slog.Default()
	t.Cleanup(func() { slog.SetDefault(original) })
	slog.SetDefault(slog.New(slog.NewJSONHandler(&rest, nil)))

	f := newMemberForwardHTTPFixture(t, false, func(f *memberForwardHTTPFixture) {
		f.scheduledPull, f.pullInterval = true, 20*time.Millisecond
		f.loginLogger = slog.New(slog.NewJSONHandler(&log, nil))
	})
	primary, follower := f.primary.s.opts.Store, f.follower.opts.Store
	hash, err := users.NewHasher(1).Hash(t.Context(), password)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := primary.WriterToken()
	if err != nil {
		t.Fatal(err)
	}
	command := func(fn func(context.Context, *sqlite.CommandTx) error) {
		t.Helper()
		if err := primary.Command(sqlite.WithWriterToken(t.Context(), writer), writer.Term(), fn); err != nil {
			t.Fatal(err)
		}
	}
	command(func(ctx context.Context, tx *sqlite.CommandTx) error {
		var user internalv1.LocalUser
		if err := tx.Get(ctx, store.Key{Kind: "LocalUser", Name: "root-command"}, &user); err != nil {
			return err
		}
		user.Spec.PasswordHash = hash
		_, err := tx.Apply(ctx, &user, store.ApplyOptions{Manager: store.ManagerSystem})
		return err
	})
	f.primary.s.publisher.Wake()
	signIn := func(username, secret string, want int) string {
		t.Helper()
		if !kudurrutestEventually(20*time.Second, func() bool {
			return installedRevision(follower) == installedRevision(primary) &&
				f.follower.publisher.Status().ProtectedReady && f.follower.publisher.Status().Served.Base.Same(follower.Authority().Installed)
		}) {
			t.Fatal("the follower did not install the primary's state")
		}
		body, err := json.Marshal(api.LoginRequest{Username: username, Password: secret}) //nolint:gosec // G117: disposable fixture password
		if err != nil {
			t.Fatal(err)
		}
		before := len(log.String())
		response, err := f.live.Client().Post(f.live.URL+api.BasePath+"/auth/login", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if response.StatusCode != want {
			t.Fatalf("sign-in through the follower: %d, want %d", response.StatusCode, want)
		}
		return log.String()[before:]
	}
	expectLoginLog(t, signIn("root-command", password, http.StatusOK), loginLogLine(loginLogSuccess, "root-command", "127.0.0.1", true))
	command(func(ctx context.Context, tx *sqlite.CommandTx) error { return adminsOnlyWithBob(ctx, tx, password) })
	// The follower does not learn why the primary refused, so the primary logs it.
	policy := loginLogLine(loginLogPolicy, "bob", "127.0.0.1", true)
	expectLoginLog(t, signIn("bob", password, http.StatusServiceUnavailable))
	expectLoginLog(t, rest.String(), policy)
	for i := range 5 {
		username, known := "root-command", true
		if i == 0 {
			username, known = "nobody", false
		}
		expectLoginLog(t, signIn(username, "wrong-password", http.StatusUnauthorized), loginLogLine(loginLogFailed, username, "127.0.0.1", known))
	}
	refused := loginLogLine(loginLogRefused, "root-command", "127.0.0.1", true)
	expectLoginLog(t, signIn("root-command", password, http.StatusTooManyRequests), refused)
	// With new counters on the follower, the primary refuses the attempt.
	f.loginHTTP.ipLimit = users.NewLimiter(users.DefaultIPLimit, f.follower.opts.Now)
	f.loginHTTP.userLimit = users.NewLimiter(users.DefaultUserLimit, f.follower.opts.Now)
	expectLoginLog(t, signIn("root-command", password, http.StatusTooManyRequests), refused)
	expectLoginLog(t, rest.String(), policy) // nothing else from the primary
	for _, secret := range []string{password, "wrong-password"} {
		if strings.Contains(log.String()+rest.String(), secret) {
			t.Errorf("the log contains %q", secret)
		}
	}
}

// TestRunServeSQLiteLoginLogBehindTrustedProxy: the mounted route writes to the
// log of the process, with the address of the client and not of the proxy.
func TestRunServeSQLiteLoginLogBehindTrustedProxy(t *testing.T) {
	cfg, _ := mountedTestConfig(t)
	cfg.Log.Level, cfg.Log.Format = "info", "json"
	cfg.Listeners.API.TrustedProxies = []string{"127.0.0.1/32"}
	stdout, originalLogger := os.Stdout, slog.Default()
	t.Cleanup(func() { os.Stdout = stdout; slog.SetDefault(originalLogger) })
	output, err := os.CreateTemp(t.TempDir(), "process-log")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = output.Close() }()
	os.Stdout = output
	stop := startStaticMount(t, cfg)
	os.Stdout = stdout
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+cfg.Listeners.API.Address+api.BasePath+"/auth/login",
		strings.NewReader(`{"username":"admin","password":"wrong-password"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Forwarded-For", "198.51.100.7")
	response, err := (&http.Client{Timeout: 20 * time.Second}).Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("sign-in with a wrong password: %d", response.StatusCode)
	}
	stop()
	raw, err := os.ReadFile(output.Name())
	if err != nil {
		t.Fatal(err)
	}
	expectLoginLog(t, string(raw), loginLogLine(loginLogFailed, "admin", "198.51.100.7", true))
}
