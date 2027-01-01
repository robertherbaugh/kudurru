package config

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/knadh/koanf/maps"
	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/v2"

	"github.com/robertherbaugh/kudurru/internal/clientid"
	"github.com/robertherbaugh/kudurru/internal/dnssec"
	"github.com/robertherbaugh/kudurru/internal/recursor"
)

// EnvPrefix is the prefix of every kudurru environment variable. Variables
// with "__" map onto settings keys (KUDURRU_NODE__NAME → node.name); the
// rest (KUDURRU_ADMIN_PASSWORD_FILE, KUDURRU_CONFIG, KUDURRU_LICENSE_KEY) are reserved.
const EnvPrefix = "KUDURRU_"

// Config is the typed view of kudurru.yaml. Node-scoped sections are host
// local; cluster-scoped sections are the Kudurru singleton.
type Config struct {
	ClientNames ClientNames `koanf:"clientNames" json:"clientNames"`
	// NodeLogSource captures host/default values and explicit node-file log
	// authority. It is process source metadata, never replicated settings.
	NodeLogSource *NodeLogSource `koanf:"-" json:"-"`

	Edge                 Edge `koanf:"edge" json:"edge"`
	VIP                  VIP  `koanf:"vip" json:"vip"`
	supervisorConfigured map[string]bool

	Node      Node               `koanf:"node" json:"node"`
	Listeners Listeners          `koanf:"listeners" json:"listeners"`
	Store     StoreConfig        `koanf:"store" json:"store"`
	Cluster   ClusterConfig      `koanf:"cluster" json:"cluster"`
	DHCP      DHCP               `koanf:"dhcp" json:"dhcp"`
	Upstreams Upstreams          `koanf:"upstreams" json:"upstreams"`
	Control   Control            `koanf:"control" json:"control"`
	DNSSEC    DNSSEC             `koanf:"dnssec" json:"dnssec"`
	Response  ResponseProcessing `koanf:"response" json:"response"`
	Cache     Cache              `koanf:"cache" json:"cache"`
	Blocking  Blocking           `koanf:"blocking" json:"blocking"`
	BlockPage BlockPage          `koanf:"blockPage" json:"blockPage"`
	Branding  Branding           `koanf:"branding" json:"branding"`
	// UnblockRequests configures the block page's request form.
	UnblockRequests UnblockRequests `koanf:"unblockRequests" json:"unblockRequests"`
	// Devices configures managed devices (devices.go).
	Devices     Devices          `koanf:"devices" json:"devices"`
	Querylog    Querylog         `koanf:"querylog" json:"querylog"`
	Audit       Audit            `koanf:"audit" json:"audit"`
	Database    Database         `koanf:"database" json:"database"`
	RateLimit   RateLimit        `koanf:"ratelimit" json:"ratelimit"`
	Log         Log              `koanf:"log" json:"log"`
	Tracing     Tracing          `koanf:"tracing" json:"tracing"`
	Auth        Auth             `koanf:"auth" json:"auth"`
	Credentials CredentialGrants `koanf:"credentials" json:"credentials"`
	RBAC        RBAC             `koanf:"rbac" json:"rbac"`

	// TSIGKeys are the node's TSIG keys (RFC 8945) for zone transfers and
	// NOTIFY; secrets stay in files and never pass through the API.
	TSIGKeys []TSIGKey `koanf:"tsigKeys" json:"tsigKeys,omitempty"`
	// Notify configures outbound NOTIFY (RFC 1996).
	Notify Notify `koanf:"notify" json:"notify"`
	// ExternalDNS configures the external-dns webhook provider (§5.6).
	ExternalDNS ExternalDNS `koanf:"externalDNS" json:"externalDNS"`
	// ExternalZones fills DNSZones of type external from Kubernetes
	// Ingresses, Gateway API routes and LoadBalancer Services (D402).
	ExternalZones ExternalZones `koanf:"externalZones" json:"externalZones"`

	// UpdateCheck reports new releases of kudurru (internal/updatecheck).
	UpdateCheck UpdateCheck `koanf:"updateCheck" json:"updateCheck"`

	// Objects are inline CRD-shaped documents and ObjectsDir the directory
	// of object files, both reconciled by internal/objects (§6.2).
	Objects    []map[string]any `koanf:"objects" json:"objects,omitempty"`
	ObjectsDir string           `koanf:"objectsDir" json:"objectsDir"`

	// SettingsFile is the cluster-scope settings layer (D25): read after
	// this file, before the environment, and watched for hot reload.
	// KUDURRU_SETTINGS_FILE overrides it; Load stores the effective path.
	SettingsFile string `koanf:"settingsFile" json:"settingsFile"`

	// DeclaredSections records explicit file declarations, before UI ownership
	// replaces a section. FileRevision fences upstream ownership changes against file edits.
	DeclaredSections []string `koanf:"-" json:"-"`
	FileRevision     string   `koanf:"-" json:"-"`

	// EnvLocked lists the key paths that came from the environment.
	EnvLocked []string `koanf:"-" json:"-"`
	// Source is the file the config was read from, or "" for defaults only.
	Source string `koanf:"-" json:"-"`
}

// UpdateCheck configures the daily check for a new release.
type UpdateCheck struct {
	Enabled bool `koanf:"enabled" json:"enabled"`
}

// Node identifies this instance.
type Node struct {
	QuerylogDir string `koanf:"querylogDir" json:"querylogDir"`
	LocalDir    string `koanf:"localDir" json:"localDir"`
	Name        string `koanf:"name" json:"name"`
	DataDir     string `koanf:"dataDir" json:"dataDir"`
	// Lameduck is how long readiness stays 503 after SIGTERM before the
	// listeners close, so load balancers and dnsdist drain the node.
	Lameduck Duration `koanf:"lameduck" json:"lameduck"`
}

