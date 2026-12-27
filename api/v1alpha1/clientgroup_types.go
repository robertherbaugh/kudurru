package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ClientMatcher identifies clients. Exactly one of the selector fields is set.
// +kubebuilder:validation:XValidation:rule="[has(self.ip), has(self.cidr), has(self.mac), has(self.clientID), has(self.hostname), has(self.nameGlob)].filter(x, x).size() == 1",message="exactly one of ip, cidr, mac, clientID, hostname or nameGlob must be set"
type ClientMatcher struct {
	// +optional
	IP string `json:"ip,omitempty"`
	// +optional
	CIDR string `json:"cidr,omitempty"`
	// MAC matches through an inventory source such as UniFi (v0.2).
	// +optional
	MAC string `json:"mac,omitempty"`
	// ClientID matches DoT SNI / DoH path client identifiers (v0.2).
	// +optional
	ClientID string `json:"clientID,omitempty"`
	// +optional
	Hostname string `json:"hostname,omitempty"`
	// +optional
	NameGlob string `json:"nameGlob,omitempty"`
	// +optional
	Name string `json:"name,omitempty"`
	// +optional
	Comment string `json:"comment,omitempty"`
}

// ClientGroupSources lets an integration add members (v0.2).
type ClientGroupSources struct {
	// +optional
	IntegrationRef *ObjectRef `json:"integrationRef,omitempty"`
}

// ClientGroupSpec defines which clients belong to the group.
type ClientGroupSpec struct {
	// RateLimitExempt skips UDP per-prefix rate limiting for clients selected
	// into this group by the winning identification tier. A true value in any
	// tied group wins; groups in lower tiers do not contribute. This does not
	// grant authentication or bypass DNS policy, ACLs or message validation.
	// Typed writes include false so SSA can clear the last spec field without
	// turning the required spec object into null.
	// +optional
	RateLimitExempt bool `json:"rateLimitExempt"`

	// +optional
	// +kubebuilder:validation:MaxItems=1000
	Clients []ClientMatcher `json:"clients,omitempty"`
	// +optional
	Sources *ClientGroupSources `json:"sources,omitempty"`
	// Devices are the settings of the kudurru agent on managed devices that
	// belong to this group. Absent means every default. They reach the devices
	// that are already enrolled without a license.
	// +optional
	Devices *DeviceSettings `json:"devices,omitempty"`
}

// Values of DeviceSettings. The empty string means the first one of each kind.
const (
	DeviceFailOpen   = "open"
	DeviceFailClosed = "closed"

	DeviceChannelStable = "stable"
	DeviceChannelBeta   = "beta"
	DeviceChannelManual = "manual"

	DevicePrivateZonesFollow = "follow"
	DevicePrivateZonesAllow  = "allow"
)

// The defaults of DeviceSettings are filled in at one place, AgentPolicy in
// api/devicekinds/v1alpha1, and never written into the object, so that a node of
// another version cannot disagree about a stored default
// (dev-docs/device-agent.md 4.3).

// DeviceSettings tell the agent on a managed device how to behave. An absent
// field means its default.
type DeviceSettings struct {
	// FailMode is what the device does while the server cannot be reached: open
	// (the default) uses the DNS of the network it is in, with a visible warning;
	// closed answers no names.
	// +kubebuilder:validation:Enum=open;closed
	// +optional
	FailMode string `json:"failMode,omitempty"`
	// PortalBypass is how long the sign-in page of a public Wi-Fi may use the
	// network's DNS while failMode is closed: 0 to 30m, 5m by default. 0 forbids
	// it. Without effect while failMode is open.
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:XValidation:rule="duration(self) >= duration('0s') && duration(self) <= duration('30m')",message="portalBypass must be between 0s and 30m"
	// +optional
	PortalBypass *metav1.Duration `json:"portalBypass,omitempty"`
	// MaxPause is the longest pause a user of the device may ask for: 0 to 24h, 1h
	// by default. 0 forbids it.
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:XValidation:rule="duration(self) >= duration('0s') && duration(self) <= duration('24h')",message="maxPause must be between 0s and 24h"
	// +optional
	MaxPause *metav1.Duration `json:"maxPause,omitempty"`
	// Strict makes the agent block other plain DNS and DNS over TLS that leaves
	// the device.
	// +optional
	Strict bool `json:"strict,omitempty"`
	// Protected asks for the removal code before the agent can be stopped, paused
	// or removed. It guards against curiosity, not against an administrator of the
	// device.
	// +optional
	Protected bool `json:"protected,omitempty"`
	// InternalDomains are names below these suffixes that the device asks the DNS
	// of its VPN or of its current network, for example corp.example. List only
	// names that are useless without the VPN or the office network: in a foreign
	// network its DNS server sees them.
	// +kubebuilder:validation:MaxItems=100
	// +kubebuilder:validation:items:MaxLength=254
	// +kubebuilder:validation:items:Pattern=`^([A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?\.)*[A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?\.?$`
	// +optional
	InternalDomains []string `json:"internalDomains,omitempty"`
	// TrustedNetworks are networks whose own DNS is used, such as an office that is
	// already filtered.
	// +kubebuilder:validation:MaxItems=20
	// +optional
	TrustedNetworks []DeviceTrustedNetwork `json:"trustedNetworks,omitempty"`
	// UpdateChannel is stored for a later version and has no effect yet.
	// +kubebuilder:validation:Enum=stable;beta;manual
	// +optional
	UpdateChannel string `json:"updateChannel,omitempty"`
	// Notice is a text of at most 500 characters that the agent shows with what
	// this server records.
	// +kubebuilder:validation:MaxLength=500
	// +optional
	Notice string `json:"notice,omitempty"`
	// PrivateZones decides about zones with queryAccess allowOnlyPrivate: follow
	// (the default) refuses a device that asks from a public address, allow answers
	// it. Explicit access lists and deny always apply.
	// +kubebuilder:validation:Enum=follow;allow
	// +optional
	PrivateZones string `json:"privateZones,omitempty"`
}

// DeviceTrustedNetwork proves itself with a TLS handshake: the host of url,
// resolved by the network the device is in, must present the key spki. It is never
// matched by a Wi-Fi name or an address, which anyone can copy.
type DeviceTrustedNetwork struct {
	// Name is shown to the user of the device.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	Name string `json:"name"`
	// URL is an https URL of a host that answers only inside this network. If it
	// can be reached from the Internet, any network can pass for this one.
	// +kubebuilder:validation:MaxLength=2048
	// +kubebuilder:validation:Pattern=`^https://[^/?#@\s]+(/[^?#\s]*)?$`
	URL string `json:"url"`
	// SPKI is the pin of the host's key: sha256/ and the base64 SHA-256 of its
	// SubjectPublicKeyInfo.
	// +kubebuilder:validation:Pattern=`^sha256/[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=$`
	SPKI string `json:"spki"`
}

// ClientGroupStatus is the observed state of a client group.
type ClientGroupStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// +optional
	Members int `json:"members,omitempty"`
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// ClientGroup names a set of clients so that Policies can target them.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=cg
// +kubebuilder:printcolumn:name="MEMBERS",type=integer,JSONPath=`.status.members`
// +kubebuilder:printcolumn:name="READY",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
type ClientGroup struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec ClientGroupSpec `json:"spec"`
	// +optional
	Status ClientGroupStatus `json:"status,omitempty"`
}

// ClientGroupList contains a list of ClientGroup.
// +kubebuilder:object:root=true
type ClientGroupList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ClientGroup `json:"items"`
}
