package pin

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

const host = "dns.home.example"

type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func sign(t *testing.T, template *x509.Certificate, key *ecdsa.PrivateKey, by *authority) *x509.Certificate {
	t.Helper()
	parent, signer := template, key
	if by != nil {
		parent, signer = by.cert, by.key
	}
	template.SerialNumber = big.NewInt(time.Now().UnixNano())
	der, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, signer)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func newCA(t *testing.T, name string, from, to time.Time) *authority {
	t.Helper()
	key := newKey(t)
	return &authority{key: key, cert: sign(t, caTemplate(name, from, to), key, nil)}
}

func caTemplate(name string, from, to time.Time) *x509.Certificate {
	return &x509.Certificate{
		Subject: pkix.Name{CommonName: name}, NotBefore: from, NotAfter: to,
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
}

func leafTemplate(from, to time.Time, usage x509.ExtKeyUsage) *x509.Certificate {
	return &x509.Certificate{
		Subject: pkix.Name{CommonName: "kudurru"}, DNSNames: []string{"devices.kudurru.invalid"}, NotBefore: from, NotAfter: to,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage},
	}
}

func pins(certs ...*x509.Certificate) []string {
	var out []string
	for _, c := range certs {
		out = append(out, deviceproto.Pin(c.RawSubjectPublicKeyInfo))
	}
	return out
}

func chain(key *ecdsa.PrivateKey, certs ...*x509.Certificate) tls.Certificate {
	c := tls.Certificate{PrivateKey: key}
	for _, x := range certs {
		c.Certificate = append(c.Certificate, x.Raw)
	}
	return c
}

// server accepts TLS connections with one certificate until the test ends.
func server(t *testing.T, cert tls.Certificate) string {
	t.Helper()
	l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	return l.Addr().String()
}

// connect does a handshake and one round trip, so that a session ticket has arrived.
func connect(t *testing.T, addr string, cfg *tls.Config) (resumed bool, err error) {
	t.Helper()
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", addr, cfg)
	if err != nil {
		return false, err
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Write([]byte("x")); err != nil {
		return false, err
	}
	if _, err := io.ReadFull(c, make([]byte, 1)); err != nil {
		return false, err
	}
	return c.ConnectionState().DidResume, nil
}

// TestChains holds the rule of 5.5 on eleven chains, each on a new and on a resumed
// session.
func TestChains(t *testing.T) {
	now := time.Now()
	from, to := now.Add(-time.Hour), now.Add(90*24*time.Hour)
	ca, other, next := newCA(t, "ca", from, to), newCA(t, "other", from, to), newCA(t, "next", from, to)
	key := newKey(t)
	leaf := func(by *authority, from, to time.Time, usage x509.ExtKeyUsage) *x509.Certificate {
		return sign(t, leafTemplate(from, to, usage), key, by)
	}
	const serverAuth = x509.ExtKeyUsageServerAuth
	good := leaf(ca, from, to, serverAuth)
	// The rotation of 7.2: the new authority signed by the old one, and the old one.
	cross := sign(t, caTemplate("next", from, to), next.key, ca)
	byNext := leaf(next, from, to, serverAuth)
	forged := leaf(other, from, to, serverAuth)
	self := sign(t, leafTemplate(from, to, serverAuth), key, nil)

	for _, c := range []struct {
		name  string
		chain []*x509.Certificate
		pins  []string
		ok    bool
	}{
		{"pinned authority", []*x509.Certificate{good, ca.cert}, pins(ca.cert), true},
		{"pinned key of the server itself", []*x509.Certificate{self}, pins(self), true},
		{"the clock of the laptop is behind", []*x509.Certificate{leaf(ca, now.Add(48*time.Hour), to, serverAuth), ca.cert}, pins(ca.cert), true},
		{"the clock of the server is behind", []*x509.Certificate{leaf(ca, now.Add(-9000*time.Hour), now.Add(-8000*time.Hour), serverAuth), ca.cert}, pins(ca.cert), true},
		{"old pin, new authority signed by the old one", []*x509.Certificate{byNext, cross, ca.cert}, pins(ca.cert), true},
		{"new pin, the same chain", []*x509.Certificate{byNext, cross, ca.cert}, pins(next.cert), true},
		{"old pin, the old authority is not sent any more", []*x509.Certificate{byNext, next.cert}, pins(ca.cert), false},
		{"the authority is not sent", []*x509.Certificate{good}, pins(ca.cert), false},
		{"a certificate for clients", []*x509.Certificate{leaf(ca, from, to, x509.ExtKeyUsageClientAuth), ca.cert}, pins(ca.cert), false},
		{"forged certificate with the real authority behind it", []*x509.Certificate{forged, ca.cert}, pins(ca.cert), false},
		{"somebody else's own certificate", []*x509.Certificate{sign(t, leafTemplate(from, to, serverAuth), key, nil)}, pins(other.cert), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			addr := server(t, chain(key, c.chain...))
			cfg := Pinned(host, c.pins)
			cfg.ClientSessionCache = tls.NewLRUClientSessionCache(4)
			_, err := connect(t, addr, cfg)
			if c.ok != (err == nil) || !c.ok && !errors.Is(err, ErrMismatch) {
				t.Fatalf("new session: %v", err)
			}
			// A session made while everything was trusted, and used with this rule.
			trusting := Pinned(host, pins(c.chain[0]))
			trusting.ClientSessionCache = cfg.ClientSessionCache
			if _, err := connect(t, addr, trusting); err != nil {
				t.Fatal(err)
			}
			var asked bool
			check := cfg.VerifyConnection
			cfg.VerifyConnection = func(cs tls.ConnectionState) error { asked = cs.DidResume; return check(cs) }
			_, err = connect(t, addr, cfg)
			// crypto/tls drops a session whose certificate has expired and shakes hands again.
			if expired := time.Now().After(c.chain[0].NotAfter); asked == expired {
				t.Fatalf("the second connection resumed the session: %v", asked)
			}
			if c.ok != (err == nil) || !c.ok && !errors.Is(err, ErrMismatch) {
				t.Fatalf("resumed session: %v", err)
			}
		})
	}
}

