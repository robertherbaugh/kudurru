package engine

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/store"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// Times of an enrollment (5.9.2).
const (
	enrollRetryMax = time.Minute
	pollCode       = 5 * time.Second
	pollApproval   = time.Minute
	pollSlow       = 10 * time.Minute
	pollSlowAfter  = time.Hour
	leaveTimeout   = 3 * time.Second
	// A follower learns of a new token or device some seconds after its primary.
	spreadTime = time.Minute
)

// errMachine is joined to the error of a system that does not tell its identity.
var errMachine = errors.New("this computer has no identity")

// errTokenNew is joined to the answer of a server that does not know a link which may be
// only a few seconds old.
var errTokenNew = errors.New("the server does not know the link yet")

// The sentences with which an enrollment ends.
const (
	saidDeclined  = "The request was declined, or its code has expired."
	saidConflict  = "The server refused this computer twice. Ask for a new enrollment link."
	saidMalformed = "The enrollment link of the managed policy is not valid."
	saidMoved     = "The disk of this computer was copied; the copy needs an enrollment of its own."
)

// enrollLoop carries an enrollment to its end: also over a reboot, and for as long as
// the server cannot be reached.
func (a *Agent) enrollLoop(ctx context.Context) {
	failures := 0
	for {
		next, failed := a.enrollStep(ctx)
		if failed {
			next = max(next, min(time.Second<<min(failures, 6), enrollRetryMax))
			failures++
		} else {
			failures = 0
		}
		var timer <-chan time.Time
		t := time.NewTimer(max(next, 0))
		if next >= 0 {
			timer = t.C
		}
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-a.enrollWake:
			t.Stop()
			failures = 0
		case <-timer:
		}
	}
}

// enrollStep makes one attempt. It returns when to make the next one, a negative time
// for never, and whether this one failed.
func (a *Agent) enrollStep(ctx context.Context) (next time.Duration, failed bool) {
	a.mu.Lock()
	if a.pend == nil {
		a.useManagedLink()
	}
	if a.pend == nil {
		a.evaluate(time.Now())
		a.mu.Unlock()
		return -1, false
	}
	p := *a.pend
	var old *store.Identity
	if a.id != nil && !a.revoked() {
		old = a.id
	}
	own, whole := a.own(p.Bundle)
	a.evaluate(time.Now())
	a.mu.Unlock()

	switch {
	case p.DeviceID != "":
		return a.poll(ctx, p)
	case old != nil && !p.Attempted && len(own.Endpoints) > 0:
		// A management tool repeats the enrollment: a live credential is not replaced. Only
		// the server that has it already gets to see it.
		c, err := a.fetch(ctx, nil, bundleTargets(own), old.Credential, old.Instance, "")
		if err == nil {
			a.use(c, old.Instance)
			a.finish(p, "")
			return -1, false
		}
		if whole && !refusedDevice(err) {
			return a.later(p, err)
		}
	}
	if p.Bundle.Credential != "" {
		return a.enrollReady(ctx, p)
	}
	return a.enrollNew(ctx, p)
}

// refusedDevice reports whether the server was reached and does not serve a credential.
func refusedDevice(err error) bool {
	return is(err, deviceproto.ErrKeyDeviceUnknown) || is(err, deviceproto.ErrKeyDeviceExpired) || is(err, deviceproto.ErrKeyDeviceDisabled)
}

// useManagedLink starts the enrollment with the link of the managed policy, once per
// link: a machine that was revoked does not come back by itself (5.9.2). Agent.mu is
// held.
func (a *Agent) useManagedLink() {
	digest := a.managed.LinkDigest()
	if digest == "" || digest == a.mem.ManagedUsed || a.id != nil && !a.revoked() {
		return
	}
	b, err := deviceproto.ParseBundle(a.managed.EnrollmentLink)
	if err != nil {
		a.log.Error("the enrollment link of the managed policy is not valid", "error", err)
		a.mem.ManagedUsed, a.mem.EnrollError = digest, saidMalformed
		a.save()
		return
	}
	a.log.Info("enrolling with the link of the managed policy")
	if err := a.begin(b, "", true); err != nil {
		a.log.Error("the enrollment cannot be written", "error", err)
	}
}

// useUpManagedLink keeps the present link of the managed policy, used or not, from bringing
// the machine back by itself after it was taken off its server. Agent.mu is held.
func (a *Agent) useUpManagedLink() {
	if digest := a.managed.LinkDigest(); digest != "" {
		a.mem.ManagedUsed = digest
	}
}

