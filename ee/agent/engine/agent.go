// Package engine is the core of the agent (dev-docs/device-agent.md 11): it knows the
// state, keeps a proven connection to the owner's server, enrolls and refreshes the
// settings, watches the network and tells the operating system when to use the stub.
//
// It knows the operating system only as a platform.OS and the network only through its
// Dial. It has no build tags, starts no process, makes no system call and has no code
// path that runs, opens or downloads anything that a server names.
//
// All state is in core, behind one mutex. Every change goes through Agent.change, which
// then decides anew what follows (evaluate) and publishes a stub.Plan and an ipc.Status.
// Nothing waits while it holds the mutex; slow work belongs to the loops of Run.
package engine

import (
	"context"
	"crypto/x509"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/store"
	"github.com/robertherbaugh/kudurru/ee/agent/stub"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// Options configures New. OS, Store and Version are required.
type Options struct {
	OS      platform.OS
	Store   *store.Store // with OS as its sealer
	Version string
	// Logger gets server addresses, links and errors, and never a query name, a
	// credential, a token, an enrollment link or the name of a Wi-Fi.
	Logger *slog.Logger
	// Level is changed by the managed policy; nil when the caller does not care.
	Level *slog.LevelVar
	// Log is the end of the log, for the diagnosis bundle; nil for none.
	Log *Ring
	// Managed reads the managed policy; nil means that there is none.
	Managed func() (store.Managed, store.Problem, error)
	// Lookup asks the resolver of the system for a name, as any program does (11.7).
	// nil is the resolver of the Go library, which uses the system's settings.
	Lookup func(ctx context.Context, name string) error
	// Roots replaces the roots of the system in tests.
	Roots *x509.CertPool
	// Unattended is for the removal of a package, and for an installer that runs as the
	// system account: no removal code is asked for (11.9). The service never sets it.
	Unattended bool
	// GOOS and GOARCH are those of the program outside tests.
	GOOS, GOARCH string
}

// Times of the core.
const (
	settle         = 3 * time.Second // a change of the state is shown when it lasts
	heartbeatEvery = 5 * time.Minute
	tickMax        = time.Minute
	clockTolerance = time.Minute
	alertSpacing   = 10 * time.Minute
	unknownFor     = 5 * time.Minute     // before a removal is believed (5.8)
	forgetAfter    = 30 * 24 * time.Hour // the credential after a removal
	crashWindow    = 3 * time.Minute     // an agent that hangs lives for up to 30 s, until the watchdog ends it
	crashesAtMost  = 5
	crashRest      = 5 * time.Minute
	loneRetry      = 5 * time.Minute // for a server that this network never reached
	networkRetry   = 5 * time.Second // for a network that the system could not describe
)

// stubPort is the DNS port.
const stubPort = 53

// stubAddresses are the addresses of the stub in the order to try (11.4). macOS has no
// other loopback address than the first one.
func stubAddresses(goos string) []netip.AddrPort {
	hosts := [][4]byte{{127, 0, 0, 55}, {127, 0, 0, 56}, {127, 0, 0, 57}, {127, 53, 0, 55}}
	if goos == "darwin" {
		hosts = [][4]byte{{127, 0, 0, 1}}
	}
	var out []netip.AddrPort
	for _, h := range hosts {
		out = append(out, netip.AddrPortFrom(netip.AddrFrom4(h), stubPort))
	}
	return out
}

// Agent is the whole agent. Run it once.
type Agent struct {
	opts   Options
	log    *slog.Logger
	os     platform.OS
	store  *store.Store
	stub   *stub.Stub
	dial   *dialer
	health *Health
	facts  platform.Facts

	plan    atomic.Pointer[stub.Plan]
	secret  atomic.Pointer[secret] // the credential in use
	seenTag atomic.Pointer[string] // the newest Kudurru-Config header

	// Signals to the loops. Each holds at most one: a loop looks at the core itself.
	retick, steerWake, probeWake, configWake, enrollWake, statusWake, portalWake, trustWake chan struct{}
	ready                                                                                   chan struct{} // closed when the files are read
	quit                                                                                    chan struct{}
	quitOnce                                                                                sync.Once
	work                                                                                    sync.WaitGroup

	mu sync.Mutex
	core
}

// secret is the credential with the server that it belongs to: a connection to another
// one never sends it, not even while an enrollment is replaced.
type secret struct{ instance, value string }

// attempt is the last try of an endpoint since the network changed.
type attempt struct {
	target
	err error
	at  time.Time
}

// view is what the user and the server see. A change of it is held back for 3 seconds,
// except where shownAtOnce says otherwise.
type view struct {
	state    ipc.State
	reason   deviceproto.Reason
	strict   deviceproto.Strict
	endpoint string
	// url and node are the way to the server in words.
	url, node string
}

// core is everything that a decision depends on. Agent.mu guards it.
type core struct {
	alive   bool // this is the service and no command
	mem     *store.State
	id      *store.Identity
	pend    *store.Pending
	cfg     *deviceproto.Config
	prev    *deviceproto.Config
	managed store.Managed
	problem store.Problem

	network   platform.Network
	readAgain time.Time // when the network is read again, because that failed
	nat64     netip.Prefix
	epoch     int       // counts networks and wakes
	fullRace  int       // the epoch whose endpoints have all been tried
	raced     bool      // a race ended since then, or takes longer than anybody waits
	trying    time.Time // until then "starting" is still the truth, because the first one goes on
	holdUntil time.Time

	up           *conn
	downErr      error
	attempts     []attempt
	unknownSince time.Time
	approval     bool // the server says that the enrolled device waits for approval

	attached   bool // Steer has succeeded
	proven     bool // since then a query of the system has arrived
	stubAt     netip.AddrPort
	stubStop   func()
	strict     deviceproto.Strict
	steerErr   error // why the system is not steered
	bypassed   bool  // it is steered, but its queries do not arrive
	bypassWhy  deviceproto.Reason
	listenFail bool
	owner      string // who handles DNS instead
	repairs    []time.Time
	steerHold  time.Time
	looked     bool          // of steerLoop: Release has seen this system
	settled    chan struct{} // closed after each pass of steerLoop
	crashLoop  bool
	cloned     bool
	mend       bool // a file with the enrollment or the settings was damaged; its copy helped
	flush      bool // the system's cache holds answers of the network
	releaseEnd bool // release when the agent stops
	failed     bool // the end is a failure

	trusted      string
	portal       bool
	portalUntil  time.Time
	portalAt     time.Time // last check
	portalEpoch  int
	trustAt      time.Time     // when the trusted networks are asked again
	skew         time.Duration // clock of the network minus ours, when known
	configErr    error         // the settings that the server has now cannot be used
	configFailed bool
	configAt     time.Time // last good answer to GET /config
	configTry    time.Time // last request
	configDue    time.Time // the next one
	statusDue    bool
	lastTamperAt time.Time

	decision Decision
	shown    view
	since    time.Time // when the protection of shown began
	segment  time.Time // when its reason did
	next     view
	nextAt   time.Time // when next began
	before   ipc.State // what was shown before "starting", when that is reported
	deadline time.Time

	alert   *ipc.Alert
	alerted map[string]time.Time

	status  ipc.Status
	changed chan struct{} // closed when status is another one
	super   chan struct{} // Plan.Superseded of the present plan

	traces int
}

// New returns an agent that has read nothing yet.
func New(opts Options) (*Agent, error) {
	if opts.OS == nil || opts.Store == nil || opts.Version == "" {
		return nil, errors.New("engine: OS, Store and Version are required")
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Lookup == nil {
		opts.Lookup = func(ctx context.Context, name string) error {
			_, err := net.DefaultResolver.LookupHost(ctx, name)
			return err
		}
	}
	if opts.GOOS == "" {
		opts.GOOS, opts.GOARCH = runtime.GOOS, runtime.GOARCH
	}
	a := &Agent{opts: opts, log: opts.Logger, os: opts.OS, store: opts.Store, ready: make(chan struct{}), quit: make(chan struct{})}
	for _, ch := range []*chan struct{}{&a.retick, &a.steerWake, &a.probeWake, &a.configWake, &a.enrollWake, &a.statusWake, &a.portalWake, &a.trustWake} {
		*ch = make(chan struct{}, 1)
	}
	a.mem, _, _ = store.New("").State() // an empty one, so that Status works before Run
	a.changed, a.super, a.settled, a.alerted = make(chan struct{}), make(chan struct{}), make(chan struct{}), map[string]time.Time{}
	a.fullRace = -1
	a.plan.Store(&stub.Plan{Superseded: a.super})
	a.secret.Store(new(secret))
	a.seenTag.Store(new(string))
	a.stub = stub.New(stub.Options{Plan: a.plan.Load, Server: a.askServer, Dial: a.os.Dial})
	a.dial = &dialer{
		os: a.os, forward: a.stub.Forwarder(), roots: opts.Roots,
		network: func() ([]platform.Link, netip.Prefix) {
			p := a.plan.Load()
			return p.Links, p.NAT64
		},
		remembered: func(host string) []netip.Addr {
			a.mu.Lock()
			defer a.mu.Unlock()
			return a.mem.Remembered(host, time.Now())
		},
		good: func(host string, addr netip.Addr) { a.change(func() { a.mem.Good(host, addr, time.Now()) }) },
		bad:  func(host string, addr netip.Addr) { a.change(func() { a.mem.Bad(host, addr) }) },
		credential: func(instance string) string {
			if s := a.secret.Load(); s.instance == instance {
				return s.value
			}
			return ""
		},
	}
	a.health = NewHealth(a.raceServer, a.healthChanged, a.raceDelay)
	a.dial.life = a.health.ctx
	return a, nil
}

// Run is the service. It returns when ctx ends or when Stop or a removal asked for it.
// In an open group it then releases the system; a closed group stays steered, because
// the service may only be restarting (11.9).
func (a *Agent) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	a.start(ctx)
	close(a.ready)
	var loops sync.WaitGroup
	for _, loop := range []func(context.Context){
		a.eventLoop, a.tickLoop, a.health.Run, a.steerLoop, a.probeLoop, a.configLoop, a.enrollLoop, a.statusLoop, a.portalLoop, a.trustLoop,
	} {
		loops.Go(func() { loop(ctx) })
	}
	for _, wake := range []chan struct{}{a.steerWake, a.enrollWake, a.trustWake} {
		signal(wake)
	}
	select {
	case <-ctx.Done():
	case <-a.quit:
	}
	cancel()
	loops.Wait()
	a.health.Close()
	a.work.Wait()
	return a.end()
}

// Stop ends Run.
func (a *Agent) Stop() { a.quitOnce.Do(func() { close(a.quit) }) }

// Fail ends Run because the service cannot go on. The next start counts it as a crash.
func (a *Agent) Fail() {
	a.mu.Lock()
	a.failed = true
	a.mu.Unlock()
	a.Stop()
}

// start reads the files and finds out how the last run ended.
func (a *Agent) start(ctx context.Context) {
	a.store.Clean()
	a.load(ctx, func(found bool, now time.Time) {
		a.alive, a.holdUntil = true, now.Add(stub.HoldMax)
		a.lastRun(found, now)
		a.checkMachine()
		a.tidy()
		a.repairFiles()
		if a.revoked() || a.configLost() {
			a.configDue = now
		} else {
			a.configDue = now.Add(configRetry)
		}
		a.mem.Running, a.mem.Asked, a.mem.BootID, a.mem.Agent = true, false, a.facts.BootID, a.opts.Version
		a.save()
	})
}

// load reads everything into the core and then calls f with the core.
func (a *Agent) load(ctx context.Context, f func(found bool, now time.Time)) {
	a.facts = a.os.Facts()
	if err := a.store.Journal().Err(); err != nil {
		// steer decides what follows from that.
		a.log.Error("the journal of system changes cannot be read", "error", err)
	}
	mem, found, err := a.store.State()
	if err != nil {
		a.log.Warn("the state of the agent starts empty", "error", err)
	}
	id, idErr := a.store.Identity()
	if idErr != nil {
		a.log.Error("a file with the enrollment cannot be read", "helped", id != nil, "error", idErr)
	}
	pend, err := a.store.Pending()
	if err != nil {
		a.log.Error("the unfinished enrollment cannot be read", "error", err)
	}
	cfg, prev, cfgErr := a.store.Config()
	if cfgErr != nil {
		a.log.Error("a file with the settings cannot be read", "helped", cfg != nil, "error", cfgErr)
	}
	network, unread := a.os.Network(ctx)
	if unread != nil {
		a.log.Warn("the network cannot be read", "error", unread)
	}
	managed, problem := a.readManaged()
	now := time.Now()
	a.change(func() {
		if unread != nil {
			a.readAgain = now.Add(networkRetry)
		}
		a.mem, a.cfg, a.prev, a.network, a.managed, a.problem = mem, cfg, prev, network, managed, problem
		a.pend, a.mend = pend, idErr != nil || cfgErr != nil
		a.setIdentity(id)
		f(found, now)
	})
}

// tidy repairs what a stop in the middle of an enrollment left behind.
func (a *Agent) tidy() {
	if a.id != nil && a.pend != nil && a.id.Credential == a.pend.Credential {
		a.pend = nil // it had just succeeded
		a.logError("the finished enrollment cannot be removed", a.store.SetPending(nil))
	}
	if a.cfg != nil && (a.id == nil || a.cfg.Instance != a.id.Instance) {
		a.cfg, a.prev = nil, nil // of the server before
	}
	if a.prev != nil && a.prev.Instance != a.id.Instance {
		a.prev = nil
	}
}

// repairFiles writes the enrollment and the settings again when one of the two files of
// either was damaged, so that the next damage finds a whole copy, too.
func (a *Agent) repairFiles() {
	if !a.mend || a.id == nil {
		return
	}
	a.logError("the enrollment cannot be written", a.store.SetIdentity(a.id))
	if a.cfg != nil {
		a.logError("the settings cannot be written", a.store.SetConfig(a.cfg, a.prev))
	}
	a.mend = false
}

// lastRun draws the conclusions from how the last run ended (5.11, 11.9).
func (a *Agent) lastRun(found bool, now time.Time) {
	m := a.mem
	if a.id == nil {
		m.Crashes, m.SteerHold = nil, time.Time{}
		return
	}
	if !found && now.Sub(a.id.EnrolledAt) > heartbeatEvery {
		m.AddTamper(now, deviceproto.TamperStateRestored)
	}
	last := m.Heartbeat
	if last.After(now.Add(clockTolerance)) {
		m.AddTamper(now, deviceproto.TamperClockSetBack)
		m.ClockSetBack(now)
		// What was left of a pause then is left now.
		m.PausedUntil = now.Add(max(0, m.PausedUntil.Sub(last)))
		last = now
	}
	sameBoot := m.BootID != "" && m.BootID == a.facts.BootID
	if found && !m.Running {
		// A clean end is a new beginning: somebody may have repaired what was wrong.
		m.SteerHold, m.Crashes = time.Time{}, nil
	}
	switch {
	case !found || last.IsZero():
	case m.Running:
		m.AddGap(last, now, deviceproto.ReasonNotRunning)
		if sameBoot {
			m.AddTamper(now, deviceproto.TamperAgentKilled)
			m.Crashes = append(m.Crashes, now)
		}
	case sameBoot && !m.Asked && m.Agent == a.opts.Version:
		// Not a shutdown and not an update: somebody stopped the service.
		m.AddGap(last, now, deviceproto.ReasonNotRunning)
		m.AddTamper(last, deviceproto.TamperServiceStopped)
	}
	m.Crashes = slices.DeleteFunc(m.Crashes, func(at time.Time) bool { return now.Sub(at) > crashWindow || at.After(now) })
	if len(m.Crashes) >= crashesAtMost && !a.closed() {
		// The agent itself may be what breaks the network, so it steps aside.
		m.SteerHold, m.Crashes = now.Add(crashRest), nil
		a.log.Error("the agent stopped 5 times within 3 minutes; DNS is released for 5 minutes")
	}
	if over(now, m.SteerHold) || a.closed() || m.SteerHold.After(now.Add(crashRest)) {
		m.SteerHold = time.Time{} // the last one: somebody has set the clock back
	}
	a.steerHold, a.crashLoop = m.SteerHold, !m.SteerHold.IsZero()
}

// checkMachine notices a copied disk: the copy does not use the credential, so two
// machines never share an identity (11.8).
func (a *Agent) checkMachine() {
	id, err := a.os.MachineID()
	if err != nil || id == "" {
		a.log.Warn("the machine has no ID", "error", err)
		return
	}
	hash := deviceproto.MachineHash("local", id)
	copied := a.mem.MachineHash != "" && a.mem.MachineHash != hash
	if a.id != nil && a.id.MachineHash != deviceproto.MachineHash(a.id.Instance, id) || copied && a.pend != nil {
		a.log.Error("this state was copied from another machine; its credential is not used")
		a.cloned = true
		a.setIdentity(nil)
		a.cfg, a.prev = nil, nil
		if a.pend != nil {
			a.pend = nil
			a.logError("the unfinished enrollment cannot be removed", a.store.SetPending(nil))
		}
	}
	if copied {
		// The link of the managed policy was used by the other machine, not by this one.
		a.mem.ManagedUsed = ""
	}
	a.mem.MachineHash = hash
}

// end is the last step of Run.
func (a *Agent) end() error {
	a.mu.Lock()
	release := a.releaseEnd || !a.closed()
	stop := a.stubStop
	a.stubStop = nil
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var err error
	if release && len(a.store.Journal().Entries()) > 0 {
		err = a.os.Release(ctx)
	}
	if stop != nil {
		stop() // after the release, so that nobody asks an address without an answer
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.mem.Running, a.mem.Asked = a.failed && !a.releaseEnd, a.releaseEnd
	a.closeGap(time.Now())
	a.save()
	return err
}

func (a *Agent) logError(message string, err error) {
	if err != nil {
		a.log.Error(message, "error", err)
	}
}

// save writes the memory. A command that works on the files leaves the heartbeat alone: it
// shows when the service ran last. Agent.mu is held.
func (a *Agent) save() {
	if a.alive {
		a.mem.Heartbeat = time.Now()
	}
	if err := a.store.SetState(a.mem); err != nil {
		a.log.Error("the state cannot be written", "error", err)
	}
}

func (a *Agent) setIdentity(id *store.Identity) {
	a.id = id
	s := new(secret)
	if id != nil {
		s.instance, s.value = id.Instance, id.Credential
	}
	a.secret.Store(s)
}

// closed reports whether nothing but the server may answer. Settings that are lost may
// have said so, and a damaged file must not open a closed group.
func (a *Agent) closed() bool {
	return a.configLost() || a.cfg != nil && a.cfg.Policy.FailMode == deviceproto.FailClosed
}

// configLost reports whether this machine is enrolled and no file told its settings. They
// are fetched again at once, with the endpoints of the enrollment link.
func (a *Agent) configLost() bool { return a.id != nil && a.cfg == nil && !a.revoked() }

func (a *Agent) revoked() bool { return a.id != nil && !a.mem.RevokedAt.IsZero() }

// targets are the endpoints of the race: the present ones, and the ones before them
// until a present one has worked.
func (a *Agent) targets() []target {
	if a.id == nil {
		return nil
	}
	var out []target
	add := func(endpoints []deviceproto.Endpoint, pins []string, previous bool) {
		for _, e := range endpoints {
			t := target{Endpoint: e, instance: a.id.Instance, pins: pins, previous: previous}
			if !slices.ContainsFunc(out, t.sameAs) {
				out = append(out, t)
			}
		}
	}
	if a.cfg != nil {
		add(a.cfg.Endpoints, a.cfg.Pins, false)
	}
	if a.prev != nil {
		add(a.prev.Endpoints, a.prev.Pins, true)
	}
	if a.cfg == nil && a.prev == nil {
		add(a.id.Bundle.Resolve(), a.id.Bundle.Pins, true)
	}
	return out
}

// current is t as the present settings have it; ok is false when they do not have it any
// more. A race can end after the settings have changed: then what was a present endpoint
// at its start may be one of the settings before. Agent.mu is held.
func (a *Agent) current(t target) (now target, ok bool) {
	targets := a.targets()
	if i := slices.IndexFunc(targets, t.sameAs); i >= 0 {
		return targets[i], true
	}
	return t, false
}

// change runs f with the core and draws all conclusions.
func (a *Agent) change(f func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if f != nil {
		f()
	}
	a.evaluate(time.Now())
}

// evaluate decides what follows from the core. It is the only place that changes the
// plan, the view and the status.
func (a *Agent) evaluate(now time.Time) {
	if left, limit := a.mem.PausedUntil.Sub(now), a.pauseLimit(); left > limit {
		a.mem.PausedUntil = now.Add(limit) // the group changed, or the clock did
	}
	before := a.decision
	hasDNS := a.hasDNS()
	a.decision = Decide(Inputs{
		Now: now, Enrolled: a.id != nil || a.waiting(), Pending: a.waiting() || a.approval, Revoked: a.revoked(),
		PausedUntil: a.mem.PausedUntil, TrustedNet: a.trusted != "", Raced: a.raced, ServerUp: a.up != nil, Steered: !a.bypassed && !a.listenFail && a.steerErr == nil,
		PortalSeen: a.portal, PortalUntil: a.portalUntil, FailClosed: a.closed(), HasNetworkDNS: hasDNS,
	})
	a.publish()
	if a.decision.Mode == stub.ToServer && before.Mode != stub.ToServer {
		a.stub.FlushNetwork()
		a.flush = true
	}
	if a.decision.Steer != before.Steer || a.flush {
		signal(a.steerWake)
	}
	a.show(now)
	a.tell()
	a.deadline = now.Add(tickMax)
	for _, at := range []time.Time{a.mem.PausedUntil, a.portalUntil, a.steerHold, a.readAgain, a.trying} {
		if at.After(now) && at.Before(a.deadline) {
			a.deadline = at
		}
	}
	if !a.nextAt.IsZero() && a.nextAt.Add(settle).Before(a.deadline) {
		a.deadline = a.nextAt.Add(settle)
	}
	signal(a.retick)
}

// waiting reports whether the first enrollment of this machine waits for a person.
func (a *Agent) waiting() bool { return a.id == nil && a.pend != nil && a.pend.DeviceID != "" }

func (a *Agent) hasDNS() bool {
	_, ok := (&stub.Plan{Links: a.network.Links}).DefaultLink()
	return ok
}

// publish makes the plan of the stub. The stub reads it without a lock.
func (a *Agent) publish() {
	p := &stub.Plan{
		Mode: a.decision.Mode, HoldUntil: a.holdUntil, Closed: a.closed(), Links: a.network.Links, NAT64: a.nat64,
		LAN: a.up != nil && a.up.target.Scope == deviceproto.ScopeLAN,
	}
	if a.cfg != nil {
		p.Internal = a.cfg.Policy.InternalDomains
	}
	old := *a.plan.Load()
	old.Superseded = nil
	if reflect.DeepEqual(old, *p) {
		return
	}
	keep := !slices.Equal(old.KeepSuffix(), p.KeepSuffix())
	done := a.super
	a.super = make(chan struct{})
	p.Superseded = a.super
	a.plan.Store(p)
	close(done)
	if keep {
		signal(a.steerWake)
	}
}

// eventLoop follows the operating system.
func (a *Agent) eventLoop(ctx context.Context) {
	events := a.os.Events()
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-events:
			if !ok {
				return
			}
			a.log.Debug("the system reports a change", "kind", e.Kind.String())
			switch e.Kind {
			case platform.EventNetwork, platform.EventWake:
				a.moved(ctx, e.Kind == platform.EventWake)
			case platform.EventSteering:
				a.change(func() {
					now := time.Now()
					if !a.attached {
						return
					}
					if now.Sub(a.lastTamperAt) > alertSpacing {
						a.lastTamperAt = now
						a.mem.AddTamper(now, deviceproto.TamperDNSSettingsChanged)
						a.save()
					}
					a.repair(now)
				})
				signal(a.probeWake)
			case platform.EventPolicy:
				a.policyChanged()
			}
		}
	}
}

