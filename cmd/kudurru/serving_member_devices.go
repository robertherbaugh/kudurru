package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/robertherbaugh/kudurru/ee/devices"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/audit"
	clusterreplica "github.com/robertherbaugh/kudurru/internal/cluster/replica"
	"github.com/robertherbaugh/kudurru/internal/serving"
	"github.com/robertherbaugh/kudurru/internal/servingauth"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/store/replication"
	"github.com/robertherbaugh/kudurru/internal/store/sqlite"
)

const (
	// memberDeviceAgent is a request of a machine that reached a follower through the
	// agent API (dev-docs/device-agent.md 8.5). The primary checks everything again.
	memberDeviceAgent = "devices.agent"
	// memberDeviceProvider is the provider of its subject.
	memberDeviceProvider = "devices"
	// memberDevicePull is how long a follower waits for the change of one pull before it
	// pulls again.
	memberDevicePull = 2 * time.Second
)

// agentCommandSubject returns the ID that the member command names: that of the
// credential which the command proves, or creates.
func agentCommandSubject(c devices.AgentCommand) string {
	switch {
	case c.Enroll != nil:
		return c.Enroll.Request.Credential.ID
	case c.Rotate != nil:
		return c.Rotate.Credential.ID
	case c.Leave != nil:
		return c.Leave.Credential.ID
	}
	return ""
}

// Forward implements deviceBackend: it sends the command of a machine from a follower to
// the primary and returns when this follower serves the result, so that the first query of
// a new laptop succeeds here as well. handled is false on every other node.
//
// The machine repeats a request whose answer was lost. The command holds the credential
// that the machine chose, so the primary recognizes it and changes nothing twice.
func (d *servingDevices) Forward(ctx context.Context, command devices.AgentCommand) (devices.AgentResult, bool, error) {
	s := d.s
	authority, blocked := s.opts.Store.ServingAuthority()
	if blocked || authority.Mode != replication.Follower || s.opts.Config.Cluster.Static() {
		return devices.AgentResult{}, false, nil
	}
	if s.memberForward == nil || s.member == nil {
		return devices.AgentResult{}, true, devicePrimaryUnavailable()
	}
	payload, err := json.Marshal(command)
	if err != nil {
		return devices.AgentResult{}, true, err
	}
	var result devices.AgentResult
	var previous *serving.Bundle
	for {
		lease, _, err := s.awaitFollowerPublication(ctx, previous)
		if err != nil {
			return devices.AgentResult{}, true, devicePrimaryUnavailable()
		}
		err = d.sendAgentCommand(ctx, lease, command, payload, &result)
		previous = lease.Bundle()
		lease.Release()
		if err == nil {
			break
		}
		if !errors.Is(err, clusterreplica.ErrNotSent) {
			d.logger.WarnContext(ctx, "the outcome of a forwarded request to the agent API is not known", "error", err)
			return devices.AgentResult{}, true, deviceOutcomeUnknown()
		}
		// This node installed a newer state before the command was sent: its next
		// publication carries that state. Any other refusal is final.
		if !errors.Is(err, replication.ErrCAS) {
			d.logger.WarnContext(ctx, "a request to the agent API did not reach the primary", "error", err)
			return devices.AgentResult{}, true, devicePrimaryUnavailable()
		}
	}
	if result.Error == nil && d.awaitAgentResult(ctx, command) != nil {
		return devices.AgentResult{}, true, deviceOutcomeUnknown()
	}
	return result, true, nil
}

// sendAgentCommand sends one member command from the publication of lease. An error that
// wraps clusterreplica.ErrNotSent came before the exchange with the primary.
func (d *servingDevices) sendAgentCommand(ctx context.Context, lease *serving.Lease, in devices.AgentCommand, payload []byte, result *devices.AgentResult) error {
	token, err := lease.SourceToken()
	if err != nil {
		return errors.Join(clusterreplica.ErrNotSent, err)
	}
	request, err := d.s.memberForward.Capture(ctx, token)
	if err != nil {
		return errors.Join(clusterreplica.ErrNotSent, err)
	}
	end := time.Now().Add(clusterreplica.DefaultCommandLifetime)
	for _, bound := range []func() (time.Time, bool){ctx.Deadline, func() (time.Time, bool) { t := request.Deadline(); return t, !t.IsZero() }} {
		if t, ok := bound(); ok && t.Before(end) {
			end = t
		}
	}
	issued, subject := time.Now().UTC(), agentCommandSubject(in)
	_, err = d.s.memberForward.Forward(ctx, request, clusterreplica.Command{
		Format: clusterreplica.CommandFormat, Version: 1, ID: uuid.NewString(), ExpectedTerm: request.OriginalTerm(),
		Hops: 1, IssuedAt: issued, NotAfter: end, Operation: memberDeviceAgent,
		Subject: clusterreplica.SubjectRef{Kind: clusterreplica.SubjectDevice, ID: subject, Provider: memberDeviceProvider,
			CredentialKind: clusterreplica.CredentialDevice, CredentialID: subject, IssuedAt: issued},
		Payload: payload,
	}, func(_ context.Context, out clusterreplica.Outcome) error {
		decoder := json.NewDecoder(bytes.NewReader(out.Body))
		decoder.DisallowUnknownFields()
		if out.Status != http.StatusOK || decoder.Decode(result) != nil || result.Status < 200 || result.Status > 599 {
			return clusterreplica.ErrProtocol
		}
		return nil
	})
	return err
}

