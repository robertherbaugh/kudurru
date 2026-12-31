package license

import (
	"encoding/base64"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// The table of dev-docs/device-agent.md 10.1, through sign, verify, install and
// status.
func TestDeviceLimit(t *testing.T) {
	f := newFixture(t)
	all, without := []Feature{FeatureOIDC, FeatureDevices}, []Feature{FeatureOIDC}
	for name, tc := range map[string]struct {
		plan     Plan
		devices  int
		features []Feature
		want     int
	}{
		"personal, as every key issued so far":     {PlanPersonal, 0, nil, 100},
		"personal, list without devices":           {PlanPersonal, 0, without, 100},
		"personal, list with devices":              {PlanPersonal, 0, all, 100},
		"personal, a smaller number":               {PlanPersonal, 5, nil, 100},
		"personal, a smaller number, short list":   {PlanPersonal, 5, without, 100},
		"personal, a larger number":                {PlanPersonal, 250, nil, 250},
		"business without a number":                {PlanBusiness, 0, nil, 0},
		"business without a number, with a list":   {PlanBusiness, 0, all, 0},
		"enterprise without a number":              {PlanEnterprise, 0, nil, 0},
		"trial without a number":                   {PlanTrial, 0, nil, 0},
		"business, 40":                             {PlanBusiness, 40, nil, 40},
		"enterprise, 40, list with devices":        {PlanEnterprise, 40, all, 40},
		"trial, 40, list with devices":             {PlanTrial, 40, all, 40},
		"business, 40, list that does not name it": {PlanBusiness, 40, without, 0},
	} {
		t.Run(name, func(t *testing.T) {
			m := f.manager(t, t0)
			raw := f.key(t, func(c *Claims) { c.Plan, c.Devices, c.Features = tc.plan, tc.devices, tc.features })
			if err := m.Set(raw, "test"); err != nil {
				t.Fatal(err)
			}
			s := m.Status()
			if s.Devices != tc.want || s.Allows(FeatureDevices) != (tc.want > 0) || slices.Contains(s.Features, FeatureDevices) != (tc.want > 0) {
				t.Fatalf("devices %d, allowed %v, want %d: %+v", s.Devices, s.Allows(FeatureDevices), tc.want, s)
			}
			// The other features are what they were.
			if want := len(tc.features) == 0 || slices.Contains(tc.features, FeatureOIDC); s.Allows(FeatureOIDC) != want {
				t.Fatalf("oidc = %v", s.Allows(FeatureOIDC))
			}
			if again, err := m.Evaluate(raw); err != nil || again.Devices != tc.want || again.Source != "" {
				t.Fatalf("Evaluate: %+v %v", again, err)
			}
		})
	}
}

func TestDevicesFollowTheState(t *testing.T) {
	f := newFixture(t)
	end := t0.Add(365 * 24 * time.Hour)
	for name, tc := range map[string]struct {
		at      time.Time
		change  func(*Claims)
		state   State
		devices int
	}{
		"active":         {t0, nil, StateActive, 100},
		"grace":          {end.Add(Grace - time.Hour), nil, StateGrace, 100},
		"expired":        {end.Add(Grace), nil, StateExpired, 0},
		"not valid yet":  {t0, func(c *Claims) { c.NotBefore = t0.Add(time.Hour).Unix() }, StateInvalid, 0},
		"business grace": {end.Add(time.Hour), func(c *Claims) { c.Plan, c.Devices = PlanBusiness, 7 }, StateGrace, 7},
	} {
		t.Run(name, func(t *testing.T) {
			m := f.manager(t, tc.at)
			if err := m.Set(f.key(t, tc.change), "test"); err != nil {
				t.Fatal(err)
			}
			if s := m.Status(); s.State != tc.state || s.Devices != tc.devices || s.Allows(FeatureDevices) != (tc.devices > 0) {
				t.Fatalf("status %+v", s)
			}
		})
	}
	m := f.manager(t, t0)
	if s := m.Status(); s.Devices != 0 || s.Allows(FeatureDevices) {
		t.Fatalf("without a key: %+v", s)
	}
	if err := m.Set("typo", "test"); err == nil || m.Status().Devices != 0 {
		t.Fatalf("an invalid key: %+v", m.Status())
	}
	if s := (*Manager)(nil).Status(); s.Devices != 0 {
		t.Fatalf("a nil manager: %+v", s)
	}
}

func TestCheckDevices(t *testing.T) {
	f := newFixture(t)
	m := f.manager(t, t0)
	if err := m.Set(f.key(t, func(c *Claims) { c.Plan, c.Devices = PlanBusiness, 5 }), "test"); err != nil {
		t.Fatal(err)
	}
	if err := m.Status().CheckDevices(4); err != nil {
		t.Errorf("the last seat: %v", err)
	}
	for _, n := range []int{5, 6} {
		if err := m.Status().CheckDevices(n); !errors.Is(err, ErrDeviceLimit) || errors.Is(err, ErrFeature) {
			t.Errorf("%d of 5: %v", n, err)
		}
	}
	if err := m.Set(f.key(t, func(c *Claims) { c.Plan = PlanBusiness }), "test"); err != nil {
		t.Fatal(err)
	}
	if err := m.Status().CheckDevices(0); !errors.Is(err, ErrFeature) {
		t.Errorf("a key without a number: %v", err)
	}
	if err := (*Manager)(nil).Status().CheckDevices(0); !errors.Is(err, ErrFeature) {
		t.Errorf("no key: %v", err)
	}
}

// The key of the dashboard suite was signed before the claim existed.
func TestExistingKeysDoNotGainDevices(t *testing.T) {
	raw, err := os.ReadFile("testdata/e2e-license.key")
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ParsePublicKey("RbzaQR8cNwJyeKs5uS9TJ7+iUQ0Flu1yge2RgHQlWjs=")
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Options{Keyring: Keyring{"e2e-test": pub}, Now: func() time.Time { return time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Set(string(raw), "test"); err != nil {
		t.Fatal(err)
	}
	s := m.Status()
	if s.State != StateActive || s.Devices != 0 || slices.Contains(s.Features, FeatureDevices) || !s.Allows(FeatureBranding) {
		t.Fatalf("status %+v", s)
	}
	if err := m.Status().CheckDevices(0); !errors.Is(err, ErrFeature) {
		t.Fatalf("CheckDevices: %v", err)
	}
}

// The order of the claims is a contract with the signer of the license portal, which
// writes the same bytes.
func TestSignOrder(t *testing.T) {
	f := newFixture(t)
	payload := func(change func(*Claims)) string {
		t.Helper()
		raw, err := base64.RawURLEncoding.DecodeString(strings.Split(f.key(t, change), ".")[1])
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	got := payload(func(c *Claims) {
		c.Plan, c.Devices, c.Features, c.IssuedAt, c.NotBefore, c.ExpiresAt = PlanBusiness, 40, []Feature{FeatureDevices}, 1, 2, 3
	})
	if want := `{"jti":"lic_1","iss":"kudurru","sub":"Homelab Hank","plan":"business","nodes":3,"devices":40,"features":["devices"],"iat":1,"nbf":2,"exp":3}`; got != want {
		t.Errorf("payload\n%s\nwant\n%s", got, want)
	}
	if got := payload(nil); strings.Contains(got, "devices") {
		t.Errorf("a key without a number names devices: %s", got)
	}
	if err := (Claims{ID: "x", Issuer: Issuer, Licensee: "x", Plan: PlanBusiness, Nodes: 1, Devices: -1, ExpiresAt: 1}).Validate(); err == nil || err.Error() != "devices is -1, want at least 0" {
		t.Errorf("a negative number: %v", err)
	}
}

func TestEvaluateInstallsNothing(t *testing.T) {
	f := newFixture(t)
	m := f.manager(t, t0)
	before := m.Capture()
	if s, err := m.Evaluate(f.key(t, nil)); err != nil || s.State != StateActive || s.ID != "lic_1" {
		t.Fatalf("%+v %v", s, err)
	}
	if s, err := m.Evaluate("typo"); !errors.Is(err, ErrMalformed) || s.State != StateInvalid {
		t.Fatalf("%+v %v", s, err)
	}
	late := f.key(t, func(c *Claims) { c.IssuedAt, c.ExpiresAt = 1, t0.Add(-Grace-time.Hour).Unix() })
	if s, err := m.Evaluate(late); err != nil || s.State != StateExpired {
		t.Fatalf("%+v %v", s, err)
	}
	if !before.Current() || m.Status().State != StateCommunity {
		t.Fatal("Evaluate changed the installed license")
	}
}
