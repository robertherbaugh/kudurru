package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/store"
	"github.com/robertherbaugh/kudurru/ee/agent/stub"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// Limits of the operations.
const (
	traceMinutes  = 10
	tracesAtMost  = 2
	bundleChunk   = 32 << 10
	releaseWait   = 10 * time.Second
	defaultMinute = 5
)

// Handle is the ipc.Handler of the service. The ipc server has checked already that an
// operation of the admin endpoint came over it.
func (a *Agent) Handle(ctx context.Context, c ipc.Caller, r ipc.Request, reply func(ipc.Response) error) error {
	if r.Op.Admin() && !c.Admin { // once more, because it matters
		return ipc.Refuse(ipc.CodeAdminRequired, "this needs administrator rights")
	}
	select {
	case <-a.ready:
	case <-ctx.Done():
		return ctx.Err()
	}
	status := func(code string) error {
		s := a.Status()
		return reply(ipc.Response{OK: true, Code: code, Status: &s})
	}
	switch r.Op {
	case ipc.OpStatus:
		return status("")
	case ipc.OpWatch:
		return a.stream(ctx, reply)
	case ipc.OpPause:
		if err := a.pause(r.Minutes, r.Code); err != nil {
			return err
		}
	case ipc.OpResume:
		a.change(func() {
			if !a.mem.PausedUntil.IsZero() {
				a.log.Info("the pause was ended", "admin", c.Admin)
				a.mem.PausedUntil = time.Time{}
				a.save()
			}
		})
	case ipc.OpRetry:
		a.retry()
	case ipc.OpPortal:
		if err := a.signInAgain(); err != nil {
			return err
		}
	case ipc.OpDoctor:
		return reply(ipc.Response{OK: true, Findings: a.Diagnose(ctx)})
	case ipc.OpEnroll:
		code, err := a.enroll(ctx, r)
		if err != nil {
			return err
		}
		return status(code)
	case ipc.OpLeave:
		if err := a.leave(ctx, r.Code); err != nil {
			return err
		}
	case ipc.OpStop:
		if err := a.permit(r.Code, true); err != nil {
			return err
		}
		a.log.Info("an administrator stops the agent")
		a.mu.Lock()
		a.releaseEnd = true
		a.mu.Unlock()
		err := status("")
		a.Stop()
		return err
	case ipc.OpBundle:
		return a.sendBundle(ctx, reply)
	case ipc.OpTrace:
		return a.trace(ctx, r.Minutes, reply)
	default:
		return ipc.Refuse(ipc.CodeInvalid, "the service does not know this operation; the command and the service may have different versions")
	}
	return status("")
}

// stream sends the status now and after each change.
func (a *Agent) stream(ctx context.Context, reply func(ipc.Response) error) error {
	for {
		s, changed := a.watch()
		if err := reply(ipc.Response{OK: true, Status: &s, More: true}); err != nil {
			return err
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		case <-a.quit:
			return ipc.Refuse(ipc.CodeInternal, "the agent is stopping")
		}
	}
}

// permit checks the removal code of a protected group (5.12). A refused stop or leave is
// reported to the server. Settings that are lost ask for no code: nobody could check it,
// and an administrator has to be able to get out of a group that blocks every name.
func (a *Agent) permit(code string, removal bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg == nil || a.id == nil || a.revoked() || !a.cfg.Policy.Protected || a.opts.Unattended {
		return nil
	}
	now, check := time.Now(), a.mem.CheckPauseCode
	if removal {
		check = a.mem.CheckCode
	}
	err := refuseCode(check(a.cfg.Policy.RemovalCodeHash, code, now))
	if err != nil && removal {
		a.log.Warn("the removal of the agent was refused")
		a.mem.AddTamper(now, deviceproto.TamperUninstallRefused)
	}
	a.save()
	return err
}

