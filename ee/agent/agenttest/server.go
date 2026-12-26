// Package agenttest is a small kudurru server for tests of the agent: DNS over HTTPS for
// devices and the agent API of dev-docs/device-agent.md 5, with the real types, on any
// listener. It has no policy engine and no store; what it knows is in memory, and a test
// can look at all of it and make it misbehave (SetIntercept).
//
// It imports nothing of package testing, so that a system test can also build a program
// of it.
package agenttest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// Mode is the listener key devices.
type Mode uint8

// The modes.
const (
	Only  Mode = iota // devices only: nothing presented is 403
	Allow             // nothing presented is an anonymous client
	Off               // the credential is not looked at
)

// Server is the server. The zero value is not usable; call New.
type Server struct {
	mu        sync.Mutex
	instance  string
	node      string
	keys      *keys
	mode      Mode
	draining  bool
	readOnly  bool
	browser   bool
	min, max  int
	endpoints []deviceproto.Endpoint
	policy    deviceproto.Policy
	logging   deviceproto.Logging
	refresh   int
	status    int
	devices   map[string]*Device
	tokens    map[string]*token
	records   map[string][]dns.RR
	asked     []string
	seen      []Seen
	intercept func(w http.ResponseWriter, r *http.Request, next http.Handler)
}

// Seen is one request to the agent API or for DNS.
type Seen struct {
	Method, Path  string
	Authorization string
	Status        int
}

// Device is one enrolled machine.
type Device struct {
	ID, Name, DisplayName string
	State                 string // active, pending or disabled
	Facts                 deviceproto.DeviceFacts
	Rotate                bool // the next config asks for a new credential
	Statuses              []deviceproto.Status
	Code                  string // of a browser enrollment, as shown

	credentials []credential
	token       string
}

type credential struct {
	id      string
	sum     [32]byte
	expires time.Time
}

// TokenOptions are the settings of an enrollment token.
type TokenOptions struct {
	MaxUses  int // 0: one use
	Expired  bool
	Approval bool
	Device   string // enrolls exactly this device again
}

type token struct {
	TokenOptions
	sum  [32]byte
	uses int
}

// EncryptionKey is the key of the server; the removal codes come from it.
var EncryptionKey = []byte("agenttest agenttest agenttest 32")

// Instance is the instance of a new Server.
const Instance = "6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914"

// New returns a server with one endpoint per URL, each with the trust rule pin and the
// scope public; SetEndpoints changes them.
func New(dnsURLs ...string) *Server {
	s := &Server{
		instance: Instance, node: "dns1", keys: newKeys(), min: deviceproto.FormatMin, max: deviceproto.FormatMax,
		policy:  deviceproto.Policy{FailMode: deviceproto.FailOpen, PortalBypassSeconds: 300, MaxPauseSeconds: 3600, UpdateChannel: deviceproto.ChannelStable},
		logging: deviceproto.Logging{Mode: deviceproto.LogFull, Address: true},
		refresh: deviceproto.DefaultRefreshSeconds, status: deviceproto.DefaultStatusSeconds,
		devices: map[string]*Device{}, tokens: map[string]*token{}, records: map[string][]dns.RR{},
	}
	for i, u := range dnsURLs {
		s.endpoints = append(s.endpoints, Endpoint(fmt.Sprintf("e%d", i+1), u, deviceproto.ScopePublic))
	}
	return s
}

// Endpoint makes an endpoint with the trust rule pin.
func Endpoint(id, dnsURL string, scope deviceproto.Scope) deviceproto.Endpoint {
	return deviceproto.Endpoint{
		ID: id, DNS: dnsURL, API: deviceproto.DefaultAPI(dnsURL), Addresses: []string{}, Trust: deviceproto.TrustPin, Scope: scope,
	}
}

func (s *Server) change(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f()
}

// SetInstance makes it another server at the same address.
func (s *Server) SetInstance(v string) { s.change(func() { s.instance = v }) }

// SetMode changes the listener key devices.
func (s *Server) SetMode(m Mode) { s.change(func() { s.mode = m }) }

