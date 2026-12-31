# Observability

This page explains what kudurru records, where it keeps the data, and what happens when a destination is away.
In all cases, a DNS answer does not wait for a record.

| Signal | The question that it answers | Where it is |
|---|---|---|
| Query log | Which client asked for what, and why did it get this answer? | `querylog.db` on each node |
| Metrics | How many queries, how fast, and how healthy? | Port 9153, for Prometheus |
| Health | Can this node take queries now? | Port 8081 |
| Traces | Where did one query spend its time? | An OpenTelemetry collector. Off by default |
| Audit trail | Who changed what? | The store, or a central database |

## The query log

```mermaid
flowchart LR
    Q["Answer sent"] --> W["Queue:<br/>10,000 queries"]
    W --> P["Remove excluded clients<br/>and names, apply the privacy mode"]
    P --> L["Live view"]
    P --> D[("querylog.db")]
    P --> S["Up to 8 additional<br/>destinations"]
    D --> C[("Central database<br/>(optional)")]
```

For each query, the log contains the client, the name, the status, the time and the upstream.
It also names the list and the rule that decided. The [query log page](../guide/dashboard/query-log.md) shows this information.

- **Load.** If the queue is full, kudurru drops the record and counts it. The client still gets its answer.
- **Privacy.** kudurru applies the privacy mode before it saves the query. You cannot get the removed data back.
- **Managed devices.** The log shows the name of the [device](devices.md), on every network.
  You can keep its address out of the log with `devices.recordAddress`.
- **Excluded clients.** A policy can keep the queries of its clients out of the log, the statistics and all destinations.
  The setting `querylog.exclude.clients` does the same without a policy.
- **Nodes.** Each node records the queries that it answered. **All nodes** in the dashboard asks each node.
  If a node does not answer, the result is not complete, and the dashboard tells you.

### How long kudurru keeps the data

| Data | Time |
|---|---|
| Each query | 30 days, or until the file has 10 GiB. You can change both values |
| Totals for each minute | 35 days |
| Totals for each hour | 400 days |
| Totals for each day | No limit |

The charts use the totals. For this reason, a long period loads quickly, and it remains after kudurru deletes the queries.
Statistics older than 24 hours need a [license key](licensing.md).

### Central database

With [PostgreSQL](../deploy/postgres.md), each node writes to its own file first and then copies the data.
When the database is away, the nodes keep the data and send it later.
A node keeps the records that it did not send, also after their usual time.

If a node stops for good, the leader completes its hourly and daily totals after 2 hours without data.

<a id="additional-sinks"></a>

### Additional destinations

kudurru can also send each query to log lines, ClickHouse, Loki or a dnstap receiver.
Each destination has its own queue. If one destination is slow, only its own records are lost, and a metric counts them.
Read [query log destinations](../deploy/query-log-sinks.md).

CAUTION: A dnstap destination with `raw: true` gets the query before the privacy mode applies.

## Query tracing

A trace shows the steps of one query, from dnsdist through kudurru to the upstream.
kudurru sends a trace when one of these conditions is true:

- dnsdist already traces the query.
- The configured sample selects the query.
- The query failed, or it needed 250 ms or more. For these traces, the limit is 100 each second.

If the collector is away, kudurru drops the traces and counts them. Read [query tracing](../deploy/tracing.md).

## Metrics

Each node, each dnsdist supervisor and each keepalived supervisor has its own metrics.
The labels never contain a client address, a query name or the name of a managed device.
Metrics thus stay small, and they contain no personal data.
[Monitoring](../deploy/monitoring.md) lists the alerts and the Grafana dashboard.

## Health

| Address on port 8081 | Meaning |
|---|---|
| `/healthz/startup` | The node has its configuration |
| `/healthz/ready` | The node can take queries |
| `/healthz/live` | The process works. The load has no effect on this result |
| `/healthz` | The state of each component |

A node is not ready while it loads its configuration, when a necessary component fails, or before a planned stop.
Kubernetes and the edge then send queries to other nodes.

An upstream that does not answer never makes a node not ready.
The node still answers for its own zones and from the cache. Without this rule, one failed upstream could remove all nodes.
A failure of the port for managed devices also never makes a node not ready.
A block list that failed to load also never makes a node not ready. `/healthz/ready` then answers `ready` and names the list on the next line.

These addresses need no sign-in. Permit port 8081 only for your probes.

## Audit

The audit trail records changes, refused requests and actions, for example a cache flush.
Each record has the time, the person or program, the action, the object and the result.
kudurru removes passwords, tokens and secrets from the record. It cannot find a secret in free text, for example in a description.

| Setup | Where the trail is | Who can read it |
|---|---|---|
| SQLite | In `state.db`. The record and the change are saved together | The node |
| Kubernetes | In `AuditLog` objects. Each replica sends its records there | Each replica |
| With a central database | In PostgreSQL | Each node |

- kudurru keeps the records for 400 days by default.
- It also writes each event as a log line with `"log":"audit"`.
- Each record contains a hash of the record before it. **Verify integrity** in the dashboard finds a changed record or a gap in this chain.
- On Kubernetes, you must create a key for the `AuditLog` objects. Without the key, the records wait on the replica.
- A change with `kubectl` does not go through kudurru. The audit log of Kubernetes records it.

The hash chain has limits. An administrator of the database can write a full new chain.
On Kubernetes, kudurru cannot find the removal of the oldest or newest `AuditLog` objects.
For a proof that is independent, send the log lines to a different system.

You need a license key to read the trail. The log lines do not need a key.
The [audit page](../guide/dashboard/audit.md) shows how to find and export an event.

Engineering detail: [Observability](../../dev-docs/architecture/observability.md).