// moved handles another network, a wake and a jump of the clock.
func (a *Agent) moved(ctx context.Context, wake bool) {
	n, err := a.os.Network(ctx)
	if err != nil {
		a.change(func() {
			if a.readAgain.IsZero() {
				a.log.Warn("the network cannot be read; it is tried again", "error", err)
			}
			a.readAgain = time.Now().Add(networkRetry)
		})
		if wake {
			a.health.Moved()
		}
		return
	}
	same := false
	a.change(func() {
		a.readAgain = time.Time{}
		if same = reflect.DeepEqual(n, a.network) && !wake; same {
			return
		}
		a.network, a.nat64 = n, netip.Prefix{}
		a.epoch++
		a.raced, a.trying, a.holdUntil = false, time.Time{}, time.Now().Add(stub.HoldMax)
		a.attempts, a.trusted = nil, ""
		a.portal, a.portalUntil = false, time.Time{}
		a.trustAt = time.Time{}
		if a.revoked() || wake {
			a.wantConfig(time.Now())
		}
	})
	if same {
		signal(a.probeWake)
		return
	}
	a.log.Info("the network has changed", "links", len(n.Links), "wake", wake)
	a.stub.FlushNetwork()
	a.health.Moved()
	for _, w := range []chan struct{}{a.steerWake, a.probeWake, a.trustWake, a.enrollWake} {
		signal(w)
	}
}