// begin stores an enrollment before anything is sent. Agent.mu is held.
func (a *Agent) begin(b deviceproto.Bundle, name string, managed bool) error {
	p := &store.Pending{Bundle: b, Credential: b.Credential, Name: ipc.PlainText(name, deviceproto.MaxHostname, false), Managed: managed, Began: time.Now()}
	if p.Credential == "" {
		p.Credential, _ = devicecred.Generate(devicecred.FormHeader)
	}
	if err := a.store.SetPending(p); err != nil {
		return err
	}
	a.pend, a.mem.EnrollError, a.cloned = p, "", false
	a.save()
	signal(a.enrollWake)
	return nil
}

func bundleTargets(b deviceproto.Bundle) []target {
	var out []target
	for _, e := range b.Resolve() {
		out = append(out, target{Endpoint: e, instance: b.Instance, pins: b.Pins, previous: true})
	}
	return out
}

// amend changes the enrollment under way, on the disk first. It returns false when that
// is another one by now.
func (a *Agent) amend(p *store.Pending, f func(*store.Pending)) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pend == nil || a.pend.Credential != p.Credential {
		return false
	}
	f(p)
	c := *p
	if err := a.store.SetPending(&c); err != nil {
		a.log.Error("the enrollment cannot be written", "error", err)
		return false
	}
	a.pend = &c
	a.evaluate(time.Now())
	return true
}

// finish ends an enrollment; said is the sentence for a failure.
func (a *Agent) finish(p store.Pending, said string) {
	a.change(func() {
		if a.pend == nil || a.pend.Credential != p.Credential {
			return
		}
		a.logError("the finished enrollment cannot be removed", a.store.SetPending(nil))
		if p.Managed {
			a.mem.ManagedUsed = a.managedDigest(p)
		}
		a.pend, a.mem.EnrollError = nil, said
		a.save()
	})
	if said != "" {
		a.log.Warn("the enrollment has failed", "result", said)
	}
}

func (a *Agent) managedDigest(p store.Pending) string {
	b, err := p.Bundle.Encode()
	if err != nil {
		return a.managed.LinkDigest()
	}
	return store.Managed{EnrollmentLink: b}.LinkDigest()
}

// later keeps an enrollment that could not be carried out now, and says why.
func (a *Agent) later(p store.Pending, err error) (time.Duration, bool) {
	wait := time.Duration(0)
	if e := (*apiError)(nil); errors.As(err, &e) {
		wait = e.retryAfter
	}
	a.log.Info("the enrollment is tried again", "error", err)
	a.change(func() {
		if a.pend != nil && a.pend.Credential == p.Credential {
			a.mem.EnrollError = enrollSentence(err)
		}
	})
	return wait, true
}

// enrollSentence says what went wrong in words of this program. The text of a server is
// not repeated: nobody has proved yet that it is the right one.
func enrollSentence(err error) string {
	e := (*apiError)(nil)
	switch {
	case errors.Is(err, errMachine):
		return "This computer does not tell its identity, which an enrollment needs. It is tried again."
	case errors.Is(err, errReply):
		return "This agent does not understand the answer of the server. It is tried again."
	case errors.Is(err, errTokenNew):
		return "The server does not know this link yet. It is tried again."
	case errors.Is(err, errAgentOld):
		return "This agent is too old for the server. Update the agent."
	case errors.Is(err, errServerOld):
		return "The server is too old for this agent. Update the server."
	case errors.As(err, &e):
		switch e.key {
		case deviceproto.ErrKeyTokenInvalid:
			return "The enrollment link is not valid any more. Ask for a new one."
		case deviceproto.ErrKeyTokenExpired:
			return "The enrollment link has expired. Ask for a new one."
		case deviceproto.ErrKeyTokenUsed:
			return "The enrollment link was already used. Ask for a new one."
		case deviceproto.ErrKeyDeviceUnknown:
			return "The server does not know the credential of this link. Ask for a new one."
		case deviceproto.ErrKeyLicenseRequired:
			return "The server cannot enroll another device. Ask its administrator."
		case deviceproto.ErrKeyReadOnly:
			return "This server cannot enroll a computer by itself. Ask its administrator for a link with a ready credential."
		case deviceproto.ErrKeyRateLimited:
			return "The server is busy with other enrollments. It is tried again."
		case deviceproto.ErrKeyDeviceDisabled:
			return "The administrator of the server has disabled this computer."
		}
		switch {
		case e.status == http.StatusNotFound:
			return "The server does not accept this enrollment now. Devices, or enrollment with a sign-in, may be turned off."
		case deviceproto.Final(e.status, e.key):
			return "The server refused the enrollment. Its version may not fit this agent."
		}
		return "The server could not answer. It is tried again."
	}
	switch endpointReason(err) {
	case deviceproto.EndpointPinMismatch:
		return "Another server answered: its key is not the one of the link. Ask for a new link."
	case deviceproto.EndpointWrongServer:
		return "Another server answered at the address of the link."
	case deviceproto.EndpointBadCertificate:
		return "The certificate of the server is not valid."
	case deviceproto.EndpointResolveFailed:
		return "The name of the server has no address on this network."
	default:
		return "The server cannot be reached from this network. It is tried again."
	}
}

