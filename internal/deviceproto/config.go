package deviceproto

import (
	"crypto/sha256"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"strings"
	"unicode/utf8"
)

// Config is the reply of GET /config and of POST /rotate, and part of the reply
// of POST /enroll (dev-docs/device-agent.md 5.9.3).
//
// It holds numbers, names, endpoint data and values of closed lists. There is no
// field for a program, a script, a download address or a command, and an unknown
// field is refused: that keeps "the server never supplies code" checkable. Never
// add such a field.
type Config struct {
	// Format equals the number the agent asked for, Protocol is the highest one this
	// node accepts.
	Format   int `json:"format"`
	Protocol int `json:"protocol"`
	// Instance is the instance of Hello. The caller compares it with the stored one.
	Instance string `json:"instance"`
	// Tag is 16 lower-case hexadecimal digits, the same on every node for the same
	// content, and opaque to the agent. It is also the ETag, in double quotes, and
	// the value of the header Kudurru-Config. The server computes it with
	// devicekinds ConfigTag. It does not cover Rotate.
	Tag    string       `json:"tag"`
	Device ConfigDevice `json:"device"`
	// Endpoints are 1 to 8 in the order to try, with unique IDs.
	Endpoints []Endpoint `json:"endpoints"`
	// Pins are 0 to 4 keys (Pin); at least one when an endpoint uses TrustPin. The
	// list replaces the old one completely.
	Pins    []string `json:"pins"`
	Policy  Policy   `json:"policy"`
	Logging Logging  `json:"logging"`
	// RefreshSeconds is the longest time between two config requests and
	// StatusSeconds the time between two reports while DNS is in use, both 60 to
	// 86,400.
	RefreshSeconds int `json:"refreshSeconds"`
	StatusSeconds  int `json:"statusSeconds"`
	// Rotate asks for a new credential now (POST /rotate). Always false on a static
	// node, which cannot store one.
	Rotate bool `json:"rotate"`
}

// ConfigDevice names the device.
type ConfigDevice struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
}

// Endpoint is one way to the server: DNS over HTTPS at DNS, the agent API at API.
type Endpoint struct {
	// ID is a label [a-z0-9-]{1,32}, unique in the list.
	ID string `json:"id"`
	// DNS is the https URL of the queries.
	DNS string `json:"dns"`
	// API is the https URL of the agent API and ends in BasePath. It is always
	// present here; a bundle may leave it out (DefaultAPI).
	API string `json:"api"`
	// Addresses are fixed IP addresses for the host name of DNS and API.
	Addresses []string `json:"addresses"`
	// Trust applies to both URLs.
	Trust Trust `json:"trust"`
	Scope Scope `json:"scope"`
	// HTTP3 is true when the endpoint also serves DNS over HTTP/3 on the same port.
	// The first agent ignores it.
	HTTP3 bool `json:"http3"`
}

// Policy is the agent settings of the device's client group
// (ClientGroup.spec.devices, 4.3) with every default filled in.
type Policy struct {
	FailMode            FailMode `json:"failMode"`
	PortalBypassSeconds int      `json:"portalBypassSeconds"` // 0 to 1,800; 0 forbids it; without effect when FailOpen
	MaxPauseSeconds     int      `json:"maxPauseSeconds"`     // 0 to 86,400; 0 forbids a pause
	Strict              bool     `json:"strict"`
	Protected           bool     `json:"protected"`
	// RemovalCodeHash is empty unless Protected (RemovalCodeHash, CheckRemovalCode).
	RemovalCodeHash string `json:"removalCodeHash"`
	// InternalDomains are lower-case suffixes without a trailing dot.
	InternalDomains []string         `json:"internalDomains"`
	TrustedNetworks []TrustedNetwork `json:"trustedNetworks"`
	UpdateChannel   UpdateChannel    `json:"updateChannel"`
}

// TrustedNetwork proves itself: the host of URL, resolved by that network, presents
// the key SPKI, which has the form of a pin.
type TrustedNetwork struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	SPKI string `json:"spki"`
}

// Logging tells the user what the server keeps about this device.
type Logging struct {
	Mode LogMode `json:"mode"`
	// Address is whether the device's network address is stored.
	Address bool `json:"address"`
	// Notice is the text of the client group, at most 500 characters. Line breaks
	// are allowed. The agent removes other control characters before it shows it.
	Notice string `json:"notice"`
}

