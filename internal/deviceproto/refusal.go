package deviceproto

import "strings"

// Refusal is the fixed extra text of an Extended DNS Error (RFC 8914) with which
// a server refuses one query of a device (dev-docs/device-agent.md 5.8). The HTTP
// status stays 200, so the answer is the same through a dnsdist edge.
//
// Unknown ID, wrong secret and wrong form are all RefusalUnknown, and state and
// expiry are looked at only after the secret matched: only the holder of a
// credential learns that it is disabled, pending or expired.
type Refusal string

// The texts.
const (
	RefusalUnknown  Refusal = "kudurru:device-unknown"
	RefusalDisabled Refusal = "kudurru:device-disabled"
	RefusalPending  Refusal = "kudurru:device-pending"
	RefusalExpired  Refusal = "kudurru:device-expired" // a rotated credential after its overlap
	// RefusalRateLimited applies to one query and is not a sign of a broken server.
	RefusalRateLimited Refusal = "kudurru:device-rate-limited"
	// RefusalUnavailable: the device registry is not ready, or devices are turned
	// off. It is a SERVFAIL, so the agent tries another endpoint.
	RefusalUnavailable Refusal = "kudurru:device-unavailable"
)

// Refusals lists every text.
func Refusals() []Refusal {
	return []Refusal{RefusalUnknown, RefusalDisabled, RefusalPending, RefusalExpired, RefusalRateLimited, RefusalUnavailable}
}

// The DNS numbers a refusal is sent with, as plain numbers because this package
// has no DNS library.
const (
	RcodeServerFailure = 2
	RcodeRefused       = 5
	EDENotReady        = 14
	EDEProhibited      = 18
)

// Answer returns the RCODE and the Extended DNS Error info code of r.
func (r Refusal) Answer() (rcode int, infoCode uint16) {
	if r == RefusalUnavailable {
		return RcodeServerFailure, EDENotReady
	}
	return RcodeRefused, EDEProhibited
}

// ParseRefusal reads the answer of a server: ok is true only when text, RCODE and
// info code belong together. Every other text is ignored, and an RCODE without
// one of the texts is a valid answer to the query.
func ParseRefusal(rcode int, infoCode uint16, text string) (r Refusal, ok bool) {
	for _, r := range Refusals() {
		if string(r) != text {
			continue
		}
		wantRcode, wantInfo := r.Answer()
		return r, rcode == wantRcode && infoCode == wantInfo
	}
	return "", false
}

// The probe (5.7): an ordinary query, with the credential, for TXT HealthName.
const (
	HealthName = "health.kudurru.internal."
	// HealthDevice is the third word of the answer to a verified device. Without it
	// the endpoint did not look at the credential and is not usable.
	HealthDevice = "device"
)

// Health is the text of the health name: "<node> <epoch>" and, for a verified
// device, a third word.
type Health struct {
	Node   string // name of the node, shown to the user
	Epoch  string
	Device bool // the server verified the credential of this query
}

// ParseHealth reads the TXT string. ok is false for any other text, which is no
// kudurru.
func ParseHealth(text string) (h Health, ok bool) {
	words := strings.Split(text, " ")
	if len(words) == 3 && words[2] == HealthDevice {
		h.Device, words = true, words[:2]
	}
	if len(words) != 2 || words[0] == "" || words[1] == "" {
		return Health{}, false
	}
	h.Node, h.Epoch = words[0], words[1]
	return h, true
}
