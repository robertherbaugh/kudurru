// Package devicetest makes enrolled devices for the tests of the query path
// (dev-docs/device-agent.md 4.1, 5.2). No product code imports it.
package devicetest

import (
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
)

// Enrolled is when New enrolls a device.
var Enrolled = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

// New returns an active device of the group ("namespace/name") with one new
// credential of form f, and the complete secret string of that credential.
func New(t testing.TB, name, group string, f devicecred.Form) (d *devicev1.Device, wire string) {
	t.Helper()
	wire, id := devicecred.Generate(f)
	kind, via := devicev1.DeviceKindAgent, devicev1.ViaFile
	if f == devicecred.FormPath {
		kind, via = devicev1.DeviceKindProfile, devicev1.ViaProfile
	}
	d = &devicev1.Device{
		ObjectMeta: metav1.ObjectMeta{Name: devicecred.NewID()},
		Spec: devicev1.DeviceSpec{
			Name: name, Group: group, State: devicev1.StateActive, Kind: kind, Platform: devicev1.PlatformOther,
			Credentials: []devicev1.DeviceCredential{{ID: id, Form: f.String(), SHA256: devicecred.Hash(wire), CreatedAt: metav1.NewTime(Enrolled)}},
			EnrolledAt:  metav1.NewTime(Enrolled), EnrolledVia: via,
		},
	}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	return d, wire
}

// Presented is what a transport makes of the secret string of a credential.
func Presented(t testing.TB, wire string) devicecred.Presented {
	t.Helper()
	if p, ok := devicecred.FromHeaderValue(wire); ok {
		return p
	}
	p, _, ok := devicecred.FromLabel(wire)
	if !ok {
		t.Fatal("not a credential")
	}
	return p
}
