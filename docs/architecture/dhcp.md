# DHCP

kudurru can assign IPv4 addresses to the devices on your network. This page
shows how it assigns an address, where it keeps the leases, and how DHCP and
DNS operate together.

DHCP is optional and off by default. It operates on Linux, with the SQLite store
or on Kubernetes. kudurru does not support DHCPv6.

CAUTION: Two DHCP servers that use the same address range can give one address
to two devices. Stop the old server before you start DHCP in kudurru.

## Scopes

A scope is the configuration for one subnet: the address range, the router, the
DNS servers, the lease time and other options. A reservation gives a fixed
address to one MAC address.

Clients reach a scope in one of two ways:

- **Direct.** The node is on the same network as the clients.
- **Relay.** A router sends the requests to kudurru. kudurru accepts only the
  relays that you list. Kubernetes always uses a relay.

## How a client gets an address

```mermaid
sequenceDiagram
    participant C as Client
    participant K as kudurru
    participant D as Lease data
    C->>K: Discover
    K->>D: Hold an address for 1 minute
    K->>K: Is the address in use?
    K-->>C: Offer
    C->>K: Request
    K->>D: Save the lease
    K-->>C: Acknowledge
```

kudurru saves the lease before it confirms the address. If it cannot save the
lease, it does not reply, and the client tries again. DNS continues to operate.

Before it offers a new address, kudurru tests if a device already uses it. It
uses ARP on a direct network and ping through a relay. If a device answers,
kudurru does not use that address for 10 minutes and tries a different one. It
tries 3 addresses for each request. The test does not find a device that sleeps
or does not answer ping.

A lease has one of these states:

| State | Meaning |
|---|---|
| `offered` | kudurru holds the address for 1 minute. |
| `bound` | The client has the address until the lease expires. |
| `declined` | A different device uses the address. kudurru does not use it for 10 minutes. |

The default lease time is 12 hours. Clients renew a lease before it ends.

## Changes to the configuration

Some changes apply immediately, and some need a restart of the node.

| Change | SQLite store | Kubernetes |
|---|---|---|
| Address range, options, reservations | Immediately, if the dashboard manages the scope | Immediately |
| New scope, subnet, relays | After a restart | Immediately |
| Network interface, server address | After a restart | After a restart |

One owner controls each scope: the dashboard, a configuration file, or a Git
tool on Kubernetes. The dashboard shows a scope of a different owner as
read-only.

The dashboard refuses a change that conflicts with an active lease. It has no
function to delete a lease, because the client continues to use the address.

## DHCP and DNS

With `registerDNS`, kudurru answers DNS queries for the names and addresses of
clients with a lease (A and PTR records).

- The records are in the domain of the scope. They are not part of a zone, so
  transfers do not contain them.
- A zone that you configure for the same domain is stronger. Only the root
  forward zone lets these records apply. Use a separate domain for DHCP names.
- The name of a reservation is stronger than the name that a client sends.
- If two clients send the same name, the first one keeps it.
- The TTL is 30 seconds by default, and never longer than the lease.

Leases also help kudurru to identify clients. A client group can match the MAC
address or the host name of a lease. Refer to
[Policies and blocking](policies-and-blocking.md).

NOTE: Clients select their own names, and a device can copy a MAC address. Do
not use them as proof of identity.

<a id="persistent-state-and-transfer"></a>

## Where the leases are

With the SQLite store, each scope has its own database in the data directory of
the node. Leases stay after a restart. If you delete or rename a scope with
active leases, DHCP does not start until these leases end or you restore the
scope.

CAUTION: If a configuration file controls DHCP, an error in the start of DHCP
stops the full node. DNS is then not available. If the dashboard controls DHCP,
DNS continues and the dashboard shows the error.

CAUTION: Include the data directory in your backups. An export of the leases
does not contain the configuration of the scopes.

<a id="three-node-quorum-failover"></a>

## Failover with three SQLite nodes

Three nodes can share the leases. One node is the leader and answers the
clients. It confirms an address only after 2 of the 3 nodes save the lease.

| Situation | Result |
|---|---|
| One node stops | The other two select a leader and continue. |
| Two nodes stop | No client gets or renews an address. Existing leases stay valid until they expire. |

The clocks of the three nodes must be correct. A clock that is too fast can end
leases too early. This failover protects only DHCP. It does not copy the DNS
configuration.

<a id="kubernetes-store"></a>

## DHCP on Kubernetes

Scopes and leases are Kubernetes objects: `DHCPScope` and `DHCPLease`. One
replica answers the clients. The others watch the leases, and all replicas
answer DNS queries for the names of the clients.

```mermaid
flowchart LR
    C[Clients] --> R[Router with relay]
    R --> LB[LoadBalancer address]
    LB --> A[Active replica]
    A --> L[DHCPLease objects]
    L --> O[Other replicas]
```

If the active replica stops, a different replica continues with the same leases,
so clients keep their addresses. If the Kubernetes API is not available,
kudurru cannot save a lease and does not reply to clients.

## Do it

- [Set up DHCP on Linux](../guide/dhcp/README.md) or
  [on Kubernetes](../guide/dhcp/kubernetes/README.md)
- [Requirements and limits](../deploy/dhcp.md)
- [Scopes and options](../deploy/dhcp-configuration.md)
- [Leases and cutover](../deploy/dhcp-leases.md)
- [Failover](../deploy/dhcp-failover.md)

Engineering detail: [DHCPv4 and lease state](../../dev-docs/architecture/dhcp.md).
