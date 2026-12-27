package deviceproto

import (
	"encoding/base64"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The two prefixes of an enrollment link (dev-docs/device-agent.md 5.3). The
// number in BundlePrefix is the bundle format. No program registers the scheme
// kudurru-agent: a web page could otherwise offer a stranger's DNS server with
// one click.
const (
	LinkPrefix   = "kudurru-agent://enroll#"
	BundlePrefix = "kdl1_"
)

// Errors of ParseBundle. None of them contains a part of the link, which holds a
// secret.
var (
	// ErrBundle is wrapped when the text is no enrollment link.
	ErrBundle = errors.New("this is not a kudurru enrollment link")
	// ErrBundleNewer is returned for a link with another bundle format.
	ErrBundleNewer = errors.New("this link needs a newer agent")
)

// Bundle is the content of an enrollment link: which server it is, how to reach
// and prove it, and at most one secret. The short JSON names keep the link short.
type Bundle struct {
	// Instance is the instance of the server (Hello.Instance).
	Instance string `json:"i"`
	// Token is an enrollment token (devicecred.NewToken); Credential is a ready
	// agent credential, only for static nodes, and the agent then skips the
	// enrollment. At most one of them is set. With neither, the agent starts a
	// browser enrollment and the bundle holds no secret.
	Token      string `json:"t,omitempty"`
	Credential string `json:"c,omitempty"`
	// Pins are key pins (Pin); needed when an endpoint uses TrustPin.
	Pins []string `json:"p,omitempty"`
	// Endpoints are 1 to 8 in the order to try.
	Endpoints []BundleEndpoint `json:"e"`
	// ExpiresAt is the Unix time after which the server refuses Token, 0 for none.
	// The agent shows it and does not enforce it.
	ExpiresAt int64 `json:"x,omitempty"`
}

// BundleEndpoint is one endpoint in a bundle.
type BundleEndpoint struct {
	ID  string `json:"n"`
	DNS string `json:"d"`
	// API is left out when it is DefaultAPI of DNS.
	API       string   `json:"a,omitempty"`
	Addresses []string `json:"b,omitempty"`
	Trust     Trust    `json:"u"`
	Scope     Scope    `json:"s"`
}

// NewBundle makes the bundle of a server from its resolved endpoints
// (config.Devices DeviceEndpoints). The caller sets Token and ExpiresAt, or
// Credential.
func NewBundle(instance string, pins []string, endpoints []Endpoint) Bundle {
	b := Bundle{Instance: instance, Pins: slices.Clone(pins)}
	for _, e := range endpoints {
		out := BundleEndpoint{ID: e.ID, DNS: e.DNS, Addresses: slices.Clone(e.Addresses), Trust: e.Trust, Scope: e.Scope}
		if e.API != DefaultAPI(e.DNS) {
			out.API = e.API
		}
		b.Endpoints = append(b.Endpoints, out)
	}
	return b
}

// Resolve returns the endpoints as in a Config: API filled in and Addresses never
// nil.
func (b Bundle) Resolve() []Endpoint {
	out := make([]Endpoint, 0, len(b.Endpoints))
	for _, e := range b.Endpoints {
		ep := Endpoint{ID: e.ID, DNS: e.DNS, API: e.API, Addresses: append([]string{}, e.Addresses...), Trust: e.Trust, Scope: e.Scope}
		if ep.API == "" {
			ep.API = DefaultAPI(e.DNS)
		}
		out = append(out, ep)
	}
	return out
}

// Validate checks the rules of 5.3. Its error names the part and never the value.
func (b Bundle) Validate() error {
	switch {
	case !ValidInstance(b.Instance):
		return errors.New("the instance is not valid")
	case b.Token != "" && b.Credential != "":
		return errors.New("a token and a credential exclude each other")
	case b.Token != "" && !validSecret(b.Token, "kde_"):
		return errors.New("the token is not valid")
	case b.Credential != "" && !validSecret(b.Credential, "kdd_"):
		return errors.New("the credential is not valid")
	case len(b.Pins) > MaxPins:
		return fmt.Errorf("more than %d pins", MaxPins)
	case len(b.Endpoints) == 0 || len(b.Endpoints) > MaxEndpoints:
		return fmt.Errorf("a link needs 1 to %d endpoints", MaxEndpoints)
	case b.ExpiresAt < 0:
		return errors.New("the expiry is not valid")
	}
	for _, p := range b.Pins {
		if _, ok := ParsePin(p); !ok {
			return errors.New("a pin is not valid")
		}
	}
	seen := map[string]bool{}
	for _, e := range b.Resolve() {
		if err := e.Validate(); err != nil {
			return errors.New("an endpoint is not valid")
		}
		if seen[e.ID] {
			return errors.New("an endpoint is listed twice")
		}
		seen[e.ID] = true
		if e.Trust == TrustPin && len(b.Pins) == 0 {
			return errors.New("an endpoint needs a pin")
		}
	}
	return nil
}

// Encode returns the bundle as text: BundlePrefix and base64url of compact JSON.
// It refuses what ParseBundle would refuse.
func (b Bundle) Encode() (string, error) {
	if err := b.Validate(); err != nil {
		return "", fmt.Errorf("deviceproto: bundle: %w", err)
	}
	raw, err := Encode(b)
	if err != nil {
		return "", err
	}
	s := BundlePrefix + base64.RawURLEncoding.EncodeToString(raw)
	if len(s) > MaxBundleBytes-len(LinkPrefix) {
		return "", fmt.Errorf("deviceproto: bundle: longer than %d bytes", MaxBundleBytes)
	}
	return s, nil
}

// Link returns the enrollment link for a bundle that Encode returned. It holds
// only characters that no shell treats specially inside single quotes.
func Link(encoded string) string { return LinkPrefix + encoded }

// ParseBundle reads an enrollment link or a bare bundle. White space and a byte
// order mark around it are ignored. The error is ErrBundleNewer for another
// bundle format, else it wraps ErrBundle; neither contains a part of the text.
func ParseBundle(text string) (Bundle, error) {
	if len(text) > MaxBundleBytes {
		return Bundle{}, fmt.Errorf("%w: longer than %d bytes", ErrBundle, MaxBundleBytes)
	}
	text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "\ufeff"))
	text = strings.TrimPrefix(text, LinkPrefix)
	encoded, ok := strings.CutPrefix(text, BundlePrefix)
	if !ok {
		if otherFormat(text) {
			return Bundle{}, ErrBundleNewer
		}
		return Bundle{}, ErrBundle
	}
	// The decoder of the standard library skips line breaks inside the text.
	if strings.ContainsAny(encoded, "\r\n") {
		return Bundle{}, fmt.Errorf("%w: a line break is in the middle of it", ErrBundle)
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return Bundle{}, fmt.Errorf("%w: it is damaged or not complete", ErrBundle)
	}
	var b Bundle
	if err := json.Unmarshal(raw, &b, json.RejectUnknownMembers(true)); err != nil {
		// The error of the decoder can quote a field name, but not a value.
		return Bundle{}, fmt.Errorf("%w: its content is not valid", ErrBundle)
	}
	if err := b.Validate(); err != nil {
		return Bundle{}, fmt.Errorf("%w: %w", ErrBundle, err)
	}
	return b, nil
}

// otherFormat recognizes kdl<number>_ with a number other than 1.
func otherFormat(text string) bool {
	rest, ok := strings.CutPrefix(text, "kdl")
	if !ok {
		return false
	}
	number, _, ok := strings.Cut(rest, "_")
	return ok && number != "" && len(number) < 10 && strings.Trim(number, "0123456789") == ""
}
