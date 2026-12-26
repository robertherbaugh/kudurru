package proxyproto

import (
	"bytes"
	"errors"
	"net/netip"
	"strings"
	"testing"

	"github.com/robertherbaugh/kudurru/internal/devicecred"
)

// The vectors of dev-docs/device-agent.md 5.2.
const (
	headerCredential = "kdd_k7q2mfa5xw3c_ICEiIyQlJicoKSorLC0uLzAxMjM0NTY3ODk6Ozw9Pj8" //nolint:gosec // a published vector
	pathCredential   = "kdd-p3xw6rbn2kfa-qcayfa4eqwdipcejrkfyzdmor6ijdeut"            //nolint:gosec // a published vector
)

// Every rule of dev-docs/device-agent.md 5.13 for the backend, over UDP and TCP.
func TestDeviceIdentity(t *testing.T) {
	trusted, err := NewPolicy([]string{dnsdistA.Addr().String()}, testSecret)
	if err != nil {
		t.Fatal(err)
	}
	loopback, err := NewPolicy([]string{"127.0.0.1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	type tlv struct {
		typ   uint8
		value string
	}
	device := func(v string) tlv { return tlv{TLVTypeDevice, v} }
	label := func(v string) tlv { return tlv{TLVTypeClientID, v} }
	fromHeader, _ := devicecred.FromHeaderValue(headerCredential)
	fromPath, _, _ := devicecred.FromLabel(pathCredential)
	for _, tc := range []struct {
		name     string
		policy   *Policy
		peer     netip.AddrPort
		command  Command
		noSecret bool
		tlvs     []tlv
		want     Identity
		drop     Reason
	}{
		{name: "nothing"},
		{name: "client ID", tlvs: []tlv{label("Phone")}, want: Identity{ClientID: "phone"}},
		{name: "credential", tlvs: []tlv{device(headerCredential)}, want: Identity{Device: &fromHeader}},
		{name: "path credential", tlvs: []tlv{label(pathCredential)}, want: Identity{Device: &fromPath}},
		{name: "path credential in upper case", tlvs: []tlv{label(strings.ToUpper(pathCredential))}, want: Identity{Device: &fromPath}},
		{name: "broken path credential", tlvs: []tlv{label(pathCredential[:40])}, want: Identity{Device: &devicecred.Presented{Form: devicecred.FormPath}}},
		{name: "credential wins over a client ID", tlvs: []tlv{label("phone"), device(headerCredential)}, want: Identity{Device: &fromHeader}},
		{name: "credential wins over a path credential", tlvs: []tlv{label(pathCredential), device(headerCredential)}, want: Identity{Device: &fromHeader}},
		{name: "in the other order", tlvs: []tlv{device(headerCredential), label(pathCredential)}, want: Identity{Device: &fromHeader}},
		{name: "two", tlvs: []tlv{device(headerCredential), device(headerCredential)}, drop: ReasonMalformed},
		{name: "empty", tlvs: []tlv{device("")}, drop: ReasonMalformed},
		{name: "short", tlvs: []tlv{device(headerCredential[:59])}, drop: ReasonMalformed},
		{name: "with Bearer", tlvs: []tlv{device("Bearer " + headerCredential)}, drop: ReasonMalformed},
		{name: "path credential as header credential", tlvs: []tlv{device(pathCredential)}, drop: ReasonMalformed},
		{name: "enrollment token", tlvs: []tlv{device("kde_" + headerCredential[4:])}, drop: ReasonMalformed},
		{name: "two labels", tlvs: []tlv{device(headerCredential), label("a"), label("b")}, drop: ReasonMalformed},
		{name: "without the secret", noSecret: true, tlvs: []tlv{device(headerCredential)}, drop: ReasonUnauthenticated},
		{name: "from a stranger", peer: neighbour, tlvs: []tlv{device(headerCredential)}, drop: ReasonUntrustedPeer},
		{name: "no secret configured", policy: loopback, peer: loopbackV4, noSecret: true, tlvs: []tlv{device(headerCredential)}, drop: ReasonUnauthenticated},
		{name: "path credential, no secret configured", policy: loopback, peer: loopbackV4, noSecret: true, tlvs: []tlv{label(pathCredential)}, drop: ReasonUnauthenticated},
		// LOCAL names no client. The query would be one of the edge itself.
		{name: "LOCAL with a credential", command: CommandLocal, tlvs: []tlv{device(headerCredential)}, drop: ReasonMalformed},
		{name: "LOCAL with a path credential", command: CommandLocal, tlvs: []tlv{label(pathCredential)}, drop: ReasonMalformed},
		{name: "LOCAL with a client ID", command: CommandLocal, tlvs: []tlv{label("phone")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy, peer, command := tc.policy, tc.peer, tc.command
			if policy == nil {
				policy = trusted
			}
			if !peer.IsValid() {
				peer = dnsdistA
			}
			if tc.command == 0 && !strings.HasPrefix(tc.name, "LOCAL") {
				command = CommandProxy
			}
			var raw []byte
			if !tc.noSecret {
				raw = secretTLV(testSecret)
			}
			for _, v := range tc.tlvs {
				raw = AppendTLV(raw, v.typ, []byte(v.value))
			}
			wire := header(t, command, raw)
			for name, read := range map[string]func(func(Identity)) error{
				"stream": func(f func(Identity)) error {
					_, _, _, err := policy.Stream(peer, bytes.NewReader(wire), f)
					return err
				},
				"datagram": func(f func(Identity)) error { _, _, _, err := policy.Datagram(peer, wire, f); return err },
			} {
				got, calls := Identity{}, 0
				err := read(func(v Identity) { got, calls = v, calls+1 })
				if tc.drop != "" {
					var drop *DropError
					if !errors.As(err, &drop) || drop.Reason != tc.drop || calls != 0 {
						t.Fatalf("%s: %v, %d observations", name, err, calls)
					}
					for _, v := range tc.tlvs {
						if len(v.value) > 8 && strings.Contains(err.Error(), v.value[:8]) {
							t.Fatalf("%s: the error quotes the TLV: %v", name, err)
						}
					}
					continue
				}
				if err != nil || got.ClientID != tc.want.ClientID || (got.Device == nil) != (tc.want.Device == nil) || got.Device != nil && *got.Device != *tc.want.Device {
					t.Fatalf("%s: %+v (device %+v), %v", name, got, got.Device, err)
				}
			}
		})
	}
}
