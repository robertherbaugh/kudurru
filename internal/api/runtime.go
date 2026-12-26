package api

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"reflect"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/internal/audit"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	blockingstage "github.com/robertherbaugh/kudurru/internal/stages/blocking"
)

// BlockingState is GET|POST /dns/blocking.
type BlockingState struct {
	// Blocking is true while blocking is on.
	Blocking bool `json:"blocking"`
	// Timer is the number of seconds until blocking comes back; absent
	// while enabled or disabled indefinitely.
	Timer *float64 `json:"timer,omitempty"`
	// Until is when blocking comes back; absent while enabled or disabled
	// indefinitely.
	Until *time.Time `json:"until,omitempty"`
	// Configured is blocking.enabled from the settings; when false the
	// toggle has no effect.
	Configured bool `json:"configured"`
	// Scope is "node" while the toggle is not replicated (the Publisher
	// seam), "cluster" once it is.
	Scope string `json:"scope" enum:"node,cluster"`
	Node  string `json:"node"`
	Took
}

type blockingOutput struct {
	Body *BlockingState
}

type setBlockingInput struct {
	Body struct {
		Blocking bool `json:"blocking"`
		// Timer disables blocking for this many seconds (with blocking
		// false); 0 or absent disables it until enabled again.
		Timer *float64 `json:"timer,omitempty" minimum:"0"`
		// Until disables blocking until this instant (RFC 3339).
		Until *time.Time `json:"until,omitempty"`
	}
}

type flushInput struct {
	Body *struct {
		// Name flushes only this exact name; absent flushes the whole cache.
		// Complete serving includes every scope, type, class, flag and subnet.
		Name string `json:"name,omitempty"`
	}
	Name string `query:"name" doc:"Same as the body field."`
}

// FlushResult is the outcome of POST /cache/flush.
type FlushResult struct {
	Flushed int    `json:"flushed"`
	Name    string `json:"name,omitempty"`
	Node    string `json:"node"`
	Took
}

type flushOutput struct {
	Body *FlushResult
}

// DNSQueryRequest is the body of POST /dns/query (the built-in dig).
type DNSQueryRequest struct {
	Name string `json:"name" minLength:"1" maxLength:"255"`
	// Type is the query type mnemonic (default A).
	Type string `json:"type,omitempty"`
	// Client is the source address the pipeline sees (policies, client
	// groups); default 127.0.0.1.
	Client string `json:"client,omitempty"`
	// Proto is the transport the pipeline sees (default udp).
	Proto string `json:"proto,omitempty" enum:"udp,tcp,dot,doh,doq,doh3"`
	// DNSSEC sets the DO bit.
	DNSSEC bool `json:"dnssec,omitempty"`
	// Device asks as this managed device: with its policy and its private zones,
	// without its credential and without a line in the query log. It needs
	// devices.read as well.
	Device string `json:"device,omitempty" pattern:"^[a-z2-7]{12}$" doc:"ID of a managed device to ask as; needs devices.read."`
}

// DNSQueryResult is the answer of POST /dns/query.
type DNSQueryResult struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Client      string `json:"client"`
	Rcode       string `json:"rcode"`
	Status      string `json:"status"`
	StatusClass string `json:"status_class"`
	Upstream    string `json:"upstream,omitempty"`
	List        string `json:"list,omitempty"`
	Rule        string `json:"rule,omitempty"`
	// Exclusions are matching disabled rules from the original query's selected
	// lists. They do not assert that the final answer or whole list is allowed.
	Exclusions          []DNSRuleExclusion `json:"exclusions,omitempty"`
	ExclusionsTruncated bool               `json:"exclusionsTruncated,omitempty" doc:"Question exclusion evidence exceeded a compile or query diagnostic bound."`
	Answer              []string           `json:"answer" nullable:"false"`
	Authority           []string           `json:"authority" nullable:"false"`
	Additional          []string           `json:"additional" nullable:"false"`
	Flags               DNSFlags           `json:"flags"`
	// LatencyMS is the pipeline latency.
	LatencyMS float64 `json:"latency_ms"`
	Error     string  `json:"error,omitempty"`
	Node      string  `json:"node"`
	Took
}

