# A query's journey

Every DNS query, on every transport, goes through the same fixed chain of
ten installed stages. A stage either answers (and the query goes no further), or
calls the next stage and may look at the answer on the way back. When the
chain returns, an observer records the outcome. This page walks that path.

Code: `internal/dnsserver` (transports), `internal/pipeline` (the chain and
the status taxonomy), `internal/stages/*` (one package per stage), and the
wiring in `cmd/kudurru/serve.go`.

```mermaid
flowchart LR
    I[ingress] --> ID[identify] --> C[control] --> P[postprocess]
    P --> A[authoritative] --> B[blocking] --> R[rewrite] --> K[cache] --> D[dnssec] --> U[upstream]
    U -. raw answer .-> D
    D -. validated raw answer .-> K
    K -. client copy .-> R
    R -. synthesized response .-> B
    B -. response .-> P
    P -. rebinding and final flags .-> L[log observer]
```

`postprocess` is a wrapper: it runs on the way back from the answering
stages. `upstream` stays terminal. The reserved `local` stage fits after
postprocess. `rewrite` wraps the raw cache so every hit receives the current
client policy before response blocking and rebinding checks.

## Before the pipeline: transports

| Transport | Implementation | PROXYv2 | TSIG |
|---|---|---|---|
| Do53 UDP | miekg/dns, one `SO_REUSEPORT` socket per CPU | yes | yes |
| Do53 TCP | miekg/dns, one socket per CPU | yes | yes |
| DoT | miekg/dns `tcp-tls`, one socket per CPU, ALPN `dot` | yes | yes |
| DoH (HTTP/1.1, HTTP/2) | `net/http`, GET `?dns=` or POST | no | yes |
| DoQ | quic-go, CID-routed socket group, ALPN `doq` | no | yes |
| DoH3 | quic-go HTTP/3, CID-routed socket group | no | yes |

On Linux, `listeners.sockets` controls UDP, TCP, DoT, DoQ and DoH3 reuse-port
groups (default: one socket per `GOMAXPROCS` CPU). Each DoT socket has its own
accept loop and uses the same reloadable TLS certificate owner. TLS/PROXYv2
wrapping, per-connection query and idle limits, and shutdown apply on every
socket. Other platforms bind one socket.

Each QUIC listener keeps an immutable group of at most 256 UDP sockets. A Linux
reuse-port BPF selector routes long and short headers by the unprotected
destination connection ID. Server-issued IDs keep one shard byte and 120 random
bits through migration; Retry and token protection work across the group. The
exclusive first bind is retained while enabling reuse-port, and any bind or
selector failure refuses startup. An accept failure closes the whole group
instead of removing a socket and changing kernel indices. There is one bounded
accept pump per socket. Existing application connection/worker caps remain
shared across the listener; the library's handshake limits apply per transport.

The pinned MIT-licensed quic-go v0.63.0 source in `third_party/quic-go` includes a
narrow path-manager fix: retain the active probing CID and retire it on the next
path switch. The upstream implementation lost that ownership when clearing
candidate paths, exhausting CID reservations after repeated migration even with
one socket. Original-file fingerprints and the focused regression test accompany
the replacement (D311).

DoH and DoH3 can also carry the credential of a [managed device](devices.md): in an
`Authorization` header or as one path component. A listener takes it when its `devices`
key is `allow` or `only`, and the separate devices listener on port 8443 takes nothing
else. The transport checks the form, keeps the ID and the digest in `Client.Device`,
and drops the text; the `identify` stage verifies it. Such a listener accepts no TLS
early data, because somebody on the way could replay it.

Every transport ends in one handler that stamps `Received` and a 5 s
deadline, runs the chain and writes the reply. DoH, DoQ and DoH3 give the
pipeline a fresh message ID, because their clients send ID 0.

DoH, DoQ and DoH3 verify TSIG against the original bounded wire before ID
adaptation. A transport-local signer retains the installed immutable keyring,
request MAC and original signature deadline. The pipeline receives verified key
metadata and an unsigned private working message. Final replies are padded,
signed with that original key/MAC, and checked again against the original
deadline; signed HTTP exchanges use `private, no-store`. Malformed framing,
unknown keys and invalid signatures are refused before pipeline entry. An
expired held exchange returns authenticated NOTAUTH/BADTIME without answer data.

