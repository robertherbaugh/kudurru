package devicetls

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"math/big"
	"slices"
	"testing"
)

// signed makes a server certificate that this key signs in the name of issuer.
func signed(t *testing.T, issuer *x509.Certificate, key crypto.Signer, ca bool) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(7), IsCA: ca, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if ca {
		template.KeyUsage |= x509.KeyUsageCertSign
	}
	der, err := x509.CreateCertificate(rand.Reader, template, issuer, &private.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return c, private
}

// TestStolenKeys: what a thief of one key can prove to an agent.
func TestStolenKeys(t *testing.T) {
	server, err := New(Options{Key: vectorKey(), PreviousKey: otherKey(7), Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	chain := present(t, server)
	held, err := server.GetCertificate(nil)
	if err != nil {
		t.Fatal(err)
	}
	oldPins, err := Pins(otherKey(7), nil)
	if err != nil {
		t.Fatal(err)
	}

	// The key of the server certificate is on every node. It signs nothing.
	leaf, _ := signed(t, chain[0], held.PrivateKey.(crypto.Signer), false)
	// Nor does a certificate that the thief calls an authority.
	authority, key := signed(t, chain[0], held.PrivateKey.(crypto.Signer), true)
	below, _ := signed(t, authority, key, false)
	// The key from before the rotation proves nothing to an agent with the present pin.
	retired, err := New(Options{Key: otherKey(7), Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	old := present(t, retired)

	for name, chain := range map[string][]*x509.Certificate{
		"signed by the server certificate":            append([]*x509.Certificate{leaf}, chain...),
		"below an authority of the server":            append([]*x509.Certificate{below, authority}, chain...),
		"the old key":                                 old,
		"the old key with the cross certificate":      append(slices.Clone(old), chain[1:]...),
		"the authority itself, without its signature": append([]*x509.Certificate{leaf}, chain[1:]...),
	} {
		if err := Verify(chain, []string{vectorPin}); !errors.Is(err, ErrPinMismatch) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, chain := range map[string][]*x509.Certificate{
		"signed by the server certificate": append([]*x509.Certificate{leaf}, chain...),
		"below an authority of the server": append([]*x509.Certificate{below, authority}, chain...),
	} {
		if err := Verify(chain, oldPins); !errors.Is(err, ErrPinMismatch) {
			t.Errorf("%s, old pin: %v", name, err)
		}
	}
}

// TestSameKeyTwice: an administrator who leaves the previous key equal to the present
// one gets one pin and a chain that works.
func TestSameKeyTwice(t *testing.T) {
	pins, err := Pins(vectorKey(), vectorKey())
	if err != nil || !slices.Equal(pins, []string{vectorPin}) {
		t.Errorf("pins %v, %v", pins, err)
	}
	c, err := New(Options{Key: vectorKey(), PreviousKey: vectorKey(), Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.Pins(), pins) {
		t.Errorf("pins %v", c.Pins())
	}
	if err := Verify(present(t, c), pins); err != nil {
		t.Error(err)
	}
}