// DNSRuleExclusion is one disabled rule from the captured filtering selection.
type DNSRuleExclusion struct {
	List   string `json:"list"`
	Source int    `json:"source" doc:"Zero-based compiled source index, excluding RPZ sources; never a source URL."`
	Rule   string `json:"rule"`
	Effect string `json:"effect" enum:"block,allow,exception,rewrite"`
}

// DNSFlags are the header flags of the answer.
type DNSFlags struct {
	AA bool `json:"aa"`
	TC bool `json:"tc"`
	RD bool `json:"rd"`
	RA bool `json:"ra"`
	AD bool `json:"ad"`
	CD bool `json:"cd"`
}

type dnsQueryInput struct {
	Body DNSQueryRequest
}

type dnsQueryOutput struct {
	Body *DNSQueryResult
}

func (s *Server) registerRuntime() {
	register(s, operation(http.MethodGet, "/cache/inspect", "inspectCache", "Inspect one raw default-route cache entry without resolving", "runtime"),
		perm{resource: "cache", verb: "read"}, s.inspectCache)
	register(s, operation(http.MethodGet, "/dns/blocking", "getBlocking", "Blocking state of this node", "runtime"),
		perm{resource: "blocking", verb: "read"}, s.getBlocking)
	toggle := operation(http.MethodPost, "/dns/blocking", "setBlocking", "Enable blocking, or disable it for a while", "runtime")
	toggle.Description = "An enrolled SQLite follower forwards one original bounded command to its enrolled primary. HTTP 202 confirms the primary commit with publication pending; GET this endpoint to observe local serving state. No automatic retry or redirect occurs. A lost reply does not prove rollback."
	receipt := s.api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[BlockingCommandReceipt](), true, "")
	toggle.Responses = map[string]*huma.Response{"202": {Description: "Primary committed; serving publication pending", Content: map[string]*huma.MediaType{"application/json": {Schema: receipt}}}}
	register(s, toggle,
		perm{resource: "blocking", verb: "toggle"}, s.setBlocking)
	register(s, operation(http.MethodPost, "/cache/flush", "flushCache", "Flush the response cache (or one name)", "runtime"),
		perm{resource: "cache", verb: "flush"}, s.flushCache)
	op := operation(http.MethodPost, "/dns/query", "dnsQuery", "Run one query through the pipeline in-process (built-in dig)", "runtime")
	if s.opts.DNSQueryOutput != nil {
		op.Middlewares = append(op.Middlewares, s.dnsQueryEmissionMW)
	}
	register(s, op,
		perm{resource: "stats", verb: "read"}, s.dnsQuery)
}

func (s *Server) blockingState() *BlockingState {
	out := &BlockingState{Blocking: true, Scope: "node", Node: s.opts.NodeName, Configured: s.config().Blocking.Enabled}
	if s.opts.Blocking == nil {
		out.Blocking = out.Configured
		return out
	}
	t := s.opts.Blocking.Toggle()
	out.Blocking = s.opts.Blocking.Enabled()
	if until := t.DisabledUntil(); !until.IsZero() && until.Before(blockingstage.Forever) {
		u := until.UTC()
		out.Until = &u
		secs := until.Sub(s.opts.Now()).Seconds()
		if secs < 0 {
			secs = 0
		}
		out.Timer = &secs
	}
	return out
}

