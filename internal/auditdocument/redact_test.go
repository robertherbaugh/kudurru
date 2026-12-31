package auditdocument

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/robertherbaugh/kudurru/api/runtimekinds"
)

func TestPublicRedactionPreservesEvidence(t *testing.T) {
	input := json.RawMessage(`{"metadata":{"name":"record","labels":{"app":"dns"},"annotations":{"custom":"fixture-secret"},"managedFields":[{"arbitrary":"fixture-secret"}]},"spec":{"zoneRef":{"name":"home"},"endpoints":[{"dnsName":"www.example.","recordType":"TXT","targets":["safe record content"]}],"generation":18446744073709551615,"credential":{"secretRef":{"name":"cloud","namespace":"dns","key":"token"}},"nested":[{"Password":"fixture-secret","private_key":"fixture-secret","Authorization":"fixture-secret","apiKey":"fixture-secret","access-token":"fixture-secret","cookie":"fixture-secret","dsn":"fixture-secret"}]}}`)
	before := bytes.Clone(input)
	safe := Redact("DNSRecordSet", input)
	if !bytes.Equal(input, before) {
		t.Fatal("redactor mutated caller document")
	}
	if bytes.Contains(safe, []byte("fixture-secret")) || bytes.Contains(safe, []byte("first")) {
		t.Fatal("public credential field survived")
	}
	for _, piece := range []string{"record", "app", "dns", "zoneRef", "home", "www.example.", "TXT", "safe record content", "18446744073709551615", "secretRef", "cloud", "namespace", "key"} {
		if !bytes.Contains(safe, []byte(piece)) {
			t.Fatal("safe change evidence removed")
		}
	}
	if !bytes.Equal(safe, Redact("DNSRecordSet", safe)) {
		t.Fatal("public redaction not idempotent")
	}
}

func TestPrivateManifestAndTokenAllowlist(t *testing.T) {
	for _, kind := range runtimekinds.Private() {
		t.Run(kind, func(t *testing.T) {
			input := json.RawMessage(`{"metadata":{"name":"id","annotations":{"opaque":"fixture-secret"}},"spec":{"owner":{"kind":"User","name":"alice"},"description":"safe label","scopes":["viewer"],"secretHash":"fixture-secret","data":"fixture-secret"},"status":{"opaque":"fixture-secret"}}`)
			safe := Redact(kind, input)
			if kind != "APIToken" {
				if safe != nil {
					t.Fatal("private document retained")
				}
				return
			}
			if bytes.Contains(safe, []byte("fixture-secret")) || bytes.Contains(safe, []byte("metadata")) || bytes.Contains(safe, []byte("status")) {
				t.Fatal("token allowlist failed")
			}
			if !bytes.Contains(safe, []byte("safe label")) || !bytes.Contains(safe, []byte("viewer")) || !bytes.Contains(safe, []byte("alice")) {
				t.Fatal("token evidence lost")
			}
		})
	}
}

func TestUntrustedSummariesAndMalformedDocuments(t *testing.T) {
	for _, input := range []string{`{"password":"fixture-secret"`, `"fixture-secret"`, `{"safe":1} "fixture-secret"`, `{"password":"first","pass\u0077ord":"fixture-secret"}`, strings.Repeat(`{"nested":`, 130) + `{}` + strings.Repeat(`}`, 130), `{"spec":{"password":"fixture-secret"},"spec":{"safe":"value"}}`, strings.Repeat("!", 8192)} {
		if Redact("runtime", json.RawMessage(input)) != nil {
			t.Fatal("malformed or unstructured input retained")
		}
	}
	for _, kind := range []string{"runtime", "APIToken"} {
		for _, marker := range []string{"true", "false", `"true"`} {
			safe := Redact(kind, json.RawMessage(`{"truncated":`+marker+`,"prefix":"fixture-secret","sha256":"fixture-secret","bytes":8000}`))
			if bytes.Contains(safe, []byte("fixture-secret")) {
				t.Fatal("untrusted summary retained a credential prefix or digest")
			}
		}
	}
}

func TestPrivateKindCaseDoesNotExposeCarrier(t *testing.T) {
	// These describe themselves with an allowlist; every other private kind is
	// omitted completely.
	described := []string{"APIToken", "Device", "DeviceToken"}
	for _, kind := range runtimekinds.Private() {
		safe := Redact(strings.ToLower(kind), json.RawMessage(`{"opaque":"fixture-private"}`))
		if (safe != nil) != slices.Contains(described, kind) {
			t.Fatalf("private kind %s: document %s", kind, safe)
		}
		if bytes.Contains(safe, []byte("fixture-private")) {
			t.Fatal("private-kind spelling exposed data")
		}
	}
}

// Digests and the machine hash never reach the audit trail, neither from a whole
// device record nor from one with fields this release does not know.
func TestDeviceDocumentsHoldNoDigest(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	for kind, doc := range map[string]string{
		"Device":      `{"metadata":{"name":"k7q2mfa5xw3c","annotations":{"x":"` + digest + `"}},"spec":{"name":"danas-laptop","group":"default/default","state":"pending","machineHash":"` + digest + `","credentials":[{"id":"k7q2mfa5xw3c","form":"header","sha256":"` + digest + `","later":"` + digest + `"}],"activation":{"codeSHA256":"` + digest + `","expiresAt":"2026-12-25T08:10:00Z"},"secret":"` + digest + `"}}`,
		"devicetoken": `{"metadata":{"name":"t4m6zqp2hd7n"},"spec":{"sha256":"` + digest + `","description":"danas-laptop","group":"default/default","maxUses":1}}`,
	} {
		safe := Redact(kind, json.RawMessage(doc))
		if bytes.Contains(safe, []byte(digest)) || !bytes.Contains(safe, []byte("danas-laptop")) || !bytes.Contains(safe, []byte("default/default")) {
			t.Fatalf("%s: %s", kind, safe)
		}
		// The devices service records the description itself, and the store describes it
		// once more: it still says which device or token it is about.
		var object struct {
			Metadata struct{ Name string }
		}
		if err := json.Unmarshal([]byte(doc), &object); err != nil {
			t.Fatal(err)
		}
		if again := Redact(kind, safe); !bytes.Contains(again, []byte(`"id":"`+object.Metadata.Name+`"`)) || !bytes.Contains(again, []byte("danas-laptop")) {
			t.Fatalf("%s described twice: %s", kind, again)
		}
	}
}

func TestAbsentDocumentsRemainAbsent(t *testing.T) {
	for _, kind := range append(runtimekinds.Private(), "DNSRecordSet") {
		for _, raw := range []json.RawMessage{nil, json.RawMessage(`null`), json.RawMessage(" \n null \t")} {
			if Redact(kind, raw) != nil {
				t.Fatal("absent document invented state")
			}
		}
	}
}
