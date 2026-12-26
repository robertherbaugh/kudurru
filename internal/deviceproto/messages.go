package deviceproto

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Hello is the reply of GET /hello (dev-docs/device-agent.md 5.9.1). Read it with
// DecodeHello.
type Hello struct {
	// Instance identifies the server or the cluster. An endpoint that answers with
	// another instance than the bundle's or the stored one is wrong_server.
	Instance string `json:"instance"`
	// Node is the name of the node that answered.
	Node string `json:"node"`
	// ProtocolMin and Protocol are the lowest and the highest format the server
	// accepts; see Negotiate.
	ProtocolMin int `json:"protocolMin"`
	Protocol    int `json:"protocol"`
	// Time lets the agent notice a wrong clock.
	Time Time `json:"time"`
}

// Validate checks the shape.
func (h *Hello) Validate() error {
	switch {
	case !ValidInstance(h.Instance):
		return invalid("instance")
	case h.ProtocolMin < 1 || h.Protocol < h.ProtocolMin:
		return invalid("protocol range")
	}
	return nil
}

// Negotiated is the outcome of Negotiate.
type Negotiated uint8

// The outcomes. The last two are the reason config_unsupported.
const (
	FormatAgreed Negotiated = iota
	AgentTooOld             // "update the agent"
	ServerTooOld            // "update the server"
)

// Negotiate chooses the format for an agent that supports agentMin to agentMax
// and a server that announced protocolMin to protocol (5.4). format is only
// meaningful with FormatAgreed.
func Negotiate(agentMin, agentMax, protocolMin, protocol int) (format int, outcome Negotiated) {
	n := min(agentMax, protocol)
	switch {
	case n < protocolMin:
		return 0, AgentTooOld
	case n < agentMin:
		return 0, ServerTooOld
	}
	return n, FormatAgreed
}

// NewCredential announces a credential that the agent made itself
// (devicecred.Generate): its ID and the digest of the complete string. The secret
// never leaves the machine except in the Authorization header.
type NewCredential struct {
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
}

// Validate checks the form of both.
func (c NewCredential) Validate() error {
	switch {
	case !validID(c.ID):
		return invalid("credential.id")
	case !validDigest(c.SHA256):
		return invalid("credential.sha256")
	}
	return nil
}

// EnrollRequest is the body of POST /enroll (5.9.2).
type EnrollRequest struct {
	Credential NewCredential `json:"credential"`
	// Activation is token with an enrollment token in the Authorization header and
	// browser without that header; the server refuses another combination.
	Activation Activation  `json:"activation"`
	Device     DeviceFacts `json:"device"`
}

// DeviceFacts is what a machine says about itself. All of it is a claim.
type DeviceFacts struct {
	Hostname     string   `json:"hostname"` // 1 to 255 characters, no control characters
	Platform     Platform `json:"platform"`
	OSVersion    string   `json:"osVersion"` // 1 to 64 printable ASCII characters
	Arch         string   `json:"arch"`      // amd64 or arm64
	AgentVersion string   `json:"agentVersion"`
	Machine      string   `json:"machine"` // MachineHash
}

// Validate checks every rule of the table in 5.9.2.
func (r *EnrollRequest) Validate() error {
	if err := r.Credential.Validate(); err != nil {
		return err
	}
	d := r.Device
	switch {
	case !r.Activation.Valid():
		return invalid("activation")
	case !validText(d.Hostname, MaxHostname) || d.Hostname == "":
		return invalid("device.hostname")
	case !d.Platform.Valid():
		return invalid("device.platform")
	case !validVersion(d.OSVersion):
		return invalid("device.osVersion")
	case d.Arch != "amd64" && d.Arch != "arm64":
		return invalid("device.arch")
	case !validVersion(d.AgentVersion):
		return invalid("device.agentVersion")
	case !validDigest(d.Machine):
		return invalid("device.machine")
	}
	return nil
}

// EnrollReply answers POST /enroll with 201 for a new device and with 200 for a
// repeated request.
type EnrollReply struct {
	Device EnrolledDevice `json:"device"`
	// Activation is null except for a browser enrollment that waits for its code.
	Activation *ActivationCode `json:"activation"`
	// Config is null while the state is pending.
	Config *Config `json:"config"`
}

// EnrolledDevice is the device a request enrolled.
type EnrolledDevice struct {
	// ID is the device ID. It is the ID of the first credential, except for the
	// re-enrollment of an existing device; the agent stores the ID it receives.
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	State       State  `json:"state"`
}

// ActivationCode is what the user enters in the dashboard. URL never contains the
// code, so a link somebody else sent cannot confirm his machine.
type ActivationCode struct {
	URL       string `json:"url"`
	Code      string `json:"code"` // FormatActivationCode
	ExpiresAt Time   `json:"expiresAt"`
}

