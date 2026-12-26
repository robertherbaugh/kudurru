// Package edge holds the model shared by the dnsdist and keepalived
// supervisors (dev-docs/design-record.md §3.6, D16-D20): the Topology that both
// dnsdist renderers (YAML, Lua) consume, the stable backend identity and
// the validation every rendered file goes through before dnsdist's own
// --check-config. The supervisors live in ee/edge/dnsdist and
// ee/edge/keepalived; the VIP abstraction in ee/edge/vip.
//
// dnsdist and keepalived are GPL-2.0 programs. kudurru only writes their
// configuration files and talks to their HTTP API and signals; nothing in
// this tree is derived from their source.
package edge

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/robertherbaugh/kudurru/internal/clientid"
)

// HealthQName is the name kudurru answers locally with TXT
// "<node-id> <serial-epoch>" (internal/stages/ingress.HealthName).
const HealthQName = "health.kudurru.internal."

// ProxyTLVSecret is the PROXYv2 TLV type carrying the shared secret
// (D45, D56; internal/dnsserver/proxyproto.TLVTypeSecret).
const ProxyTLVSecret = 0xE0

// ProxyTLVClientID is the PROXYv2 TLV type carrying the normalized client ID
// of a query (D389; internal/dnsserver/proxyproto.TLVTypeClientID). kudurru
// honors it only next to a valid ProxyTLVSecret from a trusted peer.
const ProxyTLVClientID = 0xE1

// ProxyTLVDevice is the PROXYv2 TLV type carrying a device credential in its
// header form, 60 bytes of ASCII exactly as the device sent it
// (dev-docs/device-agent.md 5.13; internal/dnsserver/proxyproto.TLVTypeDevice).
// kudurru honors it only next to a valid ProxyTLVSecret from a trusted peer.
const ProxyTLVDevice = 0xE2

// Pool names rendered into every dnsdist configuration.
const (
	PoolResolver      = "resolver"
	PoolAuthoritative = "authoritative"
)

// BackendNamespace is the UUID namespace of backend ids: id =
// uuid5(BackendNamespace, node name). It is fixed forever; changing it
// would reshuffle every chashed ring at once.
var BackendNamespace = uuid.MustParse("6b1d3c4e-2f0a-5d8b-9c47-6b75647572ff")

// BackendID returns the stable dnsdist backend id of a kudurru node.
func BackendID(nodeName string) string {
	return uuid.NewSHA1(BackendNamespace, []byte(nodeName)).String()
}

// Protocol is a dnsdist frontend protocol.
type Protocol string

// Frontend protocols (dnsdist binds[].protocol).
const (
	Do53 Protocol = "Do53"
	DoT  Protocol = "DoT"
	DoH  Protocol = "DoH"
	DoQ  Protocol = "DoQ"
	DoH3 Protocol = "DoH3"
)

// AllProtocols lists the frontend protocols in rendering order.
var AllProtocols = []Protocol{Do53, DoT, DoH, DoQ, DoH3}

// TLS reports whether the protocol needs a certificate.
func (p Protocol) TLS() bool { return p != Do53 }

// DefaultPort is the well-known port of the protocol.
func (p Protocol) DefaultPort() int {
	switch p {
	case DoT, DoQ:
		return 853
	case DoH, DoH3:
		return 443
	}
	return 53
}

// ParseProtocol accepts the case-insensitive names do53, dot, doh, doq and
// doh3.
func ParseProtocol(s string) (Protocol, error) {
	for _, p := range AllProtocols {
		if strings.EqualFold(s, string(p)) {
			return p, nil
		}
	}
	return "", fmt.Errorf("edge: unknown protocol %q (want do53, dot, doh, doq or doh3)", s)
}

// Bind is one dnsdist frontend.
type Bind struct {
	// Address is host:port.
	Address  string
	Protocol Protocol
	// CertFile and KeyFile are required for every protocol but Do53.
	CertFile, KeyFile string
	// DoHPaths are the DoH/DoH3 URL paths; default /dns-query.
	DoHPaths []string
	// Threads is the number of listener threads (Do53 only); 0 = dnsdist
	// default.
	Threads int
	// ReusePort sets SO_REUSEPORT (Do53 only).
	ReusePort bool
}

