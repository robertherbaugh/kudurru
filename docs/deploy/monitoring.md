# Metrics and alerts

Collect the metrics of each node with Prometheus, show them in Grafana and get an alert when something fails.

## What kudurru gives you

| Source | Use |
|---|---|
| `http://<node>:9153/metrics` | Metrics for Prometheus |
| `http://<node>:8081/healthz/ready` | Readiness for load balancers. It needs no sign-in. |
| `deploy/grafana/kudurru-overview.json` | A dashboard for Grafana |
| `deploy/prometheus/rules.yaml` | Alert rules for Prometheus |

## Docker and Linux

1. In Docker, publish the port on an address that Prometheus can reach. The Compose file has the line `127.0.0.1:9153:9153` as a comment.
2. Add the node to the scrape configuration of Prometheus:

   ```yaml
   scrape_configs:
     - job_name: kudurru
       static_configs:
         - targets: ["10.0.0.11:9153"]
   ```

3. Load the content of `spec.groups` from `deploy/prometheus/rules.yaml` as a rule file.
4. Import `deploy/grafana/kudurru-overview.json` into Grafana.

## Helm

| Value | Result |
|---|---|
| `serviceMonitor.enabled` | A ServiceMonitor for the metrics |
| `podMonitor.enabled` | A PodMonitor for each pod. Use one of the two. |
| `prometheusRule.enabled` | The alert rules |
| `grafanaDashboard.enabled` | A ConfigMap with the dashboard for the Grafana sidecar |

The first three need the Prometheus Operator. With `edge.enabled`, each monitor also adds a PodMonitor for dnsdist and keepalived.

## Check the result

```sh
curl -s http://127.0.0.1:9153/metrics | grep kudurru_build_info
```

In Prometheus, the target is `UP`.

## Metrics of managed devices

| Metric | Shows |
|---|---|
| `kudurru_devices` | The number of [managed devices](devices.md) in each state |
| `kudurru_devices_listener_up` | 1 while the node accepts devices, 0 when the listener is off or cannot start |
| `kudurru_device_auth_total` | Queries with a credential, by the result of the check |
| `kudurru_device_rate_limited_total` | Refused queries of devices that are over `devices.rateLimit` |
| `kudurru_license_device_limit` | How many devices the license key covers. Active and disabled devices count. |

The alert rules do not use these metrics. No label contains the name of a device.

## Alerts that need an action

| Alert | What to do |
|---|---|
| `KudurruServfailRatio`, `KudurruUpstreamUnhealthy` | Check the [upstreams](../guide/dashboard/upstreams.md). For a recursive group, see [no answers](runbooks.md#recursive-group-gets-no-answers). |
| `KudurruClusterFenced` | See [an old primary returns](sqlite-join.md#reconnecting-an-old-primary). |
| `KudurruServingFromSnapshot`, `KudurruSnapshotStale` | See [the API server is not available](runbooks.md#cold-start-without-the-apiserver). |
| `KudurruCentralDatabaseDown`, `KudurruAuditSpoolDropping` | See [the central database is not available](runbooks.md#central-database-unavailable). |
| `KudurruEdgeBackendDown`, `KudurruVIPNoMaster` | Check dnsdist and keepalived on the page [Nodes](../guide/dashboard/nodes.md). |
| `KudurruBlocklistFailed` | Open **Diagnosis** and find `LoadFailed`. Correct the source that is not a text list, or use fewer regular expressions. |
| `KudurruProxyProtocolRejected` | dnsdist and kudurru do not have the same proxy secret. |

`KudurruQuerylogNearCap` uses the default size of 10 GiB. If you change `querylog.retention.maxDBBytes`, change the rule too.

The rules have no alert for the license. To get one, compare `kudurru_license_expires_timestamp_seconds` with `time()`.
The rules also have no alert for [root trust anchors](managed-root-anchors.md).