// open races for the agent API of a bundle: the right server, and a format that both
// sides speak.
func (a *Agent) open(ctx context.Context, b deviceproto.Bundle, secret string) (*conn, int, error) {
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	var mu sync.Mutex
	formats := map[*conn]int{}
	// The token of the link proves nothing about a wrong server, so instance and format
	// are looked at for every endpoint.
	c, err := a.dial.race(ctx, bundleTargets(b), func(t target) string { return t.API }, func(ctx context.Context, c *conn) error {
		h, err := c.hello(ctx, secret)
		if err != nil {
			return err
		}
		if h.Instance != b.Instance {
			return errWrongServer
		}
		n, err := negotiate(h)
		mu.Lock()
		defer mu.Unlock()
		formats[c] = n
		return err
	}, patientTimeout, false, func(target, error) {}, &a.work)
	if err != nil {
		return nil, 0, telling(err)
	}
	mu.Lock()
	defer mu.Unlock()
	return c, formats[c], nil
}

// telling picks the most telling error of a race: an answer with a key is the server's own,
// and one without comes from a proxy in front of another endpoint.
func telling(err error) error {
	joined, ok := err.(interface{ Unwrap() []error }) //nolint:errorlint // the list itself, as errors.Join made it
	if !ok {
		return err
	}
	for _, one := range joined.Unwrap() {
		if e := (*apiError)(nil); errors.As(one, &e) && e.key != "" {
			return one
		}
	}
	return err
}

// enrollReady uses the credential of a static node's link; there is no enrollment.
func (a *Agent) enrollReady(ctx context.Context, p store.Pending) (time.Duration, bool) {
	c, err := a.fetch(ctx, nil, bundleTargets(p.Bundle), p.Credential, p.Bundle.Instance, "")
	switch {
	case err == nil:
		return a.complete(ctx, p, c)
	case ctx.Err() == nil && final(err):
		a.finish(p, enrollSentence(err))
		return -1, false
	}
	return a.later(p, err)
}

// final reports whether repeating the same enrollment is useless.
func final(err error) bool {
	e := (*apiError)(nil)
	return errors.As(err, &e) && e.key != "" && deviceproto.Final(e.status, e.key)
}

