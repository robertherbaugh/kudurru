// Package devicetls is the certificate of the devices listener
// (dev-docs/device-agent.md 7.2): a certificate authority derived from the
// encryption key, a server certificate signed by it, and the pins by which an agent
// recognizes the server.
//
// Every node of a cluster derives the same CA key, so every node has the same pins.
// The package never imports internal/license or ee/.
package devicetls

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/dnsserver/tlsreload"
)

// CAInfo is the HKDF info of the CA key: HKDF-SHA256 of the encryption key without a
// salt, 48 bytes read as a big-endian integer, modulo (n - 1), plus 1, is the P-256
// private key. Changing it breaks the pin of every enrolled device.
const CAInfo = deviceproto.InfoCA

// ServerName is a name in every derived server certificate, besides those of the
// endpoints. Agents check the key and not the name.
const ServerName = "devices.kudurru.invalid"

// The validity of the derived server certificate.
const (
	Lifetime    = 90 * 24 * time.Hour
	RenewBefore = 30 * 24 * time.Hour
)

const (
	// minKey is the shortest encryption key, as in internal/cluster/internalapi.
	minKey = 32
	// reloadEvery is how often a handshake looks at the owner's certificate files.
	reloadEvery = 30 * time.Second
	// retryEvery is the pause after a server certificate could not be made.
	retryEvery = time.Minute
)

var (
	// ErrNoKey means that there is neither an encryption key nor a certificate of the owner's own.
	ErrNoKey = errors.New("devicetls: no encryption key: the devices listener derives its certificate from it (KUDURRU_ENCRYPTION_KEY)")
	// ErrPinMismatch means that no certificate of the chain has a pinned key, or the server
	// certificate is not signed by the one that has. It is the pin_mismatch of
	// dev-docs/device-agent.md 5.5.
	ErrPinMismatch = errors.New("devicetls: the certificate does not match the pins of this server")
)

// Options configures the certificates of a node.
type Options struct {
	// Key is the encryption key, decoded, at least 32 bytes. Without it there are no
	// pins and no derived certificate.
	Key []byte
	// PreviousKey is KUDURRU_ENCRYPTION_KEY_PREVIOUS during a rotation. While it is
	// set, the chain is server certificate, new CA signed by the old CA, old CA, and
	// Pins returns both pins: agents with an old pin still accept the server.
	PreviousKey []byte
	// CertFile and KeyFile are listeners.devices.tls: the owner's own certificate
	// replaces the derived one and is read again when the files change. Both or
	// neither.
	CertFile, KeyFile string
	// Names returns the host names and addresses of all configured endpoints for the
	// derived certificate (EndpointNames); it is called for every handshake and must
	// not call back into Certificates. nil: none.
	Names func() []string
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Logger gets one line per new certificate and per failed reload; nil means
	// slog.Default.
	Logger *slog.Logger
}

// Certificates holds the certificate of the devices listener. It is safe for
// concurrent use.
type Certificates struct {
	names func() []string
	now   func() time.Time
	log   *slog.Logger
	pins  []string

	// files is the owner's own certificate, nil with the derived one.
	files     *tlsreload.Reloader
	nextCheck atomic.Int64 // Unix nanoseconds

	issuer *authority // of the server certificate; nil with files
	above  [][]byte   // the certificates that follow the server certificate

	mu        sync.Mutex
	leaf      *tls.Certificate
	leafNames []string
	retryAt   time.Time
}

// New derives the CA and makes the first server certificate. It returns ErrNoKey
// without a key and without files. With files alone it works and has no pins.
func New(opts Options) (*Certificates, error) {
	if (opts.CertFile == "") != (opts.KeyFile == "") {
		return nil, errors.New("devicetls: certFile and keyFile must be set together")
	}
	c := &Certificates{names: opts.Names, now: opts.Now, log: opts.Logger}
	if c.names == nil {
		c.names = func() []string { return nil }
	}
	if c.now == nil {
		c.now = time.Now
	}
	if c.log == nil {
		c.log = slog.Default()
	}

	var err error
	c.pins, err = Pins(opts.Key, opts.PreviousKey)
	if err != nil && (opts.CertFile == "" || !errors.Is(err, ErrNoKey)) {
		return nil, err
	}
	if opts.CertFile != "" {
		if c.files, err = tlsreload.New(opts.CertFile, opts.KeyFile, c.log); err != nil {
			return nil, fmt.Errorf("devicetls: the certificate of the devices listener: %w", err)
		}
		c.nextCheck.Store(c.now().Add(reloadEvery).UnixNano())
		return c, nil
	}
	if c.issuer, c.above, err = chainOf(opts.Key, opts.PreviousKey); err != nil {
		return nil, err
	}
	if _, err := c.derived(); err != nil {
		return nil, err
	}
	return c, nil
}