// Policies dnsdist accepts for a pool (dev-docs/research/dnsdist-keepalived.md
// §1.6).
var Policies = []string{"leastOutstanding", "firstAvailable", "wrandom", "whashed", "chashed", "roundrobin", "orderedWrandUntag"}

// PacketCache is a dnsdist packet cache attached to one pool.
type PacketCache struct {
	// Name is the cache object name; default "<pool>-cache".
	Name string
	// Size is the maximum number of entries.
	Size int
	// MaxTTL, MinTTL, StaleTTL, TemporaryFailureTTL and MaxNegativeTTL
	// are in seconds.
	MaxTTL, MinTTL, StaleTTL, TemporaryFailureTTL, MaxNegativeTTL int
}

// Pool is a dnsdist server pool.
type Pool struct {
	Name   string
	Policy string
	// Cache is nil for an uncached pool (the authoritative pool unless
	// edge.authoritativeCache is on).
	Cache *PacketCache
}

// Backend is one kudurru node behind dnsdist.
type Backend struct {
	// ID is BackendID(Name) when the node name is known, else
	// BackendID(Address).
	ID string
	// Name is the kudurru node name (pod name in Kubernetes); empty for an
	// anonymous static address.
	Name string
	// Address is host:port of the node's DNS listener (:5353 behind an
	// edge).
	Address string
	// InternalAddress is host:port of the node's internal listener
	// (:8082), polled for zone serials; empty disables polling of this
	// backend.
	InternalAddress string
	// Pools lists the pools the backend serves; every node serves all.
	Pools []string
	// ProxyProtocol sends a PROXYv2 header (always true for kudurru).
	ProxyProtocol bool
	// Weight spreads the chashed ring; default 100.
	Weight int
	// Order breaks leastOutstanding ties; default 1.
	Order int
	// Sockets is the number of UDP source sockets; default 2.
	Sockets int
}

// DisplayName is Name or, for anonymous static backends, the address.
func (b Backend) DisplayName() string {
	if b.Name != "" {
		return b.Name
	}
	return b.Address
}

// HealthCheck is the active probe dnsdist sends every backend.
type HealthCheck struct {
	QName string
	QType string
	// Interval is in seconds, Timeout in milliseconds.
	Interval, Timeout int
	MaxFailures       int
	Rise              int
	MustResolve       bool
	// ValidateNodeID renders the 2.1 validation function that requires the
	// TXT answer to start with the backend's node name, so a misrouted
	// address (a recycled pod IP now owned by another node) fails.
	// Anonymous static backends are only checked for NOERROR plus a TXT.
	ValidateNodeID bool
}

// Console is dnsdist's encrypted control socket.
type Console struct {
	// Address is a loopback host:port.
	Address string
	// Key is the base64 of 32 random bytes, generated per start.
	Key string
}

// Webserver is dnsdist's HTTP API.
type Webserver struct {
	// Address is a loopback host:port.
	Address string
	// APIKey is sent as X-API-Key; Password guards the dashboard. Both are
	// generated per start and rendered in plain text with
	// hash_plaintext_credentials so they never sit unhashed in dnsdist's
	// memory.
	APIKey, Password string
}

// Rules are the query rules rendered ahead of pool selection.
type Rules struct {
	// TransferSources may send AXFR/IXFR/NOTIFY/UPDATE; everything else
	// gets REFUSED at the edge. kudurru still applies its own
	// transferACL/notify policy to the PROXYv2-attributed address.
	TransferSources []string
	// AuthoritativeZones are routed to the authoritative pool; every other
	// query goes to the resolver pool.
	AuthoritativeZones []string
}

// DynBlocks is the opt-in dnsdist dynamic blocking group.
type DynBlocks struct {
	Enabled bool
	// QueryRate is queries per second per client prefix over Window
	// seconds; 0 disables the rule.
	QueryRate int
	// NXDomainRate is NXDOMAIN responses per second; 0 disables the rule.
	NXDomainRate int
	// Window is the measurement window in seconds; BlockFor the block
	// duration in seconds.
	Window, BlockFor int
	// Action is Drop, Refused, Truncate or NoRecurse.
	Action string
	// Exclude lists prefixes that are never blocked.
	Exclude []string
}