func refuseCode(r store.CodeResult) error {
	switch r {
	case store.CodeAccepted:
		return nil
	case store.CodeNeeded:
		return ipc.Refuse(ipc.CodeCodeNeeded, "the administrator of your server protects this agent; ask for the removal code")
	case store.CodeLimited:
		return ipc.Refuse(ipc.CodeCodeLimited, "too many wrong codes; try again in an hour")
	default:
		return ipc.Refuse(ipc.CodeCodeWrong, "the removal code is wrong")
	}
}

func (a *Agent) pause(minutes int, code string) error {
	a.mu.Lock()
	enrolled, limit := a.id != nil && !a.revoked(), a.pauseLimit()
	a.mu.Unlock()
	switch {
	case !enrolled:
		return ipc.Refuse(ipc.CodeNotEnrolled, "this computer is not connected to a server")
	case limit <= 0:
		return ipc.Refuse(ipc.CodeForbidden, "your administrator does not allow a pause")
	case minutes < 0:
		return ipc.Refuse(ipc.CodeInvalid, "a pause has at least one minute")
	case minutes == 0:
		minutes = defaultMinute
	}
	if err := a.permit(code, false); err != nil {
		return err
	}
	length := min(time.Duration(min(minutes, deviceproto.MaxPauseSecs/60))*time.Minute, limit)
	a.change(func() {
		a.mem.PausedUntil = time.Now().Add(length)
		a.log.Info("paused", "minutes", length.Minutes())
		a.save()
	})
	return nil
}

// retry starts everything over that waits for a better time.
func (a *Agent) retry() {
	a.change(func() {
		a.portalEpoch, a.trustAt = 0, time.Time{}
		if a.revoked() {
			a.wantConfig(time.Now())
		}
	})
	a.health.Kick()
	for _, w := range []chan struct{}{a.enrollWake, a.probeWake, a.trustWake, a.steerWake} {
		signal(w)
	}
}

// signInAgain opens another window for the sign-in page of a network.
func (a *Agent) signInAgain() error {
	var err error
	a.change(func() {
		now := time.Now()
		switch {
		case a.id == nil || a.revoked():
			err = ipc.Refuse(ipc.CodeNotEnrolled, "this computer is not connected to a server")
		case !a.closed(), !over(now, a.portalUntil): // the network's DNS is in use anyway
		case !a.portal:
			err = ipc.Refuse(ipc.CodeForbidden, "no sign-in page was seen on this network")
		case !a.openPortal(now):
			err = ipc.Refuse(ipc.CodeForbidden, "this network has used up its time for a sign-in page today")
		}
		a.portalEpoch = 0
	})
	signal(a.portalWake)
	return err
}

// parseLink reads an enrollment link; its error says what to do and quotes nothing.
func parseLink(link string) (deviceproto.Bundle, error) {
	b, err := deviceproto.ParseBundle(link)
	switch {
	case errors.Is(err, deviceproto.ErrBundleNewer):
		return b, ipc.Refuse(ipc.CodeInvalid, "this link needs a newer agent; update the agent")
	case err != nil:
		return b, ipc.Refuse(ipc.CodeInvalid, "this is not a valid enrollment link")
	}
	return b, nil
}

// sameLink reports whether an enrollment with the secret of this link is under way.
func sameLink(p *store.Pending, b deviceproto.Bundle) bool {
	return p != nil && p.Bundle.Token == b.Token && p.Bundle.Credential == b.Credential && p.Bundle.Instance == b.Instance && b.Token+b.Credential != ""
}

