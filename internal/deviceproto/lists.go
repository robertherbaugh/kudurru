package deviceproto

import "slices"

// The closed lists of dev-docs/device-agent.md 5.11. Each type has a function
// that returns all its values and a Valid method. The empty string is a valid
// Reason and EndpointReason and in no other list.

// Protection is what the agent claims about the queries of its machine.
type Protection string

// The values of Protection.
const (
	ProtectionProtected      Protection = "protected"
	ProtectionUnprotected    Protection = "unprotected"
	ProtectionBlocked        Protection = "blocked"
	ProtectionPortal         Protection = "portal"
	ProtectionPaused         Protection = "paused"
	ProtectionTrustedNetwork Protection = "trusted_network"
)

// Protections lists every value.
func Protections() []Protection {
	return []Protection{
		ProtectionProtected, ProtectionUnprotected, ProtectionBlocked, ProtectionPortal, ProtectionPaused, ProtectionTrustedNetwork,
	}
}

// Valid reports whether p is in the list.
func (p Protection) Valid() bool { return slices.Contains(Protections(), p) }

// Reason explains a protection other than protected, in a status and in a gap.
type Reason string

// The values of Reason.
const (
	ReasonNone              Reason = ""
	ReasonServerUnreachable Reason = "server_unreachable"
	ReasonLANOnly           Reason = "lan_only" // every endpoint has the scope lan and none answers
	ReasonServerDraining    Reason = "server_draining"
	ReasonServerUnavailable Reason = "server_unavailable"
	ReasonDeviceUnknown     Reason = "device_unknown"
	ReasonDeviceDisabled    Reason = "device_disabled"
	ReasonDeviceExpired     Reason = "device_expired"
	ReasonPinMismatch       Reason = "pin_mismatch"
	ReasonBadCertificate    Reason = "bad_certificate"
	ReasonClockWrong        Reason = "clock_wrong"
	ReasonWrongServer       Reason = "wrong_server"
	ReasonNoNetwork         Reason = "no_network"
	ReasonNoNetworkDNS      Reason = "no_network_dns"
	ReasonCaptivePortal     Reason = "captive_portal"
	ReasonPausedByUser      Reason = "paused_by_user"
	ReasonTrustedNetwork    Reason = "trusted_network"
	ReasonDNSBypassed       Reason = "dns_bypassed" // another program owns the system's DNS
	ReasonPort53Busy        Reason = "port53_busy"
	ReasonLoopbackBlocked   Reason = "loopback_blocked"
	ReasonConfigUnsupported Reason = "config_unsupported"
	// ReasonCredentialIgnored: a kudurru that did not look at the credential (5.7).
	ReasonCredentialIgnored Reason = "credential_ignored" //nolint:gosec // G101: a word of the protocol
	ReasonNotRunning        Reason = "not_running"        // only in a gap
)

// Reasons lists every value, the empty one first.
func Reasons() []Reason {
	return []Reason{
		ReasonNone, ReasonServerUnreachable, ReasonLANOnly, ReasonServerDraining, ReasonServerUnavailable,
		ReasonDeviceUnknown, ReasonDeviceDisabled, ReasonDeviceExpired, ReasonPinMismatch, ReasonBadCertificate,
		ReasonClockWrong, ReasonWrongServer, ReasonNoNetwork, ReasonNoNetworkDNS, ReasonCaptivePortal,
		ReasonPausedByUser, ReasonTrustedNetwork, ReasonDNSBypassed, ReasonPort53Busy, ReasonLoopbackBlocked,
		ReasonConfigUnsupported, ReasonCredentialIgnored, ReasonNotRunning,
	}
}

// Valid reports whether r is in the list.
func (r Reason) Valid() bool { return slices.Contains(Reasons(), r) }

// EndpointReason is why one endpoint was not usable at the last attempt.
type EndpointReason string

// The values of EndpointReason.
const (
	EndpointOK                EndpointReason = ""
	EndpointResolveFailed     EndpointReason = "resolve_failed"
	EndpointTimeout           EndpointReason = "timeout"
	EndpointRefused           EndpointReason = "refused" // the TCP connection was refused
	EndpointPinMismatch       EndpointReason = "pin_mismatch"
	EndpointBadCertificate    EndpointReason = "bad_certificate"
	EndpointWrongServer       EndpointReason = "wrong_server"
	EndpointDenied            EndpointReason = "denied" // a refusal of 5.8 with REFUSED
	EndpointUnavailable       EndpointReason = "unavailable"
	EndpointCredentialIgnored EndpointReason = "credential_ignored" //nolint:gosec // G101: a word of the protocol
	EndpointHTTPError         EndpointReason = "http_error"
)

// EndpointReasons lists every value, the empty one first.
func EndpointReasons() []EndpointReason {
	return []EndpointReason{
		EndpointOK, EndpointResolveFailed, EndpointTimeout, EndpointRefused, EndpointPinMismatch, EndpointBadCertificate,
		EndpointWrongServer, EndpointDenied, EndpointUnavailable, EndpointCredentialIgnored, EndpointHTTPError,
	}
}

// Valid reports whether r is in the list.
func (r EndpointReason) Valid() bool { return slices.Contains(EndpointReasons(), r) }

// Strict is the state of strict mode on the machine.
type Strict string

// The values of Strict.
const (
	StrictOff    Strict = "off"
	StrictActive Strict = "active"
	StrictFailed Strict = "failed" // asked for and not in force
)

