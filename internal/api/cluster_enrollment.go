package api

import (
	"net/http"
	"time"
)

// ClusterEnrollmentReview is an explicit observation for operator review. Its
// digests are comparison operands, never membership or authorization grants.
type ClusterEnrollmentReview struct {
	ClusterID    string `json:"clusterID" minLength:"36" maxLength:"36"`
	MemberID     string `json:"memberID" minLength:"36" maxLength:"36"`
	SourceDigest string `json:"sourceDigest" minLength:"64" maxLength:"64"`
	OwnerDigest  string `json:"ownerDigest" minLength:"64" maxLength:"64"`
}

// ClusterEnrollmentInfo describes the current complete local enrollment owner.
type ClusterEnrollmentInfo struct {
	ClusterEnrollmentReview
	Mode    string                    `json:"mode"`
	Dormant bool                      `json:"dormant"`
	Members []ClusterEnrollmentMember `json:"members,omitempty" maxItems:"256"`
}

// ClusterEnrollmentMember is the public part of a reviewed roster entry.
// Names may be reused after retirement. IDs and revocations are permanent.
type ClusterEnrollmentMember struct {
	MemberID string `json:"memberID"`
	Name     string `json:"name"`
	Revoked  bool   `json:"revoked"`
}

// ClusterRemoveMemberCommand binds the decision to one reviewed roster.
type ClusterRemoveMemberCommand struct {
	ClusterEnrollmentReview
	TargetMemberID string `json:"targetMemberID" minLength:"36" maxLength:"36"`
	ConfirmNode    string `json:"confirmNode" minLength:"1" maxLength:"63"`
	Reason         string `json:"reason" minLength:"1" maxLength:"512"`
}

// ClusterRemoveMemberReceipt reports durable revocation on the primary.
type ClusterRemoveMemberReceipt struct {
	Committed      bool   `json:"committed"`
	TargetMemberID string `json:"targetMemberID"`
}

// ActivateClusterCommand carries a separately reviewed source and local member
// intent. A refused request is never automatically refreshed or replayed.
type ActivateClusterCommand struct {
	ClusterEnrollmentReview
	Name    string `json:"name" minLength:"1" maxLength:"63"`
	Address string `json:"address" minLength:"1" maxLength:"320"`
	Reason  string `json:"reason" minLength:"1" maxLength:"512"`
}

// ClusterActivationReceipt reports actual durable completion, not listener,
// publication, peer connectivity or quorum readiness. No secret is returned.
type ClusterActivationReceipt struct {
	Committed       bool   `json:"committed"`
	ClusterID       string `json:"clusterID"`
	MemberID        string `json:"memberID"`
	RestartRequired bool   `json:"restartRequired"`
}

// ClusterJoinTokenCommand retains an absolute invitation expiry. The server
// never renews it after body acquisition, a refusal, or a lost response.
type ClusterJoinTokenCommand struct {
	ClusterEnrollmentReview
	Name      string    `json:"name" minLength:"1" maxLength:"63"`
	Address   string    `json:"address" minLength:"1" maxLength:"320"`
	ExpiresAt time.Time `json:"expiresAt"`
	Reason    string    `json:"reason" minLength:"1" maxLength:"512"`
}

// ClusterJoinTokenReceipt contains a bearer secret intentionally exported only
// under the original command's confirmed completion and bounded output scope.
// It must not be logged, placed in a URL or stored as unsealed response dedup.
type ClusterJoinTokenReceipt struct {
	Committed  bool      `json:"committed"`
	Invitation string    `json:"invitation"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

// ClusterEnrollmentRuntime excludes legacy, central and Kubernetes fallbacks.
type ClusterEnrollmentRuntime interface{ ClusterEnrollmentAvailable() bool }

func (s *Server) registerClusterEnrollment() {
	s.registerClusterPromotion()
	s.registerClusterAnchors()
	for _, route := range []struct {
		method, path, id, summary, verb string
		request, response               any
	}{
		{http.MethodGet, "/cluster/enrollment", "getClusterEnrollment", "Review the complete local enrollment source", "read", nil, ClusterEnrollmentInfo{}},
		{http.MethodPost, "/cluster/activate", "activateCluster", "Activate an explicitly reviewed standalone SQLite primary", "join", ActivateClusterCommand{}, ClusterActivationReceipt{}},
		{http.MethodPost, "/cluster/join-token", "issueClusterJoinToken", "Issue an invitation from an explicitly reviewed primary", "join", ClusterJoinTokenCommand{}, ClusterJoinTokenReceipt{}},
		{http.MethodPost, "/cluster/remove-member", "removeClusterMember", "Permanently revoke a reviewed follower on the primary", "join", ClusterRemoveMemberCommand{}, ClusterRemoveMemberReceipt{}},
	} {
		op := operation(route.method, route.path, route.id, route.summary, "cluster")
		op.Description = "Complete nonstatic SQLite runtime only. Activation requires current cluster.join authority, cookie CSRF when applicable, and exact separately reviewed cluster/member/source/owner identities. One original 30-second request; no automatic refresh or retry. A confirmed commit requires process restart to mount the enrolled member listener. A lost or unknown response does not prove rollback; inspect enrollment before any new decision."
		if route.path == "/cluster/join-token" {
			op.BodyReadTimeout = 30 * time.Second // root clamps this to the earlier original bound
			op.Description = "Complete enrolled Primary SQLite runtime only. Requires current cluster.join, cookie CSRF when applicable, exact separately reviewed source/owner identities, target name/address and absolute expiresAt (at most ten minutes). Source capture precedes body acquisition. The bearer invitation is emitted only after confirmed commit, under the original finite authorization and Store output exclusions; only its hash is stored. No automatic refresh, redirect or retry. A lost response does not prove rollback; do not replay this command. Transfer the invitation privately to the intended joining member."
		}
		if route.path == "/cluster/remove-member" {
			op.BodyReadTimeout = 30 * time.Second
			op.Description = "Enrolled SQLite primary only. Requires cluster.join, cookie CSRF when applicable, the four identities from GET /cluster/enrollment, the target member ID, its exact name as confirmNode and an audit reason. Stop or isolate the follower first. The original 30-second request commits revocation and audit together. The ID and key remain retired permanently. Inspect enrollment after an uncertain response. Never retry automatically."
		}
		available := func() error {
			runtime, ok := s.opts.CanonicalSettings.(ClusterEnrollmentRuntime)
			if s.staticMode() || !ok || !runtime.ClusterEnrollmentAvailable() || s.opts.AuthHandler == nil {
				return newError(http.StatusServiceUnavailable, KeyUnavailable, "cluster enrollment unavailable", "requires the complete nonstatic SQLite runtime")
			}
			return nil
		}
		s.forwardWithCapability(op, perm{resource: "cluster", verb: route.verb}, route.request, route.response, available)
	}
}