// own is the part of a link that leads to the present server by the trust that this
// machine has already: with the keys of its settings, or at an address of them that a
// public certificate proves. The instance alone proves nothing, because every link and
// GET /hello have it. whole is true when the link names nothing else. Agent.mu is held.
func (a *Agent) own(b deviceproto.Bundle) (part deviceproto.Bundle, whole bool) {
	part = b
	part.Pins, part.Endpoints = nil, nil
	if a.id == nil || a.id.Instance != b.Instance {
		return part, false
	}
	var pins, public []string
	for _, t := range a.targets() {
		if t.Trust == deviceproto.TrustPin {
			pins = append(pins, t.pins...)
		} else {
			public = append(public, t.DNS, t.API)
		}
	}
	for _, p := range b.Pins {
		if slices.Contains(pins, p) {
			part.Pins = append(part.Pins, p)
		}
	}
	known := func(address string) bool {
		return slices.ContainsFunc(public, func(p string) bool { return deviceproto.SameOrigin(p, address) })
	}
	for i, e := range b.Resolve() {
		if e.Trust == deviceproto.TrustPin && len(part.Pins) > 0 || e.Trust == deviceproto.TrustWebPKI && known(e.DNS) && known(e.API) {
			part.Endpoints = append(part.Endpoints, b.Endpoints[i])
		}
	}
	return part, len(part.Pins) == len(b.Pins) && len(part.Endpoints) == len(b.Endpoints)
}

// enroll starts an enrollment and returns as soon as it is stored: from then on it goes
// on by itself, and the status shows how it ends.
func (a *Agent) enroll(ctx context.Context, r ipc.Request) (code string, err error) {
	b, err := parseLink(r.Bundle)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	id, pend := a.id, a.pend
	if a.revoked() {
		id = nil
	}
	own, whole := a.own(b)
	a.mu.Unlock()
	wider := r.Replace && pend != nil && pend.DeviceID == "" && len(pend.Bundle.Endpoints)+len(pend.Bundle.Pins) < len(b.Endpoints)+len(b.Pins)
	if sameLink(pend, b) && !wider {
		signal(a.enrollWake)
		return "", nil // the same link again, which is under way
	}
	if id != nil {
		if len(own.Endpoints) > 0 {
			c, err := a.fetch(ctx, nil, bundleTargets(own), id.Credential, id.Instance, "")
			if err == nil {
				a.use(c, id.Instance)
				return ipc.CodeAlready, nil
			}
			// Refused: the link repairs the device. Not reached: enrollLoop looks again.
		}
		switch {
		case whole:
		case r.Replace:
			if err := a.permit(r.Code, true); err != nil {
				return "", err
			}
		case len(own.Endpoints) > 0:
			b = own
		case id.Instance == b.Instance:
			return "", ipc.Refuse(ipc.CodeOtherServer, "this link is for the server of this computer, but with a key or an address that this computer does not know; if that server got a new key, use --replace")
		default:
			return "", ipc.Refuse(ipc.CodeOtherServer, "this computer is connected to another server; to change it, use --replace")
		}
	}
	if pend != nil && pend.DeviceID != "" {
		a.goodbye(ctx, bundleTargets(pend.Bundle), store.Identity{Credential: pend.Credential})
	}
	a.change(func() { err = a.begin(b, r.Name, false) })
	if err != nil {
		a.log.Error("the enrollment cannot be written", "error", err)
		return "", err
	}
	a.log.Info("an administrator enrolls this machine", "instance", b.Instance)
	return "", nil
}

// leave ends the enrollment: the server is told once, DNS is released, and the credential
// is deleted whatever the server says.
func (a *Agent) leave(ctx context.Context, code string) error {
	if err := a.permit(code, true); err != nil {
		return err
	}
	a.mu.Lock()
	id, pend, targets, stays := a.id, a.pend, a.targets(), a.staysListed()
	a.mu.Unlock()
	if id == nil && pend == nil {
		return ipc.Refuse(ipc.CodeNotEnrolled, "this computer is not connected to a server")
	}
	a.log.Info("an administrator takes this machine off its server")
	a.change(func() {
		if a.pend = nil; pend != nil {
			a.logError("the unfinished enrollment cannot be removed", a.store.SetPending(nil))
		}
		a.useUpManagedLink()
		a.mem.EnrollError = ""
		a.forget()
	})
	a.health.Drop(errIdle)
	a.stub.FlushServer()
	released := a.released(ctx)
	switch {
	case id != nil:
		if stays {
			a.lastWord(ctx, targets, *id, false)
		}
		a.goodbye(ctx, targets, *id)
	case pend.DeviceID != "":
		a.goodbye(ctx, bundleTargets(pend.Bundle), store.Identity{Credential: pend.Credential})
	}
	if !released {
		return ipc.Refuse(ipc.CodeInternal, "the DNS settings of this computer could not be restored completely; see the log, and run \"kudurru-agent restore\"")
	}
	return nil
}