func (s *Server) getBlocking(ctx context.Context, _ *struct{}) (*blockingOutput, error) {
	if s.opts.BlockingReads != nil {
		if ctx == nil || ctx.Err() != nil {
			return nil, errUnavailable("original blocking state unavailable")
		}
		now := s.opts.Now()
		if now.IsZero() {
			return nil, errUnavailable("original blocking observation time unavailable")
		}
		configured, enabled, until, err := s.opts.BlockingReads.BlockingState(ctx, now)
		if err != nil || ctx.Err() != nil || enabled && !configured {
			return nil, errUnavailable("original blocking state unavailable")
		}
		out := &BlockingState{Configured: configured, Blocking: enabled, Scope: s.blockingScope(), Node: s.opts.NodeName}
		if configured && !enabled && until.After(now) && until.Before(blockingstage.Forever) {
			u, seconds := until.UTC(), until.Sub(now).Seconds()
			out.Until, out.Timer = &u, &seconds
		}
		return &blockingOutput{Body: out}, nil
	}
	return &blockingOutput{Body: s.blockingState()}, nil
}

func (s *Server) setBlocking(ctx context.Context, in *setBlockingInput) (*blockingOutput, error) {
	if s.opts.BlockingCommand != nil || s.opts.CanonicalSettings != nil || s.opts.ObjectCommand != nil || s.opts.BlockingReads != nil {
		return s.setBlockingCommand(ctx, in)
	}
	if s.opts.Blocking == nil {
		return nil, errNotImplemented("the blocking toggle")
	}
	before := s.blockingState()
	t := s.opts.Blocking.Toggle()
	var err error
	switch {
	case in.Body.Blocking:
		err = t.Enable()
	case in.Body.Until != nil:
		d := in.Body.Until.Sub(s.opts.Now())
		if d <= 0 {
			return nil, errInvalid("until: %s is in the past", in.Body.Until.Format(time.RFC3339))
		}
		_, err = t.Disable(d)
	case in.Body.Timer != nil && *in.Body.Timer > 0:
		_, err = t.Disable(time.Duration(*in.Body.Timer * float64(time.Second)))
	default:
		_, err = t.Disable(0)
	}
	after := s.blockingState()
	s.recordAction(ctx, "blocking.toggle", audit.Resource{Kind: "blocking"}, err, before, after)
	if err != nil {
		// The local change applied; replication failed (the Publisher).
		s.log.Warn("blocking toggle not replicated", "err", err)
	}
	return &blockingOutput{Body: after}, nil
}

func (s *Server) flushCache(ctx context.Context, in *flushInput) (*flushOutput, error) {
	if s.opts.CacheFlushCommand != nil {
		name := in.Name
		if in.Body != nil && in.Body.Name != "" {
			name = in.Body.Name
		}
		if name != "" {
			if len(name) > 1024 || strings.TrimSpace(name) == "" {
				return nil, errInvalid("name: invalid domain name")
			}
			name = dns.CanonicalName(strings.TrimSpace(name))
			if _, ok := dns.IsDomainName(name); !ok {
				return nil, errInvalid("name: invalid domain name")
			}
		}
		removed, err := s.opts.CacheFlushCommand(ctx, name)
		if removed < 0 && err == nil {
			err = errUnavailable("invalid cache flush receipt")
		}
		s.recordAction(ctx, "cache.flush", audit.Resource{Kind: "cache", Name: name}, err, nil, map[string]any{"flushed": removed})
		if err != nil {
			return nil, storeError(err)
		}
		return &flushOutput{Body: &FlushResult{Flushed: removed, Name: name, Node: s.opts.NodeName}}, nil
	}
	if s.opts.CanonicalSettings != nil || s.opts.DNSQueryCapture != nil || s.opts.ObjectReads != nil || s.opts.ObjectCommand != nil {
		return nil, errUnavailable("current local cache command unavailable")
	}
	if s.opts.ResponseCache == nil {
		return nil, errNotImplemented("the response cache")
	}
	name := in.Name
	if in.Body != nil && in.Body.Name != "" {
		name = in.Body.Name
	}
	var flushed int
	if name == "" {
		before := s.opts.ResponseCache.Len()
		s.opts.ResponseCache.Flush()
		flushed = max(before-s.opts.ResponseCache.Len(), 0)
	} else {
		if _, ok := dns.IsDomainName(dns.Fqdn(strings.TrimSpace(name))); !ok {
			return nil, errInvalid("name: %q is not a domain name", name)
		}
		flushed = s.flushName(name)
	}
	s.recordAction(ctx, "cache.flush", audit.Resource{Kind: "cache", Name: name}, nil, nil, map[string]any{"flushed": flushed})
	return &flushOutput{Body: &FlushResult{Flushed: flushed, Name: name, Node: s.opts.NodeName}}, nil
}

