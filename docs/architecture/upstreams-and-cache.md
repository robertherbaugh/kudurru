# Upstreams and the cache

A name that no local zone answers goes to an upstream group. This page shows
how kudurru selects the group, how it selects a server in the group, and when
it answers from the cache.

## Select the group

An upstream group is a named set of DNS servers. The group `default` must
exist. In a new installation it contains `1.1.1.1` and `9.9.9.9`.

```mermaid
flowchart TD
    Q[Query] --> F{Does its zone set a group?}
    F -- yes --> ZG[Group of the zone]
    F -- no --> P{Does the policy set a group?}
    P -- yes --> PG[Group of the policy]
    P -- no --> C{Is there a conditional rule?}
    C -- yes --> CG[Group of the longest domain]
    C -- no --> D[Group default]
```

The first result decides. A zone or a policy that selects `default` is the same
as no selection. If a selected group does not exist, the client receives
SERVFAIL. kudurru does not send the name to a different group, because this
can disclose internal names to a public server.

## Select a server

A group in the mode `forward` sends the query to its servers. It uses one of
these strategies:

| Strategy | What it does |
|---|---|
| `parallel_best` (default) | Asks 2 random servers at the same time and uses the first good answer. If both fail, it asks all the others. |
| `strict` | Asks the servers in your order. It uses the next server only when one fails. |
| `random` | Asks one random server, then the next. |
| `rtt_weighted` | Prefers fast servers. |

Each server has 2 seconds to answer, unless you change the timeout.

After 3 failures in sequence, kudurru puts a server into backoff. The backoff
starts at 2 seconds and increases to 1 minute. kudurru continues to use this
server, but only after all healthy servers. Thus a group always asks a server
before it fails. One good answer ends the backoff. SERVFAIL does not count as a
failure, because the server did answer.

The **Upstreams** page and the metric `kudurru_upstream_healthy` show the state
of each server.

### What the upstream server sees

kudurru makes a new query. It does not forward the address of the client. You
can permit this with EDNS Client Subnet (`upstreams.ecs.mode`). kudurru then
sends only the network, by default /24 for IPv4 and /56 for IPv6.

<a id="recursive-groups"></a>

## Resolve names without a forwarder

A group in the mode `recursive` has no servers. kudurru starts at the root
servers and follows the DNS tree to the servers of the domain. No single
provider then sees all of your queries.

- The first query for a name takes longer. Subsequent queries use the cache.
- The node needs access to port 53 (UDP and TCP) of all internet addresses.
- Each server receives only the part of the name that it needs.
- kudurru answers private names itself, for example `home.arpa`, `local`,
  `internal` and private reverse zones. It does not send them to the internet.
  A forward zone or a conditional rule can send them to your router.
- One lookup has a limit of 4 seconds and 120 queries. A lookup that uses all
  120 queries ends with SERVFAIL.

<a id="authority-dns-cookies"></a>

kudurru also protects these queries from forged answers. It uses random ports,
random letter case and DNS cookies. This needs no configuration.

## DNSSEC

| Type of group | Validation | Setting |
|---|---|---|
| `recursive` | On by default | `upstreams.recursion.dnssec` |
| `forward` | Off by default | `dnssec.enabled`, or the forward zone |

An answer has one of these results:

| Result | Client receives |
|---|---|
| Secure | The answer. The AD flag is on if the client asks for it. |
| Insecure: the domain has no signature | The answer, without the AD flag |
| Bogus: a signature is incorrect or missing | SERVFAIL and the reason, with the status `dnssec_bogus` |

A client that sets the CD flag receives the data without validation.

<a id="automatic-root-anchor-lifecycle-status"></a>

Validation starts from the root keys that are part of kudurru. SQLite nodes can
also follow a change of the root keys automatically. Refer to
[Root trust anchors](../deploy/managed-root-anchors.md).

## The cache

Each node has its own cache in memory. When many clients ask for the same name
at the same time, kudurru sends one query.

```mermaid
flowchart TD
    Q[Query] --> H{In the cache?}
    H -- no --> U[Ask the upstream group]
    H -- "yes, valid" --> A[Answer immediately]
    H -- "yes, expired" --> R{New answer in 1.8 seconds?}
    R -- yes --> N[Send the new answer]
    R -- no --> S[Send the old answer, TTL 30 seconds]
    A -. popular and almost expired .-> P[Refresh in the background]
```

| Setting | Default | Effect |
|---|---|---|
| `cache.maxEntries` | 200,000 | Number of answers. `0` turns the cache off. |
| `cache.minTTL`, `cache.maxTTL` | 5 seconds, 24 hours | Limits for the time in the cache |
| `cache.negativeTTL` | 5 minutes | Longest time for "does not exist" |
| `cache.prefetch.threshold` | 5 | Hits in 2 hours that make a name popular |
| `cache.serveStale.ttl` | 72 hours | Time that kudurru keeps an expired answer |

The old answer is useful when the internet connection fails. Names that your
clients used recently continue to operate. After a failed refresh, kudurru
sends the old answer immediately for the next 30 seconds.

### What is not in the cache

- Answers from local zones, and blocked answers
- Answers from a group other than `default`, unless you set `cache: true` for
  that group
- Errors, truncated answers, and answers with a TTL of 0

Answers from different groups stay separate. A client never receives a stored
answer from a group that its policy does not use.

### When the cache changes

The node saves the cache to disk each 10 minutes and when it stops. After a
restart, it uses this copy if it is less than 24 hours old. A change to the
upstream settings empties the cache. You can also delete one name or the full
cache of a node.

## When the upstream fails

| Situation | Client receives | Status |
|---|---|---|
| Servers send errors | SERVFAIL | `servfail_upstream` |
| No server answers in time | SERVFAIL | `timeout_upstream` |
| Validation fails | SERVFAIL | `dnssec_bogus` |
| Failure, and an expired answer is available | The expired answer | `cached_stale` |

<a id="metrics"></a>

## What you can monitor

| Metric | Meaning |
|---|---|
| `kudurru_upstream_errors_total` | Errors for each server: `timeout`, `network`, `refused`, `servfail` |
| `kudurru_upstream_request_duration_seconds` | Response time of each server |
| `kudurru_cache_requests_total`, `kudurru_cache_hits_total` | Cache lookups and hits |
| `kudurru_cache_evictions_total` | Entries that left the cache, with the reason |
| `kudurru_recursor_validations_total` | DNSSEC results of recursive groups |

## Do it

- [Upstreams](../guide/dashboard/upstreams.md): groups, conditional rules and
  the cache
- [DNSSEC validation](../deploy/dnssec-validation.md): validation, exceptions
  and errors
- [Tools](../guide/dashboard/tools.md): send a test query and empty the cache

Engineering detail: [Upstreams and the response cache](../../dev-docs/architecture/upstreams-and-cache.md).