// released waits until steerLoop has given DNS back.
func (a *Agent) released(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, releaseWait)
	defer cancel()
	for {
		a.mu.Lock()
		settled := a.settled
		a.mu.Unlock()
		signal(a.steerWake)
		if a.store.Journal().Err() != nil {
			return false // nobody knows
		}
		if len(a.store.Journal().Entries()) == 0 {
			return true
		}
		select {
		case <-settled:
		case <-ctx.Done():
			return false
		case <-a.quit:
			return false
		}
		if len(a.store.Journal().Entries()) > 0 && !wait(ctx, time.Second) {
			return false
		}
	}
}

func (a *Agent) sendBundle(ctx context.Context, reply func(ipc.Response) error) error {
	b, err := a.Bundle(ctx)
	if err != nil {
		a.log.Error("the diagnosis bundle could not be made", "error", err)
		return err
	}
	for len(b) > bundleChunk {
		if err := reply(ipc.Response{OK: true, Data: b[:bundleChunk], More: true}); err != nil {
			return err
		}
		b = b[bundleChunk:]
	}
	return reply(ipc.Response{OK: true, Data: b})
}

// trace sends a line for each query to an administrator's terminal. The names are
// written nowhere.
func (a *Agent) trace(ctx context.Context, minutes int, reply func(ipc.Response) error) error {
	if minutes < 1 || minutes > traceMinutes {
		return ipc.Refuse(ipc.CodeInvalid, "a trace takes 1 to %d minutes", traceMinutes)
	}
	a.mu.Lock()
	if a.traces >= tracesAtMost {
		a.mu.Unlock()
		return ipc.Refuse(ipc.CodeBusy, "another trace is running")
	}
	a.traces++
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.traces--
		a.mu.Unlock()
	}()
	a.log.Info("an administrator watches the queries", "minutes", minutes)
	ctx, cancel := context.WithTimeout(ctx, time.Duration(minutes)*time.Minute)
	defer cancel()
	lines := a.stub.Trace(ctx)
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				return reply(ipc.Response{OK: true})
			}
			if err := reply(ipc.Response{OK: true, Data: []byte(traceLine(l)), More: true}); err != nil {
				return err
			}
		case <-a.quit:
			return reply(ipc.Response{OK: true})
		}
	}
}

func traceLine(l stub.Line) string {
	s := fmt.Sprintf("%s %s: %s, %s, %d ms", l.Name, l.Type, l.Way, l.Answer, l.Took.Milliseconds())
	return ipc.PlainText(s, 400, false) + "\n"
}

// Healthy reports whether the agent still answers: the core is not stuck and the stub
// resolves a name of its own. A watchdog of the system asks it.
func (a *Agent) Healthy(ctx context.Context) error {
	done := make(chan bool, 1)
	go func() {
		a.mu.Lock()
		listening := a.stubStop != nil
		a.mu.Unlock()
		q := new(dns.Msg)
		q.SetQuestion("healthy."+stub.ProbeZone+".", dns.TypeA)
		wire, err := q.Pack()
		done <- err == nil && (!listening || a.stub.Handle(ctx, wire, false) != nil)
	}()
	select {
	case ok := <-done:
		if !ok {
			return errors.New("the stub does not answer")
		}
		return nil
	case <-ctx.Done():
		return errors.New("the agent does not answer")
	}
}