func TestPinnedNeedsAPin(t *testing.T) {
	key := newKey(t)
	self := sign(t, leafTemplate(time.Now(), time.Now().Add(time.Hour), x509.ExtKeyUsageServerAuth), key, nil)
	addr := server(t, chain(key, self))
	for _, list := range [][]string{nil, {"sha256/short"}, {""}} {
		if _, err := connect(t, addr, Pinned(host, list)); !errors.Is(err, ErrMismatch) {
			t.Errorf("%q: %v", list, err)
		}
	}
}

// TestWebPKI: the rule webpki checks root, name and dates, and a pin never helps it.
func TestWebPKI(t *testing.T) {
	now := time.Now()
	ca, key := newCA(t, "ca", now.Add(-time.Hour), now.Add(time.Hour)), newKey(t)
	roots := x509.NewCertPool()
	roots.AddCert(ca.cert)
	template := func(name string, from, to time.Time) *x509.Certificate {
		c := leafTemplate(from, to, x509.ExtKeyUsageServerAuth)
		c.DNSNames = []string{name}
		return sign(t, c, key, ca)
	}
	addr := server(t, chain(key, template(host, now.Add(-time.Hour), now.Add(time.Hour)), ca.cert))
	if _, err := connect(t, addr, WebPKI(host, roots)); err != nil {
		t.Error(err)
	}
	var unknown x509.UnknownAuthorityError
	if _, err := connect(t, addr, WebPKI(host, x509.NewCertPool())); !errors.As(err, &unknown) {
		t.Errorf("unknown root: %v", err)
	}
	var name x509.HostnameError
	if _, err := connect(t, addr, WebPKI("other.example", roots)); !errors.As(err, &name) {
		t.Errorf("another name: %v", err)
	}
	expired := server(t, chain(key, template(host, now.Add(-2*time.Hour), now.Add(-time.Hour)), ca.cert))
	var invalid x509.CertificateInvalidError
	if _, err := connect(t, expired, WebPKI(host, roots)); !errors.As(err, &invalid) || invalid.Reason != x509.Expired {
		t.Errorf("expired: %v", err)
	}
}

// TestLongChain: a hostile network knows the public key that is pinned and sends hundreds
// of certificates that hold it. Looking at them all would cost seconds of processor time at
// every attempt, so a chain beyond any real length is refused at once.
func TestLongChain(t *testing.T) {
	from, to := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	owner, thief := newCA(t, "kudurru", from, to), newCA(t, "kudurru", from, to)
	key := newKey(t)
	certs := []*x509.Certificate{sign(t, leafTemplate(from, to, x509.ExtKeyUsageServerAuth), key, thief)}
	for i := range 500 {
		template := caTemplate("kudurru", from, to)
		template.SerialNumber = big.NewInt(int64(i))
		der, err := x509.CreateCertificate(rand.Reader, template, thief.cert, &owner.key.PublicKey, thief.key)
		if err != nil {
			t.Fatal(err)
		}
		c, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		certs = append(certs, c)
	}
	addr := server(t, chain(key, certs...))
	began := time.Now()
	if _, err := connect(t, addr, Pinned("127.0.0.1", pins(owner.cert))); !errors.Is(err, ErrMismatch) {
		t.Fatalf("err = %v", err)
	}
	if took := time.Since(began); took > 500*time.Millisecond {
		t.Fatalf("the refusal took %v", took)
	}
}