var protoByName = map[string]pipeline.Proto{
	"": pipeline.ProtoUDP, "udp": pipeline.ProtoUDP, "tcp": pipeline.ProtoTCP, "dot": pipeline.ProtoDoT,
	"doh": pipeline.ProtoDoH, "doq": pipeline.ProtoDoQ, "doh3": pipeline.ProtoDoH3,
}

func (s *Server) dnsQuery(ctx context.Context, in *dnsQueryInput) (*dnsQueryOutput, error) {
	var handoff *dnsQueryHandoff
	if s.opts.DNSQueryOutput != nil {
		handoff, _ = ctx.Value(dnsQueryHandoffKey{}).(*dnsQueryHandoff)
		if handoff == nil {
			return nil, errUnavailable("the DNS output handoff is unavailable")
		}
	}
	complete := s.opts.DNSQueryOutput != nil || s.opts.DNSQueryCapture != nil || s.opts.ObjectReads != nil || s.opts.CanonicalSettings != nil
	if complete && (s.opts.DNSQueryCapture == nil || s.opts.Chain == nil) {
		return nil, errUnavailable("the original DNS serving generation is unavailable")
	}
	if s.opts.Chain == nil {
		return nil, errNotImplemented("the DNS pipeline")
	}
	req := in.Body
	if req.Device != "" {
		if err := s.require(ctx, "devices", "read", clusterScope, ""); err != nil {
			return nil, err
		}
		if s.opts.DeviceIdentity == nil {
			return nil, errNotImplemented("a query as a managed device")
		}
	}
	qtype := uint16(dns.TypeA)
	if req.Type != "" {
		t, ok := dns.StringToType[strings.ToUpper(strings.TrimSpace(req.Type))]
		if !ok {
			return nil, errInvalid("type: unknown query type %q", req.Type)
		}
		qtype = t
	}
	name := dns.Fqdn(strings.TrimSpace(req.Name))
	if _, ok := dns.IsDomainName(name); !ok {
		return nil, errInvalid("name: %q is not a domain name", req.Name)
	}
	client := netip.MustParseAddr("127.0.0.1")
	if req.Client != "" {
		a, err := netip.ParseAddr(req.Client)
		if err != nil {
			return nil, errInvalid("client: %q is not an IP address", req.Client)
		}
		client = a.Unmap()
	}
	proto, ok := protoByName[req.Proto]
	if !ok {
		return nil, errInvalid("proto: unknown transport %q", req.Proto)
	}
	m := new(dns.Msg)
	m.SetQuestion(name, qtype)
	m.RecursionDesired = true
	m.SetEdns0(1232, req.DNSSEC)
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	if handoff != nil {
		handoff.ctx, handoff.cancel = qctx, cancel
	} else {
		defer cancel()
	}
	start := time.Now()
	deadline, _ := qctx.Deadline()
	preq := &pipeline.Request{
		Ctx: qctx, Msg: m, Received: start, Deadline: deadline,
		CollectExclusions: s.allowed(ctx, "blocklists", "read", clusterScope),
		// Synthetic: the caller chooses the client address, so the log
		// stage must not record this as that client's traffic.
		Client: pipeline.Client{Addr: netip.AddrPortFrom(client, 0), Proto: proto, ClientID: "api-dig", Synthetic: true},
	}
	if s.opts.DNSQueryCapture != nil {
		lease, err := s.opts.DNSQueryCapture(preq)
		if lease != nil {
			if handoff != nil {
				handoff.lease = lease
			} else {
				defer lease.Release() // response cleanup below must finish first
			}
		}
		if err != nil || lease == nil {
			return nil, errUnavailable("the original DNS serving generation is unavailable")
		}
		preq.Serving = lease
	}
	if req.Device != "" {
		identity, ok := s.opts.DeviceIdentity(preq, req.Device)
		if !ok {
			return nil, newError(http.StatusNotFound, KeyNotFound, "no device with this ID may query now",
				"look at it on the Devices page: it may wait for approval, be disabled or revoked, or managed devices are off")
		}
		// Checked and charged: nobody presented a credential, and an administrator's
		// question does not use up the rate limit of the device.
		preq.Client.Device = &pipeline.Device{Checked: true, Charged: true, Identity: identity}
	}
	if handoff != nil {
		emission, err := s.opts.DNSQueryOutput(preq)
		if err != nil || emission == nil {
			return nil, errUnavailable("the original DNS output generation is unavailable")
		}
		handoff.emission = emission
	}
	resp, err := s.opts.Chain.Serve(preq)
	if handoff != nil {
		handoff.response = resp
	} else {
		defer func() { resp.Close() }() // nil-safe, including error and unused stream responses
	}
	out := &DNSQueryResult{
		Name: name, Type: dns.TypeToString[qtype], Client: client.String(), Node: s.opts.NodeName,
		Answer: []string{}, Authority: []string{}, Additional: []string{},
		LatencyMS: float64(time.Since(start).Microseconds()) / 1000,
	}
	if preq.CollectExclusions {
		for _, match := range preq.Exclusions {
			out.Exclusions = append(out.Exclusions, DNSRuleExclusion{List: match.List, Source: match.Source, Rule: match.Rule, Effect: match.Effect})
		}
		out.ExclusionsTruncated = preq.ExclusionsTruncated
	}
	if err != nil {
		out.Rcode = dns.RcodeToString[dns.RcodeServerFailure]
		out.Status = pipeline.StatusServfailUpstream.String()
		out.StatusClass = string(pipeline.StatusServfailUpstream.Class())
		out.Error = err.Error()
		if errors.Is(err, pipeline.ErrDrop) {
			out.Status, out.Rcode = pipeline.StatusDropped.String(), "none"
			out.StatusClass = string(pipeline.StatusDropped.Class())
			if resp != nil {
				out.Status, out.StatusClass = resp.Status.String(), string(resp.Status.Class())
				out.Upstream, out.List, out.Rule = resp.Upstream, resp.List, resp.Rule
			}
		}
		return &dnsQueryOutput{Body: out}, nil
	}
	if resp == nil || resp.Msg == nil {
		out.Error = "the pipeline returned no answer"
		return &dnsQueryOutput{Body: out}, nil
	}
	out.Status, out.StatusClass = resp.Status.String(), string(resp.Status.Class())
	out.Upstream, out.List, out.Rule = resp.Upstream, resp.List, resp.Rule
	r := resp.Msg
	out.Rcode = dns.RcodeToString[r.Rcode]
	out.Flags = DNSFlags{AA: r.Authoritative, TC: r.Truncated, RD: r.RecursionDesired, RA: r.RecursionAvailable, AD: r.AuthenticatedData, CD: r.CheckingDisabled}
	for _, rr := range r.Answer {
		out.Answer = append(out.Answer, rr.String())
	}
	for _, rr := range r.Ns {
		out.Authority = append(out.Authority, rr.String())
	}
	for _, rr := range r.Extra {
		if rr.Header().Rrtype == dns.TypeOPT {
			continue
		}
		out.Additional = append(out.Additional, rr.String())
	}
	return &dnsQueryOutput{Body: out}, nil
}
