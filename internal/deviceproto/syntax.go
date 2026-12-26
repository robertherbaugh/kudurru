package deviceproto

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

// Pin returns the key pin of a certificate: "sha256/" and standard base64 of the
// SHA-256 of its SubjectPublicKeyInfo (x509.Certificate.RawSubjectPublicKeyInfo).
func Pin(spki []byte) string {
	sum := sha256.Sum256(spki)
	return pinPrefix + base64.StdEncoding.EncodeToString(sum[:])
}

const pinPrefix = "sha256/"

// ParsePin reads the form of Pin. ok is false for everything else.
func ParsePin(s string) (sum [sha256.Size]byte, ok bool) {
	rest, ok := strings.CutPrefix(s, pinPrefix)
	if !ok || len(rest) != base64.StdEncoding.EncodedLen(len(sum)) || strings.ContainsAny(rest, "\r\n") {
		return sum, false
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(rest)
	if err != nil || len(raw) != len(sum) {
		return sum, false
	}
	return [sha256.Size]byte(raw), true
}

// CheckURL accepts an https URL as it may appear on the wire: an absolute URL with
// a host that is a DNS name or an IP address, an optional port, no user name, no
// query and no fragment, at most 2,048 characters. The error does not quote it.
func CheckURL(s string) error {
	if len(s) > MaxURL {
		return errors.New("the URL is too long")
	}
	u, err := url.Parse(s)
	if err != nil {
		return errors.New("not a URL")
	}
	switch {
	case u.Scheme != "https":
		return errors.New("the URL must start with https://")
	case u.User != nil:
		return errors.New("the URL must not hold a user name")
	case u.RawQuery != "" || u.ForceQuery || strings.Contains(s, "#"):
		return errors.New("the URL must not hold a query or fragment")
	}
	return checkHost(u)
}

func checkHost(u *url.URL) error {
	host := u.Hostname()
	if p := u.Port(); p != "" {
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 {
			return errors.New("the port is not valid")
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return errors.New("the port is empty")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Zone() != "" || addr.IsUnspecified() || addr.IsMulticast() {
			return errors.New("the address is not usable")
		}
		return nil
	}
	// ToLower makes an ASCII k of the Kelvin sign, so other characters are refused first.
	ascii := !strings.ContainsFunc(host, func(r rune) bool { return r > unicode.MaxASCII })
	if strings.HasPrefix(u.Host, "[") || !ascii || !ValidDomain(strings.ToLower(host)) {
		return errors.New("the host is not a DNS name or address")
	}
	return nil
}

// DefaultAPI returns the agent API URL on the same scheme, host and port as the
// DNS over HTTPS URL, and "" when dnsURL is not a URL.
func DefaultAPI(dnsURL string) string {
	u, err := url.Parse(dnsURL)
	if err != nil || u.Host == "" {
		return ""
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: BasePath}).String()
}

// SameOrigin reports whether two URLs have the same scheme, host and port. A
// missing port is the default of the scheme and the host is compared without case.
func SameOrigin(a, b string) bool {
	x, errX := url.Parse(a)
	y, errY := url.Parse(b)
	if errX != nil || errY != nil {
		return false
	}
	return strings.EqualFold(x.Scheme, y.Scheme) && strings.EqualFold(x.Hostname(), y.Hostname()) && port(x) == port(y)
}

func port(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return ""
}

// ValidDomain accepts a lower-case DNS name or suffix without a trailing dot, at
// most 253 characters, whose labels hold letters, digits, '-' and '_' and do not
// start or end with '-'. An internationalized name is written as xn--.
func ValidDomain(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for label := range strings.SplitSeq(s, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range []byte(label) {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
				return false
			}
		}
	}
	return true
}

// ValidInstance accepts 8 to 64 characters of A-Z a-z 0-9 and '-'.
func ValidInstance(s string) bool {
	return len(s) >= 8 && len(s) <= 64 && only(s, func(c byte) bool {
		return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-'
	})
}

// ValidEndpointID accepts a label [a-z0-9-]{1,32}.
func ValidEndpointID(s string) bool { return len(s) >= 1 && len(s) <= 32 && only(s, isSlug) }

// ValidName accepts the slug of a device: [a-z0-9-]{1,40} that starts and ends with
// a letter or a digit.
func ValidName(s string) bool {
	return len(s) >= 1 && len(s) <= MaxName && only(s, isSlug) && s[0] != '-' && s[len(s)-1] != '-'
}

// ValidTag accepts a config tag: 16 lower-case hexadecimal digits.
func ValidTag(s string) bool { return len(s) == 16 && only(s, isHex) }

func isSlug(c byte) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' }
func isHex(c byte) bool  { return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' }

func only(s string, ok func(byte) bool) bool {
	for i := range len(s) {
		if !ok(s[i]) {
			return false
		}
	}
	return true
}

func validDigest(s string) bool { return len(s) == hex.EncodedLen(sha256.Size) && only(s, isHex) }

// validID and validSecret repeat the rules of internal/devicecred, because each of
// the two packages imports only the standard library. TestCredentialRulesAgree
// compares them.
func validID(s string) bool {
	return len(s) == 12 && only(s, func(c byte) bool { return c >= 'a' && c <= 'z' || c >= '2' && c <= '7' })
}

func validSecret(s, prefix string) bool {
	return len(s) == 60 && strings.HasPrefix(s, prefix) && validID(s[4:16]) && s[16] == '_' && only(s[17:], func(c byte) bool {
		return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
	})
}

func validAddresses(list []string) bool {
	if len(list) > MaxEndpointAddress {
		return false
	}
	for _, s := range list {
		a, err := netip.ParseAddr(s)
		if err != nil || a.Zone() != "" || a.IsUnspecified() || a.IsMulticast() {
			return false
		}
	}
	return true
}
