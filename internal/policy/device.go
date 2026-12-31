package policy

import (
	"cmp"
	"crypto/sha256"
	"crypto/subtle"
	"slices"
	"time"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
)

// DeviceDomain is the suffix of the name that $client rules match for a device:
// <name>.devices.internal (dev-docs/device-agent.md 6.2).
const DeviceDomain = "devices.internal"

// maxDeviceDiagnoses bounds the diagnoses of one reason. Thousands of devices can
// share one missing group; one message each would push the message list of the API
// over its limit and hide every other problem.
const maxDeviceDiagnoses = 50

// DeviceSet is everything an Index needs to know about managed devices
// (dev-docs/device-agent.md 6.2). The zero value means that devices are off.
//
// SQLite nodes pass it to Build in Input.Devices, from the same image as the client
// groups. Kubernetes nodes hand it to the zone cache as the external input that
// Options.DevicesInput names; every change of a device, of the devices settings or of
// the pins sets a new value, and a change of a token does not. A DeviceSet is never
// modified after it was handed over.
type DeviceSet struct {
	// Enabled is the setting devices.enabled. While it is false every credential is
	// answered with pipeline.DeviceUnavailable; the devices still count
	// (CountedDevices).
	Enabled bool
	// Seed is deviceproto.Seed of this server: instance, resolved endpoints, pins and
	// logging. It goes into the config tag of each device and has to be equal on all
	// nodes.
	Seed [32]byte
	// RecordAddress is the setting devices.recordAddress: the query log and the
	// traces may store the client address of a device (pipeline.DeviceIdentity).
	RecordAddress bool
	// Devices are all stored devices in any state and any order. Build skips one that
	// does not pass Validate with a diagnosis, puts one whose group does not exist
	// into the default group with ReasonMissingReference, and gives a credential ID
	// that two devices claim to the one enrolled first (diagnosis
	// DuplicateCredential for the other).
	Devices []*devicev1.Device
}

// deviceIndex is the device part of an Index: nil while no valid device is stored
// and devices are off, so that an installation without devices has nothing of it.
type deviceIndex struct {
	enabled     bool
	counted     int
	credentials map[string]deviceCredential // by credential ID
	devices     map[string]deviceEntry      // by device ID
}

type deviceCredential struct {
	digest [sha256.Size]byte
	form   devicecred.Form
	state  devicev1.DeviceState
	// expires is the exclusive end of a replaced credential; zero for no end.
	expires  time.Time
	identity *pipeline.DeviceIdentity
	device   *devicev1.Device
}

type deviceEntry struct {
	membership *Membership
	// identity has no credential ID; nil when the device may not query.
	identity *pipeline.DeviceIdentity
}

// noDigest is what a presented digest is compared with when its credential ID is
// unknown. No credential has it: it is not the SHA-256 of a string anybody knows.
var noDigest [sha256.Size]byte

// VerifyDevice checks a presented credential against this index at the time of the
// query. Exactly one of the results is set: the identity of the credential, which is
// shared and must not be modified, or the reason of the denial.
//
// An unknown ID, a wrong secret and a wrong form all return pipeline.DeviceUnknown
// after the same work: the digest is compared in constant time, for an unknown ID
// with a fixed one. State and expiry are looked at only after the secret matched, so
// only its holder learns "disabled". Without an index (nil), or while
// DeviceSet.Enabled is false, the reason is pipeline.DeviceUnavailable for every
// credential; an enabled set without any device answers pipeline.DeviceUnknown.
//
// It takes no lock and does not allocate.
func (ix *Index) VerifyDevice(p devicecred.Presented, at time.Time) (*pipeline.DeviceIdentity, pipeline.DeviceDenial) {
	if ix == nil || ix.devices == nil || !ix.devices.enabled {
		return nil, pipeline.DeviceUnavailable
	}
	c, known := ix.devices.credentials[p.ID]
	digest := &c.digest
	if !known {
		digest = &noDigest
	}
	match := subtle.ConstantTimeCompare(p.Sum[:], digest[:]) == 1
	if !known || !match || p.Form != c.form {
		return nil, pipeline.DeviceUnknown
	}
	switch {
	case !c.expires.IsZero() && !at.Before(c.expires):
		return nil, pipeline.DeviceExpired
	case c.state == devicev1.StateActive:
		return c.identity, pipeline.DeviceAllowed
	case c.state == devicev1.StatePending:
		return nil, pipeline.DevicePending
	}
	return nil, pipeline.DeviceDisabled
}

// DeviceByID returns the identity of a device that may query now, without a
// credential, so that an administrator can ask as the device (POST /dns/query). ok is
// false for an unknown, pending or disabled device and while devices are off. It is
// true at most when VerifyDevice accepted one of the device's credentials.
func (ix *Index) DeviceByID(id string) (identity *pipeline.DeviceIdentity, ok bool) {
	if ix == nil || ix.devices == nil || !ix.devices.enabled {
		return nil, false
	}
	e := ix.devices.devices[id]
	return e.identity, e.identity != nil
}

// StoredDevice returns the stored device that holds a credential with this ID, in any
// state, with or without DeviceSet.Enabled, and also after the credential expired. The
// agent API authenticates with it (ee/devices.Reader): it compares the digest itself
// and knows the states that VerifyDevice hides. The object is shared and must not be
// modified.
func (ix *Index) StoredDevice(credentialID string) (*devicev1.Device, bool) {
	if ix == nil || ix.devices == nil {
		return nil, false
	}
	c, ok := ix.devices.credentials[credentialID]
	return c.device, ok
}