// ClientIDs derives the client ID of a TLS query the way a kudurru listener
// does (D389, docs/deploy/client-identity.md): from the TLS server name of a
// DoT or DoQ connection (phone.<Domain> selects phone) and from one path
// component after a DoH or DoH3 path (/dns-query/phone). The edge sends the
// ID to the backend in TLV 0xE1 next to the shared secret; a query with an ID
// never uses the edge's packet cache.
type ClientIDs struct {
	// Domain is the server name suffix of DoT and DoQ client IDs; empty
	// derives none from the server name.
	Domain string
	// Paths accepts /<path>/<id> on DoH and DoH3 frontends and answers HTTP
	// 404 for any other path below <path>, as a kudurru listener with
	// clientIDs does.
	Paths bool
}

// Enabled reports whether the edge derives any client ID.
func (c ClientIDs) Enabled() bool { return c.Domain != "" || c.Paths }

// DeviceMode says what the DoH and DoH3 frontends do with device credentials
// (dev-docs/device-agent.md 5.6 and 5.13). The zero value is off.
type DeviceMode string

// The values of DeviceMode, the same as those of the setting edge.devices.
const (
	// DevicesOff looks at no Authorization header.
	DevicesOff DeviceMode = "off"
	// DevicesAllow forwards a well-formed credential of the Authorization header
	// in TLV ProxyTLVDevice, answers a malformed one with HTTP 403 and serves
	// everybody else as before. A device-shaped path component travels as a client
	// ID in TLV ProxyTLVClientID; the backend recognizes it by its shape.
	DevicesAllow DeviceMode = "allow"
	// DevicesOnly also answers a request without any credential with HTTP 403.
	// The other frontends (Do53, DoT, DoQ) are not affected.
	DevicesOnly DeviceMode = "only"
)

// Enabled reports whether the edge forwards device credentials. A query with a
// credential never uses the packet cache of the edge.
func (m DeviceMode) Enabled() bool { return m == DevicesAllow || m == DevicesOnly }

// EBPF is the opt-in kernel socket filter DynBlocks drops are pushed into.
type EBPF struct {
	Enabled                                   bool
	IPv4MaxItems, IPv6MaxItems, QNameMaxItems int
}

// Topology is everything a dnsdist configuration needs. Both renderers
// consume it; nothing else in the rendered file is configurable.
type Topology struct {
	// ManagedCacheBypass forbids packet cache attachments and emits a global
	// skip-cache rule. A rendered target is not proof of an installed child.
	ManagedCacheBypass bool
	// ServerID is general.server_id (the edge node or pod name).
	ServerID string
	// ACL lists client prefixes allowed to query.
	ACL         []string
	Binds       []Bind
	Pools       []Pool
	Backends    []Backend
	HealthCheck HealthCheck
	Console     Console
	Webserver   Webserver
	Rules       Rules
	DynBlocks   DynBlocks
	// ProxyProtocolSecret is the TLV 0xE0 value appended to every query;
	// empty only for loopback-only edges (D56).
	ProxyProtocolSecret string
	EBPF                EBPF
	// Dnstap, when set, sends dnstap of the answers dnsdist gives itself
	// (D372).
	Dnstap *Dnstap
	// ClientIDs propagates DoT/DoQ server-name and DoH/DoH3 path client IDs
	// to the backends (D389). It needs ProxyProtocolSecret.
	ClientIDs ClientIDs
	// Devices is the handling of device credentials on every DoH and DoH3
	// frontend. A mode other than off needs ProxyProtocolSecret and at least one
	// such frontend. With off the rendered files are the same as without this field.
	Devices DeviceMode
}

// Dnstap is the dnstap output of an edge (D372): dnsdist logs every answer
// it gives without a backend, from its packet cache (cache-hit response
// rules) or from its own rules (self-answered response rules), as
// CLIENT_RESPONSE messages to a kudurru listener (listeners.dnstap). The
// queries it forwards are logged by the kudurru node that answers them, so
// together every client query is one row. kudurru also drops a message
// about a query it answered itself, so an operator rule that logs every
// response does not double them either.
type Dnstap struct {
	// Target is unix:/path or tcp:ip:port (dnsdist's Frame Streams loggers
	// have no TLS).
	Target string
	// Identity is the dnstap identity; empty uses ServerID.
	Identity string
}

// DnstapLogger is the name of the rendered dnstap logger.
const DnstapLogger = "kudurru-dnstap"

