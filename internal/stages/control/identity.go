package control

import (
	"strings"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/internal/pipeline"
)

// Identity is what the CHAOS names tell about this node.
type Identity struct {
	NodeID string
	// Hostname answers hostname.bind and id.server; empty answers NodeID.
	Hostname string
	Version  string
}

// text returns the answer for a CHAOS name of RFC 4892 or its BIND form.
func (i *Identity) text(name string) (string, bool) {
	switch strings.ToLower(name) {
	case "id.server.", "hostname.bind.":
		if i.Hostname != "" {
			return i.Hostname, true
		}
		return i.NodeID, true
	case "version.server.", "version.bind.":
		return "kudurru " + i.Version, true
	}
	return "", false
}

// identify answers a query for an identity name that the rules of v allow. nil
// passes the query on: it asks for something else. With RefuseIdentity every
// type of these names is refused, so that none reaches an upstream.
func (s *Stage) identify(v *View, req *pipeline.Request) *pipeline.Response {
	if s.identity == nil || req.Msg.Opcode != dns.OpcodeQuery {
		return nil
	}
	q := req.Question()
	if q.Qclass != dns.ClassCHAOS {
		return nil
	}
	text, ok := s.identity.text(q.Name)
	switch {
	case !ok:
		return nil
	case v.opts.RefuseIdentity:
		return refuse(req, "")
	case q.Qtype != dns.TypeTXT:
		return nil
	}
	r := pipeline.Reply(req, dns.RcodeSuccess, pipeline.StatusSpecialDomain)
	r.Msg.Authoritative = true
	r.Msg.Answer = []dns.RR{&dns.TXT{
		Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeTXT, Class: q.Qclass, Ttl: 0},
		Txt: []string{text},
	}}
	return r
}