// Validate checks the reply, the config included.
func (r *EnrollReply) Validate() error {
	switch {
	case !validID(r.Device.ID) || !ValidName(r.Device.Name) || !validText(r.Device.DisplayName, MaxDisplayName):
		return invalid("device")
	case !r.Device.State.Valid():
		return invalid("device.state")
	case (r.Config == nil) != (r.Device.State == StatePending):
		return invalid("config must be null exactly while the device is pending")
	}
	if a := r.Activation; a != nil {
		if r.Device.State != StatePending {
			return invalid("activation of a device that is not pending")
		}
		if err := CheckURL(a.URL); err != nil {
			return invalid("activation.url: %v", err)
		}
		if code, ok := ParseActivationCode(a.Code); !ok || FormatActivationCode(code) != a.Code {
			return invalid("activation.code")
		}
	}
	if r.Config != nil {
		if r.Config.Device.ID != r.Device.ID {
			return invalid("config of another device")
		}
		return r.Config.Validate()
	}
	return nil
}

// RotateRequest is the body of POST /rotate (5.9.5), authenticated with the old
// credential. The reply is a Config in which Rotate is false.
type RotateRequest struct {
	Credential NewCredential `json:"credential"`
}

// Validate checks the form of the new credential.
func (r *RotateRequest) Validate() error { return r.Credential.Validate() }

// Status is the body of POST /status (5.9.4): a claim of the device. It holds no
// DNS name, no Wi-Fi name and no network address.
type Status struct {
	AgentVersion string           `json:"agentVersion"`
	OSVersion    string           `json:"osVersion"`
	Protection   Protection       `json:"protection"`
	Reason       Reason           `json:"reason"`
	Since        Time             `json:"since"` // when protection got its present value
	Strict       Strict           `json:"strict"`
	Endpoint     string           `json:"endpoint"`  // ID of the endpoint in use, or empty
	Endpoints    []EndpointStatus `json:"endpoints"` // those tried since the last network change
	Gaps         []Gap            `json:"gaps"`      // oldest first, each one reported once
	Tamper       []Tamper         `json:"tamper"`    // oldest first, each one reported once
}

// EndpointStatus is the last attempt at one endpoint.
type EndpointStatus struct {
	ID        string         `json:"id"`
	OK        bool           `json:"ok"`
	Reason    EndpointReason `json:"reason"`
	CheckedAt Time           `json:"checkedAt"`
}

// Gap is a period in which the protection was neither protected nor
// trusted_network.
type Gap struct {
	From   Time   `json:"from"`
	To     Time   `json:"to"`
	Reason Reason `json:"reason"`
}

// Tamper is one event that worked against the agent.
type Tamper struct {
	At   Time       `json:"at"`
	Kind TamperKind `json:"kind"`
}

// Validate checks lists, lengths and closed values.
func (s *Status) Validate() error {
	switch {
	case !validVersion(s.AgentVersion):
		return invalid("agentVersion")
	case !validVersion(s.OSVersion):
		return invalid("osVersion")
	case !s.Protection.Valid():
		return invalid("protection")
	case !s.Reason.Valid():
		return invalid("reason")
	case !s.Strict.Valid():
		return invalid("strict")
	case s.Endpoint != "" && !ValidEndpointID(s.Endpoint):
		return invalid("endpoint")
	case len(s.Endpoints) > MaxEndpoints:
		return invalid("more than %d endpoints", MaxEndpoints)
	case len(s.Gaps) > MaxGaps:
		return invalid("more than %d gaps", MaxGaps)
	case len(s.Tamper) > MaxTamper:
		return invalid("more than %d tamper entries", MaxTamper)
	}
	for _, e := range s.Endpoints {
		if !ValidEndpointID(e.ID) || !e.Reason.Valid() || e.OK != (e.Reason == EndpointOK) {
			return invalid("endpoints")
		}
	}
	for _, g := range s.Gaps {
		if !g.Reason.Valid() || g.To.Time().Before(g.From.Time()) {
			return invalid("gaps")
		}
	}
	for _, t := range s.Tamper {
		if !t.Kind.Valid() {
			return invalid("tamper")
		}
	}
	return nil
}

// validText accepts up to limit characters of UTF-8 without control characters.
func validText(s string, limit int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= limit && !strings.ContainsFunc(s, unicode.IsControl)
}

// validVersion accepts 1 to MaxVersion printable ASCII characters.
func validVersion(s string) bool {
	return s != "" && len(s) <= MaxVersion && !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r > '~' })
}