// SetDraining makes the health name answer SERVFAIL, as a node does that shuts down.
func (s *Server) SetDraining(on bool) { s.change(func() { s.draining = on }) }

// SetReadOnly makes it a static node.
func (s *Server) SetReadOnly(on bool) { s.change(func() { s.readOnly = on }) }

// SetBrowser turns browser enrollment on.
func (s *Server) SetBrowser(on bool) { s.change(func() { s.browser = on }) }

// SetNode changes the name of the node, which an attacker could choose freely.
func (s *Server) SetNode(v string) { s.change(func() { s.node = v }) }

// SetFormats changes the formats that the server accepts.
func (s *Server) SetFormats(lowest, highest int) { s.change(func() { s.min, s.max = lowest, highest }) }

// SetEndpoints replaces the endpoints.
func (s *Server) SetEndpoints(e ...deviceproto.Endpoint) { s.change(func() { s.endpoints = e }) }

// SetPolicy changes the settings of the group.
func (s *Server) SetPolicy(f func(p *deviceproto.Policy, l *deviceproto.Logging)) {
	s.change(func() { f(&s.policy, &s.logging) })
}

// SetIntervals changes refreshSeconds and statusSeconds.
func (s *Server) SetIntervals(refresh, status int) {
	s.change(func() { s.refresh, s.status = refresh, status })
}

// SetIntercept puts a function before every request; it calls next or answers itself.
// nil removes it.
func (s *Server) SetIntercept(f func(w http.ResponseWriter, r *http.Request, next http.Handler)) {
	s.change(func() { s.intercept = f })
}

// SetRecords replaces the answers for the names of the records, in the form of a zone
// file. Every other name has the A record Answer.
func (s *Server) SetRecords(records ...string) error {
	fresh := map[string][]dns.RR{}
	for _, line := range records {
		rr, err := dns.NewRR(line)
		if err != nil {
			return err
		}
		k := strings.ToLower(rr.Header().Name) + dns.TypeToString[rr.Header().Rrtype]
		fresh[k] = append(fresh[k], rr)
	}
	s.change(func() { maps.Copy(s.records, fresh) })
	return nil
}

// Answer is the address of every name without a record of its own; it shows that this
// server answered. Blocked starts the names that it blocks.
const (
	Answer  = "198.51.100.1"
	Blocked = "blocked."
)

// Token makes an enrollment token and returns the secret string.
func (s *Server) Token(o TokenOptions) string {
	wire, id := devicecred.NewToken()
	_, sum, _ := devicecred.ParseToken(wire)
	if o.MaxUses == 0 {
		o.MaxUses = 1
	}
	s.change(func() { s.tokens[id] = &token{TokenOptions: o, sum: sum} })
	return wire
}

// Bundle is the content of a link without a secret.
func (s *Server) Bundle() deviceproto.Bundle {
	s.mu.Lock()
	defer s.mu.Unlock()
	return deviceproto.NewBundle(s.instance, s.keys.pins(), s.endpoints)
}

// Link returns an enrollment link with a token, or without a secret for "".
func (s *Server) Link(tok string) string {
	b := s.Bundle()
	b.Token = tok
	return encode(b)
}

// CredentialLink adds a device and returns a link with its ready credential, as
// "kudurru devices provision" does for a static node.
func (s *Server) CredentialLink(name string) string {
	wire, id := devicecred.Generate(devicecred.FormHeader)
	p, _ := devicecred.FromHeaderValue(wire)
	s.mu.Lock()
	s.devices[id] = &Device{ID: id, Name: name, DisplayName: name, State: "active", credentials: []credential{{id: id, sum: p.Sum}}}
	b := deviceproto.NewBundle(s.instance, s.keys.pins(), s.endpoints)
	s.mu.Unlock()
	b.Credential = wire
	return encode(b)
}

func encode(b deviceproto.Bundle) string {
	text, err := b.Encode()
	if err != nil {
		panic(err) // the test made an endpoint that is not valid
	}
	return deviceproto.Link(text)
}

