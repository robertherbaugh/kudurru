package config

import (
	"fmt"
	"net/netip"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
)

// APIListener is the HTTP API and UI listener (dev-docs/design-record.md §6.2,
// §10). Every key is hostOnly: a listener address or certificate path set
// through the API would be a privilege escalation.
type APIListener struct {
	Address string `koanf:"address" json:"address"`
	TLS     APITLS `koanf:"tls" json:"tls"`
	// PathPrefix mounts the API and UI below a reverse proxy path
	// ("/kudurru"); "" serves them at the root.
	PathPrefix string `koanf:"pathPrefix" json:"pathPrefix"`
	// TrustedProxies are the proxy addresses or CIDRs whose
	// X-Forwarded-For and X-Forwarded-Proto headers are believed.
	TrustedProxies []string `koanf:"trustedProxies" json:"trustedProxies"`
}

// APITLS configures TLS on the API listener.
type APITLS struct {
	// Auto is "selfsigned" (generate a certificate once into
	// <node.dataDir>/keys/) or "off"; ignored when CertFile is set.
	Auto     string `koanf:"auto" json:"auto"`
	CertFile string `koanf:"certFile" json:"certFile"`
	KeyFile  string `koanf:"keyFile" json:"keyFile"`
}

// API TLS modes accepted by listeners.api.tls.auto.
const (
	APITLSSelfSigned = "selfsigned"
	APITLSOff        = "off"
)

// Enabled reports whether the API listener terminates TLS.
func (t APITLS) Enabled() bool { return t.CertFile != "" || t.Auto == APITLSSelfSigned }

// validate checks the API listener keys the metadata cannot express.
func (l *APIListener) validate() []error {
	var errs []error
	if (l.TLS.CertFile == "") != (l.TLS.KeyFile == "") {
		errs = append(errs, fmt.Errorf("listeners.api.tls: certFile and keyFile must be set together"))
	}
	if p := l.PathPrefix; p != "" && (!strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") || strings.ContainsAny(p, "?#{} ")) {
		errs = append(errs, fmt.Errorf("listeners.api.pathPrefix: %q must start with / and not end with / (e.g. /kudurru)", p))
	}
	return errs
}

// Trusted proxy ranges wider than these are probably client networks and not
// only proxies.
const (
	minTrustedProxyBits4 = 16
	minTrustedProxyBits6 = 48
)

// WideTrustedProxies returns the trustedProxies entries wider than /16 (IPv4)
// or /48 (IPv6), as configured. Every address in an entry can choose its own
// client address with X-Forwarded-For, so a range that contains clients
// defeats the login limit per client and falsifies the audit log.
func (l *APIListener) WideTrustedProxies() []string {
	var wide []string
	for _, e := range l.TrustedProxies {
		p, err := ParsePrefixOrAddr(e)
		if err != nil {
			continue // Load refuses it
		}
		limit := minTrustedProxyBits6
		if p.Addr().Is4() {
			limit = minTrustedProxyBits4
		}
		if p.Bits() < limit {
			wide = append(wide, e)
		}
	}
	return wide
}

// ParsePrefixOrAddr parses "10.0.0.0/8" or "10.0.0.1" (returned as a
// single-address prefix).
func ParsePrefixOrAddr(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(s)
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%q is neither an address nor a CIDR", s)
	}
	a = a.Unmap()
	return netip.PrefixFrom(a, a.BitLen()), nil
}

// ExternalDNS configures the external-dns integration (§5.6, §9.6).
type ExternalDNS struct {
	Webhook ExternalDNSWebhook `koanf:"webhook" json:"webhook"`
	CRD     ExternalDNSCRD     `koanf:"crd" json:"crd"`
}

// ExternalZones enables the Kubernetes source adapter of external zones
// (D402): the elected replica reads Ingresses, Gateway API routes and
// LoadBalancer Services and maintains the record sets of every DNSZone of
// type external. The Kubernetes RBAC to read those kinds is separate (the
// Helm chart grants it only with externalZones.enabled).
type ExternalZones struct {
	Enabled bool `koanf:"enabled" json:"enabled"`
}

// ExternalDNSCRD reads external-dns objects without taking ownership of them.
// Generated DNSRecordSets remain in their source namespace.
type ExternalDNSCRD struct {
	Enabled      bool              `koanf:"enabled" json:"enabled"`
	Namespace    string            `koanf:"namespace" json:"namespace"`
	ZoneSelector map[string]string `koanf:"zoneSelector" json:"zoneSelector"`
}

// ExternalDNSWebhook is the in-process external-dns webhook provider.
type ExternalDNSWebhook struct {
	Enabled bool   `koanf:"enabled" json:"enabled"`
	Listen  string `koanf:"listen" json:"listen"`
	// TokenFile enables shared bearer authentication; empty keeps legacy clients compatible.
	// The file is read at startup, so changing its contents requires a restart.
	TokenFile string `koanf:"tokenFile" json:"tokenFile"`
	// Namespace receives the DNSRecordSets written for external-dns.
	Namespace string `koanf:"namespace" json:"namespace"`
	// ZoneSelector is a label selector on DNSZones; empty selects every
	// primary zone.
	ZoneSelector map[string]string `koanf:"zoneSelector" json:"zoneSelector"`
}

// validate checks the webhook keys.
func (e *ExternalDNS) validate() []error {
	var errs []error
	if e.CRD.Namespace != "" && len(validation.IsDNS1123Label(e.CRD.Namespace)) != 0 {
		errs = append(errs, fmt.Errorf("externalDNS.crd.namespace must be a Kubernetes namespace name"))
	}
	w := e.Webhook
	if !w.Enabled {
		return errs
	}
	if w.Listen == "" {
		errs = append(errs, fmt.Errorf("externalDNS.webhook.listen is required when the webhook is enabled"))
	}
	if w.Namespace == "" {
		errs = append(errs, fmt.Errorf("externalDNS.webhook.namespace is required when the webhook is enabled"))
	}
	return errs
}
