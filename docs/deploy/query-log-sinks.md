# Query-log sinks

Each node records its queries in a local database, which the dashboard reads.
With `querylog.sinks`, the nodes also send these queries to other systems.

| Type | Destination |
|---|---|
| `slog` | The log output of the server, one line per query |
| `clickhouse` | A table in [ClickHouse](#clickhouse) |
| `loki` | [Grafana Loki](#loki), one line per query |
| `dnstap` | A [dnstap](#dnstap) collector, for example DNS-collector or Vector |

A node can also [receive dnstap](#dnstap-listen) from a DNS server in front of it.

## Before you start

- You need the permission `settings.write`.
- Decide how much a destination can see. A sink gets the queries after `querylog.privacy` and `querylog.exclude.*`. It gets no queries of clients whose policy turns off the query log.
- Make a [credential](#credentials) that is only for this destination.

## Add a sink

`querylog.sinks` is a cluster setting. Change it in the dashboard, the settings file or `config.settings` in the Helm values.
A change applies without a restart.

```yaml
querylog:
  sink: sqlite            # the dashboard keeps its database
  sinks:
    - name: log-lines
      type: slog
    - name: warehouse
      type: clickhouse
      clickhouse:
        url: https://clickhouse.example:8443
        username: kudurru
        passwordRef: {file: /run/secrets/clickhouse-password}
```

Through the API, send the full list. A patch replaces the list and does not add to it:

```sh
kudurru api PATCH /settings --data '{"querylog":{"sinks":[{"name":"log-lines","type":"slog"}]}}'
```

- `querylog.enabled: false` stops every sink. With `querylog.privacy: nothing`, a sink gets no queries.
- You can have 8 sinks, but only one `slog` sink, and not together with `querylog.sink: slog`.
- `slog` lines have the level `info`. They need `log.level` `info` or `debug`.
- A new sink gets only new queries.

### Check the result

Send a DNS query from a client. A query with `kudurru query` or the dashboard does not reach the sinks. Then run:

```sh
kudurru api GET /querylog/sinks
```

Each node answers for its own sinks. `sent` must increase, and `errors` and `dropped` must stay at 0.

## Credentials

A sink names the place of a password, not the password:

| Form | Condition |
|---|---|
| `{file: /run/secrets/name}` | The path is in `credentials.allowedFiles` of the node. |
| `{env: NAME}` | The name is in `credentials.allowedEnvironment` of the node. |
| `{secretRef: {name: my-secret, key: password}}` | Kubernetes only. The Secret is in the namespace of kudurru and has the label `kudurru.io/query-log-sink: "true"`. |

CAUTION: A person with `settings.write` can send each of these credentials to any address.
Allow and label only credentials for these destinations.

For a file, set this in the configuration of each node and restart the node:

```yaml
credentials:
  allowedFiles:
    - /run/secrets/clickhouse-password
```

For a Kubernetes Secret, add the label:

```sh
kubectl -n kudurru create secret generic query-log-export \
  --from-literal=clickhouse-password='<password>'
kubectl -n kudurru label secret query-log-export kudurru.io/query-log-sink=true
```

- A value can have 64 KiB. For `caRef`, use a file with only the CA of the destination.
- After you change a password, the sink reads it again when the destination refuses the old one.
- After you change the CA file, change the sink or restart the node.
- Use `https`. With `http`, the password and the queries cross the network without encryption.

## ClickHouse

kudurru does not create the table. Create it one time, with a user that can insert rows:

```sql
CREATE DATABASE IF NOT EXISTS kudurru;

CREATE TABLE IF NOT EXISTS kudurru.queries
(
    ts           DateTime64(6, 'UTC'),
    id           UInt64,
    node         LowCardinality(String),
    proto        LowCardinality(String),
    client       String,
    client_name  String,
    client_group LowCardinality(String),
    domain       String,
    qtype        LowCardinality(String),
    qclass       UInt16,
    status       LowCardinality(String),
    status_class LowCardinality(String),
    rcode        LowCardinality(String),
    reply_type   LowCardinality(String),
    answers      UInt16,
    answer       String,
    latency_us   UInt64,
    upstream     LowCardinality(String),
    zone         LowCardinality(String),
    list         LowCardinality(String),
    rule         String,
    policy       LowCardinality(String),
    cname        String,
    dnssec       LowCardinality(String),
    ede          Nullable(UInt16),
    ecs          String,
    trace_id     String,
    flags        Array(LowCardinality(String))
)
ENGINE = MergeTree
PARTITION BY toYYYYMM(ts)
ORDER BY (node, ts, id)
TTL toDateTime(ts) + INTERVAL 90 DAY
SETTINGS non_replicated_deduplication_window = 1000;

CREATE USER IF NOT EXISTS kudurru IDENTIFIED BY '<password>';
GRANT INSERT ON kudurru.queries TO kudurru;
```

Then add the sink:

```yaml
querylog:
  sinks:
    - name: warehouse
      type: clickhouse
      batchSize: 5000                  # larger, less frequent inserts suit ClickHouse
      flushInterval: 5s
      clickhouse:
        url: https://clickhouse.example:8443
        database: kudurru              # default
        table: queries                 # default
        username: kudurru
        passwordRef: {file: /run/secrets/clickhouse-password}
        caRef: {file: /run/secrets/clickhouse-ca.pem}   # only for a private CA
```

- You can remove or add columns and change the engine, the sort key and the `TTL`. ClickHouse ignores a field without a column.
- kudurru sends `INSERT INTO <database>.<table> FORMAT JSONEachRow` with the settings below. The profile of the user must allow them:
  `date_time_input_format=best_effort`, `input_format_skip_unknown_fields=1` and `wait_end_of_query=1`.
- Keep `non_replicated_deduplication_window`. With it, ClickHouse ignores a batch that arrives two times.

If ClickHouse refuses a batch, the server log shows its error code:

| Code | Cause |
|---|---|
| 60 | The table does not exist. |
| 81 | The database does not exist. |
| 497 | The user cannot insert into the table. |
| 516 | The user name or the password is wrong. |

## Loki

```yaml
querylog:
  sinks:
    - name: logs
      type: loki
      loki:
        url: https://loki.example:3100
        tenant: home                   # X-Scope-OrgID; omit for a single-tenant Loki
        bearerTokenRef: {file: /run/secrets/loki-token}
        labels: {job: kudurru, site: home}
```

kudurru sends each batch with `POST <url>/loki/api/v1/push`. `tenant` becomes the header `X-Scope-OrgID`.
For Grafana Cloud, use `username` and `passwordRef` instead of the token.

| Part of the entry | Content |
|---|---|
| Stream labels | The fixed `labels`, `node` and `status_class` (`permitted`, `cached`, `blocked` or `error`) |
| Log line | The JSON record [below](#what-one-query-looks-like) |
| Structured metadata | `client`, `client_name`, `domain`, `qtype`, `status` and `trace_id` |

Do not add a label that has a different value for each query. Loki makes a stream for each value.

```logql
{job="kudurru", status_class="blocked"} | domain="ads.example.com"
{job="kudurru"} | client="192.168.1.20" | json | latency_us > 100000
```

Structured metadata needs Loki 3.0 or a newer version. If Loki answers 400 to every push, set `structuredMetadata: false`.

## dnstap

kudurru connects to the collector and sends Frame Streams:

```yaml
querylog:
  sinks:
    - name: tap
      type: dnstap
      dnstap:
        target: tls:collector.example:6000   # or unix:/run/dnstap/dnstap.sock, tcp:collector.example:6000
        caRef: {file: /run/secrets/collector-ca.pem}
        # certRef and keyRef: a client certificate for mutual TLS
        types: [client_query, client_response, auth_query, auth_response]
```

A message contains the question and the response code, but no answer records. It obeys `querylog.privacy`.
`tcp:` has no encryption.

CAUTION: With `raw: true`, the collector gets the full DNS messages and the real client addresses.
`querylog.privacy` has no effect on this sink. Only `querylog.exclude.*` and a policy that turns off the query log still apply.

Only the `admin` role can turn on `raw`, because it needs the permission `querylog.raw`. The audit log records the change.

<a id="dnstap-listen"></a>

## Receive dnstap from a front end

dnsdist or Unbound can answer from its own cache. With this listener, these queries also appear in the query log of the node.
Set it in the configuration of the node and restart the node:

```yaml
listeners:
  dnstap:
    - address: tcp:10.0.0.11:6000       # or unix:/run/kudurru/dnstap.sock, tls:0.0.0.0:6000
      allowFrom: [10.0.0.21, 10.0.0.22] # required for tcp:
      # identities: [edge-1, edge-2]    # only these senders; empty accepts any
      unforwardedIdentities: [edge-1, edge-2] # managed edges: only their own answers
      # ignoreClients: [10.0.0.11]      # e.g. kudurru's own address, see below
      # maxConnections: 16
```

| Front end | Setting |
|---|---|
| `kudurru edge run --dnstap-target tcp:10.0.0.11:6000` | Put the identity of the edge into `unforwardedIdentities`. The default identity is its server ID. |
| dnsdist or Unbound that also logs the queries it forwards | Do not list it there. kudurru then removes the duplicates, for which it needs the real client address and port. |
| Unbound behind kudurru | Put the address of kudurru into `ignoreClients`. |

These rows have the status `unknown`, because kudurru did not make the decision. A `dnstap` sink does not send them again.
Count the results with `kudurru_querylog_dnstap_frames_total` and `kudurru_querylog_dnstap_connections_total`.
The [settings reference](/reference/configuration/#listeners.dnstap) has all fields.

## When a destination is slow or down

DNS answers and the local query log never wait for a sink. Each sink has its own queue of `queueSize` queries.
When the queue is full, kudurru drops the new queries for this sink only. They stay in the local database.

- kudurru sends a batch again when the connection failed or the answer was 408, 429 or 5xx, at most `attempts` times.
- It drops a batch after a different error, or when no answer came before `timeout`.
- A second attempt can store a batch two times. Set `attempts: 1` to prevent this.
- When you change or remove a sink, or stop the node, the sink has 5 seconds to send its queue.

| Metric | Meaning |
|---|---|
| `kudurru_querylog_dropped_total{stage="sink",sink="<name>"}` | Queries that the sink lost. The alert `KudurruQuerylogDrops` uses it. |
| `kudurru_sink_sent_total{sink}` | Queries that the destination accepted |
| `kudurru_sink_errors_total{sink}` | Failed attempts |
| `kudurru_sink_queue_length{sink}` | Queries that wait. If this stays near `queueSize`, increase `batchSize`. |
| `kudurru_sink_last_success_timestamp_seconds{sink}` | Time of the last successful write |

The [settings reference](/reference/configuration/#querylog.sinks) has the defaults and the limits of each field.

## What one query looks like

`clickhouse` and `loki` send the same JSON object for each query. An optional field is missing when it has no value.

| Field | Type | Meaning |
|---|---|---|
| `ts` | string | time of the answer, RFC 3339 in UTC with microseconds, for example `2026-11-10T12:34:56.789012Z` |
| `id` | number | ID in the query log of this node |
| `node` | string | name of the node that answered |
| `proto` | string | `udp`, `tcp`, `dot`, `doh`, `doq` or `doh3` |
| `client` | string, optional | client address, as the privacy mode keeps it |
| `client_name` | string, optional | client name, or the daily pseudonym |
| `client_group` | string, optional | client group the query was attributed to |
| `domain` | string | query name in lower case without the trailing dot; `hidden` when the privacy mode hides names |
| `qtype` | string | `A`, `AAAA`, `HTTPS`, ...; `TYPE65280` for a type without a name |
| `qclass` | number | query class, 1 for `IN` |
| `status` | string | what the server did: `forwarded`, `cached`, `blocked_list`, `authoritative`, ... (the statuses of the query log) |
| `status_class` | string | `permitted`, `cached`, `blocked` or `error` |
| `rcode` | string | `NOERROR`, `NXDOMAIN`, `SERVFAIL`, ... |
| `reply_type` | string | `ip`, `cname`, `nodata`, `nxdomain`, ... |
| `answers` | number | records in the answer |
| `answer` | string, optional | summary of the first answer records; only under `querylog.privacy: full` |
| `latency_us` | number | time to answer, in microseconds |
| `upstream` | string, optional | upstream server that answered |
| `zone` | string, optional | local or forward zone that matched |
| `list` | string, optional | block list that decided |
| `rule` | string, optional | rule that decided |
| `policy` | string, optional | deciding policy, `namespace/name` |
| `cname` | string, optional | name in the CNAME chain that caused a block |
| `dnssec` | string | `secure`, `insecure`, `bogus`, `indeterminate` or `unknown` |
| `ede` | number, optional | extended DNS error code (RFC 8914) |
| `ecs` | string, optional | client subnet the query carried |
| `trace_id` | string, optional | trace ID in hex, when the query was traced |
| `flags` | list of strings, optional | those that were set of `rd`, `do`, `tc`, `ad`, `cd`, `cached`, `stale`, `prefetch`, `ecs`, `traceparent` |