// enrollNew is POST /enroll with a token, or without one for a sign-in in the browser.
func (a *Agent) enrollNew(ctx context.Context, p store.Pending) (time.Duration, bool) {
	machine, err := a.os.MachineID()
	if err != nil {
		return a.later(p, errors.Join(errMachine, err))
	}
	body := deviceproto.EnrollRequest{
		Activation: deviceproto.ActivationToken,
		Device: deviceproto.DeviceFacts{
			Hostname: hostname(p.Name, a.facts.Hostname), Platform: deviceproto.PlatformOf(a.opts.GOOS), Arch: a.opts.GOARCH,
			OSVersion: printable(a.facts.OSVersion), AgentVersion: printable(a.opts.Version),
			Machine: deviceproto.MachineHash(p.Bundle.Instance, machine),
		},
	}
	if p.Bundle.Token == "" {
		body.Activation = deviceproto.ActivationBrowser
	}
	c, format, err := a.open(ctx, p.Bundle, p.Bundle.Token)
	greeted := err == nil
	if greeted {
		defer c.Close()
		if !p.Attempted && !a.amend(&p, func(p *store.Pending) { p.Attempted = true }) {
			return configRetry, false
		}
		id, _ := devicecred.FromHeaderValue(p.Credential)
		body.Credential = deviceproto.NewCredential{ID: id.ID, SHA256: devicecred.Hash(p.Credential)}
		var r *apiReply
		sending, cancel := context.WithTimeout(ctx, apiTimeout)
		defer cancel()
		if r, err = c.formatted(sending, apiRequest{
			method: http.MethodPost, path: deviceproto.PathEnroll, secret: p.Bundle.Token, format: format, body: body,
		}, p.Bundle.Instance); err == nil {
			reply := new(deviceproto.EnrollReply)
			if deviceproto.DecodeStrict(r.body, reply) != nil || reply.Config != nil && reply.Config.Instance != p.Bundle.Instance {
				return a.later(p, errReply)
			}
			return a.answered(ctx, p, reply)
		}
	}
	if ctx.Err() != nil || !final(err) {
		return a.later(p, err)
	}
	if e := (*apiError)(nil); p.Attempted && errors.As(err, &e) && e.status == http.StatusUnauthorized {
		// Perhaps an earlier attempt succeeded and only its reply was lost: the token is
		// used up, but the server knows the credential.
		config, known := a.fetch(ctx, nil, bundleTargets(p.Bundle), p.Credential, p.Bundle.Instance, "")
		switch {
		case known == nil:
			return a.complete(ctx, p, config)
		case is(known, deviceproto.ErrKeyDevicePending):
			id, _ := devicecred.FromHeaderValue(p.Credential)
			a.amend(&p, func(p *store.Pending) { p.DeviceID, p.Since = id.ID, time.Now() })
			return pollApproval, false
		case !is(known, deviceproto.ErrKeyDeviceUnknown):
			return a.later(p, known) // the last word is still to come
		}
	}
	// Only the primary, which answers POST /enroll, has the last word on a new link.
	if !greeted && is(err, deviceproto.ErrKeyTokenInvalid) && fresh(p.Began) {
		return a.later(p, errors.Join(errTokenNew, err))
	}
	if is(err, deviceproto.ErrKeyCredentialConflict) {
		if p.Conflicted {
			a.finish(p, saidConflict)
			return -1, false
		}
		before := p
		other, _ := devicecred.Generate(devicecred.FormHeader)
		if a.amend(&before, func(b *store.Pending) { b.Credential, b.Conflicted, b.Attempted = other, true, false }) {
			return 0, false
		}
		return a.later(p, err)
	}
	a.finish(p, enrollSentence(err))
	return -1, false
}

// fresh reports whether a node may not know yet what its primary did at that time.
func fresh(at time.Time) bool {
	age := time.Since(at)
	return age >= 0 && age < spreadTime
}

// answered handles the reply of POST /enroll.
func (a *Agent) answered(ctx context.Context, p store.Pending, r *deviceproto.EnrollReply) (time.Duration, bool) {
	if r.Config != nil {
		return a.complete(ctx, p, r.Config)
	}
	ok := a.amend(&p, func(p *store.Pending) {
		p.DeviceID, p.Since = r.Device.ID, time.Now()
		if r.Activation != nil {
			p.URL, p.Code = r.Activation.URL, r.Activation.Code
		}
	})
	if !ok {
		return configRetry, false
	}
	a.log.Info("the server waits for a person to approve this machine", "device", p.DeviceID)
	return pollEvery(p, time.Now()), false
}

func pollEvery(p store.Pending, now time.Time) time.Duration {
	switch {
	case p.Code != "":
		return pollCode
	case now.Sub(p.Since) >= pollSlowAfter:
		return pollSlow
	default:
		return pollApproval
	}
}

// poll asks whether the enrollment was approved.
func (a *Agent) poll(ctx context.Context, p store.Pending) (time.Duration, bool) {
	c, err := a.fetch(ctx, nil, bundleTargets(p.Bundle), p.Credential, p.Bundle.Instance, "")
	next := pollEvery(p, time.Now())
	switch {
	case ctx.Err() != nil:
	case err == nil:
		return a.complete(ctx, p, c)
	case is(err, deviceproto.ErrKeyDeviceUnknown) && !fresh(p.Since):
		a.finish(p, saidDeclined)
		return -1, false
	case is(err, deviceproto.ErrKeyDeviceUnconfirmed):
	case is(err, deviceproto.ErrKeyDevicePending):
		if p.Code != "" {
			a.log.Info("the code was used; an administrator has to approve this machine")
			a.amend(&p, func(p *store.Pending) { p.URL, p.Code, p.Since = "", "", time.Now() })
			next = pollEvery(p, time.Now())
		}
	default:
		if e := (*apiError)(nil); errors.As(err, &e) {
			next = max(next, e.retryAfter)
		}
		a.log.Info("the approval could not be asked for", "error", err)
	}
	return next, false
}

