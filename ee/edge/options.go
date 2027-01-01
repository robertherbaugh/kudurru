package edge

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
)

// Options are the `kudurru edge run|render` inputs that shape a Topology;
// backends arrive separately from the membership source.
type Options struct {
	// ServerID is general.server_id; default the host name.
	ServerID string
	// Listen are the hosts every frontend binds; default DefaultListen.
	Listen []string
	// Protocols are the frontends; default Do53 plus every TLS protocol
	// when a certificate is configured.
	Protocols []Protocol
	// Ports overrides a protocol's default port.
	Ports map[Protocol]int
	// CertFile and KeyFile are the TLS pair (FindTLS).
	CertFile, KeyFile string
	// PoolResolver and PoolAuthoritative are the pool policies; default
	// chashed and leastOutstanding.
	PoolResolver, PoolAuthoritative string
	// ResolverCacheSize sizes a supervised, qualified resolver cache; default
	// 200000. Static rendering has no original proof and leaves it uncached.
	ResolverCacheSize int
	// ManagedCacheBypass permanently bypasses both shared caches for every
	// child of this supervisor. It must precede managed backend activation.
	ManagedCacheBypass bool
	// AuthoritativeCache requests supervised qualification of a short cache
	// with AuthoritativeCacheTTL seconds of max TTL (default 30). Static
	// rendering has no original publication proof and leaves this pool uncached.
	AuthoritativeCache    bool
	AuthoritativeCacheTTL int
	// API and Console are loopback host:port; default 127.0.0.1:8083 and
	// 127.0.0.1:5199.
	API, Console string
	// ProxyProtocolSecret is the TLV 0xE0 value.
	ProxyProtocolSecret string
	// ACL, TransferSources and AuthoritativeZones map to Topology.
	ACL                []string
	TransferSources    []string
	AuthoritativeZones []string
	DynBlocks          DynBlocks
	EBPF               EBPF
	// Threads is the Do53 listener thread count; default 2.
	Threads int
	// Dnstap sends the answers dnsdist gives itself to a kudurru dnstap
	// listener; nil sends none. An empty identity uses ServerID.
	Dnstap *Dnstap
	// ClientIDs propagates transport client IDs to the backends (D389).
	ClientIDs ClientIDs
	// Devices is the handling of device credentials (Topology.Devices).
	Devices DeviceMode
}

// DefaultListen returns every address of both families. dnsdist binds an IPv6
// wildcard with IPV6_V6ONLY and "0.0.0.0" as an IPv4 socket, so neither one
// alone reaches the clients of the other family.
func DefaultListen() []string { return []string{"0.0.0.0", "::"} }

// UsableListen returns listen without the IPv6 wildcard when this host has no
// IPv6 and the IPv4 wildcard is there too: a kernel without IPv6 fails the
// bind, which stops dnsdist, and the check of a rotated certificate needs ::1.
// An IPv6 address on its own stays, so a wrong configuration still fails.
func UsableListen(listen []string) (usable []string, dropped bool) {
	return usableListen(listen, hasIPv6)
}

func usableListen(listen []string, ipv6 func() bool) ([]string, bool) {
	is := func(want netip.Addr) func(string) bool {
		return func(host string) bool {
			a, err := netip.ParseAddr(host)
			return err == nil && a == want
		}
	}
	any6 := is(netip.IPv6Unspecified())
	if !slices.ContainsFunc(listen, any6) || !slices.ContainsFunc(listen, is(netip.IPv4Unspecified())) || ipv6() {
		return listen, false
	}
	return slices.DeleteFunc(slices.Clone(listen), any6), true
}

