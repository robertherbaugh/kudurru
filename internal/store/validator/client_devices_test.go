package validator

import (
	"encoding/json"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
)

const deviceTestPin = "sha256/ZX9bW/aC4RkfWwf9CpQ6Jbh12SyHGhUxOGJRJLIyvdI="

// The settings of the agent (dev-docs/device-agent.md 4.3) with every field, and
// with none.
func TestClientGroupDevicesSchema(t *testing.T) {
	v := testValidator(t)
	full := &public.DeviceSettings{
		FailMode: public.DeviceFailClosed, PortalBypass: &metav1.Duration{Duration: 30 * time.Minute}, MaxPause: &metav1.Duration{},
		Strict: true, Protected: true, InternalDomains: []string{"corp.example", "_sites.corp.example.", "xn--bcher-kva.example"},
		TrustedNetworks: []public.DeviceTrustedNetwork{{Name: "Office", URL: "https://canary.corp.example:8443/up", SPKI: deviceTestPin}},
		UpdateChannel:   public.DeviceChannelManual, Notice: "Queries are kept for 30 days.\nAsk IT.", PrivateZones: public.DevicePrivateZonesAllow,
	}
	for name, settings := range map[string]*public.DeviceSettings{"full": full, "empty": {}, "absent": nil} {
		g := &public.ClientGroup{ObjectMeta: metav1.ObjectMeta{Name: "laptops", Namespace: "default"}, Spec: public.ClientGroupSpec{Devices: settings}}
		if err := v.Validate(t.Context(), g, nil); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for field, bad := range map[string][]any{
		"failMode":        {"maybe", "", true},
		"portalBypass":    {"31m", "-1s", "soon", int64(300)},
		"maxPause":        {"25h", "-1s"},
		"strict":          {"yes"},
		"internalDomains": {[]any{"*.corp.example"}, []any{"corp example"}, []any{""}, []any{"-x.example"}},
		"trustedNetworks": {
			[]any{map[string]any{"name": "Office", "url": "http://canary.corp.example", "spki": deviceTestPin}},
			[]any{map[string]any{"name": "Office", "url": "https://user@canary.corp.example", "spki": deviceTestPin}},
			[]any{map[string]any{"name": "Office", "url": "https://canary.corp.example", "spki": "sha256/short"}},
			[]any{map[string]any{"name": "", "url": "https://canary.corp.example", "spki": deviceTestPin}},
			[]any{map[string]any{"name": "Office", "url": "https://canary.corp.example"}},
		},
		"updateChannel": {"nightly"},
		"privateZones":  {"deny"},
	} {
		for _, value := range bad {
			u := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": public.GroupVersion.String(), "kind": "ClientGroup", "metadata": map[string]any{"name": "bad", "namespace": "default"},
				"spec": map[string]any{"devices": map[string]any{field: value}},
			}}
			if err := v.ValidateUnstructured(t.Context(), u, nil); err == nil {
				raw, _ := json.Marshal(value)
				t.Errorf("devices.%s accepts %s", field, raw)
			}
		}
	}
}