// Listeners are the bound addresses.
type Listeners struct {
	DNS  []DNSListener  `koanf:"dns" json:"dns"`
	DoT  []TLSListener  `koanf:"dot" json:"dot"`
	DoH  []HTTPListener `koanf:"doh" json:"doh"`
	DoQ  []TLSListener  `koanf:"doq" json:"doq"`
	DoH3 []HTTPListener `koanf:"doh3" json:"doh3"`
	// Dnstap receives dnstap from front ends into the query log (D372).
	Dnstap []DnstapListener `koanf:"dnstap" json:"dnstap"`

	API               APIListener `koanf:"api" json:"api"`
	Ops               Listener    `koanf:"ops" json:"ops"`
	Metrics           Listener    `koanf:"metrics" json:"metrics"`
	ProxyProtocolFrom []string    `koanf:"proxyProtocolFrom" json:"proxyProtocolFrom"`
	// ProxyProtocolSecretFile holds the PROXYv2 TLV 0xE0 secret shared with
	// the dnsdist supervisor (dev-docs/design-record.md §3.3, D56).
	ProxyProtocolSecretFile string `koanf:"proxyProtocolSecretFile" json:"proxyProtocolSecretFile"`
	// Sockets is how many SO_REUSEPORT sockets each UDP, TCP, DoT and QUIC listener
	// binds (Linux; one elsewhere); 0 means GOMAXPROCS.
	Sockets int `koanf:"sockets" json:"sockets"`
	// Limits are shared resource limits applied separately to each DNS listener.
	Limits ListenerLimits `koanf:"limits" json:"limits"`
	// Internal is the node-to-node listener (§3.1, D47).
	Internal InternalListener `koanf:"internal" json:"internal"`
	// BlockPage is the block page listener (blockPage.enabled).
	BlockPage BlockPageListener `koanf:"blockPage" json:"blockPage"`
	// Devices is the listener for managed devices (devices.enabled).
	Devices DevicesListener `koanf:"devices" json:"devices"`
}

// ListenerLimits controls native DNS transports. Changes require restart.
type ListenerLimits struct {
	MaxTCPQueries   int      `koanf:"maxTCPQueries" json:"maxTCPQueries"`
	QUICMaxConns    int      `koanf:"quicMaxConns" json:"quicMaxConns"`
	IdleTimeout     Duration `koanf:"idleTimeout" json:"idleTimeout"`
	QUICIdleTimeout Duration `koanf:"quicIdleTimeout" json:"quicIdleTimeout"`
}

// InternalListener is the node-to-node listener (:8082). It is always
// TLS; the token and node certificate are derived from the encryption key
// unless TokenFile and TLS name files.
type InternalListener struct {
	Address   string      `koanf:"address" json:"address"`
	TokenFile string      `koanf:"tokenFile" json:"tokenFile"`
	TLS       InternalTLS `koanf:"tls" json:"tls"`
}

// InternalTLS overrides the derived internal-listener certificate and CA.
type InternalTLS struct {
	CertFile   string `koanf:"certFile" json:"certFile"`
	KeyFile    string `koanf:"keyFile" json:"keyFile"`
	CAFile     string `koanf:"caFile" json:"caFile"`
	ServerName string `koanf:"serverName" json:"serverName"`
}

// DNSListener is one DNS bind.
type DNSListener struct {
	Address   string   `koanf:"address" json:"address"`
	Protocols []string `koanf:"protocols" json:"protocols"`
}

// TLSFiles names a PEM certificate and key. Listeners naming the same pair
// share one reload watcher.
type TLSFiles struct {
	CertFile string `koanf:"certFile" json:"certFile"`
	KeyFile  string `koanf:"keyFile" json:"keyFile"`
}

// TLSListener is a DoT (tcp) or DoQ (udp, ALPN doq) bind.
type TLSListener struct {
	Address string   `koanf:"address" json:"address"`
	TLS     TLSFiles `koanf:"tls" json:"tls"`
	// ClientIDDomain opts into <id>.<domain> SNI policy selectors.
	ClientIDDomain string `koanf:"clientIDDomain" json:"clientIDDomain,omitempty"`
}

// HTTPListener is a DoH (tcp, h2 and http/1.1) or DoH3 (udp, h3) bind.
type HTTPListener struct {
	Address string   `koanf:"address" json:"address"`
	Path    string   `koanf:"path" json:"path"`
	TLS     TLSFiles `koanf:"tls" json:"tls"`
	// ClientIDs opts into /path/<id> policy selectors, never authentication.
	ClientIDs bool `koanf:"clientIDs" json:"clientIDs,omitempty"`
	// Devices is DevicesOff (also when empty), DevicesAllow or DevicesOnly: whether
	// managed devices are served here (dev-docs/device-agent.md 7.1).
	Devices string `koanf:"devices" json:"devices,omitempty"`
}

// Listener is an HTTP bind.
type Listener struct {
	Address string `koanf:"address" json:"address"`
}

// StoreConfig selects and tunes the Store driver (dev-docs/design-record.md §4.3).
type StoreConfig struct {
	// Driver is sqlite (state.db under node.dataDir) or kube (CRDs via the
	// apiserver).
	Driver string    `koanf:"driver" json:"driver"`
	Kube   KubeStore `koanf:"kube" json:"kube"`
}

// KubeStore tunes the kube driver and the local.db cold-start path (§4.4).
type KubeStore struct {
	// ExpectedClusterID is the independently provisioned kube-system UID.
	// It is required for offline snapshot admission and pins online clients
	// when set. Never derive it from local.db or a cached settings document.
	ExpectedClusterID string       `koanf:"expectedClusterID" json:"expectedClusterID"`
	StartupTimeout    Duration     `koanf:"startupTimeout" json:"startupTimeout"`
	Snapshot          KubeSnapshot `koanf:"snapshot" json:"snapshot"`
}

// KubeSnapshot bounds how old a local.db snapshot may be and still serve.
type KubeSnapshot struct {
	MaxAge Duration `koanf:"maxAge" json:"maxAge"`
}

// Upstreams configures forwarding.
type Upstreams struct {
	ImportFile  string                   `koanf:"importFile" json:"importFile,omitempty"`
	Groups      map[string]UpstreamGroup `koanf:"groups" json:"groups"`
	Bootstrap   []string                 `koanf:"bootstrap" json:"bootstrap"`
	Conditional map[string]string        `koanf:"conditional" json:"conditional"`
	ECS         ECS                      `koanf:"ecs" json:"ecs"`
	Recursion   Recursion                `koanf:"recursion" json:"recursion"`
}

// RecursiveNegativeTrustAnchor has an absolute expiry, decoded from RFC3339.
// It is independent of the forwarded DNSSEC exception setting.
type RecursiveNegativeTrustAnchor struct {
	Domain    string    `koanf:"domain" json:"domain"`
	Reason    string    `koanf:"reason" json:"reason"`
	ExpiresAt time.Time `koanf:"expiresAt" json:"expiresAt"`
}

