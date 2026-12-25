package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/auth"
	"github.com/robertherbaugh/kudurru/internal/cluster/enrollment"
	"github.com/robertherbaugh/kudurru/internal/cluster/enrollment/persistence"
	"github.com/robertherbaugh/kudurru/internal/servingauth"
	"github.com/robertherbaugh/kudurru/internal/servinghttp"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/store/replication"
	"github.com/robertherbaugh/kudurru/internal/store/sqlite"
)

func validMemberRemoval(in api.ClusterRemoveMemberCommand) bool {
	id, err := uuid.Parse(in.TargetMemberID)
	return err == nil && id != uuid.Nil && id.String() == in.TargetMemberID &&
		validClusterReview(in.ClusterEnrollmentReview) && in.TargetMemberID != in.MemberID &&
		strings.TrimSpace(in.ConfirmNode) != "" && len(in.ConfirmNode) <= 63 &&
		strings.TrimSpace(in.Reason) != "" && len(in.Reason) <= 512
}

// captureClusterOutput checks cluster.join, CSRF and primary status and binds
// the original serving source before the body is read. Never refresh a stale
// review, even if another member has since taken the same name.
func (h *servingHTTP) removeClusterMember(w http.ResponseWriter, r *http.Request) error {
	request, ok := r.Context().Value(clusterOutputRequestKey{}).(*sqlite.CommandOutputRequest)
	if !ok || request == nil {
		return clusterIssueConflict()
	}
	proof, err := servinghttp.Credential(r.Context())
	if err != nil {
		return err
	}
	token, err := servinghttp.SourceToken(r.Context())
	if err != nil {
		return err
	}
	if r.URL.RawQuery != "" {
		return servingHTTPInvalid("remove-member does not accept query parameters")
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		return servingHTTPInvalid("invalid remove-member command")
	}
	var in api.ClusterRemoveMemberCommand
	if err := decodeReviewedCommandJSON(raw, &in, "invalid remove-member command",
		"clusterID", "memberID", "sourceDigest", "ownerDigest", "targetMemberID", "confirmNode", "reason"); err != nil {
		return err
	}
	if !validMemberRemoval(in) {
		return servingHTTPInvalid("exact reviewed identities, a different member ID, confirmed node name and audit reason required")
	}
	a := token.Authority()
	if a.Mode != replication.Primary || a.Term.ClusterID != in.ClusterID || a.MemberID != in.MemberID ||
		a.Term.PrimaryID != a.MemberID || token.Generation().Digest != in.SourceDigest {
		return clusterIssueConflict()
	}
	s := h.opts.Runtime
	committed, err := s.currentAuthCommandOutput(r.Context(), request, func(ctx context.Context, tx *sqlite.CommandTx, deps servingauth.Dependencies) error {
		principal, decision, err := servingauth.ReauthorizeCurrentWithClock(ctx, tx, deps, proof, servingHTTPCluster("cluster", "join"), s.opts.Now)
		if err != nil {
			return err
		}
		owner, err := persistence.Load(ctx, tx)
		if err != nil {
			return err
		}
		if owner.State() == nil || owner.Digest() != in.OwnerDigest || in.TargetMemberID == tx.Authority().PrimaryID {
			return clusterIssueConflict()
		}
		var confirmed bool
		for _, member := range owner.State().Members() {
			if member.ID == in.TargetMemberID && member.Name == in.ConfirmNode && !member.Revoked {
				confirmed = true
				break
			}
		}
		if !confirmed {
			return &auth.Error{Status: http.StatusConflict, Key: "conflict", Message: "no matching active member; review enrollment before a new decision"}
		}
		original, err := persistence.Capture(ctx, owner, ctx.Err)
		if err != nil {
			return err
		}
		if _, err := persistence.Revoke(ctx, tx, original, in.TargetMemberID); err != nil {
			return err
		}
		return tx.RecordAudit(ctx, sqlite.AuditEntry{
			Action: "cluster.remove-member", Actor: string(principal.Kind) + ":" + principal.Name, Authz: decision.Path,
			Key: store.Key{Kind: "ClusterMember", Name: in.TargetMemberID}, Reason: in.Reason,
			RequestMethod: r.Method, RequestPath: r.URL.Path, ClientIP: h.clientKey(r),
		})
	}, request.CheckOutput)
	if errors.Is(err, sqlite.ErrCommandCompletionUnknown) {
		return &auth.Error{Status: http.StatusServiceUnavailable, Key: "completion_unknown", Message: "member retirement completion is unknown; inspect enrollment before a new decision; do not replay this command"}
	}
	if !committed {
		if errors.Is(err, replication.ErrCAS) || errors.Is(err, enrollment.ErrRefused) {
			return clusterIssueConflict()
		}
		if err == nil {
			return replication.ErrFenced
		}
		return err
	}
	// The public receipt asserts only durable completion on the primary.
	// It contains no credential and makes no claim about remote convergence.
	if err := r.Context().Err(); err != nil {
		return err
	}
	return servingHTTPJSON(w, http.StatusOK, api.ClusterRemoveMemberReceipt{Committed: true, TargetMemberID: in.TargetMemberID})
}