// CountedDevices returns the number of devices that count against the license, the
// active and the disabled ones (devicev1.Device.Counts), whether or not
// DeviceSet.Enabled is true. It is computed once in Build, costs nothing to read and
// returns 0 for a nil index.
func (ix *Index) CountedDevices() int {
	if ix == nil || ix.devices == nil {
		return 0
	}
	return ix.devices.counted
}

// HasDevices reports whether a valid device is stored, in any state and with or
// without DeviceSet.Enabled. Answers then depend on the client.
func (ix *Index) HasDevices() bool {
	return ix != nil && ix.devices != nil && len(ix.devices.devices) > 0
}

// deviceMembership is the membership of a query that came with a credential: the one
// group of a verified device. A credential that is not verified, or whose device is
// not in this index, gets the default group. The control stage refuses the first and
// no query should reach a policy with the second; neither is ever matched by its
// address, because the address belongs to the network the device is on.
func (ix *Index) deviceMembership(d *pipeline.Device) *Membership {
	if d.Verified() && ix.devices != nil {
		if e, ok := ix.devices.devices[d.Identity.ID]; ok {
			return e.membership
		}
	}
	return ix.def
}

// compileDevices fills ix.devices. It runs after intern, which sets ix.def. groups are
// the enabled client groups in the order of groupNum.
func (b *builder) compileDevices(in DeviceSet, groups []*v1alpha1.ClientGroup) {
	if !in.Enabled && len(in.Devices) == 0 {
		return
	}
	out := &deviceIndex{
		enabled:     in.Enabled,
		credentials: make(map[string]deviceCredential, len(in.Devices)),
		devices:     make(map[string]deviceEntry, len(in.Devices)),
	}
	b.ix.devices = out
	diags := map[string]int{}
	diag := func(d *devicev1.Device, reason, format string, args ...any) {
		if diags[reason]++; diags[reason] <= maxDeviceDiagnoses {
			b.diag("Device", d.Name, reason, format, args...)
		}
	}
	defer func() {
		for reason, n := range diags {
			if n > maxDeviceDiagnoses {
				b.diag("Device", "", reason, "%d more devices have this problem", n-maxDeviceDiagnoses)
			}
		}
	}()

	devices := make([]*devicev1.Device, 0, len(in.Devices))
	for _, d := range in.Devices {
		if d == nil {
			continue
		}
		// The errors name a field and never quote a value.
		if err := d.Validate(); err != nil {
			diag(d, ReasonInvalidDevice, "%v; the device is ignored and its credentials are unknown", err)
			continue
		}
		devices = append(devices, d)
	}
	// The device enrolled first keeps a credential ID that two claim. The order is
	// also the same on every node.
	slices.SortStableFunc(devices, func(a, b *devicev1.Device) int {
		return cmp.Or(a.Spec.EnrolledAt.Compare(b.Spec.EnrolledAt.Time), cmp.Compare(a.Name, b.Name))
	})
	for _, d := range devices {
		if _, again := out.devices[d.Name]; again {
			diag(d, ReasonInvalidDevice, "another device has the same ID; the one enrolled first is used")
			continue
		}
		if d.Counts() {
			out.counted++
		}
		group, membership := b.deviceGroup(d, diag)
		var spec *v1alpha1.DeviceSettings
		if group >= 0 {
			spec = groups[group].Spec.Devices
		}
		identity := pipeline.DeviceIdentity{
			ID: d.Name, Name: d.Spec.Name,
			ConfigTag:     devicev1.ConfigTag(in.Seed, spec, d),
			LogName:       "device:" + d.Spec.Name,
			ClientNames:   []string{d.Spec.Name + "." + DeviceDomain},
			PrivateZones:  devicev1.PrivateZonesAllowed(spec),
			RecordAddress: in.RecordAddress,
		}
		if group >= 0 {
			identity.Group = b.ix.groupIDs[group]
		}
		entry, usable := deviceEntry{membership: membership}, false
		for i := range d.Spec.Credentials {
			c := &d.Spec.Credentials[i]
			if first, taken := out.credentials[c.ID]; taken {
				diag(d, ReasonDuplicateCredential, "device %s was enrolled first with credential %s and keeps it; enroll this device again", first.device.Name, c.ID)
				continue
			}
			digest, _ := devicecred.ParseDigest(c.SHA256) // Validate checked it
			form, _ := devicecred.ParseForm(c.Form)
			credential := deviceCredential{digest: digest, form: form, state: d.Spec.State, device: d}
			if c.ExpiresAt != nil {
				credential.expires = c.ExpiresAt.Time
			} else {
				usable = true
			}
			mine := identity
			mine.CredentialID = c.ID
			credential.identity = &mine
			out.credentials[c.ID] = credential
		}
		if d.Spec.State == devicev1.StateActive && usable {
			entry.identity = &identity
		}
		out.devices[d.Name] = entry
	}
}

// deviceGroup finds the group of a device: its own, else the default group, else none
// (-1). A device without its group stays filtered by the default group.
func (b *builder) deviceGroup(d *devicev1.Device, diag func(*devicev1.Device, string, string, ...any)) (int, *Membership) {
	if g, ok := b.groupNum[d.Spec.Group]; ok {
		return g, b.membership([]int{g}, TierDevice)
	}
	reason, problem := ReasonMissingReference, "does not exist"
	if b.disabled["ClientGroup/"+d.Spec.Group] {
		reason, problem = ReasonDisabled, `is disabled (kudurru.io/enabled: "false")`
	}
	diag(d, reason, "client group %q %s; the default group applies", d.Spec.Group, problem)
	if g, ok := b.groupNum[objectID(b.opts.DefaultNamespace, DefaultGroupName)]; ok {
		return g, b.membership([]int{g}, TierDevice)
	}
	return -1, &Membership{Tier: TierDevice, set: b.ix.policySetFor(nil)}
}
