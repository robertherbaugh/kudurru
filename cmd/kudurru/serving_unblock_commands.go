package main

import (
	"context"
	"net/http"

	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/audit"
	"github.com/robertherbaugh/kudurru/internal/rbac"
	"github.com/robertherbaugh/kudurru/internal/servingauth"
	"github.com/robertherbaugh/kudurru/internal/servinghttp"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/store/sqlite"
	"github.com/robertherbaugh/kudurru/internal/unblock"
)

// UnblockCommand grants only this closed request operation. The decide grant
// includes its derived allow entry, policy references and ownership handoff;
// it never grants a general blocklists/policies write capability.
func (s *servingRuntime) UnblockCommand(ctx context.Context, target unblock.Target, d unblock.Decision) (*unblock.Outcome, error) {
	if s == nil || ctx == nil || !target.Valid() {
		return nil, &api.Error{Status: http.StatusServiceUnavailable, Body: api.ErrorBody{Key: api.KeyUnavailable, Message: "current unblock command unavailable"}}
	}
	proof, err := servinghttp.Credential(ctx)
	if err != nil {
		return nil, currentCommandAPIError(err)
	}
	var out *unblock.Outcome
	err = s.currentAuthCommand(ctx, func(ctx context.Context, tx *sqlite.CommandTx, deps servingauth.Dependencies) error {
		var err error
		out, err = s.executeUnblockCurrent(ctx, tx, deps, proof, target, d)
		return err
	})
	if err == nil {
		s.wakeAfterCommand(ctx)
	}
	return out, currentCommandAPIError(err)
}

// executeUnblockCurrent admits one closed delegated action using only the
// original concrete transaction, proof and immutable pinned entitlement.
func (s *servingRuntime) executeUnblockCurrent(ctx context.Context, tx *sqlite.CommandTx, deps servingauth.Dependencies, proof servingauth.Credential, target unblock.Target, d unblock.Decision) (*unblock.Outcome, error) {
	verb := "decide"
	if target.Action == unblock.Delete {
		verb = "delete"
	}
	attrs := rbac.Attributes{Resource: "unblockrequests", Verb: verb, Scope: rbac.Scope{Kind: rbac.ScopeCluster}, Namespace: target.Namespace, Name: target.Name}
	principal, err := servingauth.ReauthorizeCurrentAllWithClock(ctx, tx, deps, proof, []rbac.Attributes{attrs}, s.opts.Now)
	if err != nil {
		return nil, err
	}
	// This immutable entitlement is held by currentAuthCommand's original host
	// pin. Its original absolute deadline is checked again at final commit.
	check := func(context.Context) error {
		now := s.opts.Now().UTC()
		if !deps.License.Requests || deps.License.RequestsFrom.IsZero() || !deps.License.RequestsUntil.After(deps.License.RequestsFrom) || now.Before(deps.License.RequestsFrom) || !now.Before(deps.License.RequestsUntil) {
			return &api.Error{Status: http.StatusPaymentRequired, Body: api.ErrorBody{Key: api.KeyLicense, Message: "unblock requests need a license key"}}
		}
		return nil
	}
	if err := check(ctx); err != nil {
		return nil, err
	}
	if err := tx.RequireCommitCheck(check); err != nil {
		return nil, err
	}
	actor := audit.Actor{Kind: string(principal.Kind), Name: principal.Name, ID: principal.ID}.String()
	d.Actor = actor
	return unblock.ExecuteCurrent(store.WithActor(ctx, actor), tx, target, d, s.opts.Now().UTC())
}

// SweepUnblock is an explicit system writer command (systemCommand). Expiring a
// prior approval remains available after license loss.
func (s *servingRuntime) SweepUnblock(ctx context.Context) (unblock.SweepResult, error) {
	var out unblock.SweepResult
	err := s.systemCommand(ctx, func(ctx context.Context, tx *sqlite.CommandTx) error {
		cfg, err := s.commandSettings(ctx, tx)
		if err != nil {
			return err
		}
		out, err = unblock.SweepCurrent(store.WithActor(ctx, unblock.SystemActor), tx, s.opts.Now().UTC(), cfg.UnblockRequests.PendingExpiry.Std(), cfg.UnblockRequests.Retention.Std())
		return err
	})
	return out, err
}
