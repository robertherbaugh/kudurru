// Package pin is the trust rule of the agent (dev-docs/device-agent.md 5.5): how it
// proves the server before it sends a credential or a token.
//
// An endpoint has exactly one of two rules and never falls back from one to the other.
// There is no "accept anyway".
package pin

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"time"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// ErrMismatch is wrapped by the error of a handshake with a server whose key is not
// pinned: pin_mismatch.
var ErrMismatch = errors.New("the server does not have the expected key")

// Pinned returns the TLS configuration for the rule pin. serverName is the host of the
// URL and is sent as the server name; the rule compares neither it nor the validity
// dates, because the key is the identity: a small server without a clock battery, or a
// laptop whose clock is wrong, must not lock out its owner.
//
// The check runs in VerifyConnection, which crypto/tls also calls for a resumed session.
func Pinned(serverName string, pins []string) *tls.Config {
	want := map[[32]byte]bool{}
	for _, p := range pins {
		if sum, ok := deviceproto.ParsePin(p); ok {
			want[sum] = true
		}
	}
	c := base(serverName)
	c.InsecureSkipVerify = true //nolint:gosec // G402: VerifyConnection decides instead, on every connection
	c.VerifyConnection = func(cs tls.ConnectionState) error { return verify(cs.PeerCertificates, want) }
	return c
}

// WebPKI returns the TLS configuration for the rule webpki: roots of the operating
// system, host name and dates, as in a browser. roots is nil outside tests.
func WebPKI(serverName string, roots *x509.CertPool) *tls.Config {
	c := base(serverName)
	c.RootCAs = roots
	return c
}

// longestChain is the number of certificates that rule 2 looks at. A server sends two or
// three; a stranger who sends hundreds only wants to keep the processor busy.
const longestChain = 10

func base(serverName string) *tls.Config {
	return &tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"}}
}

// verify is the rule on a presented chain, the server's own certificate first.
func verify(chain []*x509.Certificate, want map[[32]byte]bool) error {
	if len(chain) == 0 {
		return ErrMismatch
	}
	leaf := chain[0]
	pinned := func(c *x509.Certificate) bool {
		sum, ok := deviceproto.ParsePin(deviceproto.Pin(c.RawSubjectPublicKeyInfo))
		return ok && want[sum]
	}
	// 1. The key of the server's own certificate. The handshake proved that the server
	// has the private key.
	if pinned(leaf) {
		return nil
	}
	if len(chain) > longestChain {
		return ErrMismatch
	}
	// 2. A pinned key further up, as the only root. Dates do not count, so the check
	// runs on copies that are always valid; the signatures cover the original bytes.
	timeless := make([]*x509.Certificate, len(chain))
	for i, c := range chain {
		forever := *c
		forever.NotBefore, forever.NotAfter = time.Unix(0, 0), time.Unix(1<<40, 0)
		timeless[i] = &forever
	}
	for i, root := range timeless[1:] {
		if !pinned(root) {
			continue
		}
		roots, others := x509.NewCertPool(), x509.NewCertPool()
		roots.AddCert(root)
		for j, c := range timeless[1:] {
			if i != j {
				others.AddCert(c)
			}
		}
		if _, err := timeless[0].Verify(x509.VerifyOptions{
			Roots: roots, Intermediates: others, CurrentTime: time.Unix(1<<30, 0),
			KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}); err == nil {
			return nil
		}
	}
	return ErrMismatch
}
