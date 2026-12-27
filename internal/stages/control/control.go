// Package control is the global-rules stage (dev-docs/design-record.md §7.1
// step 4). It runs after identify and before any answer is produced, and
// decides one of three things per query:
//
//   - Allow: continue down the pipeline.
//   - DropSilently: malformed queries (QR set, qtype 0 or OPT, qclass 0, a
//     question name that is not a domain name) get no answer at all. The
//     stage returns pipeline.ErrDrop with a nil Response; the log observer
//     records StatusDropped.
//   - Refuse: clients outside Options.AllowedNetworks and queries for a
//     type in Options.BlockedQTypes are answered REFUSED with
//     StatusRefusedACL and, when the query carried EDNS, EDE 18
//     (Prohibited).
//
// A query that passes these rules and asks for a CHAOS identity name
// (version.bind, version.server, hostname.bind, id.server) is answered here, or
// refused with Options.RefuseIdentity (identity.go). The health names are not:
// the ingress stage answers them for every client, because an edge or a VIP
// probe outside AllowedNetworks would lose its backends otherwise.
//
// A query with the credential of a managed device is not judged by its
// network: Options.Devices admits or refuses it, with the RCODE and the text
// of dev-docs/device-agent.md 5.8. AllowedNetworks therefore names the
// networks that may ask without a device credential.
//
// The rules come from configuration today. Per-policy rules (v0.2) read
// the policy.Decision that identify attached to the request.
package control

import (
	"net/netip"
	"slices"
	"sync/atomic"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/internal/devicegate"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
)

// ednsUDPSize is the EDNS buffer size advertised in refusals (DNS flag
// day 2020).
const ednsUDPSize = 1232

// Options are the global rules.
type Options struct {
	// AllowedNetworks, when non-empty, limits who may query: other clients
	// are refused. Loopback clients are always allowed so the local
	// self-checks and tools keep working.
	AllowedNetworks []netip.Prefix
	// BlockedQTypes are refused for every client (for example ANY-like
	// meta types or HINFO).
	BlockedQTypes []uint16
	// KeepMalformed answers malformed queries normally instead of dropping
	// them (debugging only).
	KeepMalformed bool
	// RefuseIdentity refuses the CHAOS identity names for every client.
	RefuseIdentity bool
	// RefuseNonRecursive marks each request (pipeline.Request.RefuseNonRecursive),
	// so that the authoritative stage refuses a query with RD=0 that only another
	// server can answer.
	RefuseNonRecursive bool
	// Identity answers the CHAOS identity names; nil passes them on. Like Devices
	// it belongs to the Stage, not to a View.
	Identity *Identity
	// Devices decides about queries that came with a device credential
	// (pipeline.Client.Device), after the check for malformed queries and in place
	// of AllowedNetworks (dev-docs/device-agent.md 6.3). nil refuses every such
	// query with deviceproto.RefusalUnavailable: a credential that nobody checks
	// never makes an anonymous query.
	//
	// Devices and DeviceExempt belong to the Stage, not to a View: New keeps them
	// for all views that follow by Replace or Capture, and a View on its own refuses
	// the queries of devices.
	Devices *devicegate.Gate
	// DeviceExempt reports whether the client group of a verified device has no rate
	// limit (identify.Stage.RateLimitExempt); nil exempts none.
	DeviceExempt func(*pipeline.Request) (bool, error)
}

// Action is the stage's verdict.
type Action uint8

// Actions.
const (
	Allow Action = iota
	DropSilently
	Refuse
)

func (a Action) String() string {
	switch a {
	case Allow:
		return "allow"
	case DropSilently:
		return "drop"
	case Refuse:
		return "refuse"
	}
	return "unknown"
}

// Stage implements pipeline.Stage.
type Stage struct {
	live atomic.Pointer[View]
	// Capture reads only the request's original complete serving component.
	Capture func(*pipeline.Request) (*View, error)

	identity     *Identity
	devices      *devicegate.Gate
	deviceExempt func(*pipeline.Request) (bool, error)
}

// New returns the stage. Prefixes are masked; invalid ones are ignored.
func New(opts Options) *Stage {
	s := &Stage{identity: opts.Identity, devices: opts.Devices, deviceExempt: opts.DeviceExempt}
	s.live.Store(viewOf(opts))
	return s
}

// Name implements pipeline.Stage.
func (s *Stage) Name() string { return "control" }

