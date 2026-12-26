package agenttest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"time"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// keys are an authority and a certificate, as the devices listener derives them (7.2).
type keys struct {
	ca    *x509.Certificate
	key   *ecdsa.PrivateKey
	old   *keys // during a rotation of the encryption key
	leaf  tls.Certificate
	names []string
}

func newKeys() *keys {
	k := &keys{key: mustKey()}
	k.ca = mustSign(authority(), &k.key.PublicKey, authority(), k.key)
	k.issue(time.Now().Add(-time.Hour), time.Now().Add(90*24*time.Hour))
	return k
}

func authority() *x509.Certificate {
	return &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "kudurru devices"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(10 * 365 * 24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
}

func (k *keys) issue(from, to time.Time) {
	key := mustKey()
	t := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "devices.kudurru.invalid"}, NotBefore: from, NotAfter: to,
		DNSNames: append([]string{"devices.kudurru.invalid"}, k.names...), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	leaf := mustSign(t, &key.PublicKey, k.ca, k.key)
	k.leaf = tls.Certificate{Certificate: [][]byte{leaf.Raw}, PrivateKey: key}
	if k.old != nil {
		cross := mustSign(authority(), &k.key.PublicKey, k.old.ca, k.old.key)
		k.leaf.Certificate = append(k.leaf.Certificate, cross.Raw, k.old.ca.Raw)
		return
	}
	k.leaf.Certificate = append(k.leaf.Certificate, k.ca.Raw)
}

func (k *keys) pins() []string {
	out := []string{deviceproto.Pin(k.ca.RawSubjectPublicKeyInfo)}
	if k.old != nil {
		out = append(out, deviceproto.Pin(k.old.ca.RawSubjectPublicKeyInfo))
	}
	return out
}

func mustKey() *ecdsa.PrivateKey {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	return k
}

func mustSign(t *x509.Certificate, public *ecdsa.PublicKey, parent *x509.Certificate, by *ecdsa.PrivateKey) *x509.Certificate {
	der, err := x509.CreateCertificate(rand.Reader, t, parent, public, by)
	if err != nil {
		panic(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		panic(err)
	}
	return c
}

// TLS returns the configuration of the listener; it follows RotateKey and SetCertificate.
func (s *Server) TLS() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"},
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			leaf := s.keys.leaf
			return &leaf, nil
		},
	}
}

// RotateKey gives the server another encryption key. With overlap it presents a chain
// that old and new pins accept; without one, old pins fail.
func (s *Server) RotateKey(overlap bool) {
	s.change(func() {
		k := &keys{key: mustKey(), names: s.keys.names}
		k.ca = mustSign(authority(), &k.key.PublicKey, authority(), k.key)
		if overlap {
			k.old = &keys{ca: s.keys.ca, key: s.keys.key}
		}
		k.issue(time.Now().Add(-time.Hour), time.Now().Add(90*24*time.Hour))
		s.keys = k
	})
}

// SetCertificate issues a certificate for names and a time, for the rule webpki.
func (s *Server) SetCertificate(from, to time.Time, names ...string) {
	s.change(func() {
		s.keys.names = names
		s.keys.issue(from, to)
	})
}

// Roots is the pool that makes the server's certificate valid for the rule webpki.
func (s *Server) Roots() *x509.CertPool {
	s.mu.Lock()
	defer s.mu.Unlock()
	pool := x509.NewCertPool()
	pool.AddCert(s.keys.ca)
	return pool
}

// Pins are the present key pins.
func (s *Server) Pins() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.keys.pins()
}