// Transport splits Target into dnsdist's transport (unix or tcp) and
// address.
func (d *Dnstap) Transport() (transport, address string, err error) {
	scheme, address, ok := strings.Cut(d.Target, ":")
	switch {
	case !ok || address == "":
	case scheme == "unix":
		if strings.HasPrefix(address, "/") && filepath.Clean(address) == address && safeValue(address) {
			return "unix", address, nil
		}
	case scheme == "tcp":
		if err := validAddrPort(address); err != nil {
			return "", "", fmt.Errorf("dnstap target %q: %w", d.Target, err)
		}
		return "tcp", address, nil
	}
	return "", "", fmt.Errorf("dnstap target %q is not unix:/path or tcp:ip:port", d.Target)
}

// DefaultACL is dnsdist's own default client ACL (private and loopback
// ranges); an edge on a public address must set ACL explicitly.
var DefaultACL = []string{"127.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "169.254.0.0/16", "192.168.0.0/16", "172.16.0.0/12", "::1/128", "fc00::/7", "fe80::/10"}

// DefaultHealthCheck is the §3.6 probe: TXT health.kudurru.internal.,
// must_resolve, interval 1 s, 2 failures down, 2 successes up.
func DefaultHealthCheck() HealthCheck {
	return HealthCheck{QName: HealthQName, QType: "TXT", Interval: 1, Timeout: 1000, MaxFailures: 2, Rise: 2, MustResolve: true, ValidateNodeID: true}
}

// DefaultResolverCache is the resolver pool's packet cache.
func DefaultResolverCache() *PacketCache {
	return &PacketCache{Size: 200000, MaxTTL: 86400, MinTTL: 0, StaleTTL: 60, TemporaryFailureTTL: 60, MaxNegativeTTL: 3600}
}

// AuthoritativeCache is the short cache used when edge.authoritativeCache
// is on; the supervisor flushes it on every serial change.
func AuthoritativeCache(maxTTL int) *PacketCache {
	if maxTTL <= 0 {
		maxTTL = 30
	}
	return &PacketCache{Size: 20000, MaxTTL: maxTTL, MinTTL: 0, StaleTTL: 0, TemporaryFailureTTL: 5, MaxNegativeTTL: maxTTL}
}

// Credentials are generated per start.
type Credentials struct {
	ConsoleKey string
	APIKey     string
	Password   string
}

// NewCredentials returns fresh random credentials: a base64 32-byte
// console key and hex 32-byte API key and dashboard password.
func NewCredentials() (Credentials, error) {
	var b [3][32]byte
	for i := range b {
		if _, err := rand.Read(b[i][:]); err != nil {
			return Credentials{}, err
		}
	}
	return Credentials{
		ConsoleKey: base64.StdEncoding.EncodeToString(b[0][:]),
		APIKey:     hex.EncodeToString(b[1][:]),
		Password:   hex.EncodeToString(b[2][:]),
	}, nil
}

// Apply copies the credentials into the topology.
func (c Credentials) Apply(t *Topology) {
	t.Console.Key = c.ConsoleKey
	t.Webserver.APIKey = c.APIKey
	t.Webserver.Password = c.Password
}

// Normalize fills defaults and sorts backends so that equal topologies
// render byte-identical files.
func (t *Topology) Normalize() {
	if len(t.ACL) == 0 {
		t.ACL = slices.Clone(DefaultACL)
	}
	if t.HealthCheck.QName == "" {
		t.HealthCheck = DefaultHealthCheck()
	}
	for i := range t.Backends {
		b := &t.Backends[i]
		if b.ID == "" {
			if b.Name != "" {
				b.ID = BackendID(b.Name)
			} else {
				b.ID = BackendID(b.Address)
			}
		}
		if len(b.Pools) == 0 {
			for _, p := range t.Pools {
				b.Pools = append(b.Pools, p.Name)
			}
		}
		if b.Weight == 0 {
			b.Weight = 100
		}
		if b.Order == 0 {
			b.Order = 1
		}
		if b.Sockets == 0 {
			b.Sockets = 2
		}
	}
	sort.SliceStable(t.Backends, func(i, j int) bool {
		if t.Backends[i].Name != t.Backends[j].Name {
			return t.Backends[i].Name < t.Backends[j].Name
		}
		return t.Backends[i].Address < t.Backends[j].Address
	})
	for i := range t.Pools {
		if c := t.Pools[i].Cache; c != nil && c.Name == "" {
			c.Name = t.Pools[i].Name + "-cache"
		}
	}
	for i := range t.Binds {
		b := &t.Binds[i]
		if (b.Protocol == DoH || b.Protocol == DoH3) && len(b.DoHPaths) == 0 {
			b.DoHPaths = []string{"/dns-query"}
		}
	}
	t.Rules.AuthoritativeZones = NormalizeZones(t.Rules.AuthoritativeZones)
	t.ClientIDs.Domain = strings.ToLower(strings.TrimSuffix(t.ClientIDs.Domain, "."))
	if t.DynBlocks.Enabled {
		if t.DynBlocks.Window == 0 {
			t.DynBlocks.Window = 10
		}
		if t.DynBlocks.BlockFor == 0 {
			t.DynBlocks.BlockFor = 60
		}
		if t.DynBlocks.Action == "" {
			t.DynBlocks.Action = "Drop"
		}
	}
	if t.EBPF.Enabled {
		if t.EBPF.IPv4MaxItems == 0 {
			t.EBPF.IPv4MaxItems = 1024
		}
		if t.EBPF.IPv6MaxItems == 0 {
			t.EBPF.IPv6MaxItems = 1024
		}
		if t.EBPF.QNameMaxItems == 0 {
			t.EBPF.QNameMaxItems = 1024
		}
	}
}

// NormalizeZones lower-cases, fully qualifies, de-duplicates and sorts
// zone names, dropping the root (forwarded traffic is resolver traffic).
func NormalizeZones(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, z := range in {
		z = strings.ToLower(strings.TrimSpace(z))
		if z == "" || z == "." {
			continue
		}
		if !strings.HasSuffix(z, ".") {
			z += "."
		}
		if !seen[z] {
			seen[z] = true
			out = append(out, z)
		}
	}
	sort.Strings(out)
	return out
}

// Pool returns the named pool.
func (t *Topology) Pool(name string) (Pool, bool) {
	for _, p := range t.Pools {
		if p.Name == name {
			return p, true
		}
	}
	return Pool{}, false
}

// Validate reports every problem with the topology. Renderers call it, so
// an invalid topology never reaches dnsdist.
func (t *Topology) Validate() error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if len(t.Binds) == 0 {
		add("no binds")
	}
	for _, b := range t.Binds {
		if err := validAddrPort(b.Address); err != nil {
			add("bind %s: %v", b.Address, err)
		}
		if _, err := ParseProtocol(string(b.Protocol)); err != nil {
			add("bind %s: %v", b.Address, err)
		}
		if b.Protocol.TLS() && (b.CertFile == "" || b.KeyFile == "") {
			add("bind %s (%s): certificate and key files are required", b.Address, b.Protocol)
		}
		for _, f := range append([]string{b.CertFile, b.KeyFile}, b.DoHPaths...) {
			if !safeValue(f) {
				add("bind %s (%s): %q may only contain printable ASCII without spaces, quotes or backslashes", b.Address, b.Protocol, f)
			}
		}
	}
	pools := map[string]bool{}
	for _, p := range t.Pools {
		if p.Name == "" {
			add("pool with empty name")
		}
		if pools[p.Name] {
			add("pool %q declared twice", p.Name)
		}
		pools[p.Name] = true
		if !slices.Contains(Policies, p.Policy) {
			add("pool %q: unknown policy %q (want one of %s)", p.Name, p.Policy, strings.Join(Policies, ", "))
		}
		if p.Cache != nil && p.Cache.Size <= 0 {
			add("pool %q: packet cache size must be positive", p.Name)
		}
		if t.ManagedCacheBypass && p.Cache != nil {
			add("pool %q: managed bypass forbids packet cache attachment", p.Name)
		}
	}
	if !pools[PoolResolver] {
		add("pool %q is required", PoolResolver)
	}
	if len(t.Rules.AuthoritativeZones) > 0 && !pools[PoolAuthoritative] {
		add("authoritative zones are routed but pool %q is missing", PoolAuthoritative)
	}
	ids := map[string]string{}
	for _, b := range t.Backends {
		if err := validHostPort(b.Address); err != nil {
			add("backend %s: %v", b.DisplayName(), err)
		}
		if b.InternalAddress != "" {
			if err := validHostPort(b.InternalAddress); err != nil {
				add("backend %s: internal address: %v", b.DisplayName(), err)
			}
		}
		if prev, dup := ids[b.ID]; dup {
			add("backends %s and %s share id %s", prev, b.DisplayName(), b.ID)
		}
		ids[b.ID] = b.DisplayName()
		for _, p := range b.Pools {
			if !pools[p] {
				add("backend %s: unknown pool %q", b.DisplayName(), p)
			}
		}
		if !safeName(b.Name) {
			add("backend name %q may only contain letters, digits, '.', '-' and '_'", b.Name)
		}
	}
	if !safeName(t.ServerID) {
		add("server id %q may only contain letters, digits, '.', '-' and '_'", t.ServerID)
	}
	if err := validLoopback(t.Console.Address); err != nil {
		add("console: %v", err)
	}
	if raw, err := base64.StdEncoding.DecodeString(t.Console.Key); err != nil || len(raw) != 32 {
		add("console: key must be the base64 of 32 bytes")
	}
	if err := validLoopback(t.Webserver.Address); err != nil {
		add("webserver: %v", err)
	}
	if !safeName(t.Webserver.APIKey) || !safeName(t.Webserver.Password) || t.Webserver.APIKey == "" || t.Webserver.Password == "" {
		add("webserver: api key and password are required and must be [A-Za-z0-9._-]")
	}
	hc := t.HealthCheck
	if hc.Interval <= 0 || hc.MaxFailures <= 0 || hc.Rise <= 0 || hc.Timeout <= 0 {
		add("health check: interval, timeout, max failures and rise must be positive")
	}
	for _, n := range t.Rules.TransferSources {
		if _, err := netip.ParsePrefix(n); err != nil {
			if _, err := netip.ParseAddr(n); err != nil {
				add("transfer source %q is neither an address nor a prefix", n)
			}
		}
	}
	for _, z := range t.Rules.AuthoritativeZones {
		if !safeName(strings.TrimSuffix(z, ".")) {
			add("zone %q contains characters outside [A-Za-z0-9._-]", z)
		}
	}
	for _, n := range append(slices.Clone(t.ACL), t.DynBlocks.Exclude...) {
		if _, err := netip.ParsePrefix(n); err != nil {
			add("prefix %q: %v", n, err)
		}
	}
	if s := t.ProxyProtocolSecret; s != "" {
		if err := ValidSecret([]byte(s)); err != nil {
			add("proxy protocol secret: %v", err)
		}
	}
	if c := t.ClientIDs; c.Enabled() {
		if c.Domain != "" && !clientid.Domain(c.Domain) {
			add("client ID domain %q must be a DNS suffix with room for an ID label", c.Domain)
		}
		// kudurru drops a client-ID TLV that arrives without the shared
		// secret, so an edge without one would only lose queries (D389).
		if t.ProxyProtocolSecret == "" {
			add("client IDs need the proxy protocol secret: kudurru accepts an ID only from an edge that proves it")
		}
		if c.Paths {
			for _, b := range t.Binds {
				for _, p := range b.DoHPaths {
					if !strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
						add("bind %s (%s): client ID paths need a DoH path that starts and does not end with '/', not %q", b.Address, b.Protocol, p)
					}
				}
			}
		}
	}
	switch t.Devices {
	case "", DevicesOff:
	case DevicesAllow, DevicesOnly:
		// Without the shared secret kudurru drops the TLV, and the device with it.
		if t.ProxyProtocolSecret == "" {
			add("devices need the proxy protocol secret: kudurru accepts a credential only from an edge that proves itself")
		}
		if !slices.ContainsFunc(t.Binds, func(b Bind) bool { return b.Protocol == DoH || b.Protocol == DoH3 }) {
			add("devices need a DoH or DoH3 frontend: no other protocol carries a credential")
		}
	default:
		add("devices: unknown mode %q (want off, allow or only)", t.Devices)
	}
	if d := t.Dnstap; d != nil {
		if _, _, err := d.Transport(); err != nil {
			add("%v", err)
		}
		if d.Identity == "" || len(d.Identity) > 255 || !safeValue(d.Identity) {
			add("dnstap identity %q must be 1 to 255 printable ASCII characters without spaces, quotes or backslashes", d.Identity)
		}
	}
	if t.DynBlocks.Enabled {
		switch t.DynBlocks.Action {
		case "Drop", "Refused", "Truncate", "NoRecurse":
		default:
			add("dynblocks: unknown action %q", t.DynBlocks.Action)
		}
		if t.DynBlocks.QueryRate == 0 && t.DynBlocks.NXDomainRate == 0 {
			add("dynblocks: enabled without a query or NXDOMAIN rate")
		}
	}
	return errors.Join(errs...)
}

