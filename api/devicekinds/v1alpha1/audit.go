package v1alpha1

import (
	"encoding/json"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The audit documents are allowlists, as for an API token: a new field stays out of
// the audit trail until somebody adds it here. sha256, codeSHA256 and machineHash
// are never in one.

type auditCredential struct {
	ID        string       `json:"id"`
	Form      string       `json:"form"`
	CreatedAt metav1.Time  `json:"createdAt"`
	ExpiresAt *metav1.Time `json:"expiresAt,omitempty"`
}

// AuditDocument describes the device without a digest. internal/auditdocument uses
// it for every event about a Device.
func (d *Device) AuditDocument() json.RawMessage {
	if d == nil {
		return nil
	}
	type spec struct {
		Name                string            `json:"name"`
		DisplayName         string            `json:"displayName,omitempty"`
		Owner               string            `json:"owner,omitempty"`
		Group               string            `json:"group"`
		State               DeviceState       `json:"state"`
		Kind                string            `json:"kind"`
		Platform            string            `json:"platform"`
		Credentials         []auditCredential `json:"credentials"`
		ActivationExpiresAt *metav1.Time      `json:"activationExpiresAt,omitempty"`
		EnrolledAt          metav1.Time       `json:"enrolledAt"`
		EnrolledVia         string            `json:"enrolledVia"`
		ApprovedBy          string            `json:"approvedBy,omitempty"`
		ApprovedAt          *metav1.Time      `json:"approvedAt,omitempty"`
	}
	s := d.Spec
	out := spec{
		Name: s.Name, DisplayName: s.DisplayName, Owner: s.Owner, Group: s.Group, State: s.State, Kind: s.Kind, Platform: s.Platform,
		Credentials: []auditCredential{}, EnrolledAt: s.EnrolledAt, EnrolledVia: s.EnrolledVia, ApprovedBy: s.ApprovedBy, ApprovedAt: s.ApprovedAt,
	}
	for _, c := range s.Credentials {
		out.Credentials = append(out.Credentials, auditCredential{ID: c.ID, Form: c.Form, CreatedAt: c.CreatedAt, ExpiresAt: c.ExpiresAt})
	}
	if s.Activation != nil {
		out.ActivationExpiresAt = &s.Activation.ExpiresAt
	}
	b, _ := json.Marshal(struct {
		ID   string `json:"id"`
		Spec spec   `json:"spec"`
	}{d.Name, out})
	return b
}

// AuditDocument describes the token without its digest. internal/auditdocument uses
// it for every event about a DeviceToken.
func (t *DeviceToken) AuditDocument() json.RawMessage {
	if t == nil {
		return nil
	}
	type spec struct {
		Description        string       `json:"description,omitempty"`
		Group              string       `json:"group,omitempty"`
		Owner              string       `json:"owner,omitempty"`
		CreatedBy          string       `json:"createdBy,omitempty"`
		MaxUses            int          `json:"maxUses"`
		Uses               int          `json:"uses"`
		LastDevice         string       `json:"lastDevice,omitempty"`
		ExpiresAt          *metav1.Time `json:"expiresAt"`
		RequireApproval    bool         `json:"requireApproval"`
		ReplaceSameMachine bool         `json:"replaceSameMachine"`
		Device             string       `json:"device,omitempty"`
	}
	s := t.Spec
	b, _ := json.Marshal(struct {
		ID   string `json:"id"`
		Spec spec   `json:"spec"`
	}{t.Name, spec{
		Description: s.Description, Group: s.Group, Owner: s.Owner, CreatedBy: s.CreatedBy, MaxUses: s.MaxUses, Uses: s.Uses,
		LastDevice: s.LastDevice, ExpiresAt: s.ExpiresAt, RequireApproval: s.RequireApproval, ReplaceSameMachine: s.ReplaceSameMachine, Device: s.Device,
	}})
	return b
}
