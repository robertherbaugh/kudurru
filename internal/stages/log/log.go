// Package log is the final pipeline step, implemented as a pipeline.Observer
// because it must see the final response: it builds the query event,
// enqueues it without blocking, and updates the Prometheus instruments
// (dev-docs/design-record.md §7.1 step 13).
package log

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/miekg/dns"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/robertherbaugh/kudurru/internal/metrics"
	"github.com/robertherbaugh/kudurru/internal/nodehealth"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/policy"
	"github.com/robertherbaugh/kudurru/internal/querylog"
)

// RcodeNone is the rcode label of kudurru_dns_responses_total for queries
// that were dropped without a response (rate-limit drops, control-stage
// drops; the transports send nothing).
const RcodeNone = "none"

// Observer implements pipeline.Observer.
type Observer struct {
	Node      string
	Collector querylog.Collector
	Metrics   *metrics.DNS
	// Capture returns the logging owner from the original DNS serving lease.
	// A missing/invalid capture never falls back to current operational state.
	Capture func(*pipeline.Request) (querylog.Collector, error)
	// Decide resolves the policy decision of a request the ingress stage
	// answered before the identify stage ran (identify.Stage.Decide). Nil, or
	// a nil decision, logs the query.
	Decide func(*pipeline.Request) *policy.Decision
}

// excluded reports whether the client's policy keeps req out of the query
// log. It resolves a missing decision only for a collector that is enabled:
// nothing else would log the event.
func (o *Observer) excluded(req *pipeline.Request, collector querylog.Collector) bool {
	d := policy.FromRequest(req)
	if d == nil && o.Decide != nil {
		if c, ok := collector.(interface{ Enabled() bool }); ok && !c.Enabled() {
			return false
		}
		d = o.Decide(req)
	}
	return d.QueryLogOff()
}

