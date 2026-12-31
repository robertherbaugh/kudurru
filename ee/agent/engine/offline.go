package engine

import (
	"context"
	"net/http"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/store"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// The functions of this file are for a command that works on the files itself, after it
// has made sure that no service runs. Such an Agent never sees Run.

// Allowed checks the removal code of a protected group (5.12). The command asks before it
// stops anything, because a stopped service cannot be asked any more.
func (a *Agent) Allowed(ctx context.Context, code string) error {
	a.load(ctx, func(bool, time.Time) {})
	return a.permit(code, true)
}

// Restore gives the system its DNS back (11.9). A protected group asks for the removal
// code.
func (a *Agent) Restore(ctx context.Context, code string) error {
	if err := a.Allowed(ctx, code); err != nil {
		return err
	}
	return a.undo(ctx)
}

// Remove is Restore, and then the end of the enrollment: the server is told, once, and
// all files of the agent are deleted. The journal stays when the system could not be
// restored.
func (a *Agent) Remove(ctx context.Context, code string) error {
	if err := a.Restore(ctx, code); err != nil {
		return err
	}
	a.mu.Lock()
	id, pend, targets, stays := a.id, a.pend, a.targets(), a.staysListed()
	a.mu.Unlock()
	switch {
	case id != nil:
		if stays {
			a.lastWord(ctx, targets, *id, a.opts.Unattended)
		}
		a.goodbye(ctx, targets, *id)
	case pend != nil && pend.DeviceID != "":
		a.goodbye(ctx, bundleTargets(pend.Bundle), store.Identity{Credential: pend.Credential})
	}
	return a.store.Wipe()
}

// staysListed reports whether the server keeps the record of this machine after it has
// left, because its group is protected (5.9.6). The caller holds mu.
func (a *Agent) staysListed() bool {
	return a.id != nil && !a.revoked() && a.cfg != nil && a.cfg.Policy.Protected
}

// lastWord reports that a protected agent is being removed, so that the record that stays
// does not say "protected" for another day (11.9). unasked is for an installer that did it
// without the removal code.
func (a *Agent) lastWord(ctx context.Context, targets []target, id store.Identity, unasked bool) {
	now := time.Now()
	a.mu.Lock()
	if unasked {
		a.mem.AddTamper(now, deviceproto.TamperServiceStopped)
	}
	s := &deviceproto.Status{
		AgentVersion: printable(a.opts.Version), OSVersion: printable(a.facts.OSVersion), Protection: deviceproto.ProtectionUnprotected,
		Reason: deviceproto.ReasonNotRunning, Since: deviceproto.NewTime(now), Strict: deviceproto.StrictOff,
		Endpoints: []deviceproto.EndpointStatus{}, Gaps: append([]deviceproto.Gap{}, a.mem.Gaps...), Tamper: append([]deviceproto.Tamper{}, a.mem.Tamper...),
	}
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, leaveTimeout)
	defer cancel()
	a.logError("the server was not told that a protected agent is removed", a.anyEndpoint(ctx, nil, targets, func(ctx context.Context, c *conn) error {
		_, err := c.formatted(ctx, apiRequest{method: http.MethodPost, path: deviceproto.PathStatus, secret: id.Credential, body: s}, id.Instance)
		return err
	}))
}

// Prepare stores an enrollment for the service that starts later: an installer never uses
// the network itself. A machine that is enrolled already keeps its server unless replace
// is set, so an upgrade changes nothing.
func (a *Agent) Prepare(ctx context.Context, link string, replace bool, code string) error {
	b, err := parseLink(link)
	if err != nil {
		return err
	}
	a.load(ctx, func(bool, time.Time) { a.checkMachine(); a.tidy() })
	a.mu.Lock()
	id, pend := a.id, a.pend
	if a.revoked() {
		id = nil
	}
	_, whole := a.own(b)
	a.mu.Unlock()
	if sameLink(pend, b) {
		return nil
	}
	if id != nil {
		if !replace {
			return nil
		}
		if !whole {
			if err := a.permit(code, true); err != nil {
				return err
			}
		}
	}
	a.change(func() { err = a.begin(b, "", false) })
	return err
}

// undo asks the system also without an entry: it finds what is left when the journal was
// lost, and most of it when the journal cannot be read.
func (a *Agent) undo(ctx context.Context) error {
	journal := a.journal()
	err := a.os.Release(ctx)
	if err := journal.Err(); err != nil {
		return err
	}
	if err != nil {
		return ipc.Refuse(ipc.CodeInternal, "the DNS settings of this computer could not be restored completely: %v", err)
	}
	a.logError("the DNS cache of the system could not be emptied", a.os.Flush(ctx))
	return nil
}