// Recursion configures the built-in recursive resolver that upstream
// groups with mode recursive use (internal/recursor, D170).
type Recursion struct {
	// DNSSEC validates answers along the chain of trust from the root.
	DNSSEC bool `koanf:"dnssec" json:"dnssec"`
	// AnchorMode selects static roots or retained RFC 5011 managed history.
	AnchorMode RootAnchorMode `koanf:"anchorMode" json:"anchorMode"`
	// ManagedTopology is an explicit host declaration, independent of cluster
	// policy. Direct means every client reaches these listeners without an edge.
	ManagedTopology string `koanf:"managedTopology" json:"managedTopology"`
	// ManagedEdges is the exhaustive host-declared caching edge fleet. Every
	// member must attest its retained installed bypass before startup admission.
	ManagedEdges []ManagedRootEdge `koanf:"managedEdges" json:"managedEdges"`
	// QNAMEMinimization sends each name server only the labels it needs
	// (RFC 9156).
	QNAMEMinimization bool `koanf:"qnameMinimization" json:"qnameMinimization"`
	// IPv6 is auto (use IPv6 name servers when the host has an IPv6
	// route), on or off.
	IPv6 string `koanf:"ipv6" json:"ipv6"`
	// TrustAnchors replace the built-in root DS records; empty keeps them.
	TrustAnchors         []string                       `koanf:"trustAnchors" json:"trustAnchors"`
	NegativeTrustAnchors []RecursiveNegativeTrustAnchor `koanf:"negativeTrustAnchors" json:"negativeTrustAnchors"`
	// RootHints replace the built-in root server addresses; empty keeps
	// them.
	RootHints []string `koanf:"rootHints" json:"rootHints"`
}

// ECS configures EDNS Client Subnet (RFC 7871) on upstream queries.
type ECS struct {
	// Mode is strip (default; never send a client subnet), forward (pass
	// the client's own ECS option, truncated to the prefix limits) or add
	// (forward the client's option, else derive one from a public client
	// address).
	Mode       string `koanf:"mode" json:"mode"`
	IPv4Prefix int    `koanf:"ipv4Prefix" json:"ipv4Prefix"`
	IPv6Prefix int    `koanf:"ipv6Prefix" json:"ipv6Prefix"`
}

// Cache configures the response cache (dev-docs/design-record.md §3.3).
type Cache struct {
	// MaxEntries bounds the cache; 0 disables it.
	MaxEntries  int             `koanf:"maxEntries" json:"maxEntries"`
	MinTTL      Duration        `koanf:"minTTL" json:"minTTL"`
	MaxTTL      Duration        `koanf:"maxTTL" json:"maxTTL"`
	NegativeTTL Duration        `koanf:"negativeTTL" json:"negativeTTL"`
	Prefetch    CachePrefetch   `koanf:"prefetch" json:"prefetch"`
	ServeStale  CacheServeStale `koanf:"serveStale" json:"serveStale"`
}

// CachePrefetch refreshes hot entries before they expire.
type CachePrefetch struct {
	// Threshold is the number of hits within Window that makes an entry
	// hot; 0 disables prefetching.
	Threshold int      `koanf:"threshold" json:"threshold"`
	Window    Duration `koanf:"window" json:"window"`
}

// CacheServeStale is RFC 8767 serve-stale.
type CacheServeStale struct {
	// TTL is how long past expiry an entry may still be served; 0 disables
	// serve-stale.
	TTL Duration `koanf:"ttl" json:"ttl"`
	// AnswerTTL is the TTL put on stale answers.
	AnswerTTL Duration `koanf:"answerTTL" json:"answerTTL"`
	// MaxWait is how long a query for a stale entry waits for the refresh
	// before the stale answer is sent.
	MaxWait Duration `koanf:"maxWait" json:"maxWait"`
}

// UpstreamGroup is a named set of servers with a strategy.
type UpstreamGroup struct {
	// Cache opts non-default groups into the response cache. The default
	// group always uses the cache, regardless of this field.
	Cache bool `koanf:"cache" json:"cache,omitempty"`
	// Mode is forward (the default: ask Servers) or recursive (resolve
	// from the root servers with the built-in resolver; no Servers).
	Mode    string   `koanf:"mode" json:"mode,omitempty"`
	Servers []string `koanf:"servers" json:"servers"`
	// Strategy is forward mode only. A recursive group leaves it empty and
	// omits it, so the settings it seeds pass the Kudurru CRD's enum (the
	// dashboard sends no strategy for a recursive group either).
	Strategy string   `koanf:"strategy" json:"strategy,omitempty"`
	Timeout  Duration `koanf:"timeout" json:"timeout"`
	// TracePropagation sends a sampled trace's TRACEPARENT EDNS option to
	// this group's servers (D382). Forward mode only.
	TracePropagation bool `koanf:"tracePropagation" json:"tracePropagation,omitempty"`
}

// Querylog configures the per-node query log (dev-docs/design-record.md §11.2,
// D59).
type Querylog struct {
	// Enabled turns the query log on. When false no events are collected.
	Enabled bool `koanf:"enabled" json:"enabled"`
	// Sink is sqlite (querylog.db under node.dataDir, rollups and the
	// stats API) or slog (one structured log line per query, no storage).
	Sink string `koanf:"sink" json:"sink"`
	// Privacy is full, anonymize_client, hide_domains,
	// hide_domains_clients or nothing; applied once at ingest.
	Privacy string `koanf:"privacy" json:"privacy"`
	// Anonymize selects how anonymize_client hides clients: prefix (/24,
	// /48) or pseudonym (daily HMAC).
	Anonymize string            `koanf:"anonymize" json:"anonymize"`
	Retention QuerylogRetention `koanf:"retention" json:"retention"`
	Exclude   QuerylogExclude   `koanf:"exclude" json:"exclude"`
	// Sinks are additional destinations that receive every recorded query
	// next to Sink, each through its own bounded queue (D371).
	Sinks []QuerylogSink `koanf:"sinks" json:"sinks"`
}

// Defaults and bounds of one querylog.sinks entry (D371).
const (
	DefaultQuerylogSinkQueueSize     = 10000
	DefaultQuerylogSinkBatchSize     = 1000
	DefaultQuerylogSinkFlushInterval = time.Second
	DefaultQuerylogSinkTimeout       = 10 * time.Second
	DefaultQuerylogSinkAttempts      = 3
	DefaultQuerylogSinkRetryBackoff  = time.Second
	// MaxQuerylogSinks bounds the list: every sink holds a queue in memory
	// and names a metric series.
	MaxQuerylogSinks = 8
)

// QuerylogSinkSlog is the querylog.sinks type that writes one structured
// log line per query.
const QuerylogSinkSlog = "slog"

