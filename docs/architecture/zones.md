# Zones and transfers

A zone is a part of the DNS name space for which kudurru is responsible. This
page shows the zone types, how kudurru finds an answer, and how a zone gets to
other DNS servers.

## Zone types

| Type | What kudurru does |
|---|---|
| `primary` | Answers from records that you manage in kudurru |
| `secondary` | Copies the zone from a different DNS server and answers from the copy |
| `forward` | Sends the names to an upstream group |
| `stub` | Finds the name servers of the zone and asks them directly |
| `external` | Makes records from Ingresses, Gateway routes and Services (Kubernetes only) |

A new installation has one forward zone, the root zone `.`. It sends all other
names to the group `default`.

Each zone name can exist only once. The SQLite store refuses a second zone with
the same name. On Kubernetes, the zone answers SERVFAIL until you delete one of
the two objects.

## Zones and record sets

A primary zone contains the settings, for example access and transfers. The
records are in separate objects, the record sets. Thus a team can own its
records and not the zone. A zone can limit the namespaces and labels that it
accepts.

If two record sets define the same name and type, kudurru uses the oldest one.
The other one shows `Duplicated`. Other records of that record set continue to
operate. A record outside the zone shows `OutsideZone`.

A record can have an end time, or you can turn it off. kudurru then does not
answer with it.

## How kudurru finds an answer

```mermaid
flowchart TD
    Q[Query] --> M[Zone with the longest matching name]
    M --> A{Is the client permitted?}
    A -- no --> R[REFUSED]
    A -- yes --> D{Is the zone data current?}
    D -- no --> S[SERVFAIL]
    D -- yes --> L{Does the name exist?}
    L -- yes --> Y[Answer, or no data]
    L -- no --> F{Is fallback on?}
    F -- no --> N[Name does not exist]
    F -- yes --> U[Blocking, cache and upstream]
```

- **The longest name decides.** `lab.home.example.com` is stronger than
  `home.example.com`.
- **Access.** By default, all clients can query a zone, and no client can
  transfer it. You can permit private networks, the name servers of the zone,
  or your own list of networks.
- **Data that is not current.** kudurru sends SERVFAIL and the status
  `servfail_unsynced`. It does not say that a name does not exist, because it
  does not know. On Kubernetes, a node can use its saved copy for 24 hours when
  the API server is not available.
- **Aliases.** A CNAME can point to a different local zone or to the internet.
  kudurru follows it and sends the full answer.
- **Blocking.** Block lists do not apply to a name in your zone.

### Local overrides

With `fallback`, a primary zone can answer some names of a public domain and
send all other names to the upstream group. A name that exists locally never
uses fallback, also when it has no record of the type in the query. Such a zone
is not complete, so transfers and NOTIFY are off.

<a id="client-group-views-split-horizon"></a>

### Different answers for client groups

A record can be for one client group only. That group gets the record instead of
the usual one. Other clients get the usual record, or the answer that the name
does not exist.

- A zone can have records for 16 client groups.
- If a client is in more than one of these groups, the first group in
  alphabetical order decides.
- Zones with DNSSEC signatures do not support this.
- Transfers, exports and integrations contain only the usual records.

<a id="external-zones-on-kubernetes"></a>

## Zones from Kubernetes objects

An `external` zone gets its names from Ingresses, HTTPRoutes, GRPCRoutes,
TLSRoutes and Services of the type `LoadBalancer`. kudurru reads these objects
and writes one record set for each. It never changes the source object.

It uses the external-dns annotations for the host name, the target and the TTL.
When a source goes away, its records go away. If kudurru cannot read a type of
object, it keeps the existing records and the zone shows `SourcesIncomplete`.

## The serial number

The SOA record of a zone has a serial number. Other servers use it to find
changes. kudurru increases it automatically when the records change. The new
serial is the current Unix time, or the previous serial plus 1 if that is
larger. A change that has no effect on the records does not change the serial.

## Send a zone to other servers

```mermaid
sequenceDiagram
    participant A as Administrator
    participant K as kudurru
    participant S as Secondary server
    A->>K: Change a record
    K->>K: New serial, new answers
    K->>S: NOTIFY
    S->>K: Which serial?
    S->>K: Transfer request over TCP
    K-->>S: Full zone
```

kudurru sends NOTIFY only after it answers with the new serial. If the
secondary server does not reply, kudurru tries again.

- Transfers use TCP or DNS over TLS. kudurru refuses a full transfer request
  (AXFR) over UDP.
- kudurru accepts incremental requests (IXFR). It answers with the full zone, or
  with the SOA record alone if the secondary server is current.
- With a TSIG key on the zone, the secondary server must sign each request.

<a id="secondary-copies"></a>

## Copy a zone from another server

Each node transfers a secondary zone itself and keeps a copy on disk. The SOA
record of the source controls the refresh, retry and expiry times. A NOTIFY from
the source starts a check immediately.

A failed transfer does not change the copy. The node continues to answer from
it until it expires. It then sends SERVFAIL and starts a new full transfer. A
restart does not extend the expiry time. One zone can have 1,000,000 records and
64 MiB of data.

A stub zone operates in the same way, but the node keeps only the addresses of
the name servers.

The zone page shows the state of the node that answers: serial, last
confirmation, expiry and errors. Other nodes can have a different state.

<a id="rfc-2136-on-kubernetes"></a>

## Dynamic updates

A DNS client can add and delete records in a primary zone with a signed UPDATE
message (RFC 2136). The zone gives each TSIG key the names and types that it can
change. An update cannot change records that you manage in kudurru. In a SQLite
cluster, a follower sends the update to the primary.

## What you can monitor

| Metric | Meaning |
|---|---|
| `kudurru_zone_serial` | The serial that the node uses |
| `kudurru_zone_transfers_total` | Transfers to other servers, with the result |
| `kudurru_secondary_available` | 1 when the node has a valid copy |
| `kudurru_secondary_expires_timestamp_seconds` | The time when the copy expires |
| `kudurru_stub_available` | 1 when the node has valid name servers for the zone |

## Do it

- [Zones and records](../guide/dashboard/zones.md)
- [Create a local name](../guide/local-dns/create-name.md)
- [Dynamic updates](../deploy/dynamic-updates.md) and
  [TSIG keys](../deploy/tsig-keys.md)

Engineering detail: [Zones and transfers](../../dev-docs/architecture/zones.md).
