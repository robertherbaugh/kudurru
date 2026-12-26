//go:build licensetest

package license

import (
	"os"
	"testing"
	"time"
)

// The keys the dashboard suite hands to its server verify with the test keys for the
// foreseeable future. The old one grants everything except managed devices, which
// need a device number; the new one grants everything and 5 devices.
func TestE2EKeysVerify(t *testing.T) {
	for _, tc := range []struct {
		file              string
		features, devices int
	}{
		{"testdata/e2e-license.key", len(Features()) - 1, 0},
		{"testdata/e2e-devices.key", len(Features()), 5},
	} {
		t.Run(tc.file, func(t *testing.T) {
			m, err := New(Options{})
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(tc.file)
			if err != nil {
				t.Fatal(err)
			}
			if err := m.Set(string(raw), "test"); err != nil {
				t.Fatal(err)
			}
			s := m.Status()
			if s.State != StateActive || s.Nodes != 10 || s.PolicyLimit != 0 || len(s.Features) != tc.features || s.Devices != tc.devices || s.Allows(FeatureDevices) != (tc.devices > 0) {
				t.Fatalf("status = %+v", s)
			}
			if s.ExpiresAt.Before(time.Now().AddDate(50, 0, 0)) {
				t.Fatalf("the e2e key expires at %v", s.ExpiresAt)
			}
		})
	}
}
