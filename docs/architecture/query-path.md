# The path of a query

Every DNS query goes through the same stages in the same order. This page
shows the stages, what each stage can answer, and the status that you see in
the query log.

```mermaid
flowchart LR
    T[Transport] --> I[Entry checks] --> G[Client group and policy]
    G --> Z[Local zones] --> B[Blocking] --> C[Cache] --> U[Upstream]
    U -. answer .-> C
    C -. answer .-> B
    B -. checked answer .-> T
```

No setting changes this order. The first stage that has an answer
ends the search. The answer then goes back through the earlier stages, and
these can change or refuse it.

## Transports

kudurru accepts plain DNS (UDP and TCP), DNS over TLS, DNS over HTTPS, DNS
over HTTP/3 and DNS over QUIC. All of them use the same stages. A query has
5 seconds to complete.

A [managed device](devices.md) uses DNS over HTTPS with a credential. The port
for devices, 8443, accepts only queries with a credential.

Two checks occur before the first stage:

- **Client address.** A dnsdist edge sends the address of the client in a
  PROXY protocol header. kudurru accepts this header only from the peers that
  you list. It drops the query when the peer or the shared secret is wrong.
- **TSIG signature.** kudurru refuses a query with an incorrect signature
  (NOTAUTH).

## The stages

| Order | Stage | What it does | Possible status |
|---|---|---|---|
| 1 | Entry checks | Applies the UDP rate limit. Refuses incorrect messages and the type `ANY`. Answers the health name. | `blocked_rate_limit`, `dropped`, `refused_acl`, `special_domain` |
| 2 | Identity | Checks the credential of a managed device. Finds the client groups and the policy. It does not answer. | none |
| 3 | Global controls | Refuses clients outside the permitted networks, devices with an incorrect credential, and query types that you block. Answers the version and host name queries. | `refused_acl`, `dropped`, `special_domain` |
| 4 | Local zones | Answers from your zones and from DHCP leases. | `authoritative`, `local_record`, `refused_acl`, `servfail_unsynced` |
| 5 | Blocking | Compares the name with the lists of the policy. Applies safe search and RPZ feeds. | `blocked_...`, `local_record` |
| 6 | Rewrites | Applies the rewrites of the policy and DNS64. | `local_record` |
| 7 | Cache | Answers from memory. | `cached`, `cached_stale`, `prefetch_refresh` |
| 8 | DNSSEC | Validates a forwarded answer, when you turn validation on. | `dnssec_bogus` |
| 9 | Upstream | Asks an upstream group, or resolves the name from the root servers. | `forwarded`, `servfail_upstream`, `timeout_upstream`, `dnssec_bogus` |

On the way back, kudurru does two more checks. Blocking examines the names and
addresses in the answer. Rebinding protection, when you turn it on, refuses an
answer with a private address (`blocked_upstream`).

## Why this order

- **Local zones come before blocking.** A block list cannot block a name in
  your own zone.
- **Blocking comes before the cache.** kudurru never stores a block in the
  cache. One stored answer can serve clients with different policies.
- **kudurru examines each answer from the cache again.** A new block list applies at
  once, also to names that are in the cache.

A new installation has a root zone `.` that forwards to the upstream group
`default`. Thus each name that no other zone contains goes to the upstream
stage.

## The rate limit

The rate limit is on by default. It applies only to UDP, because a sender can
forge the address of a UDP packet.

| Limit | Queries in one minute |
|---|---|
| One IPv4 or IPv6 address | 600 |
| One IPv4 /24 or IPv6 /64 network | 6,000 |
| One IPv6 /56 network | 12,000 |

Above the limit, kudurru answers half of the queries with an empty, truncated
reply. A real client then asks again over TCP, which has no limit. kudurru
drops the other half. Loopback clients have no limit. You can also exempt
networks and client groups. A managed device has its own limit instead.

[Client and query limits](../deploy/dns-controls.md) tells you how to change
the global controls.

## Status values

The query log, the dashboard and the metric
`kudurru_dns_responses_total{status}` use the same values.

| Status | Meaning |
|---|---|
| `forwarded` | An upstream group supplied the answer. |
| `cached` | The answer came from the cache. |
| `prefetch_refresh` | The answer came from the cache, and kudurru started to refresh it. |
| `cached_stale` | The answer is past its TTL, because the refresh failed or was slow. |
| `authoritative` | A local zone supplied the answer. |
| `local_record` | A rewrite or a DHCP lease supplied the answer. |
| `special_domain` | kudurru answered a name about itself, for example the health name. |
| `blocked_list` | A rule of a block list matched, or allow-only mode blocked the name. |
| `blocked_exact` | A name in a list that you typed, or in the starter list, matched. |
| `blocked_regex` | A regular expression matched. |
| `blocked_cname` | The answer contained a blocked name or address. |
| `blocked_rpz` | A rule of an RPZ feed matched. |
| `blocked_safesearch` | Safe search changed the answer. |
| `blocked_upstream` | Rebinding protection refused the answer. |
| `blocked_rate_limit` | The client sent too many queries. |
| `refused_acl` | An access rule refused the query. |
| `dropped` | The message was incorrect. |
| `servfail_upstream` | The upstream servers failed, or a necessary RPZ feed was not available. |
| `timeout_upstream` | No upstream server answered in time. |
| `servfail_unsynced` | The node does not have current data for its zones. |
| `dnssec_bogus` | DNSSEC validation failed. |

## When there is no answer

For a dropped query, kudurru sends nothing over UDP and closes the TCP or TLS
connection. For an internal error, it sends SERVFAIL.

A node that does not have its zones yet also sends SERVFAIL. It does not send
NXDOMAIN, because other resolvers store the message that a name does not exist.

When the client uses EDNS, a block and most errors include an extended DNS
error (EDE). The EDE gives the reason, for example the name of the block list.

## The query log

The node records a query after it has the answer. The client does not wait for
the log. Health checks and queries from the dashboard tools are not in the log.
Refer to [Query log](../guide/dashboard/query-log.md) to read one query, and to
[Tools](../guide/dashboard/tools.md) to send a test query.

Engineering detail: [A query's journey](../../dev-docs/architecture/query-path.md).