This authentication does not issue native UPDATE/NOTIFY capabilities: encrypted
mutation requests still receive signed REFUSED. SQLite listeners capture the
original complete serving publication before verification and retain its
immutable keys through response emission; later messages capture independently.
Kubernetes captures the currently published stored/file keyring once before
verification, without inventing a complete serving lease. Until the startup
source is prepared, signed requests receive empty unsigned SERVFAIL while
unrelated unsigned DNS continues; a failed startup preparation remains
unavailable until restart. After a successful one, each node replaces the
published keyring when the stored source changes
([stored-key management](zones.md#captured-tsig-keys-and-stored-key-management)).
Explicit fixed-key mode retains its configured startup keyring. Opaque
mutable lookup providers fail closed on these transports because they cannot
pin an installed credential generation. Stored-key administration is the
separate `/api/v1/tsigkeys` command path, not part of this transport mount.

SQLite composition also captures a private root component from that same complete
publication before signature verification and query work. Each response consumes
its original finite output attempt under the Store's Static/Managed exclusion;
managed inputs additionally hold retirement exclusion. The callback includes the
actual native framed/socket write, HTTP headers/body and explicit flush, or DoQ
write and FIN. Transfer continuations capture from the same original component
and lifetime before pulling the next frame. They cannot renew a failed frame.
Original query, signature and validation deadlines survive encoding and queueing;
shared UDP writes cannot wait beyond the original bound. A successful local
flush or FIN remains an actual effect even if a later admission check reports an
error. It is not reset, replayed or presented as evidence of remote receipt.

Authoritative, local and mixed answers of an ordinary query are bound to the
publication that is served, not to the latest commit (D378): after a canonical
commit that the node has not published yet they are still sent, and once a
successor is published they are withheld, except that a query whose
publication was captured before the swap still gets its answer for up to one
second after the swap that replaced it, as long as it is among the last eight
replaced publications (`servedSuccessorGrace`, `Publisher.ServedWithin`, D395). Nothing
qualifies across a DNS-only (fenced) publication, and the DNS dependency and
anchor checks still apply at the handoff. Before D395 the queries in flight
across each publication (about one in a few thousand) got no reply at all.
Forwarded and policy-blocked ordinary
queries retain their original immutable policy across unrelated canonical
commits, including a published successor, while still requiring the original
dependency installations, anchor input and finite output attempt.
Only internal pipeline provenance permits this behavior; wire AA/AD bits do not.
An unavailable local zone may emit an empty SERVFAIL without claiming a data
generation. So may a query whose upstream was actually asked and failed or timed
out (D377): only the upstream stage's own unattributed `servfail_upstream` or
`timeout_upstream` refusal with no answer or authority records, nothing but OPT
in the additional section, AA clear, and the internal `UpstreamContacted`
evidence that at least one forwarder received the query or the native resolver
sent a query to at least one authority. The client gets that refusal instead of
waiting for its own timeout, also after a successor is published. A refusal
that the node produces without asking any server is not in this retained class:
a failed serving capture in the upstream stage, a refused native recursion or
cache admission, a query that ended before any server was tried, indeterminate
DNSSEC validation, a failed rewrite target and other failure-origin answers. As
an ordinary query response it follows the served-publication policy above: it
is sent while its publication is still served, including after an unpublished
commit and within the grace after a swap, and withheld after that. The same
holds for the
NOTAUTH that the transport sends for a failed TSIG check of an ordinary query
before any pipeline work: it binds its own message to the captured output, so
a client that sends a wrong or replaced key right after a commit reads BADKEY,
BADSIG or BADTIME instead of timing out. A TSIG refusal of an UPDATE or
NOTIFY keeps full data currency. A zone transfer (AXFR, IXFR, every
continuation message and every refusal of one, TSIG refusals included) keeps
full data currency too, except across transfer-neutral commits (D419): the
NOTIFY acknowledgment, the status projection of a primary zone that keeps its
name server addresses, and the driver's realignment of the zone's receipt
after it. Those change nothing a transfer is computed from, and they follow
every transfer and NOTIFY exchange; before D419 each withheld every transfer
answer until the node published again, so a secondary's transfer right after
a sync saw the connection close or time out. The store records which commits
were neutral (`Store.TransferNeutral`), and any other commit, or any
superseded dependency, still withholds the transfer at once.
Node-health replies of ingress and CHAOS identity replies of the control stage
also retain the original complete route during a failed settings preparation; their internal status
establishes provenance, not a canonical zone-data grant. These retained
responses cannot start a transfer continuation.
API dig keeps the complete generation check. Native recursion starts and runs
under the same retained recursive policy as a forwarded query (D377): a lookup
that arrives after an ordinary canonical commit, before the successor
publication is served, is resolved on its original lease instead of being
refused. The native cache keeps the complete generation check for its writes:
after such a commit each cache attempt is consumed without writing, exactly
like a superseded raw-cache fill, and the resolution continues. The answer is
the same, but the part of a lookup that is not already cached costs more
authority queries, since delegations and DNSSEC keys learned during it are not
remembered (TestNativeMutationSkippedWritesStillResolve: 18 to 60 instead of 6
to 13 for a cold validating lookup in its test world, within the 120-query
budget). Anchor retirement and loss of an installed dependency still refuse
recursion.

A native UPDATE's
own commit retires that generation, so its root command adapter issues a private
completion receipt for only the exact empty acknowledgment it returned. Final
pipeline binding refuses substituted messages, changed response codes, answer
data and transfers. Emission retains the original elected writer, dependency
installations, immutable keys, signature deadline and pre-command mode/retirement
attempt. This response permission cannot authorize another command or transfer
frame. A startup capture failure instead emits only an empty unsigned SERVFAIL,
with no baseline signer, under the original transport deadline through flush/FIN.

The guarded handler's bare `Resolve` method refuses answer export because it has
no synchronous serialization handoff. SQLite API dig captures its original
output attempt before pipeline work, retains its response and serving lease
through typed serialization into a bounded 4 MiB buffer, and writes the actual
HTTP status, headers, body and explicit flush inside that attempt. The original
five-second-or-earlier request bound and proof expiry constrain the write;
cancellation tightens the deadline and joins before resource release. Partial
output aborts, while an actual completed flush survives a later scope error.
Direct guarded handler calls without this HTTP handoff refuse answer export.
Raw-cache insertion and static restore have separate pre-acquisition attempts.
Native recursion retains that same original complete component and finite query
lifetime. Each acquisition captures an independent one-shot cache attempt before
network or nested lookup work. Validated response batches enter mode/retirement
exclusion before taking native cache locks; delegation, key, address and private
proof writes recheck expiry, deadline and flush epoch at the actual mutation.
Managed builders require this source and reject a foreign cache domain.
Installed edge-cache bypass still needs its own composition. Managed resolver
activation and automatic polling remain disabled until the remaining barriers
are complete. The output mount also protects already-published static
responses when a first managed transition is attempted through the actual driver.

Native listeners share host-only `listeners.limits` settings, applied separately
to each connection or listener at startup:

| Key | Default | Applies to |
|---|---|---|
| `maxTCPQueries` | `0` (unlimited) | Queries on one TCP or DoT connection |
| `quicMaxConns` | `0` (unlimited) | Concurrent connections per DoQ or DoH3 listener |
| `idleTimeout` | `10s` | Idle TCP, DoT and DoH connections |
| `quicIdleTimeout` | `30s` | Idle DoQ and DoH3 connections |

Zero durations select these defaults; negative values are rejected. Restart
to apply changes. For example, `listeners: {limits: {maxTCPQueries: 1000,
quicMaxConns: 256, idleTimeout: 30s, quicIdleTimeout: 1m}}` limits native
listeners without changing a separate dnsdist edge. A connection cap refuses
excess QUIC connections; HTTP/3 rejection during the handshake appears as the
QUIC application error rather than an HTTP response. QUIC peers may detect an
idle close later than the server, according to their timeout implementation.

### HTTP/3 discovery

Native DoH responses advertise `Alt-Svc: h3=":443"; ma=60` (using the actual
bound port) only while a matching DoH3 listener is running. Both listeners must
bind the same address and port, use the same certificate/key files, and share
the request path and client-ID policy. An alternative never changes the HTTPS
origin, path or client selector. Different ports, interfaces, certificates or
paths are not automatically advertised. Plaintext requests and requests carrying
forwarding headers receive no native advertisement; neither does a request whose
HTTPS authority port differs from the bound port.

For direct service, configure matching `listeners.doh` and `listeners.doh3`
entries and expose that port on both TCP and UDP. A bound listener cannot prove
reachability through a firewall or NAT; deployers must make both transports
reachable. Reverse proxies own their public HTTP/3 advertisement: strip or
replace backend Alt-Svc and advertise only their externally reachable endpoint.
This is especially necessary for proxies that omit forwarding headers while
preserving the backend port. No public route is inferred from proxy headers.

### Encrypted response padding

A DoT, DoH, DoQ or DoH3 request with EDNS version 0 and a PADDING option
receives zero-filled response padding following RFC 7830 and RFC 8467. The
transport captures negotiation before the pipeline changes EDNS, then pads a
detached reply immediately before writing. PADDING is the last EDNS option;
other options and DNSSEC flags remain intact. It never enters the shared cache
or changes the original request or signed credential evidence.

Replies target multiples of 468 DNS-message bytes, excluding TCP/QUIC length
prefixes and including any final TSIG trailer and MAC. If the next full block
exceeds the client's advertised payload limit, padding uses only the remaining
budget. If even the option cannot fit, the answer is retained without padding;
records are never truncated to make room. Advertised sizes below 512 mean 512,
and the DNS message ceiling remains 65,535 bytes. Signed DoT transfers keep
chained signatures, and signature refusals remain refusals. Plaintext UDP/TCP
and requests without a padding offer do not receive generated padding; inherited
padding is stripped from their unsigned response copies.

### Built-in HTTP query

On SQLite, `POST /dns/query` clones the complete lease already retained by HTTP
authentication. Root composition wraps that clone for the DNS pipeline, which
uses it without capturing another publication. Policy, committed zone records,
lists and resolver membership therefore come from the same installation as the
authorized HTTP request. CNAME and DNS64 subqueries inherit it. Missing, released
or canceled request ownership returns 503; the handler closes any response or
unused transfer before releasing its clone.

The caller-selected address and protocol remain synthetic diagnostic inputs.
They confer no verified TSIG identity, and the query log does not record them as
client traffic. Absolute data expiry is checked at execution time. Latency,
cache hits and remote DNS answers are current observations using the retained
resources, rather than historical answers frozen by the lease. Legacy Kubernetes
construction keeps its existing independent DNS capture.

### Who is the client? (PROXYv2)

When dnsdist fronts kudurru, the real client address arrives in a PROXYv2
header. kudurru trusts that header only from known peers, because the client
address decides policies, ACLs and the query log.

```mermaid
flowchart TD
    P(["UDP datagram or TCP/DoT connection"]) --> SIG{"starts with the<br/>PROXYv2 signature?"}
    SIG -- "no" --> PEER["client = transport peer"]
    SIG -- "yes" --> LIST{"peer listed in<br/>listeners.proxyProtocolFrom?<br/>(hosts, or CIDRs when<br/>a secret is set)"}
    LIST -- "no" --> DROP1["drop<br/>proxy_untrusted_peer"]
    LIST -- "yes" --> LOCAL{"LOCAL command?"}
    LOCAL -- "yes (no delegated identity)" --> PEER
    LOCAL -- "no" --> SEC{"secret file<br/>configured?"}
    SEC -- "yes" --> TLV{"TLV 0xE0 equals<br/>the secret?"}
    TLV -- "no" --> DROP2["drop<br/>proxy_unauthenticated"]
    TLV -- "yes" --> CMD
    SEC -- "no (only 127.0.0.1<br/>and ::1 may be listed)" --> CMD{"PROXY command"}
    CMD -- "PROXY, INET/INET6" --> HDR["client = address in the header<br/>ProxiedFrom = dnsdist"]
    CMD -- "AF_UNSPEC" --> PEER
    HDR --> CID{"TLV 0xE1 client ID or<br/>0xE2 device credential?"}
    CID -- "none" --> DONE(["pipeline"])
    CID -- "0xE1, a valid label and<br/>a secret is configured" --> ID["ClientID = the label"] --> DONE
    CID -- "0xE2, or 0xE1 in the form<br/>of a credential, with a secret" --> DEV["Client.Device =<br/>ID and digest"] --> DONE
    CID -- "no secret configured,<br/>bad value or twice" --> DROP3["drop"]
```

An edge that terminates DoT, DoQ, DoH or DoH3 sends the client ID it derived
from the server name or the URL path in TLV `0xE1` (D389). kudurru honors
it only next to a valid secret TLV from a listed peer; without a configured
secret even a loopback peer's ID TLV drops the query. The credential of a managed
device travels in the same way: from the header in TLV `0xE2`, which wins over
`0xE1`, and from the path in `0xE1`, where its form tells it from a client ID.

Dnsdist health checks use LOCAL without the query-rule TLV.
For LOCAL, Kudurru keeps the transport peer and applies no advertised identity.
The peer allowlist still applies. PROXY commands still require the shared secret.

Drops never reach the pipeline; they are counted in
`kudurru_dns_dropped_total{reason}`. A bad TSIG signature is answered with
NOTAUTH by the transport, also before the pipeline.

## The stages

| # | Stage | Question it answers | Can answer with | Status values |
|---|---|---|---|---|
| 1 | `ingress` | Is this query sane, and is the client within its rate? | TC=1 or silence over the UDP rate limit; NOTIMP for opcodes other than QUERY, NOTIFY and UPDATE; FORMERR; BADVERS; REFUSED for `ANY`; the `health.kudurru.internal.` TXT, with a third word `device` for a verified device | `blocked_rate_limit`, `dropped`, `refused_acl`, `special_domain` |
| 2 | `identify` | Which client groups, which policy? | never answers; verifies the credential of a managed device, attaches `Client.GroupIDs` and the policy decision | none |
| 3 | `control` | Is the message malformed, the client outside allowed networks, the device refused or over its limit, or the query type blocked? Then: does it ask for the version or the host name? | the CHAOS names `version.bind`, `version.server`, `hostname.bind` and `id.server`, or REFUSED for them with `control.answerIdentity: false` (D453); silence for malformed messages and for a source that shows many wrong credentials; REFUSED with EDNS EDE 18 for global admission rules and refused devices; SERVFAIL while the node cannot check a credential | `dropped`, `refused_acl`, `special_domain` |
| 4 | `postprocess` | What may this client receive? | captures response settings; on response unwinding, checks rebinding and finalizes AD/CD/DO on a private copy | `blocked_upstream` when rebinding protection refuses the answer; otherwise preserves the answering status |
| 5 | `authoritative` | Is the name in a local zone? | the zone's answer (AA), from the client's group view when the zone has one ([zones](zones.md#client-group-views-split-horizon)), REFUSED by the zone ACL, an AXFR/IXFR stream, SERVFAIL while unsynced, a DHCP lease record; for a forward zone it sets the upstream group and passes on; REFUSED with EDE 20 for RD=0 where it would pass on, with `control.nonRecursiveQueries: refuse` | `authoritative`, `refused_acl`, `servfail_unsynced`, `local_record` (DHCP lease records) |
| 6 | `blocking` | Is the name blocked for this client? | a block answer, a `$dnsrewrite` answer, a safe-search CNAME, a transferred RPZ action; after the next stages return, it checks CNAME targets and IPs in the answer | `blocked_list`, `blocked_exact`, `blocked_regex`, `blocked_cname`, `blocked_safesearch`, `blocked_rpz`, `local_record` (`$dnsrewrite`) |
| 7 | `rewrite` | What response does this client need? | configured rewrites, DNS64, AAAA filtering and NXDOMAIN handling; synthesis clears AD and obsolete proofs | `local_record` for configured rewrites; otherwise preserves source status |
| 8 | `cache` | Is the answer already known? | a cached, stale or prefetching answer | `cached`, `cached_stale`, `prefetch_refresh` |
| 9 | `dnssec` | Is the raw forwarded answer authentic? | validates proofs when enabled; SERVFAIL and EDE for bogus or indeterminate data | `dnssec_bogus` |
| 10 | `upstream` | Who knows the answer? | always answers (it is the last stage); recursive groups resolve from the root and validate DNSSEC | `forwarded`, `servfail_upstream`, `timeout_upstream`, `dnssec_bogus` |

The order puts the cheap and the certain first. Global [DNS controls](../../docs/deploy/dns-controls.md)
run before local, cached and upstream answers. Authoritative answers come
before ad blocking, so your own zones are exempt from ad blocking. Blocking comes before
the cache, so a block is never cached and one raw cached answer can serve clients with the same resolution context; blocking also wraps the cache, so cached answers are still inspected
on the way out.

kudurru recurses for queries with RD=0 too, so every filter applies to them, RPZ
included. With `control.nonRecursiveQueries: refuse` the control stage marks the
request (`Request.RefuseNonRecursive`) and the authoritative stage refuses it at
the point where local data ends, before the blocking and cache stages (D454). The
control stage cannot decide this itself: it does not know which names are local.
The packet cache of dnsdist keeps RD=0 and RD=1 apart, so neither gets the cached
answer of the other (`TestNonRecursiveQueriesLive`).

Eligible UDP requests resolve immutable client membership before prefix-rate
accounting. `ClientGroup.spec.rateLimitExempt` skips that accounting when any
group selected at the winning identification tier grants an exemption; disabled
or lower-tier groups do not contribute. Membership uses the request's original
policy/inventory publication and received time, then the normal identify stage
reuses it. Policy and schedule selection remain deferred until that stage.
Exempt requests create no prefix bucket and still pass DNS controls and ACLs.
Existing disabled-limiter, encrypted/TCP, loopback, configured-network and health
exceptions remain in force. A publication change affects newly captured requests.

A query with a device credential creates no prefix bucket either, also when it arrives
over UDP from an edge. The gate in `control` counts instead: a token bucket per device,
and 30 refused credentials a minute per source. Ingress asks `identify` to verify the
credential before it answers one of its built-in names; without a valid one the query
goes on to `control`, which refuses it.

### The whole decision as one flowchart

```mermaid
flowchart TD
    Q(["query"]) --> EX["captured membership / exemptions"]
    EX --> RL{"nonexempt UDP over<br/>the rate limit?"}
    RL -- "yes" --> SLIP["50 %: empty TC=1 answer<br/>50 %: silence"]
    RL -- "no" --> SAN{"supported opcode and shape,<br/>EDNS version 0?"}
    SAN -- "no" --> ERR["NOTIMP / FORMERR /<br/>BADVERS / REFUSED"]
    SAN -- "yes" --> SPEC{"health.kudurru.internal.?"}
    SPEC -- "yes" --> SPA["answer directly<br/>special_domain"]
    SPEC -- "no" --> ID["identify: device credential,<br/>groups + policy"]
    ID --> CTL{"malformed?"}
    CTL -- "yes" --> NONE["send nothing<br/>dropped"]
    CTL -- "no" --> ADM{"verified device, or no<br/>credential and allowed network?"}
    ADM -- "no" --> REF
    ADM -- "yes" --> OP{"QUERY?"}
    OP -- "NOTIFY / UPDATE" --> HANDLER["authorized protocol handler"]
    OP -- "yes" --> CHA{"CHAOS version or<br/>host name?"}
    CHA -- "yes" --> CHAON{"control.answerIdentity?"}
    CHAON -- "true" --> SPA
    CHAON -- "false" --> REF
    CHA -- "no" --> ZONE{"longest matching zone"}
    ZONE -- "primary / secondary zone" --> ACL{"queryAccess<br/>allows client?"}
    ACL -- "no" --> REF["REFUSED"]
    ACL -- "yes" --> SYNC{"snapshot synced<br/>(and fresh)?"}
    SYNC -- "no" --> SF["SERVFAIL, never NXDOMAIN<br/>servfail_unsynced"]
    SYNC -- "yes" --> HASLOCAL{"name served locally<br/>or fallback disabled?"}
    HASLOCAL -- "yes" --> AUTH["answer from the zone<br/>authoritative"]
    HASLOCAL -- "no, RD and recursion available" --> HINT
    HASLOCAL -- "no, recursion unavailable" --> REF
    ZONE -- "forward zone<br/>(the root '.' is one)" --> HINT["set the upstream group hint"]
    HINT --> BLK{"blocked for<br/>this client?"}
    BLK -- "yes" --> BA["block answer<br/>blocked_*"]
    BLK -- "no" --> C{"in the cache?"}
    C -- "fresh" --> CA["cached"]
    C -- "stale" --> ST["refresh or<br/>cached_stale"]
    C -- "miss" --> UP["upstream group"]
    UP --> VAL{"DNSSEC enabled?<br/>authenticate raw answer"}
    VAL -- "bogus / incomplete" --> FAIL["SERVFAIL + EDE"]
    VAL -- "valid / bypass" --> RAW["store raw answer and provenance"]
    RAW --> INS{"answer's CNAMEs or<br/>IPs blocked?"}
    CA --> INS
    ST --> INS
    INS -- "yes" --> BC["block answer<br/>blocked_cname"]
    INS -- "no" --> FIN["postprocess: finalize AD/CD/DO"]
    FIN --> OK["answer<br/>forwarded / cached / ..."]
```

The bootstrap creates a root forward zone `.` pointing at the `default`
upstream group, so in practice every name matches some zone: names in
primary zones are answered locally unless their optional
[fallback](zones.md#local-overrides-with-fallback) applies; everything else
takes the resolver branch. Fallback can use forwarding or native recursion.

## Three journeys

### A name on the internet, first time and second time

```mermaid
sequenceDiagram
    autonumber
    participant C as client
    participant P as ingress → identify → control
    participant A as authoritative
    participant B as blocking
    participant K as cache
    participant V as dnssec
    participant U as upstream
    participant R as 1.1.1.1
    C->>P: A example.org
    P->>A: request (+ groups, policy)
    A->>B: zone "." is forward → hint "default"
    B->>B: lists: no match
    B->>K: next
    K->>V: miss → one shared raw fetch
    V->>U: pinned resolver/trust plan
    U->>R: query (fresh ID, RD, ECS stripped)
    R-->>U: A 93.184.215.14, TTL 300
    U-->>V: raw answer and proofs
    V->>V: validate when enabled
    V-->>K: raw answer + security provenance
    K->>K: store, bounded by proof deadlines
    K-->>B: answer
    B->>B: inspect answer: IP not on a list
    B-->>C: answer (status forwarded)
    Note over C,K: the same query a minute later stops at the cache
    C->>K: A example.org
    K-->>B: TTL counted down, status cached
    B-->>C: answer
```

When the group is recursive (`mode: recursive`), steps 7 and 8 become a
walk from the root servers with DNSSEC validation
([recursive groups](upstreams-and-cache.md#recursive-groups)). The status is
still `forwarded`, the upstream is `default/recursive`, and the query log's
`dnssec` column records `secure`, `insecure` or `bogus`, for the cached
copy too.

### A blocked name

```mermaid
sequenceDiagram
    autonumber
    participant C as client 10.0.20.15
    participant I as identify
    participant A as authoritative
    participant B as blocking
    participant L as query log
    C->>I: A ads.example
    I->>I: group kids → Policy kids (lists ads, adult)
    I->>A: request + decision
    A->>B: forward zone "." → next
    B->>B: list dns/ads matches ||ads.example^<br/>no @@ exception in that list
    B-->>C: A 0.0.0.0, TTL 10 m, EDE 15 "dns/ads"
    Note over B,L: never reaches the cache or the upstream
    B--)L: status blocked_list, list dns/ads, rule ||ads.example^
```

### A local name that points outside

```mermaid
sequenceDiagram
    autonumber
    participant C as client
    participant A as authoritative
    participant Z as zone home.example.com.
    participant N as blocking → cache → upstream
    C->>A: A www.home.example.com
    A->>Z: lookup (longest suffix)
    Z-->>A: CNAME shop.example.net. (leaves the zone)
    A->>A: target in another local primary zone? no
    A->>N: RD set → sub-request for shop.example.net.
    N-->>A: A 203.0.113.7 (status forwarded)
    A-->>C: CNAME + A, AA cleared,<br/>status and upstream from the inner answer
```

A CNAME chase follows other local primary zones first, stops at 20 hops
(SERVFAIL on a loop), and returns only the partial chain when the client
did not set RD or the target zone refuses the client.

## Answer, error, or silence

What the client receives depends on the transport when a stage decides to
send nothing:

| Outcome | UDP | TCP / DoT | DoH / DoH3 | DoQ |
|---|---|---|---|---|
| an answer | datagram, truncated to the EDNS size | message | HTTP 200, `Cache-Control: max-age=<min TTL>` | stream |
| a drop (`ErrDrop`, rate limit) | nothing | connection closed | stream reset | `DOQ_REQUEST_CANCELLED` |
| a pipeline error | SERVFAIL | SERVFAIL | SERVFAIL | SERVFAIL |
| an unparsable message | miekg rejects it | miekg rejects it | HTTP 400/413/414/415 | `DOQ_PROTOCOL_ERROR` |

## Status values

Statuses below 16 mean the query was answered normally; 16 to 23 mean it
was blocked; 24 and above mean an error. The query log, the
`kudurru_dns_responses_total{status}` metric and the dashboard colors all
use this list (`internal/pipeline/status.go`).

| Class | Values produced today | Reserved, not produced yet |
|---|---|---|
| answered | `forwarded`, `cached`, `cached_stale`, `authoritative`, `local_record`, `prefetch_refresh`, `special_domain` | `retried`, `in_progress` |
| blocked | `blocked_list`, `blocked_regex`, `blocked_exact`, `blocked_cname`, `blocked_upstream`, `blocked_rpz`, `blocked_safesearch`, `blocked_rate_limit` | — |
| error | `refused_acl`, `dropped`, `servfail_upstream`, `timeout_upstream`, `servfail_unsynced`, `dnssec_bogus` | — |

`local_record` marks a configured policy rewrite, a `$dnsrewrite` rule or a
DHCP lease record. `blocked_upstream` marks an answer refused by rebinding
protection. `blocked_rpz` marks a transferred RPZ action; both store drivers evaluate RPZ
feeds ([block lists](block-lists.md#transferred-rpz-foundation)).

## What the stages read

No stage takes a lock or touches the store on the query path. Each one reads
an immutable value that something else swaps atomically:

| Value | Read by | Replaced by |
|---|---|---|
| zonecache snapshot: zones, the policy index, compiled lists | authoritative, identify, blocking | the zonecache rebuild after a store event or a list change ([configuration](configuration-and-store.md)) |
| captured route/trust plan and cache epoch | upstream, DNSSEC, cache | one atomic replacement on `upstreams.*` or `dnssec.*` reload |
| cache settings | cache | a reload of `cache.*` |
| blocking defaults, the blocking toggle | blocking | a reload of `blocking.*`; `POST /api/v1/dns/blocking` |
| rate limits | ingress | a reload of `ratelimit.*` |
| safe-search catalogue | blocking | the catalogue refresher |
| captured logging decision, sink and privacy | log observer and collector | the complete SQLite publication prepared from accepted `querylog.*`; legacy drivers adopt one immutable operational route |
| the verified devices, part of the policy index | identify | the same rebuild; on Kubernetes the watch of the device Secrets sets it off |
| limits per device | control | a reload of `devices.rateLimit.*` |

## DNSSEC and raw cache provenance

Recursive groups retain the native resolver's validation result through the raw
cache and final response flags. The forwarded-answer validator does not replace
recursive trust settings. Cache reuse is bounded by the returned TTLs and
signature deadlines. Each complete SQLite publication owns its recursive
resolver, so held requests keep their original root hints, validation settings
and recursive negative trust anchors. Recursive exceptions are configured at
`upstreams.recursion.negativeTrustAnchors`; they share bounded matching rules
with forwarded exceptions but have independent authority. Their absolute expiry
changes native and raw-cache scope and fences late fills without a reload.
Every recursive cached answer is conservatively bounded by the next active
recursive exception expiry, including after durable cache restore.

Validation defaults off; a forward zone can override the global setting.
The validator uses shipped IANA root anchors and explicit operator anchors,
with bounded proof queries on the captured route. NTAs expire absolutely,
including on cache hits. AD comes only from locally secure, unmodified data
with current proofs; CD bypasses validation in a separate cache context.
The cache retains raw proof material and validation metadata before response
personalization, and stale serving cannot outlive a proof deadline. A flush,
route/trust reload or NTA expiry fences detached cache insertions. Restarted
cache data rebinds only to an identical semantic context. See the
[operator runbook](../../docs/deploy/dnssec-validation.md).

## After the chain: the observer

When the chain returns, the log observer runs synchronously but never waits:
it updates the DNS metrics and makes a non-blocking hand-off of a
`QueryEvent` to the query log. The health name and the dashboard's built-in
dig are not logged. [Observability](observability.md) follows the event from
there. Complete SQLite requests retain the logging component from their
original DNS lease through observer emission. A settings change cannot enable
a held disabled request, redirect its sink, or replace its privacy transform.

## Not built yet

`local` (custom host records, `.local`/`.onion`/RFC 6303 answers) remains
reserved in `pipeline.Order`. [Response processing](../../docs/deploy/response-processing.md) implements
configured rewrites, DNS64, AAAA filtering, NXDOMAIN handling and rebinding.
Recursive upstream groups already answer RFC 6303 and special-use names and validate their answers. NSID is not implemented, and
the `epoch` in the health TXT is always `0`.

## DHCP lease records

Identification samples DHCP hostnames alongside the captured provider inventory,
and fills the lease MAC when that inventory has no MAC for the address and the
captured policy index has a `ClientGroup` `mac` matcher (D397); without such a
matcher the query reads no lease snapshot.
Alias and dependency queries retain those original names; a new client query
observes current lease names.

The authoritative stage can answer A/PTR records from committed in-memory
[DHCP lease snapshots](dhcp.md#lease-dns-and-policy-names). The optional hook
runs after the unsynced gate when no zone matches or the match is the
catch-all root forward zone. Specific configured zones and a primary root
retain precedence. It does not add a pipeline stage or modify zone contents.

### ClientGroup rate-limit exemptions

`ClientGroup.spec.rateLimitExempt: true` skips the UDP per-prefix limiter for
clients selected into that group. Global disabled, transport, loopback,
configured-prefix and health-name exemptions retain precedence. For other UDP
queries, ingress asks the normal identify stage to resolve the original
captured policy index and inventory snapshot early. The normal stage and
synchronous dependencies reuse the same membership, decision, source identity
and request time; DNS never reads the store for this decision.

The existing identification tiers apply: managed device, exact IP, MAC, longest
CIDR, hostname/name glob, client ID, catch-all CIDR, then default group. Any true value
among tied groups in the winning tier exempts; lower-tier or disabled groups do
not contribute. Exemption does not bypass message validation, DNS policy or
ACLs, and grants no authentication. Unmatched and non-exempt clients retain
the existing shared prefix budgets, slip/drop behavior and bucket bounds.

### QUIC connection-state synchronization

The pinned QUIC event loop publishes a migrated sender under its connection-state
mutex. Public state and address readers capture that same sender under the same
mutex, so an HTTP/3 request cannot observe a partially initialized replacement.
The independent send queue records permanent GSO refusal with an atomic flag;
capability readers retain the existing per-path fallback behavior. These local
changes complement CID retirement and leave routing, deadlines and socket counts
unchanged. Actual DoQ/HTTP3 migration tests exercise concurrent state/address
inspection on one original connection with one and three listener sockets.
