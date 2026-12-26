package devicetls

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// vectorPin is the pin of the encryption key 000102...1e1f (7.2).
const vectorPin = "sha256/ZX9bW/aC4RkfWwf9CpQ6Jbh12SyHGhUxOGJRJLIyvdI="

func vectorKey() []byte {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	return key
}

func otherKey(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

func newClock() *clock { return &clock{t: time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)} }

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func parse(t *testing.T, c *tls.Certificate) []*x509.Certificate {
	t.Helper()
	var chain []*x509.Certificate
	for _, der := range c.Certificate {
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		chain = append(chain, cert)
	}
	return chain
}

func present(t *testing.T, c *Certificates) []*x509.Certificate {
	t.Helper()
	cert, err := c.GetCertificate(nil)
	if err != nil {
		t.Fatal(err)
	}
	return parse(t, cert)
}

func TestPinVector(t *testing.T) {
	pins, err := Pins(vectorKey(), nil)
	if err != nil || !slices.Equal(pins, []string{vectorPin}) {
		t.Fatalf("pins %v, %v", pins, err)
	}
	both, err := Pins(vectorKey(), otherKey(7))
	if err != nil || len(both) != 2 || both[0] != vectorPin || both[1] == vectorPin {
		t.Errorf("during a rotation: %v, %v", both, err)
	}
	if same, err := Pins(vectorKey(), vectorKey()); err != nil || len(same) != 1 {
		t.Errorf("the same key twice: %v, %v", same, err)
	}
	if _, err := Pins(nil, vectorKey()); !errors.Is(err, ErrNoKey) {
		t.Errorf("without a key: %v", err)
	}
	if _, err := Pins([]byte("short"), nil); err == nil || strings.Contains(err.Error(), "short") {
		t.Errorf("a short key: %v", err)
	}
}