// MinSecretLen is the shortest accepted PROXYv2 secret
// (internal/dnsserver/proxyproto.MinSecretLen).
const MinSecretLen = 32

// ValidSecret checks a PROXYv2 TLV secret: at least 32 bytes of printable
// ASCII without spaces or quotes. Raw binary secrets cannot be expressed in
// a YAML string (YAML escapes are code points, not bytes, so dnsdist would
// send their UTF-8 encoding), so the supervisor requires a hex or base64
// secret (`openssl rand -hex 32`).
func ValidSecret(b []byte) error {
	if len(b) < MinSecretLen {
		return fmt.Errorf("%d bytes, need at least %d", len(b), MinSecretLen)
	}
	for _, c := range b {
		if c < 0x21 || c > 0x7e || c == '"' || c == '\'' || c == '\\' {
			return errors.New("must be printable ASCII without spaces, quotes or backslashes (generate it with `openssl rand -hex 32`)")
		}
	}
	return nil
}

// safeName reports whether s is empty or made of [A-Za-z0-9._-] only: the
// characters that need no quoting in YAML, Lua or keepalived.conf.
func safeName(s string) bool {
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

// safeValue reports whether s (a file or URL path rendered into
// dnsdist.yml and dnsdist.lua) is printable ASCII without spaces, quotes
// or backslashes, so no renderer has to escape it.
func safeValue(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x21 || c > 0x7e || c == '"' || c == '\'' || c == '\\' {
			return false
		}
	}
	return true
}

