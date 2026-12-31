package license

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

var t0 = time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC)

type fixture struct {
	pub  ed25519.PublicKey
	priv ed25519.PrivateKey
	ring Keyring
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return fixture{pub, priv, Keyring{"test-1": pub}}
}

func (f fixture) key(t *testing.T, mutate func(*Claims)) string {
	t.Helper()
	c := Claims{
		ID: "lic_1", Licensee: "Homelab Hank", Plan: PlanPersonal, Nodes: 3,
		IssuedAt: t0.Add(-24 * time.Hour).Unix(), ExpiresAt: t0.Add(365 * 24 * time.Hour).Unix(),
	}
	if mutate != nil {
		mutate(&c)
	}
	k, err := Sign(f.priv, "test-1", c)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func (f fixture) manager(t *testing.T, now time.Time) *Manager {
	t.Helper()
	m, err := New(Options{Keyring: f.ring, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestVerifyRoundTrip(t *testing.T) {
	f := newFixture(t)
	c, err := Verify("  "+f.key(t, nil)+"\n", f.ring) // whitespace from an email or a mounted file
	if err != nil {
		t.Fatal(err)
	}
	if c.Licensee != "Homelab Hank" || c.Plan != PlanPersonal || c.Nodes != 3 || c.Issuer != Issuer {
		t.Errorf("claims = %+v", c)
	}
}

func TestVerifyRefusals(t *testing.T) {
	f := newFixture(t)
	good := f.key(t, nil)
	otherPub, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	forged, _ := Sign(otherPriv, "test-1", Claims{ID: "x", Licensee: "Eve", Plan: PlanEnterprise, Nodes: 99, IssuedAt: 1, ExpiresAt: 2})
	unknownKid, _ := Sign(f.priv, "other-kid", Claims{ID: "x", Licensee: "Eve", Plan: PlanEnterprise, Nodes: 99, IssuedAt: 1, ExpiresAt: 2})
	parts := strings.Split(good, ".")
	tampered := parts[0] + "." + strings.Replace(parts[1], parts[1][:4], "AAAA", 1) + "." + parts[2]
	_ = otherPub

	cases := []struct {
		name string
		raw  string
		want error
	}{
		{"empty", "", ErrMalformed},
		{"garbage", "not-a-key", ErrMalformed},
		{"signed by a stranger", forged, ErrBadSignature},
		{"unknown kid", unknownKid, ErrUnknownKey},
		{"tampered payload", tampered, ErrBadSignature},
	}
	for _, tc := range cases {
		if _, err := Verify(tc.raw, f.ring); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
}

func TestSignRejectsBadClaims(t *testing.T) {
	f := newFixture(t)
	for name, mutate := range map[string]func(*Claims){
		"no id":       func(c *Claims) { c.ID = "" },
		"no licensee": func(c *Claims) { c.Licensee = " " },
		"bad plan":    func(c *Claims) { c.Plan = "free-for-all" },
		"no nodes":    func(c *Claims) { c.Nodes = 0 },
		"exp<=iat":    func(c *Claims) { c.ExpiresAt = c.IssuedAt },
	} {
		c := Claims{ID: "x", Licensee: "a", Plan: PlanPersonal, Nodes: 1, IssuedAt: 1, ExpiresAt: 2}
		mutate(&c)
		if _, err := Sign(f.priv, "test-1", c); err == nil {
			t.Errorf("%s: Sign accepted the claims", name)
		}
	}
}

func TestCommunityWithoutKey(t *testing.T) {
	f := newFixture(t)
	for name, m := range map[string]*Manager{"manager": f.manager(t, t0), "nil": nil, "zero": {}} {
		s := m.Status()
		if s.State != StateCommunity || s.Nodes != CommunityNodes || len(s.Features) != 0 || s.PolicyLimit != 1 {
			t.Errorf("%s: status = %+v", name, s)
		}
		if err := m.Require(FeatureOIDC); !errors.Is(err, ErrFeature) {
			t.Errorf("%s: Require = %v", name, err)
		}
		if err := m.CheckNodes(1); err != nil {
			t.Errorf("%s: one node must be free: %v", name, err)
		}
		if err := m.CheckNodes(2); !errors.Is(err, ErrNodeLimit) {
			t.Errorf("%s: CheckNodes(2) = %v", name, err)
		}
		// One policy, the seeded default: none can be added beside it.
		if err := m.CheckPolicies(0); err != nil {
			t.Errorf("%s: the first policy must be free: %v", name, err)
		}
		if err := m.CheckPolicies(1); !errors.Is(err, ErrPolicyLimit) || !strings.Contains(err.Error(), "1 policy exists") {
			t.Errorf("%s: CheckPolicies(1) = %v", name, err)
		}
		// And only the default policy can be created: never another name or
		// namespace, even with none left.
		if err := m.CheckPolicyCreate("default", "default", CommunityPolicyName, 0); err != nil {
			t.Errorf("%s: creating the default with none left must be free: %v", name, err)
		}
		if err := m.CheckPolicyCreate("default", "default", CommunityPolicyName, 1); !errors.Is(err, ErrPolicyLimit) {
			t.Errorf("%s: a second default = %v", name, err)
		}
		for _, other := range [][2]string{{"default", "kids"}, {"other", "default"}} {
			if err := m.CheckPolicyCreate("default", other[0], other[1], 0); !errors.Is(err, ErrPolicyLimit) || !strings.Contains(err.Error(), "only the policy default/default") {
				t.Errorf("%s: CheckPolicyCreate(%s/%s, 0) = %v", name, other[0], other[1], err)
			}
		}
		// In Kubernetes the seeded defaults live in the release namespace (#40):
		// the default policy is "default" there, and no other namespace's.
		if err := m.CheckPolicyCreate("dns", "dns", CommunityPolicyName, 0); err != nil {
			t.Errorf("%s: the default policy of the release namespace must be free: %v", name, err)
		}
		if err := m.CheckPolicyCreate("dns", "default", CommunityPolicyName, 0); !errors.Is(err, ErrPolicyLimit) || !strings.Contains(err.Error(), "only the policy dns/default") {
			t.Errorf("%s: default/default with the release namespace dns = %v", name, err)
		}
	}
}

func TestLifecycle(t *testing.T) {
	f := newFixture(t)
	key := f.key(t, nil)
	exp := time.Unix(Claims{ExpiresAt: t0.Add(365 * 24 * time.Hour).Unix()}.ExpiresAt, 0)
	steps := []struct {
		name     string
		now      time.Time
		state    State
		nodes    int
		feat     bool
		policies int
	}{
		{"active", t0, StateActive, 3, true, 0},
		{"last second", exp.Add(-time.Second), StateActive, 3, true, 0},
		{"just expired: grace", exp, StateGrace, 3, true, 0},
		{"end of grace", exp.Add(Grace - time.Second), StateGrace, 3, true, 0},
		{"after grace", exp.Add(Grace), StateExpired, 1, false, 1},
	}
	for _, st := range steps {
		m := f.manager(t, st.now)
		if err := m.Set(key, "test"); err != nil {
			t.Fatal(err)
		}
		s := m.Status()
		if s.State != st.state || s.Nodes != st.nodes || m.Allows(FeatureEdge) != st.feat || s.PolicyLimit != st.policies {
			t.Errorf("%s: state=%s nodes=%d edge=%v policyLimit=%d", st.name, s.State, s.Nodes, m.Allows(FeatureEdge), s.PolicyLimit)
		}
	}
}

func TestRequireStart(t *testing.T) {
	f := newFixture(t)
	exp := time.Unix(t0.Add(365*24*time.Hour).Unix(), 0)
	for _, tc := range []struct {
		name    string
		now     time.Time
		mutate  func(*Claims)
		wantErr bool
		warn    string
	}{
		{"active", t0, nil, false, ""},
		{"grace", exp.Add(24 * time.Hour), nil, false, "keeps working until"},
		{"expired past grace, all features", exp.Add(Grace + 24*time.Hour), nil, false, "keeps running because it was licensed"},
		{"expired past grace, named feature", exp.Add(Grace + 24*time.Hour), func(c *Claims) { c.Features = []Feature{FeatureEdge} }, false, "keeps running because it was licensed"},
		{"expired past grace, other feature", exp.Add(Grace + 24*time.Hour), func(c *Claims) { c.Features = []Feature{FeatureOIDC} }, true, ""},
		{"active, other feature", t0, func(c *Claims) { c.Features = []Feature{FeatureOIDC} }, true, ""},
	} {
		m := f.manager(t, tc.now)
		if err := m.Set(f.key(t, tc.mutate), "test"); err != nil {
			t.Fatal(err)
		}
		warn, err := m.RequireStart(FeatureEdge)
		if (err != nil) != tc.wantErr || (tc.warn == "") != (warn == "") || !strings.Contains(warn, tc.warn) {
			t.Errorf("%s: warning %q, err %v", tc.name, warn, err)
		}
	}
	// No key, a bad key and a nil manager: a first start with nothing to lose.
	var nilManager *Manager
	for name, m := range map[string]*Manager{"none": f.manager(t, t0), "nil": nilManager} {
		if _, err := m.RequireStart(FeatureEdge); !errors.Is(err, ErrFeature) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	bad := f.manager(t, t0)
	_ = bad.Set("typo", "test")
	if _, err := bad.RequireStart(FeatureEdge); !errors.Is(err, ErrFeature) {
		t.Errorf("a bad key started the supervisor: %v", err)
	}
}

func TestNotYetValid(t *testing.T) {
	f := newFixture(t)
	m := f.manager(t, t0)
	if err := m.Set(f.key(t, func(c *Claims) { c.NotBefore = t0.Add(time.Hour).Unix() }), "test"); err != nil {
		t.Fatal(err)
	}
	if s := m.Status(); s.State != StateInvalid || s.Nodes != 1 || s.PolicyLimit != 1 || !strings.Contains(s.Error, "not valid before") {
		t.Errorf("status = %+v", s)
	}
}

func TestFeatureList(t *testing.T) {
	f := newFixture(t)
	m := f.manager(t, t0)
	if err := m.Set(f.key(t, func(c *Claims) { c.Features = []Feature{FeatureOIDC, "from-the-future"} }), "test"); err != nil {
		t.Fatal(err)
	}
	if !m.Allows(FeatureOIDC) || m.Allows(FeatureEdge) {
		t.Errorf("features = %v", m.Status().Features)
	}
	// An empty Enterprise list grants every feature this build knows; devices also
	// need a number.
	if err := m.Set(f.key(t, func(c *Claims) { c.Plan, c.Devices = PlanEnterprise, 1 }), "test"); err != nil {
		t.Fatal(err)
	}
	for _, ft := range Features() {
		if !m.Allows(ft) {
			t.Errorf("empty feature list does not grant %s", ft)
		}
	}
}

func TestInvalidKeyDropsThePreviousOne(t *testing.T) {
	f := newFixture(t)
	m := f.manager(t, t0)
	if err := m.Set(f.key(t, nil), "file"); err != nil {
		t.Fatal(err)
	}
	if err := m.Set("typo", "file"); err == nil {
		t.Fatal("a bad key was accepted")
	}
	if s := m.Status(); s.State != StateInvalid || s.Nodes != 1 || m.Allows(FeatureOIDC) {
		t.Errorf("status after a bad key = %+v", s)
	}
	if err := m.Set("", ""); err != nil || m.Status().State != StateCommunity {
		t.Errorf("clearing the key: %v, %s", err, m.Status().State)
	}
}

func TestLoadOrderAndFiles(t *testing.T) {
	f := newFixture(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "license.key")
	m := f.manager(t, t0)

	// No source holds a key: community. A missing file is no key.
	if err := m.Load([]Source{Literal("flag", ""), File("file", path)}); err != nil || m.Status().State != StateCommunity {
		t.Fatalf("empty sources: %v, %s", err, m.Status().State)
	}
	// The file wins when nothing is earlier.
	if err := os.WriteFile(path, []byte(f.key(t, nil)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Load([]Source{Literal("flag", ""), File("file", path)}); err != nil || m.Status().Source != "file" || m.Status().State != StateActive {
		t.Fatalf("file source: %v, %+v", err, m.Status())
	}
	// An earlier source wins, and a bad one does not fall through.
	if err := m.Load([]Source{Literal("flag", "typo"), File("file", path)}); err == nil || m.Status().State != StateInvalid {
		t.Fatalf("bad flag: %v, %s", err, m.Status().State)
	}
	// An unreadable source is an error, not "no key".
	if err := m.Load([]Source{File("dir", dir)}); err == nil || m.Status().State != StateInvalid {
		t.Fatalf("unreadable source: %v, %s", err, m.Status().State)
	}
}

func TestEmbeddedKeyring(t *testing.T) {
	ring, err := EmbeddedKeyring()
	if err != nil {
		t.Fatal(err)
	}
	if len(ring) == 0 {
		t.Fatal("no embedded keys")
	}
	for kid, pub := range ring {
		if len(pub) != ed25519.PublicKeySize || kid == "" {
			t.Errorf("key %q: %d bytes", kid, len(pub))
		}
	}
	if _, err := New(Options{}); err != nil {
		t.Fatal(err)
	}
}

func TestUnrestricted(t *testing.T) {
	m := Unrestricted()
	if err := m.CheckNodes(1000); err != nil {
		t.Error(err)
	}
	if err := m.Status().CheckDevices(100000); err != nil {
		t.Error(err)
	}
	for _, f := range Features() {
		if err := m.Require(f); err != nil {
			t.Error(err)
		}
	}
}

func TestCollector(t *testing.T) {
	f := newFixture(t)
	m := f.manager(t, t0)
	if err := m.Set(f.key(t, nil), "test"); err != nil {
		t.Fatal(err)
	}
	if n := testutil.CollectAndCount(NewCollector(m)); n != 4 {
		t.Errorf("metrics = %d, want 4", n)
	}
	const want = `
# HELP kudurru_license_device_limit Effective limit of managed devices of the license; 0 means none.
# TYPE kudurru_license_device_limit gauge
kudurru_license_device_limit 100
`
	if err := testutil.CollectAndCompare(NewCollector(m), strings.NewReader(want), "kudurru_license_device_limit"); err != nil {
		t.Error(err)
	}
}

func TestRunLogsAndReloads(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(t.TempDir(), "license.key")
	m := f.manager(t, t0)
	ctx, cancel := contextWithCancel(t)
	done := make(chan error, 1)
	go func() {
		done <- m.Run(ctx, []Source{File("file", path)}, 10*time.Millisecond, slog.New(slog.DiscardHandler))
	}()
	if err := os.WriteFile(path, []byte(f.key(t, nil)), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for m.Status().State != StateActive {
		if time.Now().After(deadline) {
			t.Fatalf("Run never picked up the key file: %+v", m.Status())
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// The licensor signs a changed license under the same ID, so a customer who bought
// more devices must see a log line for the numbers alone.
func TestRunLogsAChangedNumber(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(t.TempDir(), "license.key")
	write := func(devices int) {
		t.Helper()
		next := path + ".new"
		if err := os.WriteFile(next, []byte(f.key(t, func(c *Claims) { c.Plan, c.Devices = PlanBusiness, devices })), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(next, path); err != nil {
			t.Fatal(err)
		}
	}
	write(40)
	lines := make(chan string, 16)
	log := slog.New(slog.NewTextHandler(lineWriter(lines), nil))
	m := f.manager(t, t0)
	ctx, cancel := contextWithCancel(t)
	defer cancel()
	go func() { _ = m.Run(ctx, []Source{File("file", path)}, 5*time.Millisecond, log) }()
	next := func() string {
		t.Helper()
		select {
		case l := <-lines:
			return l
		case <-time.After(5 * time.Second):
			t.Fatal("no log line")
			return ""
		}
	}
	if l := next(); !strings.Contains(l, "devices=40") {
		t.Fatalf("first line %q", l)
	}
	write(60)
	if l := next(); !strings.Contains(l, "devices=60") || !strings.Contains(l, "id=lic_1") {
		t.Fatalf("second line %q", l)
	}
	time.Sleep(50 * time.Millisecond)
	if len(lines) != 0 {
		t.Fatalf("an unchanged license was logged again: %q", <-lines)
	}
}

type lineWriter chan string

func (w lineWriter) Write(b []byte) (int, error) {
	w <- string(b)
	return len(b), nil
}

func contextWithCancel(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return ctx, cancel
}

// A release build trusts the licensor's keys and nothing else: the throwaway
// key of the dashboard suite exists only under -tags licensetest.
func TestDefaultBuildTrustsNoTestKey(t *testing.T) {
	if len(testKeys) != 0 {
		t.Skip("built with -tags licensetest")
	}
	ring, err := EmbeddedKeyring()
	if err != nil {
		t.Fatal(err)
	}
	for kid, file := range map[string]string{"e2e-test": "testdata/e2e-license.key", "e2e-test-2": "testdata/e2e-devices.key"} {
		if _, ok := ring[kid]; ok {
			t.Fatalf("the test key %s is trusted by a default build", kid)
		}
		raw, err := os.ReadFile(file) //nolint:gosec // G304: the two files above
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Verify(string(raw), ring); !errors.Is(err, ErrUnknownKey) {
			t.Fatalf("%s verifies in a default build: %v", file, err)
		}
	}
}
