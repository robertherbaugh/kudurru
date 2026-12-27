// Package v1alpha1 defines the private kinds of managed devices
// (dev-docs/device-agent.md 4.1): Device, one record per enrolled machine or
// native profile, and DeviceToken, an enrollment token.
//
// Private means: no CRD, not in safe exports or `kudurru backup`, not reachable
// through `kudurru apply` or kubectl, and included in full replication images and
// in a copy of the data volume. On Kubernetes they are Secrets of type
// kudurru.io/internal-object, named kudurru-device.<id> and
// kudurru-devicetoken.<id>. They hold digests and never a secret, but names, owners
// and platforms are personal data.
//
// Do not implement PrivateCarrierLimit here. It switches the Kubernetes store to
// strict decoding, and then one damaged Secret would hide every other device, and
// a later field would stop older replicas.
package v1alpha1

import (
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
)

// The kinds.
const (
	KindDevice      = "Device"
	KindDeviceToken = "DeviceToken"
)

// Kinds lists the kinds of this package, sorted.
var Kinds = []string{KindDevice, KindDeviceToken}

// Limits of the store. A pending browser enrollment past its expiry counts for
// none of them (Device.Lapsed). Whoever creates an object checks them in the same
// transaction.
const (
	MaxDevices        = 20000 // in any state
	MaxPending        = 1000  // of these, pending
	MaxPendingBrowser = 100   // of these, browser enrollments
	MaxTokens         = 1000
	MaxCredentials    = 4 // per device
)

// Limits of the fields, in characters.
const (
	MaxDisplayName = 128
	MaxOwner       = 256
	MaxDescription = 256
	MaxTokenUses   = 100000
)

// DeviceState is the state of a device. Revoking deletes the object; there is no
// state for it.
type DeviceState string

// The states.
const (
	StateActive   DeviceState = "active"
	StatePending  DeviceState = "pending" // waits for an approval or a browser code
	StateDisabled DeviceState = "disabled"
)

// The values of DeviceSpec.Kind.
const (
	DeviceKindAgent   = "agent"   // runs the kudurru agent; credentials of form header
	DeviceKindProfile = "profile" // uses a native DNS profile; credentials of form path
)

// The values of DeviceSpec.Platform.
const (
	PlatformMacOS   = "macos"
	PlatformWindows = "windows"
	PlatformLinux   = "linux"
	PlatformOther   = "other"
)

// The values of DeviceCredential.Form, the spelling of devicecred.Form.
const (
	FormHeader = "header"
	FormPath   = "path"
)

// The values of DeviceSpec.EnrolledVia, and the prefix before a token ID.
const (
	ViaTokenPrefix = "token:"
	ViaBrowser     = "browser"
	ViaProfile     = "profile"
	ViaFile        = "file"
)

// Device is one enrolled device. metadata.name is the device ID, which is the ID of
// its first credential and stays the same when the credential is rotated or the
// device is enrolled again. Cluster-scoped.
type Device struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              DeviceSpec `json:"spec"`
}

// DeviceSpec is the whole record. Group, state and digests are in one object so that
// a change of any of them is one commit.
type DeviceSpec struct {
	// Name is a unique slug, [a-z0-9-]{1,40}. It is what logs show.
	Name        string `json:"name"`
	DisplayName string `json:"displayName,omitempty"`
	// Owner is a principal ID or free text.
	Owner string `json:"owner,omitempty"`
	// Group is "namespace/name" of exactly one ClientGroup.
	Group string      `json:"group"`
	State DeviceState `json:"state"`
	// Kind is agent or profile.
	Kind string `json:"kind"`
	// Platform is macos, windows, linux or other.
	Platform string `json:"platform"`
	// MachineHash is deviceproto.MachineHash as the agent sent it, or empty. It is a
	// claim: it finds the old record of a reimaged laptop and proves nothing.
	MachineHash string `json:"machineHash,omitempty"`
	// Credentials are 1 to MaxCredentials with unique IDs. More than one exists only
	// during a rotation.
	Credentials []DeviceCredential `json:"credentials"`
	// Activation is present only while a browser enrollment waits for its code.
	Activation *DeviceActivation `json:"activation,omitempty"`
	EnrolledAt metav1.Time       `json:"enrolledAt"`
	// EnrolledVia is token:<id>, browser, profile or file.
	EnrolledVia string       `json:"enrolledVia"`
	ApprovedBy  string       `json:"approvedBy,omitempty"`
	ApprovedAt  *metav1.Time `json:"approvedAt,omitempty"`
}

// DeviceCredential is the digest of one credential (internal/devicecred).
type DeviceCredential struct {
	ID string `json:"id"`
	// Form is header or path; the credential is refused in the other form.
	Form string `json:"form"`
	// SHA256 is devicecred.Hash of the complete string.
	SHA256    string      `json:"sha256"`
	CreatedAt metav1.Time `json:"createdAt"`
	// ExpiresAt is set only on a credential that was replaced by a rotation: it
	// works until then. Age alone never ends a credential.
	ExpiresAt *metav1.Time `json:"expiresAt,omitempty"`
}

// DeviceActivation is the open browser enrollment of a device.
type DeviceActivation struct {
	// CodeSHA256 is deviceproto.ActivationDigest of the code.
	CodeSHA256 string      `json:"codeSHA256"`
	ExpiresAt  metav1.Time `json:"expiresAt"`
}

// DeviceToken is an enrollment token. metadata.name is the token ID.
// Cluster-scoped.
type DeviceToken struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              DeviceTokenSpec `json:"spec"`
}