// QuerylogSink is one entry of querylog.sinks: an additional destination
// with its own bounded queue, batch policy and attempt budget. Zero values
// mean the defaults. A sink type keeps its own settings in a field named
// after the type; the sink receives that object unchanged.
type QuerylogSink struct {
	// Name labels the sink in metrics and logs.
	Name string `koanf:"name" json:"name"`
	// Type is the kind of destination.
	Type string `koanf:"type" json:"type"`
	// QueueSize bounds the events waiting for this sink; overflow is
	// dropped and counted for this sink only.
	QueueSize int `koanf:"queueSize" json:"queueSize,omitempty"`
	// BatchSize and FlushInterval are the batch policy: one write per
	// BatchSize events or per FlushInterval, whichever comes first.
	BatchSize     int      `koanf:"batchSize" json:"batchSize,omitempty"`
	FlushInterval Duration `koanf:"flushInterval" json:"flushInterval,omitempty"`
	// Timeout bounds opening the sink and each write attempt.
	Timeout Duration `koanf:"timeout" json:"timeout,omitempty"`
	// Attempts is how often one batch is written when the destination asks
	// to try again; 1 never retries.
	Attempts int `koanf:"attempts" json:"attempts,omitempty"`
	// RetryBackoff is the wait before the second attempt; it doubles up to
	// 30 s.
	RetryBackoff Duration `koanf:"retryBackoff" json:"retryBackoff,omitempty"`
	// ClickHouse and Loki are the settings of those types (querylog_sinks.go).
	ClickHouse *QuerylogClickHouse `koanf:"clickhouse" json:"clickhouse,omitempty"`
	Loki       *QuerylogLoki       `koanf:"loki" json:"loki,omitempty"`
	// Dnstap is the settings of that type (querylog_dnstap.go, D372).
	Dnstap *QuerylogDnstap `koanf:"dnstap" json:"dnstap,omitempty"`
}

// querylogSinkName is a lowercase DNS label of at most 32 characters: the
// name is a metric label value.
var querylogSinkName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

// validateSinks checks what the item shape cannot: the list bound, names,
// duplicates and the durations.
func (q *Querylog) validateSinks() []error {
	var errs []error
	if len(q.Sinks) > MaxQuerylogSinks {
		errs = append(errs, fmt.Errorf("querylog.sinks: %d sinks, at most %d are supported", len(q.Sinks), MaxQuerylogSinks))
	}
	seen := make(map[string]bool, len(q.Sinks))
	logLines := q.Sink == "slog"
	for i, s := range q.Sinks {
		at := fmt.Sprintf("querylog.sinks[%d]", i)
		switch {
		case s.Name == "":
			// The shape reports the missing name.
		case s.Name == "sqlite" || s.Name == "slog":
			errs = append(errs, fmt.Errorf("%s.name: %q names the primary sink in metrics; choose another name", at, s.Name))
		case !querylogSinkName.MatchString(s.Name):
			errs = append(errs, fmt.Errorf("%s.name: %q is not a lowercase name of letters, digits and hyphens, at most 32 characters", at, s.Name))
		case seen[s.Name]:
			errs = append(errs, fmt.Errorf("%s.name: duplicate sink name %q", at, s.Name))
		}
		seen[s.Name] = true
		if s.Type == QuerylogSinkSlog {
			if logLines {
				errs = append(errs, fmt.Errorf("%s.type: a second slog sink would write every query twice (querylog.sink or an earlier entry already writes log lines)", at))
			}
			logLines = true
		}
		// An unset batch size follows a smaller queue; a set one must fit.
		queue := s.QueueSize
		if queue == 0 {
			queue = DefaultQuerylogSinkQueueSize
		}
		if s.BatchSize > queue {
			errs = append(errs, fmt.Errorf("%s.batchSize: %d is larger than the queue of %d", at, s.BatchSize, queue))
		}
		errs = append(errs, s.validateType(at)...)
		for _, d := range []struct {
			field    string
			value    Duration
			min, max time.Duration
		}{
			{"flushInterval", s.FlushInterval, 100 * time.Millisecond, time.Minute},
			{"timeout", s.Timeout, time.Second, 2 * time.Minute},
			{"retryBackoff", s.RetryBackoff, 100 * time.Millisecond, time.Minute},
		} {
			if d.value != 0 && (d.value.Std() < d.min || d.value.Std() > d.max) {
				errs = append(errs, fmt.Errorf("%s.%s: %s is outside %s-%s", at, d.field, d.value, d.min, d.max))
			}
		}
	}
	return errs
}

// QuerylogRetention bounds the raw fact table.
type QuerylogRetention struct {
	// Raw is how long per-query rows are kept; 0 keeps them until
	// MaxDBBytes forces deletion.
	Raw Duration `koanf:"raw" json:"raw"`
	// MaxDBBytes caps querylog.db; the oldest rows go first. 0 disables
	// the cap.
	MaxDBBytes ByteSize `koanf:"maxDBBytes" json:"maxDBBytes"`
}

// QuerylogExclude lists what is never logged.
type QuerylogExclude struct {
	// Domains: exact names, "*.suffix" wildcards or "/regex/".
	Domains []string `koanf:"domains" json:"domains"`
	// Clients: IP addresses, CIDR prefixes or client names.
	Clients []string `koanf:"clients" json:"clients"`
	// SUDN drops special-use names (.local, localhost, private reverse
	// zones, ...).
	SUDN bool `koanf:"sudn" json:"sudn"`
}

// validate checks the query log settings.
func (q *Querylog) validate() []error {
	var errs []error
	switch q.Sink {
	case "sqlite", "slog":
	default:
		errs = append(errs, fmt.Errorf("querylog.sink: unknown sink %q (sqlite, slog)", q.Sink))
	}
	switch q.Privacy {
	case "full", "anonymize_client", "hide_domains", "hide_domains_clients", "nothing":
	default:
		errs = append(errs, fmt.Errorf("querylog.privacy: unknown mode %q (full, anonymize_client, hide_domains, hide_domains_clients, nothing)", q.Privacy))
	}
	switch q.Anonymize {
	case "prefix", "pseudonym":
	default:
		errs = append(errs, fmt.Errorf("querylog.anonymize: unknown method %q (prefix, pseudonym)", q.Anonymize))
	}
	if q.Retention.Raw < 0 {
		errs = append(errs, fmt.Errorf("querylog.retention.raw: %s is negative", q.Retention.Raw))
	} else if q.Retention.Raw > 0 && q.Retention.Raw < Duration(time.Hour) {
		// The hourly rollups are derived from the raw rows.
		errs = append(errs, fmt.Errorf("querylog.retention.raw: %s is shorter than 1h (use 0 for size-only retention)", q.Retention.Raw))
	}
	if q.Retention.MaxDBBytes < 0 {
		errs = append(errs, fmt.Errorf("querylog.retention.maxDBBytes: %d is negative", int64(q.Retention.MaxDBBytes)))
	}
	for _, d := range q.Exclude.Domains {
		if len(d) > 2 && strings.HasPrefix(d, "/") && strings.HasSuffix(d, "/") {
			if _, err := regexp.Compile(d[1 : len(d)-1]); err != nil {
				errs = append(errs, fmt.Errorf("querylog.exclude.domains: %q: %w", d, err))
			}
		}
	}
	return append(errs, q.validateSinks()...)
}

