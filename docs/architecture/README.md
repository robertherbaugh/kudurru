# How kudurru works

These pages explain what kudurru does with a query, a change and a failure, and why.
To do a task, use the [guides](../guide/README.md). For the terms, read [how kudurru decides](../guide/concepts.md).

![kudurru at a glance: clients on the left, the optional edge, one node with its pipeline and leader tasks, the store below and the internet on the right](diagrams/overview.excalidraw.svg)

## Five ideas behind the design

1. **One program, and all nodes are equal.** Each node answers DNS and serves the API and the dashboard.
   Some tasks, for example the download of block lists, run on one node only: the leader.
2. **The store holds the configuration.** On Kubernetes, the store is the Kubernetes API.
   On other systems, it is the file `state.db` of the node.
3. **A query never waits for the store.** Each node keeps a complete copy of the configuration in memory.
   It continues to answer from this copy when the store is away.
4. **The order of the steps is fixed.** You cannot change it.
   Thus the query log can always name the step that made an answer.
5. **Runtime data stays on the node.** Each node has its own query log and its own cache.
   A central database is optional.

## Where to read more

| Question | Page |
|---|---|
| What happens to one query? | [A query's journey](query-path.md) |
| How does kudurru find the rules for a client? | [Clients, policies and blocking](policies-and-blocking.md) |
| How does a block list get to each node? | [Block lists](block-lists.md) |
| Which server answers a forwarded query? | [Upstreams and the cache](upstreams-and-cache.md) |
| How does kudurru answer for its own names? | [Zones and transfers](zones.md) |
| How do devices get an address? | [DHCPv4 and leases](dhcp.md) |
| How does a laptop keep its policy away from home? | [Managed devices](devices.md) |
| How does a change become active? | [Configuration and the store](configuration-and-store.md) |
| What happens when a part fails? | [Deployment shapes](deployment.md) |
| Who can do what? | [Access](access.md) |
| What does kudurru record? | [Observability](observability.md) |
| How does kudurru work with Cloudflare, UniFi or a webhook? | [Integrations](integrations.md) |
| What does a license key change? | [License keys](licensing.md) |

The [list of ports](../deploy/ports-and-secrets.md) shows each listener and who uses it.

## Built and not built

These pages describe only what the program does now. This table shows the limits that people ask about most.

| Area | Built | Not built |
|---|---|---|
| Clusters without Kubernetes | Static twins, and one primary with followers | Automatic promotion of a follower, and a store with a quorum |
| Zones | Primary, forward, secondary and stub zones, NOTIFY, dynamic updates. On Kubernetes also external zones | DNSSEC signatures for your own zones, and catalog zones |
| Zone transfer to other servers | Full transfer | Incremental transfer. An IXFR request gets the full zone |
| DHCP | DHCPv4 on Linux | DHCPv6 |
| The agent for managed devices | Linux with systemd. Windows and macOS as a preview | An agent for phones |
| Integrations on Kubernetes | Cloudflare publication, UniFi clients and groups | Webhooks, UniFi records and writes to UniFi |
| Accounts on Kubernetes | Password sign-in, OIDC, API tokens, RoleBinding objects | Authenticator codes and account changes through the API |

Some functions depend on the store. [What works where](../deploy/capabilities.md) compares each shape
and explains each refusal.

## About the diagrams

In the drawings, blue is a client or a person, clay is kudurru, and purple is dnsdist or keepalived.
Yellow is a task of the leader. The gray boxes show stored data.

The engineering notes for contributors are in [dev-docs/architecture](../../dev-docs/architecture/README.md).