// hasIPv6 reports whether this network namespace has the IPv6 loopback
// address, which it has whenever IPv6 is on.
func hasIPv6() bool {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

// Build returns the Topology for o, the given backends and credentials.
// The result is normalized and validated.
func Build(o Options, backends []Backend, creds Credentials) (*Topology, error) {
	if o.ServerID == "" {
		o.ServerID, _ = os.Hostname()
	}
	if len(o.Listen) == 0 {
		o.Listen = DefaultListen()
	}
	for _, host := range o.Listen {
		if _, err := netip.ParseAddr(host); err != nil {
			return nil, fmt.Errorf("edge: listen address %q: %w (dnsdist binds to IP addresses)", host, err)
		}
	}
	if len(o.Protocols) == 0 {
		o.Protocols = []Protocol{Do53}
		if o.CertFile != "" {
			o.Protocols = slices.Clone(AllProtocols)
		}
	}
	if o.PoolResolver == "" {
		o.PoolResolver = "chashed"
	}
	if o.PoolAuthoritative == "" {
		o.PoolAuthoritative = "leastOutstanding"
	}
	if o.API == "" {
		o.API = "127.0.0.1:8083"
	}
	if o.Console == "" {
		o.Console = "127.0.0.1:5199"
	}
	if o.Threads == 0 {
		o.Threads = 2
	}
	t := &Topology{
		ManagedCacheBypass:  o.ManagedCacheBypass,
		ServerID:            o.ServerID,
		ACL:                 o.ACL,
		Console:             Console{Address: o.Console},
		Webserver:           Webserver{Address: o.API},
		HealthCheck:         DefaultHealthCheck(),
		Rules:               Rules{TransferSources: o.TransferSources, AuthoritativeZones: o.AuthoritativeZones},
		DynBlocks:           o.DynBlocks,
		EBPF:                o.EBPF,
		ProxyProtocolSecret: o.ProxyProtocolSecret,
		ClientIDs:           o.ClientIDs,
		Devices:             o.Devices,
	}
	if o.Dnstap != nil {
		d := *o.Dnstap
		if d.Identity == "" {
			d.Identity = o.ServerID
		}
		t.Dnstap = &d
	}
	creds.Apply(t)
	for _, p := range o.Protocols {
		if p.TLS() && o.CertFile == "" {
			return nil, fmt.Errorf("edge: %s needs a certificate (--tls-dir)", p)
		}
		port := p.DefaultPort()
		if v, ok := o.Ports[p]; ok && v > 0 {
			port = v
		}
		for _, host := range o.Listen {
			b := Bind{Address: net.JoinHostPort(host, strconv.Itoa(port)), Protocol: p}
			if p.TLS() {
				b.CertFile, b.KeyFile = o.CertFile, o.KeyFile
			}
			if p == Do53 {
				b.ReusePort, b.Threads = true, o.Threads
			}
			t.Binds = append(t.Binds, b)
		}
	}
	// Only the supervisor's original, time-bounded publication proof can
	// authorize a shared cache. Persisted startup/render targets remain
	// uncached even when the operator requests that qualification.
	t.Pools = []Pool{{Name: PoolResolver, Policy: o.PoolResolver}, {Name: PoolAuthoritative, Policy: o.PoolAuthoritative}}
	for _, b := range backends {
		b.ProxyProtocol = true
		t.Backends = append(t.Backends, b)
	}
	t.Normalize()
	if err := t.Validate(); err != nil {
		return nil, err
	}
	return t, nil
}

// ErrNoTLS is returned by FindTLS when the directory holds no known pair.
var ErrNoTLS = errors.New("edge: no certificate pair found")

// tlsPairs are the file names FindTLS looks for, in order: the
// kubernetes.io/tls Secret layout, Let's Encrypt and a generic pair.
var tlsPairs = [][2]string{{"tls.crt", "tls.key"}, {"fullchain.pem", "privkey.pem"}, {"cert.pem", "key.pem"}}

// FindTLS returns the certificate and key paths in dir.
func FindTLS(dir string) (cert, key string, err error) {
	for _, p := range tlsPairs {
		c, k := filepath.Join(dir, p[0]), filepath.Join(dir, p[1])
		if fileExists(c) && fileExists(k) {
			return c, k, nil
		}
	}
	return "", "", fmt.Errorf("%w in %s (want tls.crt+tls.key, fullchain.pem+privkey.pem or cert.pem+key.pem)", ErrNoTLS, dir)
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