// GetCertificate returns the chain for a handshake: dnsserver.Spec.Certificates. It
// ignores the server name. It renews a derived certificate that ends within
// RenewBefore, or whose names are no longer those of Options.Names, and keeps the
// old one when that fails.
func (c *Certificates) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	if c.files == nil {
		return c.derived()
	}
	now := c.now().UnixNano()
	// One handshake reads the files again; the others do not wait for it. The
	// Reloader logs a failure and keeps the certificate it has.
	if next := c.nextCheck.Load(); now >= next && c.nextCheck.CompareAndSwap(next, now+int64(reloadEvery)) {
		_, _ = c.files.Reload()
	}
	return c.files.Certificate(), nil
}

// derived returns the present server certificate and makes a new one when it has to.
func (c *Certificates) derived() (*tls.Certificate, error) {
	names := certificateNames(c.names())
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.leaf != nil {
		// A certificate from the future was made before a wrong clock was put right.
		usable := now.Before(c.leaf.Leaf.NotAfter.Add(-RenewBefore)) && !now.Before(c.leaf.Leaf.NotBefore) && slices.Equal(names, c.leafNames)
		if usable || now.Before(c.retryAt) {
			return c.leaf, nil
		}
	}
	leaf, err := c.issuer.serverCertificate(names, now)
	if err != nil {
		if c.leaf == nil {
			return nil, err
		}
		c.retryAt = now.Add(retryEvery)
		c.log.Warn("the certificate of the devices listener was not renewed; the present one stays in use", "err", err)
		return c.leaf, nil
	}
	leaf.Certificate = append(leaf.Certificate, c.above...)
	c.leaf, c.leafNames, c.retryAt = leaf, names, time.Time{}
	c.log.Info("made a certificate for the devices listener", "names", names, "notAfter", leaf.Leaf.NotAfter, "pins", c.pins)
	return leaf, nil
}

// Pins returns the pins of the derived CAs as deviceproto writes them
// ("sha256/<base64>"), the present key first, then the previous one. They do not
// depend on CertFile, so that all nodes of a cluster send the same config whatever
// certificate their listeners use. The result is not to be modified.
func (c *Certificates) Pins() []string { return c.pins }

// Pins derives the pins of the keys without making a certificate, for a node whose
// devices listener does not run: Certificates.Pins of the same keys. previous may be
// nil.
func Pins(key, previous []byte) ([]string, error) {
	if len(key) == 0 {
		return nil, ErrNoKey
	}
	var pins []string
	for _, k := range [][]byte{key, previous} {
		if len(k) == 0 {
			continue
		}
		private, err := deriveKey(k)
		if err != nil {
			return nil, err
		}
		spki, err := x509.MarshalPKIXPublicKey(&private.PublicKey)
		if err != nil {
			return nil, fmt.Errorf("devicetls: encode the CA key: %w", err)
		}
		if pin := deviceproto.Pin(spki); !slices.Contains(pins, pin) {
			pins = append(pins, pin)
		}
	}
	return pins, nil
}

// Verify applies the trust rule "pin" of dev-docs/device-agent.md 5.5 to the
// certificates a server presented, its own first, as the setup check does (8.2) and
// in the same way as an agent: accept when the key of the server certificate is
// pinned, or when it is signed for server authentication by a presented certificate
// whose key is pinned. Neither names nor dates are checked. The error wraps
// ErrPinMismatch.
func Verify(chain []*x509.Certificate, pins []string) error {
	if len(chain) == 0 {
		return fmt.Errorf("%w: the server sent none", ErrPinMismatch)
	}
	if pinned(chain[0], pins) {
		return nil
	}
	// The dates do not count, and the verifier has no switch for that: it gets copies
	// that are valid for ever. Signatures are checked over the original bytes.
	undated := make([]*x509.Certificate, len(chain))
	for i, cert := range chain {
		c := *cert
		c.NotBefore, c.NotAfter = time.Unix(0, 0), time.Unix(1<<40, 0)
		undated[i] = &c
	}
	for i := 1; i < len(undated); i++ {
		if !pinned(undated[i], pins) {
			continue
		}
		roots, intermediates := x509.NewCertPool(), x509.NewCertPool()
		roots.AddCert(undated[i])
		for j, cert := range undated[1:] {
			if j+1 != i {
				intermediates.AddCert(cert)
			}
		}
		if _, err := undated[0].Verify(x509.VerifyOptions{
			Roots: roots, Intermediates: intermediates, CurrentTime: time.Unix(1, 0),
			KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}); err == nil {
			return nil
		}
	}
	return ErrPinMismatch
}

func pinned(cert *x509.Certificate, pins []string) bool {
	return slices.Contains(pins, deviceproto.Pin(cert.RawSubjectPublicKeyInfo))
}