// tickLoop evaluates again when a pause, a window or a held-back change ends, writes the
// heartbeat and compares the two clocks of the machine.
func (a *Agent) tickLoop(ctx context.Context) {
	last := time.Now()
	for {
		a.mu.Lock()
		next := a.deadline
		a.mu.Unlock()
		if beat := last.Add(tickMax); beat.Before(next) {
			next = beat
		}
		t := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-a.retick:
			t.Stop()
			continue
		case <-t.C:
		}
		now := time.Now()
		drift := now.Round(0).Sub(last.Round(0)) - now.Sub(last)
		last = now
		again := false
		a.change(func() {
			again = !a.readAgain.IsZero() && over(now, a.readAgain)
			if drift < -clockTolerance {
				a.mem.AddTamper(now, deviceproto.TamperClockSetBack)
				a.mem.ClockSetBack(now)
				if left := a.mem.PausedUntil.Sub(now); left > 0 {
					a.mem.PausedUntil = now.Add(left) // the same end, in the new time
				}
				a.save()
			}
			if now.Sub(a.mem.Heartbeat) >= heartbeatEvery {
				a.save()
			}
			if a.steerHold != (time.Time{}) && over(now, a.steerHold) {
				a.steerHold, a.crashLoop, a.mem.SteerHold = time.Time{}, false, time.Time{}
				signal(a.steerWake)
			}
		})
		switch {
		case drift > settle:
			// The machine slept and nobody said so.
			a.moved(ctx, true)
		case again:
			a.moved(ctx, false)
		}
	}
}

// readManaged reads the managed policy; nothing of it is used when it is not valid.
func (a *Agent) readManaged() (store.Managed, store.Problem) {
	if a.opts.Managed == nil {
		return store.Managed{}, store.NoProblem
	}
	m, problem, err := a.opts.Managed()
	if err != nil {
		a.log.Error("the managed policy is not used", "problem", string(problem), "error", err)
	}
	if a.opts.Level != nil {
		a.opts.Level.Set(m.Level())
	}
	return m, problem
}

func (a *Agent) policyChanged() {
	m, problem := a.readManaged()
	a.change(func() { a.managed, a.problem = m, problem })
	signal(a.enrollWake)
}

// pauseLimit is the longest pause that is allowed, the stricter of the group and the
// managed policy.
func (a *Agent) pauseLimit() time.Duration {
	if a.cfg == nil {
		return 0
	}
	return time.Duration(a.managed.PauseLimit(a.cfg.Policy.MaxPauseSeconds)) * time.Second
}