// Observe implements pipeline.Observer.
func (o *Observer) Observe(req *pipeline.Request, resp *pipeline.Response, err error, latency time.Duration) {
	q := req.Question()
	proto := req.Client.Proto.String()

	status := pipeline.StatusUnknown
	rcode := dns.RcodeServerFailure
	answers := 0
	var upstream, list, rule string
	if resp != nil {
		status = resp.Status
		upstream, list, rule = resp.Upstream, resp.List, resp.Rule
		if resp.Msg != nil {
			rcode = resp.Msg.Rcode
			answers = len(resp.Msg.Answer)
		}
	} else if err != nil {
		status = pipeline.StatusDropped
	}
	// What the transport sends: nothing for a drop (dnsserver.IsDrop and
	// pipeline.ErrDrop), so the rcode label is "none", not SERVFAIL.
	rcodeLabel := metrics.RcodeLabel(rcode)
	if errors.Is(err, pipeline.ErrDrop) || (err == nil && resp != nil && resp.Msg == nil &&
		(resp.Status == pipeline.StatusDropped || resp.Status == pipeline.StatusBlockedRateLimit)) {
		rcodeLabel = RcodeNone
	}

	if o.Metrics != nil {
		o.Metrics.Requests.WithLabelValues(proto, metrics.QTypeLabel(q.Qtype)).Inc()
		o.Metrics.Responses.WithLabelValues(proto, rcodeLabel, status.String()).Inc()
		duration := o.Metrics.Duration.WithLabelValues(proto, string(status.Class()))
		// A kept trace links the latency bucket to the trace (an
		// OpenMetrics exemplar on /metrics, D382).
		if exemplar, ok := duration.(prometheus.ExemplarObserver); ok && req.Trace.Kept() {
			exemplar.ObserveWithExemplar(latency.Seconds(), prometheus.Labels{"trace_id": req.Trace.ID().String()})
		} else {
			duration.Observe(latency.Seconds())
		}
	}

	// A query with a device credential that was refused is counted above and
	// not logged: an open port would fill the log with strangers
	// (dev-docs/device-agent.md 9.2).
	device := req.Client.Device
	if device != nil && !device.Verified() {
		return
	}
	// Synthetic requests (the API's built-in dig) are not client traffic.
	collector := o.Collector
	if o.Capture != nil {
		var captureErr error
		collector, captureErr = o.Capture(req)
		if captureErr != nil {
			return
		}
	} else if req.Serving != nil {
		return
	}
	// The health name is probed every second by dnsdist and keepalived and
	// is never logged.
	if collector == nil || req.Client.Synthetic || nodehealth.IsName(q.Name) {
		return
	}
	ev := &querylog.Event{
		Time:    req.Received,
		Latency: latency,
		Node:    o.Node,
		Proto:   req.Client.Proto,
		Client:  req.Client.Addr.Addr(),
		// For the dedup index of a dnstap listener; never stored.
		ClientPort: req.Client.Addr.Port(),
		Name:       strings.ToLower(q.Name),
		QType:      q.Qtype,
		QClass:     q.Qclass,
		Status:     status,
		Rcode:      rcode,
		Upstream:   upstream,
		List:       list,
		Rule:       rule,
		Answers:    answers,
	}
	ev.ClientName = req.Client.ClientID
	// A device is logged by its name. Without devices.recordAddress nothing of
	// the event says where it was: neither its address nor a client subnet it
	// sent, in the raw messages included.
	address := device.AddressRecorded()
	if device != nil {
		ev.ClientName = device.Identity.LogName
		if !address {
			ev.Client, ev.ClientPort = netip.IPv4Unspecified(), 0
		}
	}
	if len(req.Client.GroupIDs) > 0 {
		ev.ClientGroup = req.Client.GroupIDs[0]
	}
	if d := policy.FromRequest(req); d != nil {
		ev.Policy = d.Policy
	}
	ev.Zone = zoneName(req.Zone)
	// Only a kept trace is exported, so only its id links anywhere.
	if req.Trace.Kept() {
		ev.TraceID = req.Trace.ID()
	}
	ev.Flags.Traceparent = req.Traceparent
	if req.Msg != nil {
		ev.Flags.RD = req.Msg.RecursionDesired
		ev.Flags.CD = req.Msg.CheckingDisabled
		if opt := req.Msg.IsEdns0(); opt != nil {
			ev.Flags.DO = opt.Do()
			for _, o := range opt.Option {
				if sn, ok := o.(*dns.EDNS0_SUBNET); ok && address {
					if a, ok := netip.AddrFromSlice(sn.Address); ok {
						if p, err := a.Unmap().Prefix(int(sn.SourceNetmask)); err == nil {
							ev.ECS = p
							ev.Flags.ECS = true
						}
					}
				}
			}
		}
	}
	ev.ReplyType = querylog.ReplyNone
	if resp != nil {
		ev.DNSSEC = querylog.DNSSECState(resp.DNSSEC) // same values
	}
	if resp != nil && resp.Msg != nil {
		// The wire AD bit is neither necessary (DO=0 clients) nor
		// sufficient (untrusted upstreams) evidence of local validation.
		if !resp.Modified && (resp.Origin == pipeline.OriginForwarded || resp.Origin == pipeline.OriginFailure) {
			switch resp.Security.State {
			case pipeline.ValidationSecure:
				ev.DNSSEC = querylog.DNSSECSecure
			case pipeline.ValidationInsecure:
				ev.DNSSEC = querylog.DNSSECInsecure
			case pipeline.ValidationBogus:
				ev.DNSSEC = querylog.DNSSECBogus
			case pipeline.ValidationIndeterminate:
				ev.DNSSEC = querylog.DNSSECIndeterminate
			}
		}
		ev.Flags.TC = resp.Msg.Truncated
		ev.Flags.AD = resp.Msg.AuthenticatedData
		ev.ReplyType = replyType(q.Qtype, resp.Msg)
		ev.Answer = answerSummary(resp.Msg.Answer)
		if opt := resp.Msg.IsEdns0(); opt != nil {
			for _, o := range opt.Option {
				if e, ok := o.(*dns.EDNS0_EDE); ok {
					ev.EDE, ev.HasEDE = e.InfoCode, true
					break
				}
			}
		}
	}
	ev.Flags.Cached = status == pipeline.StatusCached || status == pipeline.StatusCachedStale
	ev.Flags.Stale = status == pipeline.StatusCachedStale
	ev.Flags.Prefetch = status == pipeline.StatusPrefetchRefresh
	// An excluded event is still enqueued: see querylog.Event.Excluded.
	ev.Excluded = o.excluded(req, collector)
	if retainer, ok := collector.(querylog.WireRetainer); ok && !ev.Excluded && retainer.RetainsWire() {
		ev.Wire = captureWire(req, resp, address)
	}
	collector.Enqueue(ev)
}