// Validate is the check of the agent before it uses a config, and of the server
// before it sends one: format, limits, https and a host without user name in
// every URL, the syntax of every name and address, and a pin where one is needed.
// The caller also compares Format with the number it asked for and Instance with
// the stored instance.
func (c *Config) Validate() error {
	switch {
	case c.Format < FormatMin || c.Format > FormatMax:
		return invalid("format %d", c.Format)
	case c.Protocol < c.Format:
		return invalid("protocol")
	case !ValidInstance(c.Instance):
		return invalid("instance")
	case !ValidTag(c.Tag):
		return invalid("tag")
	case !validID(c.Device.ID) || !ValidName(c.Device.Name) || !validText(c.Device.DisplayName, MaxDisplayName):
		return invalid("device")
	case len(c.Endpoints) == 0 || len(c.Endpoints) > MaxEndpoints:
		return invalid("endpoints: 1 to %d", MaxEndpoints)
	case len(c.Pins) > MaxPins:
		return invalid("pins: at most %d", MaxPins)
	case c.RefreshSeconds < MinIntervalSecs || c.RefreshSeconds > MaxIntervalSecs:
		return invalid("refreshSeconds")
	case c.StatusSeconds < MinIntervalSecs || c.StatusSeconds > MaxIntervalSecs:
		return invalid("statusSeconds")
	case !c.Logging.Mode.Valid():
		return invalid("logging.mode")
	case !utf8.ValidString(c.Logging.Notice) || utf8.RuneCountInString(c.Logging.Notice) > MaxNotice:
		return invalid("logging.notice")
	}
	for _, p := range c.Pins {
		if _, ok := ParsePin(p); !ok {
			return invalid("pins")
		}
	}
	seen := map[string]bool{}
	for _, e := range c.Endpoints {
		if err := e.Validate(); err != nil {
			return err
		}
		if seen[e.ID] {
			return invalid("endpoints: %s is listed twice", e.ID)
		}
		seen[e.ID] = true
		if e.Trust == TrustPin && len(c.Pins) == 0 {
			return invalid("endpoint %s needs a pin", e.ID)
		}
	}
	return c.Policy.Validate()
}

// Validate checks one endpoint without its neighbors.
func (e Endpoint) Validate() error {
	if !ValidEndpointID(e.ID) {
		return invalid("endpoint ID")
	}
	if err := CheckURL(e.DNS); err != nil {
		return invalid("endpoint %s: dns: %v", e.ID, err)
	}
	if err := CheckURL(e.API); err != nil {
		return invalid("endpoint %s: api: %v", e.ID, err)
	}
	switch {
	case !strings.HasSuffix(e.API, BasePath):
		return invalid("endpoint %s: api does not end in %s", e.ID, BasePath)
	case !validAddresses(e.Addresses):
		return invalid("endpoint %s: addresses", e.ID)
	case !e.Trust.Valid():
		return invalid("endpoint %s: trust", e.ID)
	case !e.Scope.Valid():
		return invalid("endpoint %s: scope", e.ID)
	}
	return nil
}

// Validate checks limits and closed lists.
func (p Policy) Validate() error {
	switch {
	case !p.FailMode.Valid():
		return invalid("policy.failMode")
	case p.PortalBypassSeconds < 0 || p.PortalBypassSeconds > MaxPortalBypassSecs:
		return invalid("policy.portalBypassSeconds")
	case p.MaxPauseSeconds < 0 || p.MaxPauseSeconds > MaxPauseSecs:
		return invalid("policy.maxPauseSeconds")
	case p.Protected != (p.RemovalCodeHash != "") || p.Protected && !ValidRemovalCodeHash(p.RemovalCodeHash):
		return invalid("policy.removalCodeHash")
	case len(p.InternalDomains) > MaxInternalDomains:
		return invalid("policy.internalDomains: at most %d", MaxInternalDomains)
	case len(p.TrustedNetworks) > MaxTrustedNetworks:
		return invalid("policy.trustedNetworks: at most %d", MaxTrustedNetworks)
	case !p.UpdateChannel.Valid():
		return invalid("policy.updateChannel")
	}
	for _, d := range p.InternalDomains {
		if !ValidDomain(d) {
			return invalid("policy.internalDomains")
		}
	}
	for _, n := range p.TrustedNetworks {
		if n.Name == "" || !validText(n.Name, MaxNetworkName) || CheckURL(n.URL) != nil {
			return invalid("policy.trustedNetworks")
		}
		if _, ok := ParsePin(n.SPKI); !ok {
			return invalid("policy.trustedNetworks: spki")
		}
	}
	return nil
}

// SeedInput is the part of a config that is the same for every device of a
// server. Logging.Notice is not part of it: the notice belongs to the client group
// and is covered there.
type SeedInput struct {
	Instance  string     `json:"instance"`
	Endpoints []Endpoint `json:"endpoints"`
	Pins      []string   `json:"pins"`
	Logging   Logging    `json:"logging"`
}

// Seed digests the common part of the config. Together with the settings of the
// client group and the names and credential IDs of a device it makes the tag
// (ConfigTag in api/devicekinds/v1alpha1). Equal input gives the same seed on every
// node; a nil list equals an empty one. A node that has no key for the pins yet
// must not compute one with an empty list, because its tags would differ from
// those of the other nodes.
func Seed(in SeedInput) [sha256.Size]byte {
	in.Logging.Notice = ""
	// Encoding this struct cannot fail: it holds strings, numbers and lists, and
	// invalid UTF-8 is replaced instead of refused.
	b, _ := json.Marshal(in, json.Deterministic(true), jsontext.AllowInvalidUTF8(true))
	return sha256.Sum256(append([]byte("kudurru/devices-config-seed/v1\x00"), b...))
}
