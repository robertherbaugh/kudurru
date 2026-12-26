package engine

import (
	"cmp"
	"errors"
	"net/url"
	"slices"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// Limits for texts of a server, in characters.
const (
	maxNodeText    = 64
	maxMessageText = 300
)

// reason explains the state with a word of 5.11.
func (a *Agent) reason() deviceproto.Reason {
	switch a.decision.State {
	case ipc.StatePaused:
		return deviceproto.ReasonPausedByUser
	case ipc.StateTrusted:
		return deviceproto.ReasonTrustedNetwork
	case ipc.StatePortal:
		return deviceproto.ReasonCaptivePortal
	case ipc.StateBypassed:
		if a.listenFail {
			return deviceproto.ReasonPort53Busy
		}
		return cmp.Or(a.bypassWhy, deviceproto.ReasonDNSBypassed)
	case ipc.StateProtected:
		if a.configErr != nil {
			return deviceproto.ReasonConfigUnsupported
		}
	case ipc.StateDegraded, ipc.StateBlocked:
		why := a.failure()
		if a.configLost() && why != deviceproto.ReasonNoNetwork {
			return deviceproto.ReasonConfigUnsupported // the protocol has no other word for it
		}
		return why
	default: // nothing is reported in the other states
	}
	return deviceproto.ReasonNone
}

// failure says why no endpoint is usable, from the last attempt of each.
func (a *Agent) failure() deviceproto.Reason {
	if len(a.network.Links) == 0 {
		return deviceproto.ReasonNoNetwork
	}
	var denied *Denied
	words, dates, early := map[deviceproto.EndpointReason]int{}, 0, false
	for _, t := range a.attempts {
		if t.err == nil {
			continue
		}
		words[endpointReason(t.err)]++
		if d, e := wrongDate(t.err); d {
			dates, early = dates+1, early || e
		}
		if d := (*Denied)(nil); errors.As(t.err, &d) && (denied == nil || d.Refusal != deviceproto.RefusalUnknown) {
			denied = d
		}
	}
	lan, home := a.onlyLAN()
	if denied != nil {
		switch denied.Refusal {
		case deviceproto.RefusalUnknown:
			return deviceproto.ReasonDeviceUnknown
		case deviceproto.RefusalDisabled:
			return deviceproto.ReasonDeviceDisabled
		case deviceproto.RefusalExpired:
			return deviceproto.ReasonDeviceExpired
		case deviceproto.RefusalPending, deviceproto.RefusalRateLimited, deviceproto.RefusalUnavailable:
			return deviceproto.ReasonServerUnavailable
		}
	}
	for _, t := range a.attempts {
		if errors.Is(t.err, errDraining) {
			return deviceproto.ReasonServerDraining
		}
	}
	switch {
	case words[deviceproto.EndpointCredentialIgnored] > 0:
		return deviceproto.ReasonCredentialIgnored
	case words[deviceproto.EndpointWrongServer] > 0:
		return deviceproto.ReasonWrongServer
	case dates > 0 && (early || a.skew.Abs() > time.Hour):
		return deviceproto.ReasonClockWrong
	case lan && !home:
		// Somebody else may own the server's private address here, so a wrong key says
		// nothing about the server.
		return deviceproto.ReasonLANOnly
	case words[deviceproto.EndpointPinMismatch] > 0 && words[deviceproto.EndpointPinMismatch] == len(a.attempts):
		return deviceproto.ReasonPinMismatch
	case words[deviceproto.EndpointBadCertificate] > 0 && words[deviceproto.EndpointBadCertificate] == len(a.attempts):
		return deviceproto.ReasonBadCertificate
	case lan:
		return deviceproto.ReasonLANOnly
	case !a.hasDNS() && !a.closed():
		return deviceproto.ReasonNoNetworkDNS
	}
	return deviceproto.ReasonServerUnreachable
}

// onlyLAN reports whether the server has no address for other networks, and whether it was
// reached on this one before.
func (a *Agent) onlyLAN() (lan, home bool) {
	_, home = a.mem.Winner[a.network.ID]
	return !slices.ContainsFunc(a.targets(), func(t target) bool { return t.Scope != deviceproto.ScopeLAN }), home
}

// shownAtOnce are the states that begin and end without a delay: the user did it, or it
// is no matter of the network.
func shownAtOnce(s ipc.State) bool {
	switch s {
	case ipc.StateUnenrolled, ipc.StatePending, ipc.StateRevoked, ipc.StatePaused, "":
		return true
	default:
		return false
	}
}

// show moves the view to the present state when that has lasted for 3 seconds (11.3).
// The queries follow the state at once; only the eyes of people get this rest.
func (a *Agent) show(now time.Time) {
	v := view{state: a.decision.State, reason: a.reason(), strict: a.strict}
	if v.state == ipc.StateProtected && !a.proven {
		// Nobody has seen the system ask the stub yet (11.10, rule 6).
		v.state, v.reason = ipc.StateStarting, deviceproto.ReasonNone
	}
	if now.Before(a.trying) && (v.state == ipc.StateDegraded || v.state == ipc.StateBlocked) {
		v.state, v.reason = ipc.StateStarting, deviceproto.ReasonNone
	}
	if v.strict == "" {
		v.strict = deviceproto.StrictOff
	}
	if a.up != nil {
		v.endpoint, v.url, v.node = a.up.target.ID, a.up.target.DNS, a.up.node
	}
	switch {
	case v == a.shown:
		a.nextAt = time.Time{}
		return
	case shownAtOnce(v.state), shownAtOnce(a.shown.state), a.shown.state == ipc.StateStarting:
		a.settleOn(v, now)
	case a.nextAt.IsZero():
		a.next, a.nextAt = v, now
	default:
		// "Starting" only says that something else follows, so it neither begins nor ends a
		// change. It is shown too when it lasts: nothing proves the old state any more.
		if v.state != a.next.state && v.state != ipc.StateStarting && a.next.state != ipc.StateStarting {
			a.nextAt = now
		}
		if a.next = v; now.Sub(a.nextAt) >= settle {
			a.settleOn(v, a.nextAt)
		}
	}
}

// settleOn makes v the view. at is when it began.
func (a *Agent) settleOn(v view, at time.Time) {
	old, was := a.shown, a.shown.state
	if was == ipc.StateStarting {
		was = a.before
	}
	a.shown, a.nextAt = v, time.Time{}
	p, reported := protection(old.state)
	q, _ := protection(v.state)
	if p != q || old.reason != v.reason {
		if reported && !good(p) {
			a.mem.AddGap(a.segment, at, old.reason)
			a.save()
		}
		if old.state != ipc.StateStarting || was == "" {
			a.segment = at // the time of "starting" belongs to what follows
		}
	}
	if a.before = was; !isReported(was) {
		a.before = ""
	}
	if p != q || a.since.IsZero() {
		a.since = at
	}
	if old.state != v.state || old.reason != v.reason {
		a.log.Info("the state has changed", "state", string(v.state), "reason", string(v.reason), "endpoint", v.endpoint)
	}
	a.notify(old, was, v, time.Now())
	if v.url, v.node, old.url, old.node = "", "", "", ""; v != old {
		a.statusDue = true
		signal(a.statusWake)
	}
}

// closeGap ends a gap that is open when the agent stops.
func (a *Agent) closeGap(now time.Time) {
	if p, reported := protection(a.shown.state); reported && !good(p) {
		a.mem.AddGap(a.segment, now, a.shown.reason)
		a.segment = now
	}
}

// notify decides whether a change deserves a notification: at most one per state and
// network in 10 minutes, and for a server that is only at home one per network. was is
// the state before the change without "starting", which explains nothing to anybody.
func (a *Agent) notify(old view, was ipc.State, v view, now time.Time) {
	p, _ := protection(was)
	q, reported := protection(v.state)
	due := false
	switch {
	case old.state == "" || old.state == v.state:
	case v.state == ipc.StateRevoked, v.state == ipc.StatePortal:
		due = true
	case old.state == ipc.StatePending && v.state != ipc.StateUnenrolled:
		due = good(q) || v.state == ipc.StateStarting
	case good(q):
		due = !good(p) && was != "" && was != ipc.StatePaused
	case reported:
		due = good(p) && v.state != ipc.StatePaused
	}
	if !due {
		return
	}
	key := string(v.state) + " " + a.network.ID
	last, seen := a.alerted[key]
	if seen && (v.reason == deviceproto.ReasonLANOnly || now.Sub(last) < alertSpacing) {
		return
	}
	a.alerted[key] = now
	text := a.sentence(v)
	if old.state == ipc.StatePending {
		text = "This computer was approved."
	}
	id := uint64(1)
	if a.alert != nil {
		id = a.alert.ID + 1
	}
	a.alert = &ipc.Alert{ID: id, Text: text}
}

// sentence is the text of 11.3, and for some reasons a second one that helps.
func (a *Agent) sentence(v view) string {
	switch v.state {
	case ipc.StateProtected:
		s := "Protected by your server."
		if node := ipc.PlainText(v.node, maxNodeText, false); node != "" {
			s = "Protected by " + node + "."
		}
		if errors.Is(a.configErr, errAgentOld) {
			return s + " Its settings need a newer agent: update the agent."
		}
		if a.configErr != nil {
			return s + " Its new settings are not valid for this agent; the last good ones stay in use."
		}
		return s
	case ipc.StateTrusted:
		return "This network (" + ipc.PlainText(a.trusted, deviceproto.MaxNetworkName, false) + ") protects you."
	case ipc.StateStarting:
		return "Connecting…"
	case ipc.StateDegraded:
		return "Not protected: your server cannot be reached. This network's DNS is in use." + help(v.reason)
	case ipc.StatePortal:
		return "This network wants you to sign in. Protection returns afterwards."
	case ipc.StateBypassed:
		if a.crashLoop {
			return "Not protected: the agent stopped several times, so it leaves DNS alone for 5 minutes."
		}
		if a.owner == "" {
			return "Another program handles DNS."
		}
		return "Another program (" + ipc.PlainText(a.owner, maxNodeText, false) + ") handles DNS."
	case ipc.StateBlocked:
		if v.reason == deviceproto.ReasonNoNetwork || v.reason == deviceproto.ReasonNoNetworkDNS {
			return "No network."
		}
		if a.configLost() {
			return "Internet names are blocked: the settings of this agent are damaged, and your server has to send them again." + help(a.failure())
		}
		return "Internet names are blocked until your server can be reached." + help(v.reason)
	case ipc.StatePaused:
		return "Paused until " + a.mem.PausedUntil.Local().Format("15:04") + "."
	case ipc.StatePending:
		if address, code := a.signIn(); address != "" {
			return "Sign in: " + address + ", code " + code + "."
		}
		return "Waiting for approval by an administrator."
	default:
		if a.pend != nil {
			return "This computer is not connected to a server yet. It keeps trying."
		}
		return "This computer is not connected to a server."
	}
}

func help(r deviceproto.Reason) string {
	switch r {
	case deviceproto.ReasonPinMismatch:
		return " The server's identity changed. If you reinstalled it, use a new enrollment link."
	case deviceproto.ReasonLANOnly:
		return " It can only be reached from its own network."
	case deviceproto.ReasonDeviceDisabled:
		return " Its administrator has disabled this computer."
	case deviceproto.ReasonDeviceUnknown, deviceproto.ReasonDeviceExpired:
		return " It does not accept this computer any more; ask for a new enrollment link."
	case deviceproto.ReasonClockWrong:
		return " The clock of this computer is wrong."
	case deviceproto.ReasonCredentialIgnored:
		return " It answers without knowing this computer; its administrator has to turn on devices for this address."
	case deviceproto.ReasonBadCertificate:
		return " Its certificate is not valid."
	case deviceproto.ReasonWrongServer:
		return " Another server answers at its address."
	default:
		return ""
	}
}

// signIn is the address and the code of a browser enrollment that is outstanding. Only
// https counts, and the address is written with ASCII characters alone.
func (a *Agent) signIn() (address, code string) {
	if a.pend == nil || a.pend.DeviceID == "" || a.pend.URL == "" || deviceproto.CheckURL(a.pend.URL) != nil {
		return "", ""
	}
	u, err := url.Parse(a.pend.URL)
	if err != nil {
		return "", ""
	}
	return u.String(), ipc.PlainText(a.pend.Code, 16, false)
}

// tell makes the status that every local user may see, and wakes the watchers when it
// is another one. It holds no query name, no network name and no credential.
func (a *Agent) tell() {
	s := ipc.Status{
		State: a.shown.state, Reason: a.shown.reason, Message: a.sentence(a.shown), Since: a.since.Round(0),
		HideIcon: a.managed.HideTray, Alert: a.alert, Enrolling: a.pend != nil, EnrollError: a.mem.EnrollError, Version: a.opts.Version,
	}
	switch a.shown.state {
	case ipc.StatePaused:
		s.Until = a.mem.PausedUntil.Round(0)
	case ipc.StatePortal:
		if a.closed() {
			s.Until = a.portalUntil.Round(0)
		}
	default:
	}
	s.SignInURL, s.SignInCode = a.signIn()
	s.Server, s.Endpoint = ipc.PlainText(a.shown.node, maxNodeText, false), a.shown.url
	if a.cfg != nil && a.id != nil && !a.revoked() {
		s.Device = ipc.PlainText(a.cfg.Device.DisplayName, deviceproto.MaxDisplayName, false)
		s.Notice = ipc.PlainText(a.cfg.Logging.Notice, deviceproto.MaxNotice, true)
		s.Logging = a.cfg.Logging
		s.Logging.Notice = s.Notice
		s.PauseMaxMinutes = int(a.pauseLimit() / time.Minute)
		s.Protected = a.cfg.Policy.Protected
	}
	if s == a.status {
		return
	}
	a.status = s
	close(a.changed)
	a.changed = make(chan struct{})
}

// Status returns what every local user may see.
func (a *Agent) Status() ipc.Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.status.Version == "" {
		a.evaluate(time.Now())
	}
	return a.status
}

// watch returns the status and a channel that is closed when it is another one.
func (a *Agent) watch() (ipc.Status, <-chan struct{}) {
	s := a.Status()
	a.mu.Lock()
	defer a.mu.Unlock()
	if s != a.status {
		s = a.status
	}
	return s, a.changed
}

// attemptOf remembers the last attempt of an endpoint. An endpoint of the settings before
// has an entry of its own, also when a present one has the same name. Agent.mu is held.
func (a *Agent) attemptOf(t target, err error) {
	entry := attempt{target: t, err: err, at: time.Now()}
	if i := slices.IndexFunc(a.attempts, func(o attempt) bool { return o.sameAs(t) }); i >= 0 {
		a.attempts[i] = entry
		return
	}
	a.attempts = append(a.attempts, entry)
}

// keepAttempts forgets the attempts of endpoints that no settings have any more: their
// last answer would count for ever. Agent.mu is held.
func (a *Agent) keepAttempts() {
	kept := a.attempts[:0]
	for _, t := range a.attempts {
		if now, known := a.current(t.target); known {
			t.target = now
			kept = append(kept, t)
		}
	}
	a.attempts = kept
}
