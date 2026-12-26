package objects

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/store"
)

const deviceDocument = `apiVersion: kudurru.io/v1alpha1
kind: Device
metadata: {name: k7m2qpxw4tez}
spec:
  name: front-desk
  group: default/default
  state: active
  kind: agent
  platform: other
  enrolledAt: "2026-12-26T00:00:00Z"
  enrolledVia: file
  credentials:
    - {id: k7m2qpxw4tez, form: header, sha256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", createdAt: "2026-12-26T00:00:00Z"}
`

func acceptDevices(o *Options) { o.Devices = true }

func TestDeviceDocument(t *testing.T) {
	f := newFixture(t, nil, acceptDevices)
	file := filepath.Join(f.dir, "device.yaml")
	if err := os.WriteFile(file, []byte(deviceDocument), 0o600); err != nil {
		t.Fatal(err)
	}
	if rep := f.l.Load(ctx(t)); rep.Created != 1 || len(rep.Diagnoses) != 0 {
		t.Fatalf("first load: %+v", rep)
	}
	key := store.Key{Kind: kindDevice, Name: "k7m2qpxw4tez"}
	var d devicev1.Device
	if err := f.st.Get(ctx(t), key, &d); err != nil {
		t.Fatal(err)
	}
	if store.ManagedBy(&d) != Manager("objects.d/device.yaml") || d.Spec.Name != "front-desk" || len(d.Spec.Credentials) != 1 {
		t.Fatalf("stored %+v", d)
	}
	if rep := f.l.Load(ctx(t)); rep.Unchanged != 1 || rep.Created+rep.Updated+rep.Deleted != 0 {
		t.Fatalf("the same document again: %+v", rep)
	}
	if err := os.WriteFile(file, []byte(strings.Replace(deviceDocument, "state: active", "state: disabled", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if rep := f.l.Load(ctx(t)); rep.Updated != 1 || len(rep.Diagnoses) != 0 {
		t.Fatalf("changed document: %+v", rep)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if rep := f.l.Load(ctx(t)); rep.Deleted != 1 {
		t.Fatalf("removed document: %+v", rep)
	}
	if err := f.st.Get(ctx(t), key, &d); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("the device outlived its file:", err)
	}
}

func TestDeviceDocumentRefusals(t *testing.T) {
	change := func(old, with string) string {
		out := strings.Replace(deviceDocument, old, with, 1)
		if out == deviceDocument {
			t.Fatal("no change:", old)
		}
		return out
	}
	for name, c := range map[string]struct {
		document string
		reason   Reason
		options  func(*Options)
	}{
		"unknown field":    {change("  name: front-desk\n", "  name: front-desk\n  secret: x\n"), ReasonInvalid, acceptDevices},
		"credential":       {change(`sha256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"`, "sha256: kdc_plain"), ReasonInvalid, acceptDevices},
		"pending":          {change("state: active", "state: pending"), ReasonInvalid, acceptDevices},
		"enrolled by link": {change("enrolledVia: file", "enrolledVia: token:k7m2qpxw4tez"), ReasonInvalid, acceptDevices},
		"other name":       {change("metadata: {name: k7m2qpxw4tez}", "metadata: {name: front-desk}"), ReasonInvalid, acceptDevices},
		"other group":      {change("kudurru.io/v1alpha1", "example.com/v1"), ReasonUnknownKind, acceptDevices},
		"enrollment token": {change("kind: Device\n", "kind: DeviceToken\n"), ReasonUnknownKind, acceptDevices},
		"other store":      {deviceDocument, ReasonUnknownKind, func(*Options) {}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, nil, c.options)
			if err := os.WriteFile(filepath.Join(f.dir, "device.yaml"), []byte(c.document), 0o600); err != nil {
				t.Fatal(err)
			}
			rep := f.l.Load(ctx(t))
			if len(rep.Diagnoses) != 1 || rep.Diagnoses[0].Reason != c.reason || rep.Created != 0 {
				t.Fatalf("%+v", rep)
			}
			if hint := rep.Diagnoses[0].Hint; name != "enrollment token" && !strings.Contains(hint, "kudurru devices provision") {
				t.Fatalf("hint %q", hint)
			}
			if strings.Contains(rep.Diagnoses[0].Message, "kdc_plain") {
				t.Fatal("the diagnosis repeats a credential")
			}
		})
	}
}