// Devices returns copies of all devices, by name.
func (s *Server) Devices() []Device {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Device
	for _, d := range s.devices {
		c := *d
		c.Statuses, c.credentials = slices.Clone(d.Statuses), slices.Clone(d.credentials)
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b Device) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Update changes the device with this ID, and all devices for "".
func (s *Server) Update(id string, f func(*Device)) {
	s.change(func() {
		for _, d := range s.devices {
			if id == "" || d.ID == id {
				f(d)
			}
		}
	})
}

// Revoke removes a device and returns a function that brings it back, as a backup does.
func (s *Server) Revoke(id string) (restore func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.devices[id]
	delete(s.devices, id)
	return func() { s.change(func() { s.devices[id] = d }) }
}

// RemovalCode is the code of a device, as an administrator sees it.
func (s *Server) RemovalCode(id string) string {
	return deviceproto.RemovalCode(deviceproto.RemovalKey(EncryptionKey), id)
}

// Requests returns every request so far; the agent API without its base path, DNS
// queries with the path of the endpoint.
func (s *Server) Requests() []Seen {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.seen)
}

// Count counts the requests with a method and path, such as "POST /enroll".
func (s *Server) Count(request string) int {
	n := 0
	for _, r := range s.Requests() {
		if r.Method+" "+r.Path == request {
			n++
		}
	}
	return n
}

// Asked returns the names that devices asked for, without the health name.
func (s *Server) Asked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.asked)
}

// Saw reports whether a device asked for the name.
func (s *Server) Saw(name string) bool { return slices.Contains(s.Asked(), dns.Fqdn(name)) }

// Serve answers on l, with TLS, until the returned function is called.
func (s *Server) Serve(l net.Listener) (stop func()) {
	srv := &http.Server{Handler: s, TLSConfig: s.TLS(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 5 * time.Minute, ErrorLog: quiet()}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.ServeTLS(l, "", "")
	}()
	return func() {
		_ = srv.Close()
		<-done
	}
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, deviceproto.BasePath)
	rec := &recorder{ResponseWriter: w}
	defer func() {
		s.change(func() {
			s.seen = append(s.seen, Seen{Method: r.Method, Path: path, Authorization: r.Header.Get("Authorization"), Status: rec.status})
		})
	}()
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if path != r.URL.Path {
			s.api(w, r, path)
			return
		}
		s.dns(w, r)
	})
	s.mu.Lock()
	intercept := s.intercept
	s.mu.Unlock()
	if intercept != nil {
		intercept(rec, r, next)
		return
	}
	next(rec, r)
}

type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

// verify is the check of a credential. present is false when there was none.
func (s *Server) verify(r *http.Request) (d *Device, refusal deviceproto.Refusal, present, ok bool) {
	p, present, ok := devicecred.FromAuthorization(r.Header.Values("Authorization"))
	if !present || !ok {
		return nil, "", present, ok
	}
	for _, d := range s.devices {
		for _, c := range d.credentials {
			if c.id != p.ID || c.sum != p.Sum {
				continue
			}
			switch {
			case !c.expires.IsZero() && time.Now().After(c.expires):
				return d, deviceproto.RefusalExpired, true, true
			case d.State == "disabled":
				return d, deviceproto.RefusalDisabled, true, true
			case d.State == "pending":
				return d, deviceproto.RefusalPending, true, true
			}
			return d, "", true, true
		}
	}
	return nil, deviceproto.RefusalUnknown, true, true
}

func (s *Server) config(d *Device) *deviceproto.Config {
	c := &deviceproto.Config{
		Format: deviceproto.FormatMax, Protocol: max(s.max, deviceproto.FormatMax), Instance: s.instance,
		Device:    deviceproto.ConfigDevice{ID: d.ID, Name: d.Name, DisplayName: d.DisplayName},
		Endpoints: slices.Clone(s.endpoints), Pins: s.keys.pins(), Policy: s.policy, Logging: s.logging,
		RefreshSeconds: s.refresh, StatusSeconds: s.status,
	}
	if c.Policy.Protected {
		c.Policy.RemovalCodeHash = deviceproto.RemovalCodeHash(deviceproto.RemovalKey(EncryptionKey), d.ID)
	}
	c.Policy.InternalDomains = append([]string{}, c.Policy.InternalDomains...)
	c.Policy.TrustedNetworks = append([]deviceproto.TrustedNetwork{}, c.Policy.TrustedNetworks...)
	b, err := deviceproto.Encode(c)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(b)
	c.Tag, c.Rotate = hex.EncodeToString(sum[:8]), d.Rotate
	return c
}

