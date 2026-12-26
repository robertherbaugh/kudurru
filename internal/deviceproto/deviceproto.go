// Package deviceproto is the wire protocol between a kudurru server and the
// kudurru agent (dev-docs/device-agent.md section 5): the JSON bodies of the
// agent API, the enrollment link, the closed lists, the header names, the limits
// and the fixed texts of refusals inside DNS. Both sides import this package and
// nothing else of each other, so it imports only the standard library.
// Credentials and tokens are in internal/devicecred.
//
// # Reading a body
//
// DecodeStrict reads every request and reply of the agent API, and then runs the
// Validate method of the type. Only the reply of GET /hello and the body of an
// error are read leniently, with DecodeHello and DecodeError, so that a newer
// server can add to them.
//
// # Changing it
//
// Format is the number of the exact set of fields. Inside a format no field is
// added, removed or changed and no closed list grows: any change is a new format
// (5.4). The tests of this package hold the examples of the specification byte for
// byte, so a change shows up there first.
package deviceproto

// Format numbers of the JSON bodies this release speaks (5.4). A release supports
// its newest format and the one before it.
const (
	FormatMin = 1
	FormatMax = 1
)

// Paths. BasePath is the root of the agent API; its number is the major version.
// The others follow it.
const (
	BasePath   = "/kudurru-agent/v1"
	PathHello  = "/hello"
	PathEnroll = "/enroll"
	PathConfig = "/config"
	PathStatus = "/status"
	PathRotate = "/rotate"
	PathDevice = "/device"

	// DNSPath is the DNS over HTTPS path of the devices listener.
	DNSPath = "/dns-query"
)

// Header names, in the spelling that net/http uses for its keys.
const (
	// HeaderFormat is the format number of the request body and of the reply; the
	// agent sends it with enroll, config, status and rotate.
	HeaderFormat = "Kudurru-Agent-Format"
	// HeaderConfig is set on the DNS over HTTPS reply to a verified device: the tag
	// of its current config (Config.Tag). A tag that differs from the stored one
	// makes the agent fetch the config.
	HeaderConfig = "Kudurru-Config"
	// HeaderCheck authenticates a server's own reachability check at GET /hello
	// (SignCheck, VerifyCheck).
	HeaderCheck = "Kudurru-Check"
)

// Size limits in bytes.
const (
	MaxRequestBytes = 16 << 10  // body of a request to the agent API
	MaxStatusBytes  = 8 << 10   // body of POST /status
	MaxReplyBytes   = 128 << 10 // body of a reply; the agent reads no further
	MaxBundleBytes  = 8 << 10   // an enrollment link or bundle as text
)

// Limits of lists and strings.
const (
	MaxEndpoints        = 8
	MaxPins             = 4
	MaxInternalDomains  = 100
	MaxTrustedNetworks  = 20
	MaxGaps             = 16
	MaxTamper           = 16
	MaxHostname         = 255 // characters, device.hostname
	MaxVersion          = 64  // characters, device.osVersion and device.agentVersion
	MaxName             = 40  // characters, the slug of a device
	MaxDisplayName      = 128 // characters
	MaxNotice           = 500 // characters
	MaxURL              = 2048
	MaxEndpointAddress  = 8  // fixed addresses of one endpoint
	MaxNetworkName      = 64 // characters, name of a trusted network
	MaxPortalBypassSecs = 30 * 60
	MaxPauseSecs        = 24 * 60 * 60
	MinIntervalSecs     = 60 // refreshSeconds and statusSeconds
	MaxIntervalSecs     = 24 * 60 * 60
)

// Values a server sends when nothing else is configured.
const (
	DefaultRefreshSeconds = 900
	DefaultStatusSeconds  = 300
)

// The rate limits of the agent API (5.9). Beyond one of them the answer is 429
// rate_limited with Retry-After.
const (
	RequestsPerDeviceMinute = 60 // requests of one device
	StatusSpacingSeconds    = 30 // shortest time between two reports of one device
	FailedEnrollsPerMinute  = 10 // per source, IPv4 /32 or IPv6 /64
	BrowserStartsPerMinute  = 10 // per source
	OpenBrowserPerSource    = 5  // open browser enrollments of one source
	EnrollLimitRetryAfter   = 600
)

// Other fixed times of the protocol.
const (
	RotationOverlapSeconds   = 24 * 60 * 60 // the old credential after POST /rotate (5.9.5)
	RotationToleranceSeconds = 60 * 60      // how early a rotation counts as due (5.9.5)
	ActivationSeconds        = 10 * 60      // lifetime of a browser enrollment code (5.9.2)
	CheckSkewSeconds         = 60           // lifetime of a check header, either way (5.9.1)
)

// LicenseMessage is the only text an agent gets with 402 license_required. It
// names no number, plan or licensee, because the caller is not signed in.
const LicenseMessage = "this server cannot enroll another device; ask its administrator"
