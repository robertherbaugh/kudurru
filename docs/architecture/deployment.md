# Deployment shapes

kudurru is one program that runs in different shapes. This page compares the shapes
and shows what happens when a part fails.

## The shapes

| Shape | Nodes that answer | Where you change the configuration | License key |
|---|---|---|---|
| [One container or Linux package](../deploy/docker.md) | 1 | On the node | Optional |
| One host with the dnsdist edge | 1, behind dnsdist | On the node | Necessary |
| [Static twins with a virtual IP address](../deploy/compose-ha.md) | All, behind dnsdist | In files that you copy to each host | Necessary |
| [SQLite cluster](../deploy/sqlite-cluster.md) | All | On the primary. The followers copy it | Necessary |
| [Kubernetes](../deploy/helm.md) | All replicas, 2 by default | On any replica, or with GitOps | Necessary for more than 1 replica |
| [Kubernetes, standalone](../deploy/helm.md#modestandalone) | 1 | On the node | Optional |

More than 1 node and the edge need a key. A free personal key covers 3 nodes.
[License keys](licensing.md) explains what happens without a key.

[Managed devices](devices.md) work with each shape. Laptops connect to port 8443 of a node, or to an edge or a reverse proxy.

## One node

![Shape A is one kudurru container with DNS on port 53 and the dashboard on port 8080. In shape B, dnsdist owns the DNS ports and sends each query to kudurru on the same host](diagrams/deploy-docker.excalidraw.svg)

One node needs only its data directory. The directory contains the configuration, the query log and the downloaded lists.

### What the edge adds

The edge is an optional container with [dnsdist](https://www.dnsdist.org/), a DNS load balancer. It has these functions:

- It distributes queries to more than one node, and it removes a node that does not answer.
- It receives encrypted DNS: DoT, DoH, DoQ and DoH3. A node can also do this without an edge.
- It can cache answers, but only when kudurru can prove that all clients get the same answer.
  This cache stays off on Kubernetes, with the default rate limit, and with rules for only some clients.
  The cache of each node always works.
- It drops the queries of a client that you [block at the edge](../../docs-site/content/reference/cli.md#kudurru-edge-block).

kudurru continues to see the address of the client, because dnsdist sends it with each query.
A node accepts this address only from the configured edge.

## Kubernetes

```mermaid
flowchart LR
    C["Clients"] --> S["DNS Service"]
    S --> E["dnsdist edge<br/>(optional)"]
    E --> A["Replica A<br/>(leader)"]
    E --> B["Replica B"]
    A --> K[("Kubernetes API:<br/>objects and Lease")]
    B --> K
    G["GitOps, kubectl"] --> K
```

Without the edge, the Service sends queries directly to the replicas.
Each replica reads the objects from the Kubernetes API and answers from memory.
A Lease selects the leader. The configuration needs no volume.

By default, the query log and the saved copy of the configuration go away with the pod.
You can add volumes, or keep the query log in [a central database](../deploy/postgres.md).

## Static twins

![Three hosts, each with keepalived, dnsdist and kudurru. Each dnsdist sends queries to all kudurru nodes. Host A has the virtual IP address](diagrams/deploy-compose-ha.excalidraw.svg)

Clients use one virtual IP address. keepalived gives this address to one host.
The dnsdist on that host sends the queries to all kudurru nodes, not only to its own node.

The nodes do not share data. Each node reads its own copy of the same files, so the API refuses changes with `503 read_only`.
After the first start, a change of a [cluster setting](configuration-and-store.md#who-owns-a-cluster-setting) in the files has no effect.

## SQLite cluster

One node is the primary and accepts changes. The followers copy its complete state every 5 seconds
and answer DNS from their own copy. A follower sends most object changes to the primary for you.
kudurru does not promote a follower automatically, because two primaries can make different changes.
This shape has no virtual IP address of its own. Give the clients the address of more than one node, or add an edge.

## What happens when a part fails

| Failure | What happens | What a client notices |
|---|---|---|
| The only node stops | No DNS from this node | No answers, if the client has no other DNS server |
| A node behind the edge stops | dnsdist removes it after 2 failed checks, about 2 seconds | Some queries are slow or fail for a moment |
| dnsdist stops on the host with the virtual IP address | The supervisor starts dnsdist again. After 3 failed checks, about 3 seconds, the address moves | A short interruption |
| The host with the virtual IP address stops | A different host takes the address after about 3 seconds | A short interruption |
| All kudurru nodes stop | No host keeps the virtual IP address | No answers |
| A Kubernetes replica stops | The Service sends queries to the other replicas | A short interruption for some clients |
| The leader stops | DNS continues. Downloads and status updates wait for a new leader | Nothing |
| The primary of a SQLite cluster stops | The followers continue to answer. Changes wait until the primary returns or you promote a follower | Nothing, if the client can use a follower |
| The Kubernetes API is away | DNS continues from memory. [A restart is different](configuration-and-store.md#when-the-store-is-away) | Nothing |
| The central database is away | Each node keeps its data and sends it later | Nothing |
| All upstreams are away | Local zones and cached names continue | Other names fail |

When a host comes back, it does not take the virtual IP address back. This prevents a second interruption.
An administrator can move the address with `kudurru vip rebalance`.

## A planned stop

When a node gets the signal to stop, it first reports that it is not ready. This state is `lameduck`.
The edge and Kubernetes then use other nodes, while the node continues to answer the remaining queries.
The default time is 2 seconds, and the Helm chart adds 5 seconds.
Thus you can upgrade one node at a time while the other nodes answer.
[Upgrade kudurru](../deploy/upgrade.md) gives the steps.

Engineering detail: [Deployment shapes](../../dev-docs/architecture/deployment.md).
