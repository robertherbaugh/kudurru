package v1alpha1

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// ErrInvalid is wrapped by every error of the Validate methods. The errors name the
// field and never its value, because a value can be a name of a person or a digest.
var ErrInvalid = errors.New("invalid device record")

func invalid(field string) error { return fmt.Errorf("%w: %s", ErrInvalid, field) }

// Validate checks every rule of dev-docs/device-agent.md 4.1 that one record can
// prove. Not checked here, because it needs the other records or the settings: that
// the name and the credential IDs are unique, that the group exists, and the limits.
// A reader that finds an invalid record skips it and reports a diagnosis; one bad
// record must never hide the others.
func (d *Device) Validate() error {
	if d == nil {
		return invalid("no record")
	}
	s := &d.Spec
	switch {
	case d.Namespace != "" || !devicecred.ValidID(d.Name):
		return invalid("metadata.name")
	case !deviceproto.ValidName(s.Name):
		return invalid("spec.name")
	case !text(s.DisplayName, MaxDisplayName):
		return invalid("spec.displayName")
	case !text(s.Owner, MaxOwner):
		return invalid("spec.owner")
	case !ValidGroup(s.Group):
		return invalid("spec.group")
	case s.State != StateActive && s.State != StatePending && s.State != StateDisabled:
		return invalid("spec.state")
	case s.Kind != DeviceKindAgent && s.Kind != DeviceKindProfile:
		return invalid("spec.kind")
	case s.Platform != PlatformMacOS && s.Platform != PlatformWindows && s.Platform != PlatformLinux && s.Platform != PlatformOther:
		return invalid("spec.platform")
	case s.MachineHash != "" && !digest(s.MachineHash):
		return invalid("spec.machineHash")
	case len(s.Credentials) == 0 || len(s.Credentials) > MaxCredentials:
		return invalid("spec.credentials")
	case !validVia(s.EnrolledVia):
		return invalid("spec.enrolledVia")
	case !text(s.ApprovedBy, MaxOwner):
		return invalid("spec.approvedBy")
	}
	form := FormHeader
	if s.Kind == DeviceKindProfile {
		form = FormPath
	}
	seen := map[string]bool{}
	for _, c := range s.Credentials {
		if !devicecred.ValidID(c.ID) || seen[c.ID] || c.Form != form || !digest(c.SHA256) {
			return invalid("spec.credentials")
		}
		seen[c.ID] = true
	}
	if a := s.Activation; a != nil && (s.State != StatePending || s.EnrolledVia != ViaBrowser || !digest(a.CodeSHA256) || a.ExpiresAt.IsZero()) {
		return invalid("spec.activation")
	}
	return nil
}

// Validate checks every rule of dev-docs/device-agent.md 4.1 for a token.
func (t *DeviceToken) Validate() error {
	if t == nil {
		return invalid("no record")
	}
	s := &t.Spec
	switch {
	case t.Namespace != "" || !devicecred.ValidID(t.Name):
		return invalid("metadata.name")
	case !digest(s.SHA256):
		return invalid("spec.sha256")
	case !text(s.Description, MaxDescription):
		return invalid("spec.description")
	case !text(s.Owner, MaxOwner):
		return invalid("spec.owner")
	case !text(s.CreatedBy, MaxOwner):
		return invalid("spec.createdBy")
	case s.MaxUses < 0 || s.MaxUses > MaxTokenUses:
		return invalid("spec.maxUses")
	case s.Uses < 0 || s.MaxUses > 0 && s.Uses > s.MaxUses:
		return invalid("spec.uses")
	case s.LastDevice != "" && !devicecred.ValidID(s.LastDevice):
		return invalid("spec.lastDevice")
	case s.ExpiresAt != nil && s.ExpiresAt.IsZero():
		return invalid("spec.expiresAt")
	}
	if s.Device == "" {
		if !ValidGroup(s.Group) {
			return invalid("spec.group")
		}
		return nil
	}
	if !devicecred.ValidID(s.Device) || s.MaxUses != 1 || s.Group != "" || s.Owner != "" || s.RequireApproval || s.ReplaceSameMachine {
		return invalid("spec.device")
	}
	return nil
}

// ValidGroup accepts "namespace/name" with two DNS-1123 names.
func ValidGroup(s string) bool {
	namespace, name, ok := strings.Cut(s, "/")
	return ok && len(validation.IsDNS1123Label(namespace)) == 0 && len(validation.IsDNS1123Subdomain(name)) == 0
}

func validVia(s string) bool {
	if id, ok := strings.CutPrefix(s, ViaTokenPrefix); ok {
		return devicecred.ValidID(id)
	}
	return s == ViaBrowser || s == ViaProfile || s == ViaFile
}

func digest(s string) bool {
	_, ok := devicecred.ParseDigest(s)
	return ok
}

// text accepts at most limit characters of UTF-8 without control characters.
func text(s string, limit int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= limit && !strings.ContainsFunc(s, unicode.IsControl)
}
