# Clients, policies and blocking

Blocking in kudurru is per client. Two stages decide it: `identify` works out
who is asking and which policy applies, and `blocking` judges the name
against that policy's lists. Between them sit four kinds of object:

```mermaid
erDiagram
    ClientGroup ||--o{ ClientMatcher : "spec.clients[]"
    Policy }o--o{ ClientGroup : "clientGroupRefs"
    Policy }o--o{ BlockList : "blockListRefs (mode block)"
    Policy }o--o{ BlockList : "allowListRefs (mode allow)"
    BlockList }o--o{ ClientGroup : "optional clientGroupRefs scope"
    Policy }o--o{ CatalogueService : "blockedServices / blockedCategories"
    BlockList ||--|{ Source : "sources[]: url | inline | configMapRef | entries | rpz"
    ClientMatcher {
        string ip
        string cidr
        string mac "from the client inventory"
        string hostname "inventory, DHCP lease or reverse-PTR name"
        string nameGlob "pattern over the same names"
        string clientID "DoT/DoQ SNI, DoH path or PROXYv2 TLV"
    }
    Policy {
        int priority
        object schedule
        bool allowOnly
        string blockMode
        duration blockTTL
        string upstreamGroup
        bool safeSearch
    }
```

Code: `internal/policy` (the index, matching, merging, schedules),
`internal/stages/identify`, `internal/stages/blocking`, `internal/blocking`
(the compiled lists and the matchers), `internal/domainlist`,
`internal/unblock`, `internal/blockpage`, `internal/listdata/catalogue`.

