package pipeline

import "github.com/robertherbaugh/kudurru/internal/devicecred"

// Device is the credential of a managed device that came with a query
// (dev-docs/device-agent.md 6.2). A DNS over HTTPS transport or an authenticated
// dnsdist edge sets Client.Device with Cred and nothing else; the raw text of the
// credential does not travel further than the transport. The identify stage fills
// the rest once. Every query without a credential has a nil Client.Device and
// allocates nothing for it.
//
// Client is copied by value into subqueries (DNS64, rewrite chains) and captured
// paths. They share this one Device, so a credential is verified once and charged
// once per request. The fields have no lock: the identify stage writes them before
// any other goroutine can see the request, and only the gate writes Charged after
// that.
type Device struct {
	// Cred is what was presented: credential ID, digest and form.
	Cred devicecred.Presented
	// Checked is true once the identify stage has verified Cred, whatever came out.
	Checked bool
	// Charged is true once the gate (internal/devicegate) has counted this request.
	Charged bool
	// Denied says why the device is not verified; DeviceAllowed while Checked is
	// false and for a verified device.
	Denied DeviceDenial
	// Identity is the verified device, nil unless Checked is true and Denied is
	// DeviceAllowed. It belongs to the policy index: shared by all requests, never
	// modified.
	Identity *DeviceIdentity
}

// Verified reports whether d is a credential that was checked and is valid. It is
// false for nil.
func (d *Device) Verified() bool { return d != nil && d.Checked && d.Identity != nil }

// AddressRecorded reports whether the query log and the traces may store the client
// address of a query with this Device. It is true for nil, a query without a
// credential, and false for a credential that is not verified: a stranger's address
// next to a credential that belongs to somebody else says nothing about either.
func (d *Device) AddressRecorded() bool {
	return d == nil || d.Verified() && d.Identity.RecordAddress
}

// DeviceIdentity is one enrolled device as the query path sees it. The policy index
// builds it once per credential and publication.
type DeviceIdentity struct {
	// ID is the device ID, 12 characters of a-z and 2-7.
	ID string
	// Name is the unique slug of the device. <Name>.devices.internal is its name for
	// $client rules.
	Name string
	// Group is the ClientGroup ("namespace/name") whose policies apply; the default
	// group when the one of the device does not exist.
	Group string
	// CredentialID is the ID of the credential that was presented; empty when an
	// administrator asks as the device (POST /dns/query). A device has more than one
	// credential only while a rotation overlaps.
	CredentialID string
	// ConfigTag is the present tag of the device's config, for the reply header
	// Kudurru-Config (ConfigTag in api/devicekinds/v1alpha1).
	ConfigTag string
	// LogName is "device:" + Name, the client name in the query log.
	LogName string
	// ClientNames holds the one name <Name>.devices.internal, what $client rules
	// match. It is shared: read it, never modify it.
	ClientNames []string
	// RecordAddress allows the query log and the traces to store the client address
	// of this device (the setting devices.recordAddress). The zero value stores
	// no address.
	RecordAddress bool
	// PrivateZones lets the device pass the allowOnlyPrivate rule of a zone
	// (dev-docs/device-agent.md 6.4).
	PrivateZones bool
}

// DeviceDenial says why a presented credential was not accepted. Each value but
// DeviceAllowed has one refusal of dev-docs/device-agent.md 5.8.
type DeviceDenial uint8

// The values of DeviceDenial.
const (
	DeviceAllowed DeviceDenial = iota
	// DeviceUnknown is an unknown ID, a wrong secret or a wrong form; the three are
	// never told apart.
	DeviceUnknown
	// DeviceDisabled, DevicePending and DeviceExpired are only given to a caller
	// whose secret matched.
	DeviceDisabled
	DevicePending
	DeviceExpired
	// DeviceUnavailable: there is no policy index yet, or devices.enabled is off.
	DeviceUnavailable
)

// String returns the value of the result label of kudurru_device_auth_total.
func (d DeviceDenial) String() string {
	switch d {
	case DeviceAllowed:
		return "ok"
	case DeviceUnknown:
		return "unknown"
	case DeviceDisabled:
		return "disabled"
	case DevicePending:
		return "pending"
	case DeviceExpired:
		return "expired"
	case DeviceUnavailable:
		return "unavailable"
	}
	return "invalid"
}