// captureWire packs the query and the response for a raw sink (D372). It
// runs only while the route feeds one, so the default path packs nothing.
// The response is the one the pipeline produced; the transport may still
// truncate or pad what it sends. Without address the port and the client
// subnet options are left out.
func captureWire(req *pipeline.Request, resp *pipeline.Response, address bool) *querylog.Wire {
	w := &querylog.Wire{}
	pack := func(m *dns.Msg) []byte { return packWire(withoutSubnet(m)) }
	if address {
		w.ClientPort, pack = req.Client.Addr.Port(), packWire
	}
	if req.Msg != nil {
		w.Query = pack(req.Msg)
	}
	if resp != nil && resp.Msg != nil {
		w.Response = pack(resp.Msg)
	}
	return w
}

// withoutSubnet returns m, or a copy of it without its client subnet options.
func withoutSubnet(m *dns.Msg) *dns.Msg {
	subnet := func(o dns.EDNS0) bool { return o.Option() == dns.EDNS0SUBNET }
	if opt := m.IsEdns0(); opt == nil || !slices.ContainsFunc(opt.Option, subnet) {
		return m
	}
	m = m.Copy()
	opt := m.IsEdns0()
	opt.Option = slices.DeleteFunc(opt.Option, subnet)
	return m
}

// packWire packs m without changing it. Packing an extended rcode writes
// it into the OPT record, so such a message is copied first; a message that
// does not pack is left out.
func packWire(m *dns.Msg) []byte {
	if m.Rcode > 0xF {
		m = m.Copy()
	}
	b, err := m.Pack()
	if err != nil {
		return nil
	}
	return b
}

// zoneName returns the name of the zone the authoritative stage matched
// (Request.Zone is an opaque handle; a *zone.Zone has Name()).
func zoneName(z any) (name string) {
	n, ok := z.(interface{ Name() string })
	if !ok {
		return ""
	}
	defer func() {
		if recover() != nil { // typed nil handle
			name = ""
		}
	}()
	return strings.TrimSuffix(n.Name(), ".")
}

// ReplyType classifies a response for the query log as the observer does;
// the dnstap listener uses it for the answers it ingests (D372).
func ReplyType(qtype uint16, m *dns.Msg) querylog.ReplyType { return replyType(qtype, m) }

// AnswerSummary renders the first answer records as the observer does.
func AnswerSummary(answer []dns.RR) string { return answerSummary(answer) }

// replyType classifies the response for the query log.
func replyType(qtype uint16, m *dns.Msg) querylog.ReplyType {
	switch m.Rcode {
	case dns.RcodeSuccess:
	case dns.RcodeNameError:
		return querylog.ReplyNXDomain
	case dns.RcodeServerFailure:
		return querylog.ReplyServfail
	case dns.RcodeRefused:
		return querylog.ReplyRefused
	case dns.RcodeNotImplemented:
		return querylog.ReplyNotImp
	default:
		return querylog.ReplyOther
	}
	if len(m.Answer) == 0 {
		return querylog.ReplyNoData
	}
	sawCNAME := false
	for _, rr := range m.Answer {
		switch rr.(type) {
		case *dns.A, *dns.AAAA:
			return querylog.ReplyIP
		case *dns.CNAME, *dns.DNAME:
			sawCNAME = true
		}
	}
	switch {
	case qtype == dns.TypePTR || qtype == dns.TypeNS:
		return querylog.ReplyDomain
	case sawCNAME && (qtype == dns.TypeA || qtype == dns.TypeAAAA || qtype == dns.TypeCNAME):
		return querylog.ReplyCNAME
	}
	return querylog.ReplyBlob
}

// answerSummaryRRs and answerSummaryBytes bound the stored answer summary.
const (
	answerSummaryRRs   = 3
	answerSummaryBytes = 256
)

// answerSummary renders the first answer records compactly: addresses as
// is, other types as "TYPE rdata". The writer stores it only under privacy
// full (D59).
func answerSummary(answer []dns.RR) string {
	if len(answer) == 0 {
		return ""
	}
	var b strings.Builder
	for i, rr := range answer {
		if i == answerSummaryRRs {
			fmt.Fprintf(&b, " (+%d)", len(answer)-i)
			break
		}
		if i > 0 {
			b.WriteString(", ")
		}
		switch v := rr.(type) {
		case *dns.A:
			b.WriteString(v.A.String())
		case *dns.AAAA:
			b.WriteString(v.AAAA.String())
		default:
			h := rr.Header()
			b.WriteString(dns.TypeToString[h.Rrtype])
			b.WriteByte(' ')
			b.WriteString(strings.TrimPrefix(rr.String(), h.String()))
		}
		if b.Len() >= answerSummaryBytes {
			break
		}
	}
	s := b.String()
	if len(s) > answerSummaryBytes {
		s = s[:answerSummaryBytes]
	}
	return s
}