func devicePrimaryUnavailable() error {
	e := &api.Error{Status: http.StatusServiceUnavailable, Body: api.ErrorBody{Key: api.KeyUnavailable,
		Message: "the primary of this cluster is not reachable from this node; nothing was changed", Hint: "send the same request again"}}
	e.GetHeaders().Set("Retry-After", "5")
	return e
}

// awaitAgentResult pulls the state of the primary and returns when this follower serves
// what the command changed.
func (d *servingDevices) awaitAgentResult(ctx context.Context, command devices.AgentCommand) error {
	id, present := agentCommandSubject(command), true
	switch {
	case command.Rotate != nil:
		id = command.Rotate.New.ID
	case command.Leave != nil:
		present = false
	}
	served := func() (bool, bool) {
		// Not what the request captured when it arrived, but what this node serves now.
		_, index, err := d.view(context.Background()) //nolint:contextcheck // see above
		if err != nil {
			return false, false
		}
		_, known := index.StoredDevice(id)
		return known == present, false
	}
	pull := d.s.memberSelfPull
	if pull == nil {
		pull = d.s.member.Pull
	}
	for {
		// A pull that was already under way may have read the state before the command.
		_ = pull(ctx)
		wait, cancel := context.WithTimeout(ctx, memberDevicePull)
		err := awaitServed(wait, d.s.publisher.Subscribe, served)
		cancel()
		if err == nil || ctx.Err() != nil {
			return err
		}
	}
}

// rootMemberDeviceDomain runs the request of a machine that a follower forwarded, on the
// primary and in the transaction of the member command. The follower vouches for nothing:
// Service.RunAgent compares the digest, the state, the limits and the license with what
// the transaction reads.
type rootMemberDeviceDomain struct {
	runtime *servingRuntime
	devices *servingDevices
	in      devices.AgentCommand
}

func (d *rootMemberDeviceDomain) bind(servingauth.Dependencies) {}

// The result holds no secret and there is no API credential whose end could stop it.
func (d *rootMemberDeviceDomain) output(scope context.Context, write func(context.Context) error) error {
	return write(scope)
}

func (d *rootMemberDeviceDomain) Authorize(ctx context.Context, tx clusterreplica.CommandTx, command clusterreplica.Command) (context.Context, error) {
	concrete, ok := tx.State().(*sqlite.CommandTx)
	if !ok || concrete == nil || d.devices == nil || d.devices.service == nil || command.Version != 1 || command.Operation != memberDeviceAgent || len(command.Preconditions) != 0 || command.Credential != nil {
		return nil, clusterreplica.ErrProtocol
	}
	decoder := json.NewDecoder(bytes.NewReader(command.Payload))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&d.in) != nil || d.in.Validate() != nil {
		return nil, clusterreplica.ErrProtocol
	}
	claim, subject := command.Subject, agentCommandSubject(d.in)
	if claim.Kind != clusterreplica.SubjectDevice || claim.Provider != memberDeviceProvider || claim.CredentialKind != clusterreplica.CredentialDevice || claim.ID != subject || claim.CredentialID != subject {
		return nil, clusterreplica.ErrProtocol
	}
	ctx = store.WithActor(ctx, deviceAgentActor)
	return audit.WithRequest(ctx, audit.Actor{Kind: "device", ID: subject}, audit.Request{ID: command.ID, Method: http.MethodPost, Path: clusterreplica.PathWrite}, nil), nil
}

func (d *rootMemberDeviceDomain) Execute(ctx context.Context, tx clusterreplica.CommandTx, _ clusterreplica.Command) (clusterreplica.Outcome, error) {
	concrete, ok := tx.State().(*sqlite.CommandTx)
	if !ok {
		return clusterreplica.Outcome{}, clusterreplica.ErrForbidden
	}
	var result devices.AgentResult
	command := &deviceCommand{fn: func(ctx context.Context, tx devices.Tx) error {
		var err error
		result, err = d.devices.service.RunAgent(ctx, tx, d.in)
		return err
	}}
	if err := command.body(ctx, d.runtime, concrete); err != nil {
		return clusterreplica.Outcome{}, err
	}
	body, err := json.Marshal(result)
	return clusterreplica.Outcome{Status: http.StatusOK, Body: body, Unchanged: !result.Changed}, err
}
