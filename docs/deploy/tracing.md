# Query tracing

kudurru can send OpenTelemetry traces of DNS queries to a collector, for example Jaeger, Grafana Tempo or an OpenTelemetry Collector.
A trace shows how long each step of one query took. Tracing is off by default.

## Turn on tracing

1. Add this to the configuration of the node:

   ```yaml
   tracing:
     enabled: true
     endpoint: http://otel-collector:4318/v1/traces   # the path is used as written
     sampleRate: 1000        # traces per million queries: 0.1 % (default)
     slowThreshold: 250ms    # always keep slower queries; 0s turns the rule off
   ```

2. For a collector with a token, set `tracing.bearerTokenRef.file` and add the same path to `credentials.allowedFiles`.
3. Restart the node.

You cannot change these settings through the API. The [settings reference](/reference/configuration/#tracing.enabled) lists all of them.

## Check the result

Set `sampleRate: 1000000` on a test node, send some queries and look at the metrics:

```sh
curl -s http://127.0.0.1:9153/metrics | grep kudurru_tracing
```

`kudurru_tracing_traces_total{result="exported"}` must increase, and the collector must show traces of the service `kudurru`.
The query log shows the `trace_id` of each query with a trace that kudurru kept.

## Which queries get a trace

kudurru keeps a trace when one of these conditions is true:

- `sampleRate` selected the query.
- The query failed, for example because the upstreams did not answer or the DNSSEC validation failed.
- The query took `slowThreshold` or longer.
- The query came from a trusted dnsdist that traces it.

A node keeps at most 100 traces per second of failed and slow queries.
Traces contain the name only when `querylog.privacy` is `full` or `anonymize_client`. They contain the client address only with `full`.

## Continue a trace from dnsdist

dnsdist 2.1 or later can start the trace:

```lua
setOpenTelemetryTracing(true)
-- trace 0.1 % of queries and pass the trace id to the backends
addAction(ProbaRule(0.001), SetTraceAction(true, {sendDownstreamTraceparent=true}))
```

kudurru accepts the trace only from a peer in `listeners.proxyProtocolFrom` with the shared secret of `listeners.proxyProtocolSecretFile`.
It keeps all these traces, so select the sample in dnsdist. `tracing.acceptTraceparent: false` turns this off.
`kudurru edge` does not write these lines. Use your own dnsdist configuration.

## Continue a trace at an upstream

Set `tracePropagation` for a group of servers that you operate:

```yaml
upstreams:
  groups:
    internal:
      servers: [10.0.0.53]
      tracePropagation: true
```

Do not set it for public resolvers, because they then get your trace IDs. A recursive group does not accept it.

## When the collector is slow or down

DNS answers never wait for the collector. kudurru drops the traces that it cannot send, and does not send them again.
The label `result` of `kudurru_tracing_traces_total` shows the reason:

| Result | Meaning |
|---|---|
| `exported` | The collector accepted the trace. |
| `not_kept` | No condition was true. |
| `queue_full` | The queue of `tracing.queueSize` traces was full. |
| `export_failed` | The collector refused the traces or did not answer. The server log has the reason. |
| `tail_limited` | The node had more than 100 failed or slow queries in one second. |

<a id="what-tracing-costs-a-query"></a>

## Cost

With tracing on, each query takes about 3 to 5 microseconds more. A node with 50,000 queries per second uses about 0.15 CPU cores more.