// StrictStates lists every value.
func StrictStates() []Strict { return []Strict{StrictOff, StrictActive, StrictFailed} }

// Valid reports whether s is in the list.
func (s Strict) Valid() bool { return slices.Contains(StrictStates(), s) }

// TamperKind is something that worked against the agent.
type TamperKind string

// The values of TamperKind.
const (
	TamperDNSSettingsChanged TamperKind = "dns_settings_changed"
	TamperServiceStopped     TamperKind = "service_stopped"
	TamperAgentKilled        TamperKind = "agent_killed"
	TamperClockSetBack       TamperKind = "clock_set_back"
	TamperStateRestored      TamperKind = "state_restored"
	TamperUninstallRefused   TamperKind = "uninstall_refused"
)

// TamperKinds lists every value.
func TamperKinds() []TamperKind {
	return []TamperKind{
		TamperDNSSettingsChanged, TamperServiceStopped, TamperAgentKilled, TamperClockSetBack, TamperStateRestored, TamperUninstallRefused,
	}
}

// Valid reports whether k is in the list.
func (k TamperKind) Valid() bool { return slices.Contains(TamperKinds(), k) }

// FailMode is what the agent does while no endpoint is usable.
type FailMode string

// The values of FailMode.
const (
	FailOpen   FailMode = "open"   // the network's DNS, with a visible warning
	FailClosed FailMode = "closed" // SERVFAIL
)

// FailModes lists every value.
func FailModes() []FailMode { return []FailMode{FailOpen, FailClosed} }

// Valid reports whether m is in the list.
func (m FailMode) Valid() bool { return slices.Contains(FailModes(), m) }

// UpdateChannel is stored for a later version of the agent and has no effect yet.
type UpdateChannel string

// The values of UpdateChannel.
const (
	ChannelStable UpdateChannel = "stable"
	ChannelBeta   UpdateChannel = "beta"
	ChannelManual UpdateChannel = "manual"
)

// UpdateChannels lists every value.
func UpdateChannels() []UpdateChannel {
	return []UpdateChannel{ChannelStable, ChannelBeta, ChannelManual}
}

// Valid reports whether c is in the list.
func (c UpdateChannel) Valid() bool { return slices.Contains(UpdateChannels(), c) }

// Trust is how the agent proves the server of one endpoint (5.5). The server's
// setting auto is resolved before anything is sent and is never on the wire.
type Trust string

// The values of Trust.
const (
	TrustPin    Trust = "pin"    // a pinned key; names and dates are not checked
	TrustWebPKI Trust = "webpki" // the operating system's roots, as in a browser
)

// Trusts lists every value.
func Trusts() []Trust { return []Trust{TrustPin, TrustWebPKI} }

// Valid reports whether t is in the list.
func (t Trust) Valid() bool { return slices.Contains(Trusts(), t) }

// Scope says from where an endpoint is meant to be reached. It is used for texts
// and for the routing of private names (11.4), never for trust.
type Scope string

// The values of Scope.
const (
	ScopeLAN    Scope = "lan"
	ScopePublic Scope = "public"
)

// Scopes lists every value.
func Scopes() []Scope { return []Scope{ScopeLAN, ScopePublic} }

// Valid reports whether s is in the list.
func (s Scope) Valid() bool { return slices.Contains(Scopes(), s) }

// LogMode is what the server's query log keeps about a device: LogOff, or the
// value of the setting querylog.privacy.
type LogMode string

// The values of LogMode.
const (
	LogOff                LogMode = "off"
	LogFull               LogMode = "full"
	LogAnonymizeClient    LogMode = "anonymize_client"
	LogHideDomains        LogMode = "hide_domains"
	LogHideDomainsClients LogMode = "hide_domains_clients"
	LogNothing            LogMode = "nothing"
)

// LogModes lists every value.
func LogModes() []LogMode {
	return []LogMode{LogOff, LogFull, LogAnonymizeClient, LogHideDomains, LogHideDomainsClients, LogNothing}
}

// Valid reports whether m is in the list.
func (m LogMode) Valid() bool { return slices.Contains(LogModes(), m) }

// Activation is how POST /enroll is authorized.
type Activation string

// The values of Activation.
const (
	ActivationToken   Activation = "token"   // with an enrollment token
	ActivationBrowser Activation = "browser" // without an Authorization header; a person confirms a code
)

// Valid reports whether a is in the list.
func (a Activation) Valid() bool { return a == ActivationToken || a == ActivationBrowser }

// Platform is the operating system of a machine with the agent.
type Platform string

// The values of Platform.
const (
	PlatformMacOS   Platform = "macos"
	PlatformWindows Platform = "windows"
	PlatformLinux   Platform = "linux"
)

// Platforms lists every value.
func Platforms() []Platform { return []Platform{PlatformMacOS, PlatformWindows, PlatformLinux} }

// Valid reports whether p is in the list.
func (p Platform) Valid() bool { return slices.Contains(Platforms(), p) }

// PlatformOf maps a GOOS value to its Platform, and any other system to "".
func PlatformOf(goos string) Platform {
	switch goos {
	case "darwin":
		return PlatformMacOS
	case "windows":
		return PlatformWindows
	case "linux":
		return PlatformLinux
	}
	return ""
}

// State is the state of a device in a reply. A disabled device never gets one.
type State string

// The values of State.
const (
	StateActive  State = "active"
	StatePending State = "pending"
)

// Valid reports whether s is in the list.
func (s State) Valid() bool { return s == StateActive || s == StatePending }