// Decide applies the rules to req. The code and the text of a refusal are not part
// of the result.
func (s *Stage) Decide(req *pipeline.Request) Action {
	v, err := s.pin(req)
	if err != nil {
		return DropSilently
	}
	action, _, err := s.decide(v, req)
	if err != nil {
		return DropSilently
	}
	return action
}

// decide applies the rules of v, and for a query with a credential the gate, which v
// does not have. refusal is set when the gate refused the query.
func (s *Stage) decide(v *View, req *pipeline.Request) (action Action, refusal deviceproto.Refusal, err error) {
	if req.Client.Device == nil {
		return v.Decide(req), "", nil
	}
	if req.Msg == nil || !v.opts.KeepMalformed && malformed(req.Msg) {
		return DropSilently, "", nil
	}
	if s.devices == nil {
		return Refuse, deviceproto.RefusalUnavailable, nil
	}
	exempt := false
	if s.deviceExempt != nil && req.Client.Device.Verified() {
		if exempt, err = s.deviceExempt(req); err != nil {
			return DropSilently, "", err
		}
	}
	switch verdict := s.devices.Check(req, exempt); verdict.Action {
	case devicegate.Allow:
		if v.blockedType(req.Msg) {
			return Refuse, "", nil
		}
		return Allow, "", nil
	case devicegate.Drop:
		return DropSilently, "", nil
	default:
		return Refuse, verdict.Refusal, nil
	}
}

// Decide applies this immutable view's rules to a request.
func (v *View) Decide(req *pipeline.Request) Action {
	m := req.Msg
	if m == nil {
		return DropSilently
	}
	if !v.opts.KeepMalformed && malformed(m) {
		return DropSilently
	}
	if req.Client.Device != nil {
		return Refuse // the Stage asks its gate instead
	}
	if len(v.opts.AllowedNetworks) > 0 && !v.allowed(req.Client.Addr.Addr()) {
		return Refuse
	}
	if v.blockedType(m) {
		return Refuse
	}
	return Allow
}

func (v *View) blockedType(m *dns.Msg) bool {
	return len(v.opts.BlockedQTypes) > 0 && len(m.Question) > 0 && slices.Contains(v.opts.BlockedQTypes, m.Question[0].Qtype)
}

func (v *View) allowed(a netip.Addr) bool {
	if !a.IsValid() {
		return false
	}
	a = a.Unmap()
	if a.IsLoopback() {
		return true
	}
	for _, p := range v.opts.AllowedNetworks {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// malformed reports queries that deserve no answer. Opcode, question
// count and EDNS version are already checked by ingress.
func malformed(m *dns.Msg) bool {
	if m.Response {
		return true
	}
	if len(m.Question) != 1 {
		return true
	}
	q := m.Question[0]
	if q.Qtype == 0 || q.Qtype == dns.TypeOPT || q.Qclass == 0 {
		return true
	}
	_, ok := dns.IsDomainName(q.Name)
	return !ok || !dns.IsFqdn(q.Name)
}

// Serve implements pipeline.Stage.
func (s *Stage) Serve(req *pipeline.Request, next pipeline.Next) (*pipeline.Response, error) {
	v, err := s.pin(req)
	if err != nil {
		return nil, err
	}
	action, refusal, err := s.decide(v, req)
	if err != nil {
		return nil, err
	}
	switch action {
	case DropSilently:
		return nil, pipeline.ErrDrop
	case Refuse:
		return refuse(req, refusal), nil
	}
	if r := s.identify(v, req); r != nil {
		return r, nil
	}
	req.RefuseNonRecursive = v.opts.RefuseNonRecursive
	return next(req)
}

// refuse answers a query that a rule refuses, or with refusal the device gate.
func refuse(req *pipeline.Request, refusal deviceproto.Refusal) *pipeline.Response {
	rcode, ede := dns.RcodeRefused, &dns.EDNS0_EDE{InfoCode: dns.ExtendedErrorCodeProhibited}
	if refusal != "" {
		rcode, ede.InfoCode = refusal.Answer()
		ede.ExtraText = string(refusal)
	}
	r := pipeline.Reply(req, rcode, pipeline.StatusRefusedACL)
	if opt := req.Msg.IsEdns0(); opt != nil {
		r.Msg.SetEdns0(ednsUDPSize, opt.Do())
		ro := r.Msg.IsEdns0()
		ro.Option = append(ro.Option, ede)
	}
	return r
}