// validHostPort checks a backend's host:port. The host is an IP address
// (netip; not unspecified, an IPv6 zone must be an interface name) or a
// host name: nothing else may reach the rendered configuration (a newline
// would end a Lua comment), and a bracketed or all-numeric name such as
// "[0]:1" is neither.
func validHostPort(s string) error {
	if ap, err := netip.ParseAddrPort(s); err == nil {
		if ap.Addr().IsUnspecified() {
			return errors.New("the unspecified address")
		}
		return validAddrPort(s)
	}
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		return err
	}
	if host == "" {
		return errors.New("empty host")
	}
	if strings.HasPrefix(s, "[") || !hostName(host) {
		return fmt.Errorf("host %q is neither an IP address nor a host name", host)
	}
	if p, err := strconv.Atoi(port); err != nil || p <= 0 || p > 65535 {
		return fmt.Errorf("invalid port %q", port)
	}
	return nil
}

// hostName reports whether s is a host name (RFC 1123): dot-separated
// labels of 1-63 letters, digits and inner hyphens, at most 253
// characters, the last label not all digits (so it is no IPv4 shorthand).
func hostName(s string) bool {
	s = strings.TrimSuffix(s, ".")
	if s == "" || len(s) > 253 {
		return false
	}
	labels := strings.Split(s, ".")
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, c := range l {
			if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' {
				return false
			}
		}
	}
	return strings.Trim(labels[len(labels)-1], "0123456789") != ""
}

// validAddrPort checks the ip:port of a bind: dnsdist binds to addresses,
// not names, and an IPv6 zone must be an interface name.
func validAddrPort(s string) error {
	ap, err := netip.ParseAddrPort(s)
	if err != nil {
		return err
	}
	if ap.Port() == 0 {
		return errors.New("port 0")
	}
	if z := ap.Addr().Zone(); !safeName(z) {
		return fmt.Errorf("zone %q is not an interface name", z)
	}
	return nil
}

func validLoopback(s string) error {
	if err := validHostPort(s); err != nil {
		return fmt.Errorf("%q: %w", s, err)
	}
	host, _, _ := net.SplitHostPort(s)
	a, err := netip.ParseAddr(host)
	if err != nil || !a.IsLoopback() {
		return fmt.Errorf("%q must be a loopback address (credentials are per start and the API has no TLS)", s)
	}
	return nil
}
