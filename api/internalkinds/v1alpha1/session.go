/*
Copyright 2026 Robert Herbaugh.

SPDX-License-Identifier: LicenseRef-Kudurru-Community
See the LICENSE file in the repository root.
*/

package v1alpha1

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// SessionSpec is one enrolled browser session. It names the owner and the
// lifetime; it holds no credential. The sealed cookie proves the session, and
// this record keeps the cookie valid: without it the cookie is refused.
type SessionSpec struct {
	// OwnerID is the principal ID of the owner ("local:alice", "oidc:…").
	OwnerID string `json:"ownerID"`
	// AccountUID is the owner's account incarnation.
	AccountUID string `json:"accountUID"`
	// IssuedAt is the sign-in.
	IssuedAt metav1.Time `json:"issuedAt"`
	// ExpiresAt is the end of the absolute lifetime.
	ExpiresAt metav1.Time `json:"expiresAt"`
}

// SessionStatus records use.
type SessionStatus struct {
	// IdleExpiresAt is the last recorded idle deadline. The cookie has the
	// exact one; this one is some minutes behind it.
	// +optional
	IdleExpiresAt *metav1.Time `json:"idleExpiresAt,omitempty"`
}

// Session is an internal kind: the server-side record of a browser session.
//
// +kubebuilder:object:root=true
type Session struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec SessionSpec `json:"spec"`
	// +optional
	Status SessionStatus `json:"status,omitempty"`
}

// SessionList contains a list of Session.
//
// +kubebuilder:object:root=true
type SessionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Session `json:"items"`
}

// SessionName is the object name of the session with the cookie's identifier
// sid. It is a digest, so a list of sessions does not show the identifiers.
func SessionName(sid string) string {
	sum := sha256.Sum256([]byte(sid))
	return hex.EncodeToString(sum[:16])
}

var (
	sessionNamePattern     = regexp.MustCompile(`^[0-9a-f]{32}$`)
	externalAccountPattern = regexp.MustCompile(`^ea-[0-9a-f]{32}\.[0-9a-f]{32}$`)
)

// Validate implements Validator.
func (s *Session) Validate() error {
	errs := validateMeta(KindSession, s.Namespace, s.Name)
	if !sessionNamePattern.MatchString(s.Name) {
		errs.add("metadata.name", "must be a session digest")
	}
	if s.Spec.OwnerID == "" || s.Spec.AccountUID == "" {
		errs.add("spec", "a session needs its owner and account")
	}
	if s.Spec.IssuedAt.IsZero() || !s.Spec.ExpiresAt.After(s.Spec.IssuedAt.Time) {
		errs.add("spec.expiresAt", "must be after issuedAt")
	}
	return errs.err(KindSession, s.Namespace, s.Name)
}

// ExcludeFromBackup keeps sessions out of full backups: a restore must not
// make a revoked session valid again.
func (s *Session) ExcludeFromBackup() bool { return true }

// ExternalAccountSpec is a person who signed in through an identity provider.
// The provider owns the profile, which each sign-in refreshes; kudurru owns
// Disabled and ValidAfter.
type ExternalAccountSpec struct {
	// UID is the account's own identity. It stays the same after a restore,
	// unlike the object's UID.
	UID string `json:"uid"`
	// Provider, Issuer and Subject are the identity. An email or a username
	// is never part of it.
	Provider string `json:"provider"`
	Issuer   string `json:"issuer"`
	Subject  string `json:"subject"`
	// +optional
	Username string `json:"username,omitempty"`
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// +optional
	Email string `json:"email,omitempty"`
	// Groups are those of the last sign-in, for display. Authorization never
	// reads them.
	// +optional
	Groups []string `json:"groups,omitempty"`
	// CreatedAt is the first sign-in.
	CreatedAt metav1.Time `json:"createdAt"`
	// Disabled refuses every credential of the account.
	// +optional
	Disabled bool `json:"disabled,omitempty"`
	// ValidAfter refuses every credential issued at or before it.
	// +optional
	ValidAfter *metav1.Time `json:"validAfter,omitempty"`
}

// ExternalAccount is an internal kind: the account of an OIDC user.
//
// +kubebuilder:object:root=true
type ExternalAccount struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec ExternalAccountSpec `json:"spec"`
}

// ExternalAccountList contains a list of ExternalAccount.
//
// +kubebuilder:object:root=true
type ExternalAccountList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ExternalAccount `json:"items"`
}

// ExternalAccountName is the object name of the account of one identity.
func ExternalAccountName(provider, issuer, subject string) string {
	sum := sha256.Sum256([]byte(provider + "\x00" + issuer + "\x00" + subject))
	return ExternalAccountObject(hex.EncodeToString(sum[:]))
}

// ExternalAccountObject returns the object name for the 64-digit digest that
// the API shows. The digest is split because a DNS label has 63 characters.
func ExternalAccountObject(digest string) string {
	if len(digest) != 64 {
		return ""
	}
	return "ea-" + digest[:32] + "." + digest[32:]
}

// Digest is the name of the account in the API.
func (a *ExternalAccount) Digest() string {
	if !externalAccountPattern.MatchString(a.Name) {
		return ""
	}
	return a.Name[3:35] + a.Name[36:]
}

// Validate implements Validator.
func (a *ExternalAccount) Validate() error {
	errs := validateMeta(KindExternalAccount, a.Namespace, a.Name)
	if a.Spec.Provider == "" || a.Spec.Issuer == "" || a.Spec.Subject == "" {
		errs.add("spec", "an account needs its provider, issuer and subject")
	}
	if a.Name != ExternalAccountName(a.Spec.Provider, a.Spec.Issuer, a.Spec.Subject) {
		errs.add("metadata.name", "must match the account identity")
	}
	if !sessionNamePattern.MatchString(a.Spec.UID) {
		errs.add("spec.uid", "must be 32 hexadecimal digits")
	}
	if a.Spec.CreatedAt.IsZero() {
		errs.add("spec.createdAt", "required")
	}
	return errs.err(KindExternalAccount, a.Namespace, a.Name)
}