// Two nodes with the same key present the same CA, byte for byte.
func TestCAIsTheSameOnEveryNode(t *testing.T) {
	a, err := New(Options{Key: vectorKey(), PreviousKey: otherKey(7), Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(Options{Key: vectorKey(), PreviousKey: otherKey(7), Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	x, y := present(t, a), present(t, b)
	if len(x) != 3 || !x[1].Equal(y[1]) || !x[2].Equal(y[2]) || x[0].Equal(y[0]) {
		t.Errorf("chains of %d and %d certificates differ above the server certificate", len(x), len(y))
	}
	if !slices.Equal(a.Pins(), b.Pins()) || a.files != nil {
		t.Error("pins differ")
	}
}

// The logger is the one of the devices listener and says so already: a second "component"
// in the same line is an error to some readers of JSON.
func TestLogLineNamesItsComponentOnce(t *testing.T) {
	var out bytes.Buffer
	if _, err := New(Options{Key: vectorKey(), Logger: slog.New(slog.NewJSONHandler(&out, nil)).With("component", "devices")}); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String(), `"component"`); n != 1 || strings.Count(out.String(), "\n") != 1 {
		t.Errorf("%d components: %s", n, out.String())
	}
}

func TestServerCertificate(t *testing.T) {
	clock := newClock()
	names := []string{"DNS.home.example.", "192.168.1.10", "[2001:db8::1]", "not a name", "fe80::1%eth0", "192.168.1.10"}
	c, err := New(Options{Key: vectorKey(), Now: clock.now, Names: func() []string { return names }, Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	chain := present(t, c)
	if len(chain) != 2 {
		t.Fatalf("%d certificates", len(chain))
	}
	leaf := chain[0]
	if !slices.Equal(leaf.DNSNames, []string{ServerName, "dns.home.example"}) || len(leaf.IPAddresses) != 2 {
		t.Errorf("names %v %v", leaf.DNSNames, leaf.IPAddresses)
	}
	for _, name := range []string{ServerName, "dns.home.example", "192.168.1.10", "2001:db8::1"} {
		if err := leaf.VerifyHostname(name); err != nil {
			t.Error(err)
		}
	}
	if !leaf.NotAfter.Equal(clock.now().Add(Lifetime)) || leaf.IsCA {
		t.Errorf("valid until %s, CA %v", leaf.NotAfter, leaf.IsCA)
	}
	// An owner may install the CA in a system; the certificate then verifies there with
	// names and dates.
	roots := x509.NewCertPool()
	roots.AddCert(chain[1])
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "dns.home.example", CurrentTime: clock.now()}); err != nil {
		t.Error(err)
	}
}

func TestRenewal(t *testing.T) {
	clock := newClock()
	start := clock.now()
	names := []string{"a.example"}
	c, err := New(Options{Key: vectorKey(), Now: clock.now, Names: func() []string { return names }, Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	first := present(t, c)[0]
	clock.set(start.Add(Lifetime - RenewBefore - time.Second))
	if !present(t, c)[0].Equal(first) {
		t.Error("renewed too early")
	}
	clock.set(start.Add(Lifetime - RenewBefore))
	second := present(t, c)[0]
	if second.Equal(first) {
		t.Error("not renewed 30 days before the end")
	}
	names = []string{"a.example", "b.example"}
	third := present(t, c)[0]
	if third.Equal(second) || !slices.Contains(third.DNSNames, "b.example") {
		t.Error("a new endpoint is not in the certificate")
	}
	// The clock was wrong at the start and is put right.
	clock.set(start.Add(-365 * 24 * time.Hour))
	if past := present(t, c)[0]; past.Equal(third) || past.NotBefore.After(clock.now()) {
		t.Error("the certificate is from the future")
	}
}

func TestWithoutKeyAndFiles(t *testing.T) {
	if _, err := New(Options{Logger: quiet()}); !errors.Is(err, ErrNoKey) {
		t.Errorf("no key: %v", err)
	}
	if _, err := New(Options{Key: vectorKey(), CertFile: "x", Logger: quiet()}); err == nil {
		t.Error("a certificate file without a key file was accepted")
	}
	if _, err := New(Options{Key: []byte("short"), Logger: quiet()}); err == nil {
		t.Error("a short key was accepted")
	}
}

// The owner's own certificate is used and read again; the pins stay those of the key.
func TestOwnCertificate(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	write := func(name string) {
		t.Helper()
		private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{name}, NotAfter: time.Now().Add(time.Hour)},
			&x509.Certificate{Subject: pkix.Name{CommonName: "own"}}, &private.PublicKey, private)
		if err != nil {
			t.Fatal(err)
		}
		pkcs8, err := x509.MarshalPKCS8PrivateKey(private)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(
			os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600),
			os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	write("one.example")
	clock := newClock()
	c, err := New(Options{Key: vectorKey(), CertFile: certFile, KeyFile: keyFile, Now: clock.now, Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	if c.files == nil || !slices.Equal(c.Pins(), []string{vectorPin}) {
		t.Errorf("own files %v, pins %v", c.files != nil, c.Pins())
	}
	write("two.example")
	if got := present(t, c)[0].DNSNames; got[0] != "one.example" {
		t.Errorf("read again at once: %v", got)
	}
	clock.set(clock.now().Add(reloadEvery))
	if got := present(t, c)[0].DNSNames; got[0] != "two.example" {
		t.Errorf("not read again: %v", got)
	}
	if err := os.WriteFile(certFile, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	clock.set(clock.now().Add(reloadEvery))
	if got := present(t, c)[0].DNSNames; got[0] != "two.example" {
		t.Errorf("a broken file replaced the certificate: %v", got)
	}

	alone, err := New(Options{CertFile: certFile + "x", KeyFile: keyFile, Logger: quiet()})
	if err == nil {
		t.Errorf("a missing file was accepted: %v", alone)
	}
	write("three.example")
	if alone, err = New(Options{CertFile: certFile, KeyFile: keyFile, Logger: quiet()}); err != nil || len(alone.Pins()) != 0 {
		t.Errorf("files without a key: %v", err)
	}
}

// An agent knows one pin, that of the time it enrolled.
func TestVerify(t *testing.T) {
	oldPins, _ := Pins(otherKey(7), nil)
	c, err := New(Options{Key: vectorKey(), PreviousKey: otherKey(7), Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	rotating := present(t, c)
	stranger, err := New(Options{Key: otherKey(9), Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	foreign := present(t, stranger)
	longAgo := &clock{t: time.Date(1999, 1, 1, 0, 0, 0, 0, time.UTC)}
	c, err = New(Options{Key: vectorKey(), Now: longAgo.now, Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	dated := present(t, c)

	// A certificate that the CA signed for something else than a server.
	issuer, err := newAuthority(vectorKey())
	if err != nil {
		t.Fatal(err)
	}
	private, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(3), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}, issuer.cert, &private.PublicKey, issuer.key)
	if err != nil {
		t.Fatal(err)
	}
	client, _ := x509.ParseCertificate(der)

	for name, tc := range map[string]struct {
		chain []*x509.Certificate
		pins  []string
		ok    bool
	}{
		"present pin":                        {rotating, []string{vectorPin}, true},
		"old pin":                            {rotating, oldPins, true},
		"both pins":                          {rotating, append([]string{vectorPin}, oldPins...), true},
		"certificates in another order":      {[]*x509.Certificate{rotating[0], rotating[2], rotating[1]}, oldPins, true},
		"expired long ago":                   {dated, []string{vectorPin}, true},
		"server key pinned":                  {foreign[:1], []string{deviceproto.Pin(foreign[0].RawSubjectPublicKeyInfo)}, true},
		"stranger":                           {foreign, []string{vectorPin}, false},
		"stranger who appends the right CA":  {append(slices.Clone(foreign), rotating[1], rotating[2]), append([]string{vectorPin}, oldPins...), false},
		"old CA without the cross signature": {[]*x509.Certificate{rotating[0], rotating[2]}, oldPins, false},
		"not for server authentication":      {[]*x509.Certificate{client, issuer.cert}, []string{vectorPin}, false},
		"no certificate":                     {nil, []string{vectorPin}, false},
		"no pins":                            {rotating, nil, false},
		"a pin that is none":                 {rotating, []string{"sha256/"}, false},
	} {
		err := Verify(tc.chain, tc.pins)
		if tc.ok && err != nil || !tc.ok && !errors.Is(err, ErrPinMismatch) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A real handshake: the chain of a rotation reaches a client that has only the old pin.
func TestHandshake(t *testing.T) {
	oldPins, _ := Pins(otherKey(7), nil)
	c, err := New(Options{Key: vectorKey(), PreviousKey: otherKey(7), Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: c.GetCertificate})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				_ = conn.(*tls.Conn).HandshakeContext(context.Background())
				_, _ = io.Copy(io.Discard, conn)
				_ = conn.Close()
			}(conn)
		}
	}()
	dial := func(pins []string) error {
		conn, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{
			ServerName:         "anything.example",
			InsecureSkipVerify: true, //nolint:gosec // G402: Verify checks the pin
			VerifyConnection:   func(s tls.ConnectionState) error { return Verify(s.PeerCertificates, pins) },
		})
		if err == nil {
			_ = conn.Close()
		}
		return err
	}
	if err := dial(oldPins); err != nil {
		t.Error(err)
	}
	if err := dial([]string{vectorPin}); err != nil {
		t.Error(err)
	}
	if err := dial([]string{"sha256/" + strings.Repeat("A", 43) + "="}); !errors.Is(err, ErrPinMismatch) {
		t.Errorf("another pin: %v", err)
	}
}

func TestConcurrentHandshakes(t *testing.T) {
	clock := newClock()
	c, err := New(Options{Key: vectorKey(), Now: clock.now, Names: func() []string { return []string{clock.now().Format("x150405.example")} }, Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for i := range 50 {
				clock.set(newClock().t.Add(time.Duration(i) * time.Second))
				if _, err := c.GetCertificate(&tls.ClientHelloInfo{ServerName: "x"}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
}

func TestEndpointNames(t *testing.T) {
	got := EndpointNames([]deviceproto.Endpoint{
		{DNS: "https://192.168.1.10:8443/dns-query", API: "https://192.168.1.10:8443/kudurru-agent/v1", Addresses: []string{}},
		{DNS: "https://dns.home.example/dns-query", API: "https://api.home.example/kudurru-agent/v1", Addresses: []string{"203.0.113.5"}},
		{DNS: "https://[2001:db8::1]:8443/dns-query"},
	})
	want := []string{"192.168.1.10", "192.168.1.10", "dns.home.example", "api.home.example", "203.0.113.5", "2001:db8::1"}
	if !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
}