// complete turns a finished enrollment into the identity of this machine. The one
// before it stayed in use until now.
func (a *Agent) complete(ctx context.Context, p store.Pending, c *deviceproto.Config) (time.Duration, bool) {
	machine, err := a.os.MachineID()
	if err != nil {
		return a.later(p, errors.Join(errMachine, err))
	}
	bundle := p.Bundle
	bundle.Token, bundle.Credential, bundle.ExpiresAt = "", "", 0
	id := &store.Identity{
		Instance: bundle.Instance, DeviceID: c.Device.ID, Credential: p.Credential, Bundle: bundle, EnrolledAt: time.Now(),
		MachineHash: deviceproto.MachineHash(bundle.Instance, machine),
	}
	// The link has just worked. Its endpoints stay in the race until one of the settings
	// has worked too.
	linked := *c
	linked.Endpoints, linked.Pins = bundle.Resolve(), append([]string{}, bundle.Pins...)

	var old *store.Identity
	var oldTargets []target
	written := true
	a.change(func() {
		if a.pend == nil || a.pend.Credential != p.Credential {
			written = false // somebody canceled it
			return
		}
		own, _ := a.own(bundle)
		same := len(own.Endpoints) > 0
		if same {
			id.Proven = a.id.Proven
		}
		// The identity first: with it alone the agent can still fetch the settings.
		if err := a.store.SetIdentity(id); err != nil {
			a.log.Error("the enrollment cannot be written", "error", err)
			written = false
			return
		}
		a.logError("the settings cannot be written", a.store.SetConfig(c, &linked))
		if a.id != nil && !same && !a.revoked() {
			old, oldTargets = a.id, a.targets()
		}
		a.setIdentity(id)
		a.cfg, a.prev = c, &linked
		a.mem.RevokedAt, a.mem.PausedUntil = time.Time{}, time.Time{}
		if old != nil {
			a.mem.Gaps, a.mem.Tamper = nil, nil // they were the other server's business
		}
		now := time.Now()
		a.configAt, a.configDue = now, now.Add(a.refreshEvery())
		a.seenTag.Store(&c.Tag)
		a.reset(now)
	})
	if !written {
		return enrollRetryMax, true
	}
	a.finish(p, "")
	a.log.Info("this machine is enrolled", "device", id.DeviceID, "instance", id.Instance)
	a.health.Drop(errMoved)
	a.health.Kick()
	a.stub.FlushServer()
	signal(a.configWake)
	signal(a.steerWake)
	if old != nil {
		a.goodbye(ctx, oldTargets, *old)
	}
	return -1, false
}

// goodbye tells a server that this machine has left it, once and for at most 3 seconds
// (5.9.6). What it answers does not matter.
func (a *Agent) goodbye(ctx context.Context, targets []target, id store.Identity) {
	ctx, cancel := context.WithTimeout(ctx, leaveTimeout)
	defer cancel()
	err := a.anyEndpoint(ctx, nil, targets, func(ctx context.Context, c *conn) error {
		_, err := c.call(ctx, apiRequest{method: http.MethodDelete, path: deviceproto.PathDevice, secret: id.Credential})
		return err
	})
	a.log.Info("the server was told that this machine has left", "error", err)
}

// hostname is what the server shows: the name that somebody chose, else the machine's.
func hostname(chosen, own string) string {
	for _, s := range []string{chosen, own, "computer"} {
		s = strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, strings.ToValidUTF8(s, "")))
		if r := []rune(s); len(r) > deviceproto.MaxHostname {
			s = string(r[:deviceproto.MaxHostname])
		}
		if s != "" {
			return s
		}
	}
	return ""
}

// printable keeps what the protocol allows in a version.
func printable(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' {
			return -1
		}
		return r
	}, s)
	if s = s[:min(len(s), deviceproto.MaxVersion)]; s == "" {
		return "unknown"
	}
	return s
}
