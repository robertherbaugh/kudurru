---
title: DNS for an office network
linkTitle: Office network
audience: Network admin
description: Plan several nodes, a virtual IP, zones and monitoring.
weight: 30
---

An office network needs DNS that continues when one host fails. Choose the setup first, then do the tasks below.

## Choose the setup

| You want | Use |
|---|---|
| One virtual IP, encrypted DNS and load balancing on three hosts | [Three hosts with a virtual IP](/deploy/compose-ha/). dnsdist and keepalived run in front of kudurru. |
| Changes in the dashboard that all nodes copy | [SQLite cluster](/deploy/sqlite-cluster/) |
| Kubernetes | [Kubernetes](/start/kubernetes/) |

Production use in a business or government needs a [commercial agreement](/enterprise/).
[What works where](/deploy/capabilities/) compares the setups.

## Checklist

1. Open the ports and make the secrets: [Ports and secrets](/deploy/ports-and-secrets/).
2. Install the nodes with the page of your setup.
3. Add the [license key](/guide/dashboard/license/).
4. Connect your sign-in provider: [Users and sign-in](/guide/dashboard/identity/).
5. Set the [upstreams](/guide/dashboard/upstreams/), with a route for each internal domain.
6. Add your [zones](/guide/dashboard/zones/), or import them with [`kudurru import bind`](/reference/cli/#kudurru-import-bind).
7. Make the [client groups](/guide/dashboard/groups/) and [policies](/guide/dashboard/policies/).
8. Connect Prometheus: [Metrics and alerts](/deploy/monitoring/).
9. Test the failure of one node before you change the DNS servers of the clients.

## More tasks

- Accept updates from DHCP servers or ACME clients: [Dynamic updates](/deploy/dynamic-updates/)
- Limit queries for each client network: [Client and query limits](/deploy/dns-controls/)
- Keep laptops on this DNS away from the office: [Managed devices](/deploy/devices/)
- Send the query log to ClickHouse or Loki: [Query-log sinks](/deploy/query-log-sinks/)
- Keep client data private: [Settings](/guide/dashboard/settings/)