// ByteSize is a byte count that reads and writes as "10GiB" (binary
// suffixes KiB..TiB, decimal KB..TB, or a plain integer).
type ByteSize int64

var byteUnits = []struct {
	suffix string
	mult   int64
}{
	{"TiB", 1 << 40}, {"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10},
	{"TB", 1e12}, {"GB", 1e9}, {"MB", 1e6}, {"KB", 1e3}, {"B", 1},
}

// UnmarshalText implements encoding.TextUnmarshaler.
func (b *ByteSize) UnmarshalText(text []byte) error {
	s := strings.TrimSpace(string(text))
	mult := int64(1)
	for _, u := range byteUnits {
		if strings.HasSuffix(s, u.suffix) {
			s, mult = strings.TrimSpace(strings.TrimSuffix(s, u.suffix)), u.mult
			break
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid byte size %q", string(text))
	}
	if n != 0 && (n*mult)/mult != n {
		return fmt.Errorf("byte size %q overflows", string(text))
	}
	*b = ByteSize(n * mult)
	return nil
}

// MarshalText implements encoding.TextMarshaler with the largest exact
// binary suffix.
func (b ByteSize) MarshalText() ([]byte, error) { return []byte(b.String()), nil }

// String implements fmt.Stringer.
func (b ByteSize) String() string {
	n := int64(b)
	for _, u := range byteUnits[:4] {
		if n != 0 && n%u.mult == 0 {
			return strconv.FormatInt(n/u.mult, 10) + u.suffix
		}
	}
	return strconv.FormatInt(n, 10)
}

// Duration is a time.Duration that reads and writes as "2s" in YAML, JSON
// and the environment.
type Duration time.Duration

// UnmarshalText implements encoding.TextUnmarshaler.
func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// MarshalText implements encoding.TextMarshaler.
func (d Duration) MarshalText() ([]byte, error) { return []byte(time.Duration(d).String()), nil }

// String implements fmt.Stringer.
func (d Duration) String() string { return time.Duration(d).String() }

// Std returns the time.Duration.
func (d Duration) Std() time.Duration { return time.Duration(d) }

// BlockingListsDir returns blocking.listsDir, defaulting to
// <node.dataDir>/lists (§6.3).
func (c *Config) BlockingListsDir() string {
	if c.Blocking.ListsDir != "" {
		return c.Blocking.ListsDir
	}
	return filepath.Join(c.Node.DataDir, "lists")
}

// TSIGKey is one TSIG key: its name (a domain name the zones reference in
// spec.policy.transferTSIGKeyRefs), algorithm and the file holding the
// base64 secret (as written by tsig-keygen or BIND's key statement).
type TSIGKey struct {
	Name       string `koanf:"name" json:"name"`
	Algorithm  string `koanf:"algorithm" json:"algorithm"`
	SecretFile string `koanf:"secretFile" json:"secretFile"`
}

// Notify configures outbound NOTIFY messages.
type Notify struct {
	// Source is the local IP address NOTIFY messages are sent from; empty
	// lets the kernel choose. Secondaries match NOTIFY senders against
	// their primaries list (dev-docs/design-record.md §4.6).
	Source string `koanf:"source" json:"source"`
}

// Log configures logging.
type Log struct {
	Level  string `koanf:"level" json:"level"`
	Format string `koanf:"format" json:"format"`
}

// mergeLayer merges a configuration layer into the layers below it like
// koanf does, except that an upstream group the layer defines replaces the
// group of the same name below instead of inheriting its fields: a file
// with default: {mode: recursive} must not inherit the default group's
// servers.
func mergeLayer(src, dest map[string]any) error {
	if groups, ok := subMap(src, "upstreams", "groups"); ok {
		if below, ok := subMap(dest, "upstreams", "groups"); ok {
			for name := range groups {
				delete(below, name)
			}
		}
	}
	maps.Merge(src, dest)
	return nil
}

// subMap returns the nested map at path in m.
func subMap(m map[string]any, path ...string) (map[string]any, bool) {
	cur := m
	for _, p := range path {
		next, ok := cur[p].(map[string]any)
		if !ok {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

// Load reads defaults, then the file (if path is non-empty), then the
// settings file (settingsFile or KUDURRU_SETTINGS_FILE, cluster-scope keys
// only), then the environment overrides, and validates the result.
func Load(path string, environ []string) (*Config, error) {
	return LoadWithSections(path, environ, nil)
}

// SectionLoader returns complete UI-owned public sections before validation.
// Local host declarations survive replacement; environment locks still win.
type SectionLoader func(*Config) (map[string]any, error)

// LoadWithSections reads the normal layers, then replaces owned sections before
// decoding and validating. This also permits startup with stale Git declarations.
func LoadWithSections(path string, environ []string, owned SectionLoader) (*Config, error) {
	return load(path, environ, owned, nil)
}

// LoadSupervisors loads the normal layers, followed by explicitly supplied
// render/run flag overrides. Only known host-local supervisor keys are allowed.
// This does not grant settings writers access to host-only keys.
func LoadSupervisors(path string, environ []string, final map[string]any) (*Config, error) {
	for path := range final {
		key, ok := Lookup(path)
		if !ok || !supervisorKey(path) || key.Scope != ScopeNode || !key.HostOnly {
			return nil, fmt.Errorf("config: %s is not a host supervisor setting", path)
		}
	}
	return load(path, environ, nil, final)
}

func load(path string, environ []string, owned SectionLoader, final map[string]any) (*Config, error) {
	k := koanf.New(".")
	declared := map[string]bool{}
	configured := map[string]bool{}
	defaultUpstreamDeclared := false
	var nodeLogFileLocked []string
	var nodeFile map[string]any
	if path != "" {
		b, err := os.ReadFile(path) //nolint:gosec // operator-selected node configuration file
		if err != nil {
			return nil, fmt.Errorf("config: read %s: %w", path, err)
		}
		raw, err := yaml.Parser().Unmarshal(b)
		if err != nil {
			return nil, fmt.Errorf("config: read %s: %w", path, err)
		}
		nodeFile = raw
		defaultUpstreamDeclared = declaresDefaultUpstream(raw)
		if values, ok := subMap(raw, "log"); ok {
			for _, leaf := range []string{"level", "format"} {
				if _, exists := values[leaf]; exists {
					nodeLogFileLocked = append(nodeLogFileLocked, "log."+leaf)
				}
			}
		}
		for _, section := range []string{"edge", "vip"} {
			if values, ok := subMap(raw, section); ok {
				for name := range values {
					configured[section+"."+name] = true
				}
			}
		}
		for section := range raw {
			declared[section] = true
		}
	}
	if err := k.Load(confmap.Provider(Defaults(), "."), nil); err != nil {
		return nil, fmt.Errorf("config: defaults: %w", err)
	}
	if path != "" {
		// Source declarations and effective values must belong to the same
		// original read. Empty delimiter preserves the parsed nested map.
		if err := k.Load(confmap.Provider(nodeFile, ""), nil, koanf.WithMergeFunc(mergeLayer)); err != nil {
			return nil, fmt.Errorf("config: read %s: %w", path, err)
		}
	}
	overrides, locked, err := envOverrides(environ, final)
	if err != nil {
		return nil, err
	}
	settingsPath := settingsFilePath(k, overrides, environ)
	var sections map[string]any
	localSections := map[string]any{}
	if owned != nil {
		// Decode only node identity and storage here: stale UI-owned section
		// declarations must not fail decoding before they can be replaced.
		var location struct {
			Node  Node        `koanf:"node"`
			Store StoreConfig `koanf:"store"`
		}
		nodeLayer := koanf.New(".")
		if err := nodeLayer.Load(confmap.Provider(k.Raw(), "."), nil); err != nil {
			return nil, err
		}
		if err := nodeLayer.Load(confmap.Provider(overrides, "."), nil); err != nil {
			return nil, err
		}
		if err := nodeLayer.Unmarshal("", &location); err != nil {
			return nil, err
		}
		base := Config{Node: location.Node, Store: location.Store, SettingsFile: settingsPath}
		sections, err = owned(&base)
		if err != nil {
			return nil, err
		}
		for section := range sections {
			if section != "upstreams" {
				return nil, fmt.Errorf("config: unsupported UI-owned section %q", section)
			}
		}
		// Read host fields from the original node document, before any stale
		// shared section can erase them or inject its own values. An absent
		// host field retains its schema default even when the public section
		// is malformed and will be replaced as a whole below.
		for _, key := range Schema {
			parts := strings.Split(key.Path, ".")
			if _, replaced := sections[parts[0]]; !replaced || PublicClusterKey(key) {
				continue
			}
			localSections[key.Path] = key.Default
			if parent, ok := subMap(nodeFile, parts[:len(parts)-1]...); ok {
				if value, present := parent[parts[len(parts)-1]]; present {
					localSections[key.Path] = value
				}
			}
		}
	}
	if settingsPath != "" {
		tree, err := readSettingsTree(settingsPath)
		if err != nil {
			return nil, err
		}
		defaultUpstreamDeclared = defaultUpstreamDeclared || declaresDefaultUpstream(tree)
		// Validate only authoritative file sections. Even malformed or unknown
		// keys in a UI-owned section are ignored as a whole, before decoding.
		checked := map[string]any{}
		for section, value := range tree {
			declared[section] = true
			if _, uiOwned := sections[section]; !uiOwned {
				checked[section] = value
			}
		}
		if _, err := flattenSettingsTree(settingsPath, checked); err != nil {
			return nil, err
		}
		if err := k.Load(confmap.Provider(tree, "."), nil, koanf.WithMergeFunc(mergeLayer)); err != nil {
			return nil, fmt.Errorf("config: settings file %s: %w", settingsPath, err)
		}
	}
	importPath := k.String("upstreams.importFile")
	if value, ok := overrides["upstreams.importFile"].(string); ok {
		importPath = value
	}
	if _, uiOwned := sections["upstreams"]; !uiOwned {
		if err := importUpstreams(k, path, importPath, defaultUpstreamDeclared); err != nil {
			return nil, err
		}
	}
	fileBytes, err := json.Marshal(k.Get("upstreams"))
	if err != nil {
		return nil, err
	}
	fileHash := fmt.Sprintf("%x", sha256.Sum256(fileBytes))
	for section, value := range sections {
		k.Delete(section)
		if err := k.Load(confmap.Provider(map[string]any{section: value}, "."), nil); err != nil {
			return nil, err
		}
	}
	// Host source and topology declarations survive replacement of the public
	// section. The later environment layer still has its original precedence.
	if err := k.Load(confmap.Provider(localSections, "."), nil); err != nil {
		return nil, err
	}
	// Supervisor collections replace whole lower values, including maps. Delete
	// before merging so an explicit empty map or list also clears the lower layer.
	for key := range overrides {
		if supervisorKey(key) {
			k.Delete(key)
			configured[key] = true
		}
	}
	if err := k.Load(confmap.Provider(overrides, "."), nil, koanf.WithMergeFunc(mergeLayer)); err != nil {
		return nil, fmt.Errorf("config: environment: %w", err)
	}
	for key := range final {
		k.Delete(key)
		configured[key] = true
	}
	if err := k.Load(confmap.Provider(final, "."), nil); err != nil {
		return nil, fmt.Errorf("config: supervisor flags: %w", err)
	}

	var cfg Config
	if err := k.Unmarshal("", &cfg); err != nil {
		return nil, fmt.Errorf("config: decode: %w", err)
	}
	cfg.NodeLogSource = &NodeLogSource{Baseline: cfg.Log, FileLocked: nodeLogFileLocked}
	cfg.supervisorConfigured = configured
	cfg.Upstreams.normalize()
	cfg.EnvLocked = locked
	cfg.Source = path
	cfg.SettingsFile = settingsPath
	cfg.FileRevision = fileHash
	for section := range declared {
		cfg.DeclaredSections = append(cfg.DeclaredSections, section)
	}
	sort.Strings(cfg.DeclaredSections)
	if cfg.Node.Name == "" {
		if h, err := os.Hostname(); err == nil {
			cfg.Node.Name = h
		} else {
			cfg.Node.Name = "kudurru"
		}
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// Validate checks every key against its metadata (enum, bounds, format
// and the shape of list and map values; shape.go), then the invariants
// the metadata cannot express. Errors name the key; the metadata ones are
// *FieldError.
func (c *Config) Validate() error {
	errs := c.validateSchema()
	errs = append(errs, c.validateStaticCluster()...)
	if err := c.ClientNames.ReversePTR.validate(); err != nil {
		errs = append(errs, err)
	}
	if err := c.ValidateStorageDirs(); err != nil {
		errs = append(errs, err)
	}
	if id := c.Store.Kube.ExpectedClusterID; len(id) > 128 || strings.IndexFunc(id, func(r rune) bool {
		allowed := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.'
		return !allowed
	}) >= 0 {
		errs = append(errs, errors.New("store.kube.expectedClusterID: use at most 128 ASCII letters, digits, hyphens, underscores or periods"))
	}
	if len(c.Listeners.DNS) == 0 {
		errs = append(errs, errors.New("listeners.dns: at least one listener is required"))
	}
	errs = append(errs, c.Listeners.validateTLS()...)
	errs = append(errs, c.Listeners.validateProxyProtocol()...)
	errs = append(errs, c.Listeners.validateDnstap()...)
	for path, value := range map[string]Duration{
		"listeners.limits.idleTimeout":     c.Listeners.Limits.IdleTimeout,
		"listeners.limits.quicIdleTimeout": c.Listeners.Limits.QUICIdleTimeout,
	} {
		if value < 0 {
			errs = append(errs, fmt.Errorf("%s: must not be negative", path))
		}
	}
	if _, ok := c.Upstreams.Groups["default"]; !ok {
		errs = append(errs, errors.New("upstreams.groups.default is required"))
	}
	errs = append(errs, c.Upstreams.validate()...)
	errs = append(errs, c.Tracing.validate()...)
	if err := c.ValidateManagedRootTopology(); err != nil {
		errs = append(errs, err)
	}
	if err := c.validateRootAnchorDriver(); err != nil {
		errs = append(errs, err)
	}
	errs = append(errs, c.Cache.validate()...)
	if _, err := c.DNSSEC.Validator(nil); err != nil {
		errs = append(errs, err)
	}
	if _, err := c.Response.Compile(); err != nil {
		errs = append(errs, err)
	}
	errs = append(errs, c.Blocking.validate()...)
	errs = append(errs, c.validateBlockPage()...)
	errs = append(errs, c.Branding.Validate())
	errs = append(errs, c.validateUnblockRequests()...)
	errs = append(errs, c.Querylog.validate()...)
	errs = append(errs, c.validateSinkSecrets()...)
	errs = append(errs, c.validateAudit()...)
	errs = append(errs, c.Database.validate()...)
	errs = append(errs, c.validateDHCP()...)
	errs = append(errs, c.validateSupervisors()...)
	errs = append(errs, c.validateDevices()...)
	if t := c.Listeners.Internal.TLS; (t.CertFile == "") != (t.KeyFile == "") {
		errs = append(errs, errors.New("listeners.internal.tls: certFile and keyFile must be set together"))
	}
	errs = append(errs, validateTSIGKeys(c.TSIGKeys)...)
	errs = append(errs, c.Listeners.API.validate()...)
	errs = append(errs, c.ExternalDNS.validate()...)
	if c.ExternalDNS.CRD.Enabled && c.Store.Driver != "kube" {
		errs = append(errs, errors.New("externalDNS.crd.enabled requires store.driver: kube"))
	}
	if c.ExternalZones.Enabled && c.Store.Driver != "kube" {
		errs = append(errs, errors.New("externalZones.enabled requires store.driver: kube (external zones are filled from Kubernetes objects)"))
	}
	if c.Auth.Kubernetes.Mode == KubernetesModeImpersonate && c.Store.Driver != "kube" {
		errs = append(errs, errors.New("auth.kubernetes.mode: impersonate requires store.driver: kube (it impersonates principals at the Kubernetes apiserver)"))
	}
	errs = append(errs, c.Auth.validate()...)
	errs = append(errs, c.Credentials.validate()...)
	for suffix, group := range c.Upstreams.Conditional {
		if _, ok := c.Upstreams.Groups[group]; !ok {
			errs = append(errs, fmt.Errorf("upstreams.conditional[%s]: unknown group %q", suffix, group))
		}
	}
	if _, err := c.Control.Rules(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// validateTSIGKeys checks that tsigKeys names are unique
// case-insensitively; the metadata requires a name, a supported algorithm
// and a secret file per key. The files are read when the DNS server
// builds its keyring.
func validateTSIGKeys(keys []TSIGKey) []error {
	var errs []error
	seen := map[string]bool{}
	for i, k := range keys {
		name := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(k.Name), "."))
		if name != "" && seen[name] {
			errs = append(errs, fmt.Errorf("tsigKeys[%d]: key %q is defined twice", i, k.Name))
		}
		seen[name] = true
	}
	return errs
}

// validate checks the cache durations.
func (c *Cache) validate() []error {
	var errs []error
	for _, d := range []struct {
		key string
		v   Duration
	}{
		{"cache.minTTL", c.MinTTL}, {"cache.maxTTL", c.MaxTTL}, {"cache.negativeTTL", c.NegativeTTL},
		{"cache.prefetch.window", c.Prefetch.Window}, {"cache.serveStale.ttl", c.ServeStale.TTL},
		{"cache.serveStale.answerTTL", c.ServeStale.AnswerTTL}, {"cache.serveStale.maxWait", c.ServeStale.MaxWait},
	} {
		if d.v < 0 {
			errs = append(errs, fmt.Errorf("%s: %s is negative", d.key, d.v))
		}
	}
	if c.MaxTTL > 0 && c.MinTTL > c.MaxTTL {
		errs = append(errs, fmt.Errorf("cache.minTTL (%s) exceeds cache.maxTTL (%s)", c.MinTTL, c.MaxTTL))
	}
	return errs
}

// validateTLS checks the doh and doh3 paths; the metadata requires an
// address and a certificate and key for every dot, doh, doq and doh3
// listener.
func (l *Listeners) validateTLS() []error {
	var errs []error
	for _, listeners := range [][]TLSListener{l.DoT, l.DoQ} {
		for _, listener := range listeners {
			if listener.ClientIDDomain != "" && !clientid.Domain(listener.ClientIDDomain) {
				errs = append(errs, errors.New("listeners: clientIDDomain must be a DNS suffix with room for an ID label"))
			}
		}
	}
	for _, listeners := range [][]HTTPListener{l.DoH, l.DoH3} {
		for _, listener := range listeners {
			if listener.ClientIDs && strings.HasSuffix(listener.Path, "/") {
				errs = append(errs, errors.New("listeners: client ID base path must not end with /"))
			}
		}
	}
	check := func(key string, i int, path string) {
		if path != "" && !strings.HasPrefix(path, "/") {
			errs = append(errs, fmt.Errorf("listeners.%s[%d].path %q must start with /", key, i, path))
		}
	}
	for i, x := range l.DoH {
		check("doh", i, x.Path)
	}
	for i, x := range l.DoH3 {
		check("doh3", i, x.Path)
	}
	return errs
}

// validateProxyProtocol enforces D56: every non-loopback PROXYv2 peer needs
// the shared secret. Entries that do not parse are reported by the DNS
// server when it builds the policy.
func (l *Listeners) validateProxyProtocol() []error {
	if l.ProxyProtocolSecretFile != "" {
		return nil
	}
	for _, entry := range l.ProxyProtocolFrom {
		entry = strings.TrimSpace(entry)
		var addr netip.Addr
		if pfx, err := netip.ParsePrefix(entry); err == nil {
			addr = pfx.Addr()
		} else if a, err := netip.ParseAddr(entry); err == nil {
			addr = a
		} else {
			continue
		}
		addr = addr.Unmap()
		if addr != netip.AddrFrom4([4]byte{127, 0, 0, 1}) && addr != netip.IPv6Loopback() {
			return []error{fmt.Errorf("listeners.proxyProtocolSecretFile is required when proxyProtocolFrom contains a non-loopback peer (%s)", entry)}
		}
	}
	return nil
}

// envOverrides maps KUDURRU_<SECTION>__<KEY>[_FILE]=value onto schema paths.
func envOverrides(environ []string, final map[string]any) (map[string]any, []string, error) {
	paths := lowerPaths()
	out := map[string]any{}
	var locked []string
	for _, kv := range environ {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || !strings.HasPrefix(name, EnvPrefix) || !strings.Contains(name, "__") {
			continue
		}
		rest := strings.TrimPrefix(name, EnvPrefix)
		fromFile := false
		if strings.HasSuffix(rest, "_FILE") {
			rest = strings.TrimSuffix(rest, "_FILE")
			fromFile = true
		}
		lower := strings.ToLower(strings.ReplaceAll(rest, "__", "."))
		path, known := paths[lower]
		if !known {
			return nil, nil, fmt.Errorf("config: environment variable %s does not match a settings key", name)
		}
		// Only a validated, explicitly supplied supervisor override may skip
		// parsing its lower environment value, including an overridden _FILE read.
		if _, replaced := final[path]; replaced && supervisorKey(path) {
			continue
		}
		if fromFile {
			b, err := os.ReadFile(value) //nolint:gosec // the operator names the file on purpose (KUDURRU_*_FILE)
			if err != nil {
				return nil, nil, fmt.Errorf("config: %s: %w", name, err)
			}
			value = strings.TrimSpace(string(b))
		}
		key, _ := Lookup(path)
		typed, err := coerceSupervisor(key, value)
		if err != nil {
			return nil, nil, fmt.Errorf("config: %s: %w", name, err)
		}
		out[path] = typed
		locked = append(locked, path)
	}
	return out, locked, nil
}

func coerce(t Type, v string) (any, error) {
	switch t {
	case TypeInt:
		return strconv.Atoi(v)
	case TypeBool:
		return strconv.ParseBool(v)
	case TypeStringList:
		if v == "" {
			return []string{}, nil
		}
		parts := strings.Split(v, ",")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		return parts, nil
	case TypeList, TypeMap:
		return nil, fmt.Errorf("list and map keys cannot be set from the environment; use the config file")
	default:
		return v, nil
	}
}

// Upstream group modes.
const (
	UpstreamModeForward   = "forward"
	UpstreamModeRecursive = "recursive"
)

// Defaults of a group's own fields. A group in a file or settings layer
// replaces the built-in group of the same name (mergeLayer), so the fields
// it leaves out are filled here; internal/upstream uses the same values.
const (
	DefaultUpstreamStrategy = "parallel_best"
	// DefaultUpstreamTimeout bounds one exchange with one server.
	DefaultUpstreamTimeout = 2 * time.Second
	// DefaultRecursiveTimeout bounds one recursive lookup; it stays below
	// the 5 s query deadline.
	DefaultRecursiveTimeout = 4 * time.Second
)

// normalize fills the fields a group left out with the values it runs
// with, so the effective configuration (dashboard, GET /settings, config
// show) matches what the upstream groups do.
func (u *Upstreams) normalize() {
	for name, g := range u.Groups {
		switch g.Mode {
		case UpstreamModeRecursive:
			if g.Timeout == 0 {
				g.Timeout = Duration(DefaultRecursiveTimeout)
			}
		default:
			if g.Strategy == "" {
				g.Strategy = DefaultUpstreamStrategy
			}
			if g.Timeout == 0 {
				g.Timeout = Duration(DefaultUpstreamTimeout)
			}
		}
		u.Groups[name] = g
	}
}

// validate checks what the group shape cannot: a forwarding group needs
// servers and a recursive group has none.
func (u Upstreams) validate() []error {
	var errs []error
	names := make([]string, 0, len(u.Groups))
	for n := range u.Groups {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		g := u.Groups[n]
		switch g.Mode {
		case UpstreamModeRecursive:
			if len(g.Servers) > 0 {
				errs = append(errs, fmt.Errorf("upstreams.groups[%s].servers: a recursive group asks the root servers itself; remove the servers or use mode forward", n))
			}
			if g.TracePropagation {
				errs = append(errs, fmt.Errorf("upstreams.groups[%s].tracePropagation: a recursive group asks the internet's authoritative servers, which must never receive trace ids", n))
			}
		case "", UpstreamModeForward:
			if len(g.Servers) == 0 {
				errs = append(errs, &FieldError{Path: "upstreams.groups[" + n + "].servers", Message: msgRequired})
			}
		}
	}
	if _, err := dnssec.NewExceptions(u.Recursion.NTAs(), time.Now()); err != nil {
		errs = append(errs, fmt.Errorf("upstreams.recursion.negativeTrustAnchors: %w", err))
	}
	if len(u.Recursion.TrustAnchors) > 0 {
		if _, err := recursor.ParseTrustAnchors(u.Recursion.TrustAnchors); err != nil {
			errs = append(errs, fmt.Errorf("upstreams.recursion.trustAnchors: %w", err))
		}
	}
	if _, err := u.Recursion.RootAnchorPolicy(); err != nil {
		errs = append(errs, err)
	}
	return errs
}