// DeviceTokenSpec says what a token enrolls.
type DeviceTokenSpec struct {
	// SHA256 is devicecred.Hash of the complete token.
	SHA256      string `json:"sha256"`
	Description string `json:"description,omitempty"`
	// Group and Owner are copied to each device the token enrolls.
	Group     string `json:"group,omitempty"`
	Owner     string `json:"owner,omitempty"`
	CreatedBy string `json:"createdBy,omitempty"`
	// MaxUses of 0 means no limit. Uses counts the enrollments.
	MaxUses int `json:"maxUses"`
	Uses    int `json:"uses"`
	// LastDevice is the ID of the device of the last use. On Kubernetes token and
	// device are two writes; an agent that repeats a request which broke off between
	// them is recognized here and not charged again. Revoking or leaving clears it
	// first, so a revoked device cannot come back this way.
	LastDevice string `json:"lastDevice,omitempty"`
	// ExpiresAt is absent only when the creator asked for no expiry.
	ExpiresAt          *metav1.Time `json:"expiresAt,omitempty"`
	RequireApproval    bool         `json:"requireApproval,omitempty"`
	ReplaceSameMachine bool         `json:"replaceSameMachine,omitempty"`
	// Device, when set, makes this a re-enrollment link: one use, no license seat,
	// and it replaces all credentials of exactly this device, whose group, owner
	// and name stay. Group, Owner, RequireApproval and ReplaceSameMachine are then
	// empty.
	Device string `json:"device,omitempty"`
}

// DeviceList is the private storage list of devices.
type DeviceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Device `json:"items"`
}

// DeviceTokenList is the private storage list of enrollment tokens.
type DeviceTokenList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []DeviceToken `json:"items"`
}

// Counts reports whether the device uses a seat of the license: active and
// disabled devices of either kind do, pending ones do not. A disabled device counts
// because disabling must not be a way to swap seats. Everything that counts devices
// uses this function (license check, GET /license, enrollment object, metric).
func (d *Device) Counts() bool {
	return d != nil && (d.Spec.State == StateActive || d.Spec.State == StateDisabled)
}

// Lapsed reports whether the device is a browser enrollment whose code expired. It
// counts for no limit from that moment, and an hourly task deletes it.
func (d *Device) Lapsed(now time.Time) bool {
	return d != nil && d.Spec.State == StatePending && d.Spec.Activation != nil && !now.Before(d.Spec.Activation.ExpiresAt.Time)
}

// Expired reports whether the token is past its expiry.
func (t *DeviceToken) Expired(now time.Time) bool {
	return t.Spec.ExpiresAt != nil && !now.Before(t.Spec.ExpiresAt.Time)
}

// Used reports whether the token has no use left.
func (t *DeviceToken) Used() bool { return t.Spec.MaxUses > 0 && t.Spec.Uses >= t.Spec.MaxUses }

// DeepCopy detaches every list, pointer and map.
func (d *Device) DeepCopy() *Device {
	if d == nil {
		return nil
	}
	out := *d
	out.ObjectMeta = *d.ObjectMeta.DeepCopy()
	if d.Spec.Credentials != nil {
		out.Spec.Credentials = make([]DeviceCredential, len(d.Spec.Credentials))
		for i, c := range d.Spec.Credentials {
			c.ExpiresAt = c.ExpiresAt.DeepCopy()
			out.Spec.Credentials[i] = c
		}
	}
	if d.Spec.Activation != nil {
		a := *d.Spec.Activation
		out.Spec.Activation = &a
	}
	out.Spec.ApprovedAt = d.Spec.ApprovedAt.DeepCopy()
	return &out
}

// DeepCopyObject implements runtime.Object without generated public files.
func (d *Device) DeepCopyObject() runtime.Object {
	if d == nil {
		return nil
	}
	return d.DeepCopy()
}

// DeepCopy detaches metadata and expiry.
func (t *DeviceToken) DeepCopy() *DeviceToken {
	if t == nil {
		return nil
	}
	out := *t
	out.ObjectMeta = *t.ObjectMeta.DeepCopy()
	out.Spec.ExpiresAt = t.Spec.ExpiresAt.DeepCopy()
	return &out
}

// DeepCopyObject implements runtime.Object without generated public files.
func (t *DeviceToken) DeepCopyObject() runtime.Object {
	if t == nil {
		return nil
	}
	return t.DeepCopy()
}

// DeepCopyObject detaches all list members and metadata.
func (l *DeviceList) DeepCopyObject() runtime.Object {
	if l == nil {
		return nil
	}
	out := *l
	l.DeepCopyInto(&out.ListMeta)
	out.Items = make([]Device, len(l.Items))
	for i := range l.Items {
		out.Items[i] = *l.Items[i].DeepCopy()
	}
	return &out
}

// DeepCopyObject detaches all list members and metadata.
func (l *DeviceTokenList) DeepCopyObject() runtime.Object {
	if l == nil {
		return nil
	}
	out := *l
	l.DeepCopyInto(&out.ListMeta)
	out.Items = make([]DeviceToken, len(l.Items))
	for i := range l.Items {
		out.Items[i] = *l.Items[i].DeepCopy()
	}
	return &out
}

// AddToScheme registers the private device kinds and their lists.
func AddToScheme(s *runtime.Scheme) error {
	s.AddKnownTypes(public.GroupVersion, &Device{}, &DeviceList{}, &DeviceToken{}, &DeviceTokenList{})
	metav1.AddToGroupVersion(s, public.GroupVersion)
	return nil
}
