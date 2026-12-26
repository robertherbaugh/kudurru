package devicetls

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// The CA is valid for a fixed time, so that its certificate has the same bytes on
// every node and after every start. Agents do not look at the dates.
var (
	caNotBefore = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	caNotAfter  = time.Date(2125, 1, 1, 0, 0, 0, 0, time.UTC)
)

// clockSkew is how far a server certificate reaches into the past.
const clockSkew = 5 * time.Minute

// authority is a derived CA.
type authority struct {
	key  *ecdsa.PrivateKey
	cert *x509.Certificate // signed by itself
}

// deriveKey is the CA key of dev-docs/device-agent.md 7.2. P-256 and not Ed25519,
// because the systems of native DNS profiles can trust such a CA if an owner
// installs it.
func deriveKey(key []byte) (*ecdsa.PrivateKey, error) {
	if len(key) < minKey {
		return nil, fmt.Errorf("devicetls: the encryption key has %d bytes, want at least %d", len(key), minKey)
	}
	seed, err := hkdf.Key(sha256.New, key, nil, CAInfo, 48)
	if err != nil {
		return nil, fmt.Errorf("devicetls: derive the CA key: %w", err)
	}
	one := big.NewInt(1)
	d := new(big.Int).SetBytes(seed)
	d.Mod(d, new(big.Int).Sub(elliptic.P256().Params().N, one))
	d.Add(d, one)
	private, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), d.FillBytes(make([]byte, 32)))
	if err != nil {
		return nil, fmt.Errorf("devicetls: derive the CA key: %w", err)
	}
	return private, nil
}

func newAuthority(key []byte) (*authority, error) {
	private, err := deriveKey(key)
	if err != nil {
		return nil, err
	}
	a := &authority{key: private}
	if a.cert, err = a.certify(a); err != nil {
		return nil, err
	}
	return a, nil
}

// certify returns the certificate of a's key that issuer signs; a itself for the
// self-signed one.
func (a *authority) certify(issuer *authority) (*x509.Certificate, error) {
	spki, err := x509.MarshalPKIXPublicKey(&a.key.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("devicetls: encode the CA key: %w", err)
	}
	id := sha256.Sum256(spki)
	template := &x509.Certificate{
		SerialNumber: new(big.Int).SetBytes(id[:16]),
		// The two CAs of a rotation have different names, or a verifier could mistake
		// one for the other.
		Subject:               pkix.Name{CommonName: "kudurru devices CA " + hex.EncodeToString(id[:4]), Organization: []string{"kudurru"}},
		NotBefore:             caNotBefore,
		NotAfter:              caNotAfter,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		// One CA below it: that of the next encryption key.
		MaxPathLen:   1,
		SubjectKeyId: id[:20],
	}
	parent := template
	if issuer != a {
		parent = issuer.cert
	}
	// Without a random source the signature is deterministic (RFC 6979).
	der, err := x509.CreateCertificate(nil, template, parent, &a.key.PublicKey, issuer.key)
	if err != nil {
		return nil, fmt.Errorf("devicetls: make the CA certificate: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("devicetls: make the CA certificate: %w", err)
	}
	return cert, nil
}

// chainOf returns the CA that signs the server certificate and what is presented
// above it: the CA, or during a rotation the new CA signed by the old one, and the
// old one. An agent that has only the old pin finds its key at the end of that
// chain, and one that has only the new pin finds it in the middle.
func chainOf(key, previous []byte) (*authority, [][]byte, error) {
	issuer, err := newAuthority(key)
	if err != nil {
		return nil, nil, err
	}
	if len(previous) == 0 {
		return issuer, [][]byte{issuer.cert.Raw}, nil
	}
	old, err := newAuthority(previous)
	if err != nil {
		return nil, nil, err
	}
	if old.key.Equal(issuer.key) {
		return issuer, [][]byte{issuer.cert.Raw}, nil
	}
	cross, err := issuer.certify(old)
	if err != nil {
		return nil, nil, err
	}
	return issuer, [][]byte{cross.Raw, old.cert.Raw}, nil
}

// serverCertificate makes a server certificate for names, which certificateNames
// returned, with a new key that never leaves the memory.
func (a *authority) serverCertificate(names []string, now time.Time) (*tls.Certificate, error) {
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("devicetls: make a server key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, fmt.Errorf("devicetls: make a serial number: %w", err)
	}
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "kudurru devices", Organization: []string{"kudurru"}},
		NotBefore:    now.Add(-clockSkew),
		NotAfter:     now.Add(Lifetime),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, name := range names {
		if ip, err := netip.ParseAddr(name); err == nil {
			template.IPAddresses = append(template.IPAddresses, net.IP(ip.AsSlice()))
		} else {
			template.DNSNames = append(template.DNSNames, name)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, a.cert, &private.PublicKey, a.key)
	if err != nil {
		return nil, fmt.Errorf("devicetls: make a server certificate: %w", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("devicetls: make a server certificate: %w", err)
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: private, Leaf: leaf}, nil
}

// certificateNames returns ServerName and the usable ones of names, in a fixed order
// and each once. What is neither a DNS name nor an address is left out: a mistake in
// one endpoint must not stop the listener.
func certificateNames(names []string) []string {
	out := []string{ServerName}
	for _, name := range names {
		if ip, err := netip.ParseAddr(strings.Trim(name, "[]")); err == nil {
			if ip.Zone() == "" {
				out = append(out, ip.Unmap().String())
			}
			continue
		}
		if name = strings.TrimSuffix(strings.ToLower(name), "."); deviceproto.ValidDomain(name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// EndpointNames returns what Options.Names has to return: the hosts of both URLs and
// the fixed addresses of all endpoints (config.Config DeviceEndpoints).
func EndpointNames(endpoints []deviceproto.Endpoint) []string {
	var out []string
	for _, e := range endpoints {
		for _, raw := range []string{e.DNS, e.API} {
			if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
				out = append(out, u.Hostname())
			}
		}
		out = append(out, e.Addresses...)
	}
	return out
}
