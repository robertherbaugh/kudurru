package clientid

import "testing"

func TestClientIDBoundaries(t *testing.T) {
	for _, input := range []string{"", "-x", "x-", "x.y", "x/y", "x%2fy", " x", "é", "a\x00"} {
		if _, ok := Normalize(input); ok {
			t.Errorf("accepted %q", input)
		}
	}
	if got := FromSNI("PHONE.dot.Example.com.", "dot.example.com"); got != "phone" {
		t.Fatal(got)
	}
	for _, sni := range []string{"phone.notdot.example.com", "x.phone.dot.example.com", "dot.example.com", "phone.dot.example.com.evil"} {
		if got := FromSNI(sni, "dot.example.com"); got != "" {
			t.Fatalf("accepted SNI %q as %q", sni, got)
		}
	}
	if id, ok := FromPath("/dns-query/Phone", "/dns-query", true); !ok || id != "phone" {
		t.Fatal(id, ok)
	}
	for _, path := range []string{"/dns-query/", "/dns-query//phone", "/dns-query/phone/x", "/dns-queryevil/phone"} {
		if _, ok := FromPath(path, "/dns-query", true); ok {
			t.Fatalf("accepted path %q", path)
		}
	}
	if _, ok := FromPath("/dns-query/phone", "/dns-query", false); ok {
		t.Fatal("accepted disabled client ID")
	}
}

// A label with the shape of a device credential is no client ID, wherever it is
// broken: it must not be logged as one (dev-docs/device-agent.md 5.14).
func TestDeviceCredentialIsNoClientID(t *testing.T) {
	const credential = "kdd-p3xw6rbn2kfa-qcayfa4eqwdipcejrkfyzdmor6ijdeut" //nolint:gosec // the published vector of 5.2
	for _, label := range []string{credential, "KDD-P3XW6RBN2KFA-qcayfa4eqwdipcejrkfyzdmor6ijdeut", credential[:30], credential + "x"} {
		if got := FromSNI(label+".dot.example.com", "dot.example.com"); got != "" {
			t.Errorf("client ID %q", got)
		}
	}
	for _, label := range []string{"kdd", "kdd-phone", "kde-p3xw6rbn2kfa-x"} {
		if got := FromSNI(label+".dot.example.com", "dot.example.com"); got != label {
			t.Errorf("%q became %q", label, got)
		}
	}
}