// dns answers DNS over HTTPS as 5.6 to 5.8 say.
func (s *Server) dns(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/dns-message" {
		http.Error(w, "", http.StatusBadRequest)
		return
	}
	wire := make([]byte, 0, 512)
	buf := make([]byte, 512)
	for {
		n, err := r.Body.Read(buf)
		wire = append(wire, buf[:n]...)
		if err != nil || len(wire) > 65535 {
			break
		}
	}
	q := new(dns.Msg)
	if q.Unpack(wire) != nil || len(q.Question) != 1 {
		http.Error(w, "", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	d, refusal, present, ok := s.verify(r)
	if s.mode != Off && present && !ok || s.mode == Only && !present {
		s.mu.Unlock()
		w.WriteHeader(http.StatusForbidden)
		return
	}
	m := new(dns.Msg)
	m.SetReply(q)
	m.RecursionAvailable = true
	m.SetEdns0(1232, false)
	verified := s.mode != Off && d != nil && refusal == ""
	if verified {
		w.Header().Set(deviceproto.HeaderConfig, s.config(d).Tag)
	}
	switch name := strings.ToLower(q.Question[0].Name); {
	case s.mode != Off && refusal != "":
		rcode, info := refusal.Answer()
		m.Rcode = rcode
		extend(m, info, string(refusal))
	case name == deviceproto.HealthName:
		if s.draining {
			m.Rcode = dns.RcodeServerFailure
			break
		}
		text := s.node + " 7"
		if verified {
			text += " " + deviceproto.HealthDevice
		}
		m.Answer = []dns.RR{&dns.TXT{Hdr: header(q, dns.TypeTXT, 0), Txt: []string{text}}}
	default:
		s.asked = append(s.asked, name)
		s.answer(m, name)
	}
	s.mu.Unlock()
	out, err := m.Pack()
	if err != nil {
		http.Error(w, "", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/dns-message")
	_, _ = w.Write(out)
}

func (s *Server) answer(m *dns.Msg, name string) {
	qtype := m.Question[0].Qtype
	rrs := s.records[name+dns.TypeToString[qtype]]
	switch {
	case strings.HasPrefix(name, Blocked):
		if qtype == dns.TypeA {
			m.Answer = []dns.RR{&dns.A{Hdr: header(m, dns.TypeA, 300), A: net.IPv4zero}}
		}
		extend(m, dns.ExtendedErrorCodeBlocked, "kudurru:blocked by a list")
	case len(rrs) > 0:
		for _, rr := range rrs {
			m.Answer = append(m.Answer, dns.Copy(rr))
		}
	case qtype == dns.TypeA:
		m.Answer = []dns.RR{&dns.A{Hdr: header(m, dns.TypeA, 300), A: net.ParseIP(Answer)}}
	}
}

func header(m *dns.Msg, rrtype uint16, ttl uint32) dns.RR_Header {
	return dns.RR_Header{Name: m.Question[0].Name, Rrtype: rrtype, Class: dns.ClassINET, Ttl: ttl}
}

func extend(m *dns.Msg, code uint16, text string) {
	opt := m.IsEdns0()
	opt.Option = append(opt.Option, &dns.EDNS0_EDE{InfoCode: code, ExtraText: text})
}

// errStopped ends a wait of a test that asks for something that never comes.
var errStopped = errors.New("agenttest: it did not happen in time")

// Until waits until f is true.
func Until(ctx context.Context, f func() bool) error {
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for !f() {
		select {
		case <-t.C:
		case <-ctx.Done():
			return errStopped
		}
	}
	return nil
}