![From a client address to a verdict: identify by tiers, collect the group's policies, merge them, then evaluate the name](../../docs/architecture/diagrams/policy-decision.excalidraw.svg)

## 1. Who is asking

The policy index is rebuilt (as part of the zonecache snapshot) whenever a
ClientGroup, Policy or BlockList changes. At query time `Identify` walks
**tiers** and stops at the first tier with a hit; only that tier's groups
are used. A client in an IP group and a CIDR group belongs to the IP group
only. Two groups that claim the same address in the same tier both apply
(and the index reports a `Tie`).

A [managed device](devices.md) never gets that far. Its credential names one
group, and nothing about the network it is on is looked at:

```mermaid
flowchart TD
    Q(["query"]) --> DEV{"credential of a<br/>managed device?"}
    DEV -- "valid" --> DG["the one group of the device<br/>(default when it is missing or disabled)"]
    DEV -- "not valid" --> DR["refused by control"]
    DEV -- "none" --> C["client address<br/>(after PROXYv2)"]
    C --> IP{"exact IP<br/>in a group?"}
    IP -- "yes" --> G["those groups"]
    IP -- "no" --> MAC{"MAC?"}
    MAC -- "yes" --> G
    MAC -- "no" --> CIDR{"longest matching<br/>CIDR prefix?"}
    CIDR -- "yes" --> G
    CIDR -- "no" --> HN{"hostname /<br/>name glob?"}
    HN -- "yes" --> G
    HN -- "no" --> CID{"client ID?"}
    CID -- "yes" --> G
    CID -- "no" --> CATCH{"a group with<br/>0.0.0.0/0 or ::/0?"}
    CATCH -- "yes" --> G
    CATCH -- "no" --> DEF["group default<br/>(if it exists)"]
```

An IPv6 client whose device is known (D467) is looked up with the IPv4
addresses of that device too: own exact IP, then linked exact IPv4, MAC, linked
IPv4 range, own IPv6 range, and the rest as above. See
[IPv6 clients](#ipv6-clients).

The MAC, hostname and client-ID tiers match only when something supplies that
identity for the client: the captured inventory (MAC addresses and names),
DHCP lease names and, when the inventory has no MAC for the address, the lease
MAC, the optional reverse-PTR lookup, or an opt-in encrypted
transport client ID. [Captured client identity](#captured-client-identity)
describes each source. Without one, a client is matched by exact IP, by CIDR,
or falls through to the catch-all.
The bootstrap `ClientGroup default` lists `0.0.0.0/0` and `::/0`, which is
how "default matches everybody" works.

## 2. Which policy applies

Every Policy attached to any of the client's groups is a candidate. The
index precomputes the merged result for each combination of scheduled
policies being on or off, so the query path only picks the right one.

```mermaid
flowchart TD
    G(["client's groups"]) --> CAND["candidates: policies attached to those groups<br/>sorted by priority (high first), then namespace/name"]
    CAND --> SCHED["drop policies whose schedule<br/>is not active at the query time"]
    SCHED --> ANY{"any left?"}
    ANY -- "no" --> DEFP{"Policy default<br/>exists and active?"}
    DEFP -- "yes" --> MERGE
    DEFP -- "no" --> NOF["no filtering at all"]
    ANY -- "yes" --> MERGE["merge in order"]
    MERGE --> R1["allowOnly: from the top policy only"]
    MERGE --> R2["blockMode, blockTTL, upstreamGroup,<br/>queryLog, safeSearch, safeSearchMode:<br/>first policy that sets a value wins"]
    MERGE --> R3["lists: allow lists of every active policy,<br/>then block lists and service lists of every<br/>active policy, de-duplicated; each list goes<br/>to the allow or block side by its own mode"]
```

A schedule is `{weekdays, start, end, tz}`. An `end` earlier than `start`
crosses midnight and belongs to the start day; `start == end` means 24 hours;
no weekdays means every day. A schedule that does not parse makes the policy
**always active** (it fails closed) and raises a diagnosis.

An effective `queryLog: false` keeps the client's queries out of the query log
and everything fed from it; unset means they are logged. The highest-priority
active policy that sets it wins, so a `true` overrides a lower `false`. See
[the query log pipeline](observability.md#the-query-log-pipeline). `rewrites`
are compiled into the decision in policy priority order and answered by the
`rewrite` stage with status `local_record`
([response processing](../../docs/deploy/response-processing.md)).

## 3. Is this name blocked?

The diagram below describes ordinary list evaluation. The transferred RPZ
adapter inserts ordered feed evaluation after explicit allow/allow-only and
before ordinary denies, rewrites and safe search. It uses one resolved response
for both RPZ and ordinary answer inspection; required unavailable feeds fail
closed. Both store drivers mount the adapter. On Kubernetes it binds the lists
of the request's own policy decision to the node's feeds. See
[transferred RPZ](block-lists.md#transferred-rpz-foundation) for that flow.

```mermaid
flowchart TD
    D(["policy decision on the request"]) --> AP{"a policy applies?"}
    AP -- "no" --> PASS["next stage, unfiltered"]
    AP -- "yes" --> UG["apply the policy's upstreamGroup<br/>(only over an empty or default hint)"]
    UG --> EN{"filters, and blocking<br/>enabled on this node?"}
    EN -- "no" --> PASS
    EN -- "yes" --> AL{"any allow list<br/>matches the name?"}
    AL -- "yes" --> UNT["next stage, untouched<br/>(no safe search, no answer check)"]
    AL -- "no" --> AO{"allowOnly?"}
    AO -- "yes" --> BLK17["block, EDE 17 Filtered"]
    AO -- "no" --> BL{"for each block list in order:<br/>a deny rule matches and that same<br/>list has no @@ exception?"}
    BL -- "yes" --> BLK15["block, EDE 15 Blocked"]
    BL -- "no" --> SS{"safe search on and the<br/>name is a search engine?"}
    SS -- "yes" --> SSA["CNAME to the safe host,<br/>resolved through the cache<br/>blocked_safesearch, EDE 4"]
    SS -- "no" --> NEXT["next stage (cache → upstream)"]
    NEXT --> RESP{"NOERROR answer: a CNAME or<br/>SVCB/HTTPS target, or an A/AAAA<br/>address, on a block list?"}
    RESP -- "yes" --> BLKC["block, blocked_cname"]
    RESP -- "no" --> OUT["the answer"]
```

Rules worth remembering:

- **Allow wins across policies.** An allow list of any active policy beats
  every block list of every active policy.
- **`@@` exceptions are per list.** An exception in list A does not cancel a
  match in list B.
- **The answer is checked too.** Up to 64 names and addresses from the
  answer are checked against the same lists (an allow match skips that
  item), so a CNAME into a tracker domain is blocked even when the asked
  name is clean. This also applies to cached answers.

### What a block looks like

The mode comes from the BlockList that matched (`spec.response`), else the
policy's `blockMode`, else `blocking.defaultResponse`:

| Mode | A / AAAA | Other types |
|---|---|---|
| `zeroIP` (default) | `0.0.0.0` / `::` | NODATA |
| `nxdomain` | NXDOMAIN (no SOA) | NXDOMAIN |
| `customIP` | the list's or the configured address | NODATA |
| `blockPage` | the block page addresses (zeroIP when none is set) | NODATA |
| `refused` | REFUSED | REFUSED |

A [managed device](devices.md) gets `zeroIP` in place of `blockPage`: the page has an
address of the home network, and it knows its visitors by their address.

A catalog service can set `response: nxdomain` (the category `browser-dns`:
`use-application-dns.net`, `mask.icloud.com`, `mask-h2.icloud.com`). When the
blocked question name belongs to such a service, `Catalogue.ResponseFor` makes
the answer NXDOMAIN after the mode is chosen, whichever list blocked it. A
block that comes from the answer (a CNAME target or an address) keeps the
chosen mode.

The TTL is the policy's `blockTTL`, else `blocking.blockTTL`, else 10
minutes. When the client sent EDNS, the answer carries EDE 15 (or 17 for
allow-only) with the list name as extra text. The query log records the
list (`namespace/name` or `service:<id>`) and the rule, which is how the
dashboard explains every block. The status is `blocked_regex` for a regex
rule, `blocked_exact` for an exact or suffix rule from a list made only of
inline entries, and `blocked_list` otherwise.

### Turning blocking off for a while

`POST /api/v1/dns/blocking {blocking: false, timer: 300}` disables blocking
until an absolute deadline. Complete SQLite stores canonical
`Kudurru.status.blocking` in its original authorized command and acknowledges
the matching complete serving publication. Static SQLite twins retain independent
local state and report `scope: "node"`; enrolled replication uses the complete
image, with its separate membership and transport requirements.

Kubernetes stores the release namespace's runtime state in the
`kudurru-runtime` ConfigMap annotation `kudurru.io/blocking-disabled-until`:
absent means enabled, `forever` means an indefinite disable, and otherwise the
value is an absolute RFC 3339 timestamp. A command retains its original bounded
request and checks authorization before reading and before a single
resourceVersion/UID-bound update (or create when absent). Conflicts are returned
without replay. Only a confirmed API-server result changes the local toggle;
a lost reply returns an unknown outcome, not a rollback or success.

Every replica reconciles this field through a bounded read once per second,
serialized with its local commands. The API reports `scope: "cluster"`, with
eventual cross-node observation rather than synchronous acknowledgment from
every replica. Restart and repeated reads preserve the original deadline.
The existing cache-flush observer runs when applied state changes. Before first
observation, DNS keeps blocking enabled; during an outage it retains confirmed
state and its absolute expiry, while unavailable runtime reads return 503.
Malformed state is refused rather than silently repaired. Kubernetes auditing
records the runtime action separately from the ConfigMap write; this path does
not claim SQLite's same-transaction identity and audit guarantees.

## Blocked services and safe search

The blocked-services catalog is a kudurru-authored JSON document embedded
in the binary (and optionally replaced from `blocking.catalogue.url`, which
the leader downloads and the other nodes pull over `:8082`, like a list).

- Each **service** compiles to a block list named `service:<id>`, in the
  same compiled snapshot as the BlockLists. A policy's `blockedServices`
  plus the services of its `blockedCategories`, minus `allowedServices`,
  are appended after its block lists.
- Each **search engine** has a safe host. With `safeSearch` on, a query for
  the engine's name is answered with a CNAME to the safe host (`strict` or,
  where the engine has one, `moderate`), and kudurru resolves the target
  itself so the client gets addresses in one answer.

## Allow and deny from the dashboard

The **Allowlist** and **Denylist** pages do not edit policies directly. They
write structured entries into four managed BlockLists, and a leader loop
keeps those lists attached to the right policies:

| List | Holds | Attached to |
|---|---|---|
| `ui-allow` / `ui-deny` | entries for everyone | every writable policy in the namespace |
| `ui-allow-<group>` / `ui-deny-<group>` | entries for one group | the policies that name that group |

Policies owned by files or integrations are never edited; they are reported
as skipped.

Attachment makes a list available to a policy; `BlockList.spec.clientGroupRefs`
restricts it to the captured winning membership of the query. These optional
namespace-local names form a set: any matching group permits the list, including
ties in the winning tier. Lower tiers and groups from another namespace do not.
The policy index copies this scope and filters list references before building
its immutable selection, including fallback decisions. Serving never reads the
store for scope, and a held request keeps its original complete publication.

General lists without this field remain unrestricted. Reserved
`ui-allow-<group>` and `ui-deny-<group>` names keep their exact group meaning for
legacy objects too; dashboard and unblock writers materialize that scope on the
list. Admission rejects an explicit scope that contradicts a reserved name.
`ui-allow` and `ui-deny` retain their everyone meaning. A shared policy can
therefore carry a group's allow or deny list without applying it to other groups.
Content and regex caches stay shared behind the scoped selection; cached raw
responses are inspected under the original request's selection.

## The block page and unblock requests

With `blockMode: blockPage`, a blocked web site resolves to the block page
listener. The page explains the block and lets the user ask for an
exception; an administrator approves it in the dashboard.

```mermaid
sequenceDiagram
    autonumber
    actor U as user (10.0.20.15)
    participant D as kudurru DNS
    participant BP as block page :80
    participant Q as query log / policy index
    participant S as store
    actor A as administrator
    U->>D: A ads.example
    D-->>U: A = blockPage.ipv4
    U->>BP: GET / (Host: ads.example)
    BP->>Q: why? query log tail (10 min), else re-evaluate the policy
    BP-->>U: "blocked by dns/ads: ||ads.example^" + request form
    U->>BP: POST /.kudurru/request (same origin, rate limited)
    BP->>S: Apply UnblockRequest ur-<HMAC(client, domain)> (Pending)
    A->>S: approve under original current proof and writer (scope, match, duration)
    S->>S: one SQLite transaction: entry, policy references, request decision
    Note over A,S: decide permission delegates only these derived effects#59; final credential and license checks
    Note over S,D: every node: list recompiles → new snapshot → allow list wins
    A->>D: the API flushes the name from this node's cache
    U->>D: A ads.example (after the old block TTL)
    D-->>U: the real address
```

- One request object exists per (client, domain): the name is an HMAC of
  both, so repeated submissions update one object. The client address is
  stored according to `querylog.privacy`.
- A leader janitor runs every minute: on SQLite its original elected writer
  atomically applies current canonical retention/expiry policy. Time-limited
  approvals expire (and
  their allow entry is removed), pending requests expire after 14 days, and
  decided requests are deleted after 30 days.
- The block page finds the reason in the query log first. Under the
  stricter privacy modes it cannot, and falls back to evaluating the policy
  for the client's address (which cannot see CNAME blocks).

Next: [Block lists](block-lists.md) shows how the lists behind all of this
are fetched and compiled.

## Captured client identity

The identify stage captures one immutable inventory snapshot before matching.
It supplies normalized MACs, hostnames and tags to the policy and modifier
engines. Group IDs are policy membership, not inventory tags. The fixed order
is managed device, exact IP, MAC, longest nonzero CIDR, exact hostname, hostname
glob, ClientID, catch-all CIDR, then default group. All matches within a tier join; in
particular, multiple MAC addresses cannot make group selection depend on order.
A known-empty inventory result stays empty for that query and its dependencies.

Inventory producers replace complete bounded batches off the DNS query path.
Observed and expiry timestamps describe the device observation, not a repeated
poll. The newest IP claim wins; equal-time conflicting claims are ambiguous.
Expired or removed claims do not expose an older device at a reassigned IP.
Failures retain the previous batch only until its existing expiry. The holder
is shared by integrations; queries never call a provider or perform PTR lookups.

When the captured inventory has no MAC for the source address and the captured
index has a `ClientGroup` `mac` matcher, the identify stage fills it from the live bound lease of the built-in DHCP server, read from
the committed in-memory lease snapshot (D397). Inventory MACs win; colliding
leases fill nothing; the lease MAC clears the inventory source, so a
source-bound private grant cannot match it. The lease snapshot is local to the
process: on Kubernetes every replica watches all leases, while on a SQLite
cluster only the node serving the scope has them, so another node answers the
same client without the lease MAC. The block page's `PolicyFinder` identifies
the client by its address, and an IPv6 client also by its linked IPv4 addresses
(D467); it does not apply this fill. `GET /inventory` presents the same
rule: it lists inventory devices and leases with each address's state
(assigned, expired, ambiguous, superseded or withdrawn) and never reads the
DNS path.

```mermaid
flowchart LR
    provider["Inventory producer"] --> batch["Validate complete source batch"]
    batch --> snapshot["Immutable IP ownership snapshot"]
    transport["Address and optional client ID"] --> identify["Capture inventory once"]
    snapshot --> identify
    dhcp["Current local DHCP names<br/>and lease MACs"] --> identify
    ptr["Bounded asynchronous PTR cache"] -. "only if no inventory/DHCP name" .-> identify
    identify --> tiers["D86 matching tiers"]
    tiers --> policy["Client policy"]
    identify --> modifiers["Client names and tags"]
```

### IPv6 clients

`internal/clientlink` finds the IPv4 addresses of the device behind an IPv6
client (D467, `clientNames.linkIPv6`, on by default, node setting with restart).

```mermaid
flowchart TD
    Q(["query from an IPv6 address"]) --> INV{"inventory knows<br/>the address?"}
    INV -- "yes" --> DEV["IPv4 addresses of that device"]
    INV -- "no" --> NB{"MAC in the copy of the<br/>neighbor table?"}
    NB -- "no" --> ASK["read the kernel; on a connected<br/>network, send a neighbor request<br/>and wait 100 ms at most"]
    ASK -- "no answer" --> NONE["not linked: own address only"]
    ASK -- "MAC" --> V4
    NB -- "yes" --> V4["IPv4 addresses of the MAC: inventory,<br/>DHCP leases of this node, neighbor table"]
    V4 -- "none" --> ARP["ask the connected networks for the<br/>exact IPv4 matchers of the index"]
    V4 --> SAME{"all addresses give<br/>the same groups?"}
    DEV --> SAME
    ARP --> SAME
    SAME -- "no" --> NONE
    SAME -- "yes" --> ID["Index.IdentifyLinked"]
```

- `Neighbors` copies the IPv6 and ARP table of the kernel every 10 seconds with
  an unprivileged netlink dump. A lookup of a known address reads memory only.
  Entries that the kernel removed stay for 24 hours, unless another MAC takes
  the address.
- The kernel does not know a new privacy address when its first query arrives:
  the device already has the MAC of this host, so it sends no neighbor
  solicitation. `probe` sends an empty UDP datagram to the discard port with a
  hop limit of 1, which makes the kernel ask. The answer to the query needs the
  same resolution. A device answers in a few milliseconds.
- Only addresses on a connected network with MAC addresses are asked for. A
  query from behind a router never waits and uses no try.
- A query waits 100 ms at most for the answer of its IPv6 address, and then 100 ms
  at most for its IPv4 address. A later answer counts for the next try.
- Bounds: 20 tries and 128 requests per second for the process, one try at a
  time for a device (a longer list of IPv4 matchers is asked for in parts), and a delay from 1 second that doubles to 10 minutes for a
  device that stays unknown. Requests without an answer occupy the kernel table,
  which has 1,024 entries by default. During a flood from forged addresses, a
  new address can be identified by its own address only.
- More than 8 IPv4 addresses on one MAC, or addresses in different groups, are a
  repeater or proxy ARP and link nothing.
- The neighbor table gives a MAC to IPv6 clients only. An IPv4 client gets one
  from the inventory or a lease.
- Each node knows its own neighbors. A dnsdist edge on another host does not
  pass a MAC on; the kudurru node itself must be on the segment.

### Optional reverse-PTR name fallback

`clientNames.reversePTR.enabled` opts the host into background name acquisition.
The operator must provide one to four unicast IP:port DNS servers and one to 32
client CIDRs in `networks`. These node settings are host-only and require restart;
API updates and null resets are refused. The default is disabled.

Identification samples the memory cache only when captured inventory and local
DHCP provide no name. A cold or expired lookup returns immediately and requests
background work through a bounded nonblocking queue. Two workers and 4,096 cache
entries are the defaults (limits: eight workers, 65,536 entries, 256 queued
addresses). Exact IP, MAC and nonzero CIDR matching retain higher precedence.
The resulting names and membership remain pinned to the original request and its
dependencies. PTR is an operator-selected DNS observation, never authentication.

Acquisition uses direct UDP with a single original timeout across configured
sources. Only a direct, unambiguous PTR target with matching ID/question/owner,
IN class and nonzero TTL is admitted. Truncated answers, CNAME chasing and invalid
hostnames are refused. Positive lifetime starts at acquisition and is capped by
`maxAge`; failed/negative acquisitions use `negativeTTL` backoff. No stale name is
returned while refreshing. Shutdown cancels and joins the fixed workers and
invalidates local observations. This source is independent of the resolver's
ordinary DNS cache and never uses system name resolution or the query pipeline.
