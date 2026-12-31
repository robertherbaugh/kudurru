# Managed devices and the Kudurru Agent

A laptop leaves the house, and the DNS server stays at home. **Managed devices**
let such a machine use its owner's kudurru, with its own policy, wherever it is.
Two programs make that work: the server, which knows each device by a credential
instead of an address, and the **Kudurru Agent**, a service on the laptop that
keeps the system's DNS on that server.

This page follows the code. The wire format, the threat model and every limit
are in the [specification](../device-agent.md); how to run it is in the
[deployment documentation](../../docs/deploy/devices.md). The short page for
readers is [docs/architecture/devices.md](../../docs/architecture/devices.md).

```mermaid
flowchart LR
    subgraph laptop["laptop, anywhere"]
        direction TB
        prog["programs"] --> os["resolver of the system"]
        os --> stub["Kudurru Agent<br/>stub on 127.0.0.55:53"]
        icon["icon, window, CLI"] -->|"local socket or pipe"| stub
    end
    subgraph node["kudurru node"]
        direction TB
        dl["devices listener :8443<br/>/dns-query and /kudurru-agent/v1"]
        chain["pipeline<br/>identify, control, ..."]
        svc["ee/devices<br/>enroll, config, status, rotate, leave"]
        reg[("devices and tokens<br/>in the store")]
        seen[("last seen, reports<br/>local.db")]
        dl -->|"DNS"| chain
        dl -->|"agent API"| svc
        svc --> reg
        reg -->|"publication"| chain
        svc --> seen
        chain --> seen
    end
    stub -->|"DoH, with the credential<br/>of the device"| dl
    stub -.->|"DoH through an edge or a proxy"| edge["dnsdist, ingress"]
    edge -.-> chain
    admin["dashboard, CLI"] -->|"/api/v1/devices"| svc
```

Code, server: `internal/devicecred` (credentials), `internal/deviceproto` (the
protocol, shared with the agent), `internal/policy/device.go` (verification and
the device tier), `internal/devicegate` (rate limits), `internal/devicestatus`
(last seen and reports), `internal/devicetls` (certificate and pins),
`ee/devices` (enrollment, administration, the agent API) and
`cmd/kudurru/*device*.go` (the listener and one backend per store). Code, agent:
[`ee/agent`](../../ee/agent/README.md).

## Three rules

1. **An enrolled device never depends on a license.** `ee/devices` checks the
   key where a device is added. Verification, admission, the listener and the
   status are outside of `ee/` and import neither it nor `internal/license`
   (`TestDevicePathImportsNoLicense`).
2. **"Protected" is a proof.** The agent says so only when the server confirmed
   the credential of this device, and a query of the system has arrived at the
   stub.
3. **The server gives settings, never orders.** Its answers are a closed list of
   fields. There is none that runs a program, downloads something or names a
   path, and the agent refuses an unknown field.

## What is stored where

| Data | Place | Leaves the node |
|---|---|---|
| `Device`: name, state, group, digest of the credential | the object store, a private kind like TSIG keys; on Kubernetes a Secret per device | to followers with the image |
| `DeviceToken`: digest of an enrollment link, its uses and expiry | the same | the same |
| Settings of the agent: fail mode, pauses, internal names | `ClientGroup.spec.devices` | the same |
| Endpoints and switches | cluster settings `devices.*` | the same |
| Last seen, address, report of the agent | memory, saved in `local.db` every 5 minutes | only as an answer to another node |
| The credential itself | the laptop, readable by the service only; with DPAPI on Windows | never |

Neither kind appears in `kudurru get`, an export or a generic API route: the
dashboard, the CLI and `/api/v1/devices` are the only ways to them
(`api/runtimekinds`).

## Enrollment

An administrator gets a link, `kudurru-agent://enroll#…`. It holds the endpoints
with their pins and a token. The agent makes its credential itself and sends
only the digest, so the server never sees the secret before the first query.

```mermaid
sequenceDiagram
    autonumber
    participant A as Kudurru Agent
    participant N as node (devices listener)
    participant S as ee/devices
    participant O as store
    A->>A: read the link, make a credential,<br/>save it as a draft
    A->>N: TLS: pin or public certificate
    A->>N: GET /hello, with the token
    N-->>A: instance, protocol, time
    A->>A: is it the instance of the link?
    A->>N: POST /enroll: token, digest, facts of the machine
    N->>S: limits of the source, then the command
    S->>O: one transaction: token, repeated?, uses,<br/>license, device, audit event
    O-->>S: committed
    S->>S: wait until this node serves the device
    S-->>A: settings of the agent, or "pending"
    A->>N: probe: TXT health.kudurru.internal., with the credential
    N-->>A: "node epoch device"
    A->>A: steer the DNS of the system to the stub
```

- The checks run in a fixed order, and a **repeated request comes before uses
  and expiry**. An agent that lost the answer sends the same request again and
  gets the same device; the token is not charged twice.
- The answer waits for the publication on the node that was asked, so the first
  query of the laptop succeeds there.
- With approval the device is `pending`: it has no DNS from this server until an
  administrator confirms it. With browser enrollment there is no token; the
  person signs in to the dashboard and types a code that the agent shows.
- DNS is steered last. A wrong link never costs anybody their DNS.

## A query of a device

The credential comes in the `Authorization` header, or in the path for native
profiles of an operating system. The transport keeps its ID and digest and drops
the rest. Verification happens in the pipeline, against the same immutable
policy index that then selects the group, so a revocation applies to the first
query after its publication, also on a connection that is already open.

```mermaid
flowchart TD
    H(["DoH or DoH3 request"]) --> E{"credential?"}
    E -- "none, listener for devices only" --> F403["HTTP 403"]
    E -- "none" --> NORMAL["an ordinary client"]
    E -- "broken form" --> F403
    E -- "well formed: header, path,<br/>or PROXYv2 TLV from an edge" --> V{"identify: ID and<br/>digest known?"}
    V -- "no" --> U["device-unknown"]
    V -- "expired after a rotation" --> X["device-expired"]
    V -- "disabled or pending" --> D["device-disabled<br/>device-pending"]
    V -- "registry not ready,<br/>devices off" --> UN["SERVFAIL<br/>device-unavailable"]
    V -- "yes" --> T["device tier: the one group of the device<br/>client name = name.devices.internal"]
    U & X & D --> LIM{"over 30 a minute<br/>from this source?"}
    LIM -- "yes" --> DROP["no answer"]
    LIM -- "no" --> REF["REFUSED + EDE 18<br/>with that text"]
    T --> B{"bucket of the device empty?"}
    B -- "yes" --> R["REFUSED<br/>device-rate-limited"]
    B -- "no" --> P(["control, zones, blocking, ..."])
```

- **The credential is the identity.** The address, the MAC and the network are
  not consulted, because behind a NAT they belong to somebody else. The device
  tier is above all the others
  ([policies](policies-and-blocking.md#1-who-is-asking)).
- **A refusal is a DNS answer** with HTTP status 200 and a fixed text in the
  Extended DNS Error. It looks the same through an edge, and the agent can tell
  "this server does not want me" from "this name does not exist".
- `control.allowedNetworks` does not apply to a verified device, and the prefix
  rate limit does not either; the bucket of the device takes its place
  (`devices.rateLimit`, and none for a group with `rateLimitExempt`).
- The credential is in no log, trace or metric. The query log names the device
  (`device:<name>`), and the Clients page shows it as one client whatever
  addresses it had.
- Every answer to a verified device carries the header `Kudurru-Config`, a short
  tag of its settings. When it changes, the agent fetches `GET /config`; without
  a change it asks every 15 minutes.

The path form is a credential only when it has its exact shape, `kdd-` and so
on. It is never taken for a [client ID](../../docs/deploy/client-identity.md), also
while devices are off (404).

## The devices listener

One TCP port, 8443, that may face the Internet. It has two things: DNS for
devices and the agent API. The dashboard and `/api/v1` are not there.

- It follows the cluster setting `devices.enabled` without a restart. When the
  port is taken, the node reports `DevicesListenerFailed` and tries again every
  30 seconds. It never affects readiness.
- A connection that shows no valid credential or token is closed after 30
  seconds, and there are at most 4,096. When they are all taken, a new one takes
  the place of the oldest that has shown nothing. TLS early data is off, because it can be
  replayed.
- The same agent API is at `/kudurru-agent/v1/` of the API server, outside of
  `/api/v1`, for a proxy or an ingress that ends TLS. While devices are off it
  answers 404 everywhere.
- With `http3: true` it takes QUIC on the same port number.

### Trust without a public certificate

A server at home has no certificate that a laptop trusts. The node derives a
P-256 certification authority from the encryption key (`internal/devicetls`),
and the link carries its pin.

```mermaid
flowchart LR
    key["KUDURRU_ENCRYPTION_KEY<br/>the same on every node"] -->|"HKDF"| ca["CA of the devices<br/>never stored"]
    ca -->|"signs"| cert["server certificate<br/>90 days, in memory"]
    ca -->|"SHA-256 of its key"| pin["pin in the link<br/>and in the settings"]
    prev["KUDURRU_ENCRYPTION_KEY_PREVIOUS"] -.->|"old CA signs the new one"| ca
    cert --> agent{"agent: does the chain end<br/>in a pinned key?"}
    pin --> agent
```

Every node of a cluster therefore has the same pin without exchanging anything.
During a change of the encryption key both pins are valid, and each laptop gets
the new one with its settings. Endpoints with a public certificate use the
ordinary check (`webpki`).

## Who writes

The agent API works on every node. What happens after it depends on the store:

```mermaid
flowchart TD
    REQ(["enroll, rotate or leave<br/>at any node"]) --> K{"store"}
    K -- "SQLite, primary<br/>or standalone" --> G["group of up to 100 commands<br/>in one transaction"]
    G --> PUB["publish once a second"]
    PUB --> ANS(["answer when this node<br/>serves the result"])
    K -- "SQLite, follower" --> M["member command devices.agent<br/>digests only, over mutual TLS"]
    M --> PR["primary: checks digest, state,<br/>uses and license again"]
    PR --> PULL["the follower waits for its own pull"] --> ANS
    K -- "Kubernetes" --> SEC["write the Secret itself,<br/>resourceVersion as the condition"]
    SEC --> W["watch: the registry in memory"] --> ANS
    K -- "static files" --> RO(["503 read_only"])
```

**Transactions of many machines.** Every SQLite commit prepares the complete
serving image, which takes longer with each device. A company that installs 500
laptops at once would keep the node busy with images that the next commit makes
obsolete. So the commands that arrive during a commit share the next one,
commits are collected for one second, and the next group waits until the node
serves the last one. A group that finds the request of an administrator gives
way for up to two seconds, because that request belongs to one publication and
would otherwise lose against every enrollment (`deviceCommitGroup` in
`cmd/kudurru/serving_devices.go`, D444).

**Administration** (`/api/v1/devices*`) goes to the primary, and a follower
names it in `503 primary_required`. The change waits up to 10 seconds for its
publication and is then answered in any case.

**Kubernetes.** Each replica follows the Secrets of devices and tokens by watch
and serves them from memory (`cmd/kudurru/devices_kube.go`, D445):

```mermaid
stateDiagram-v2
    [*] --> Loading: start
    Loading --> Live: everything read once
    Loading --> Saved: the API does not answer<br/>and local.db has a copy
    Loading --> Refusing: no usable copy
    Saved --> Live: the API is back
    Saved --> Refusing: older than the limit
    Refusing --> Live: the API is back
    Live --> Live: watch, and all of it<br/>every 10 minutes
```

`Refusing` says `device-unavailable`. It never says `device-unknown`, which an
agent would take for its removal after five minutes.

**Static nodes** read `Device` documents from `objects.d`. `kudurru devices
provision --offline` makes such a document with the digest, and a link with the
finished credential.

## Seen and reported

Queries and reports arrive at whichever node the laptop reaches. Each node keeps
what it saw, and the node that is asked collects:

```mermaid
sequenceDiagram
    participant D as dashboard
    participant N1 as node 1
    participant N2 as node 2
    participant N3 as node 3 (down)
    D->>N1: GET /api/v1/devices
    par 2 seconds each
        N1->>N2: GET /internal/devices
        N2-->>N1: what it saw
    and
        N1->>N3: GET /internal/devices
        N3--xN1: no answer
    end
    N1->>N1: list from the store,<br/>the newest entry per device
    N1-->>D: devices, partial: true
```

The list comes from the store and is complete in any case; `partial` says that a
node may have seen a device later. These data never enter the store, because
each write there would be a publication. The agent reports when its state
changes, and every 5 minutes while programs use DNS: the state, the gaps since
the last report, and what somebody did to it. An idle laptop sends nothing. All
of it is the claim of a machine that its user may control, and the pages say so.

An address from outside of the private networks proves that a public endpoint
works, and so does the report of a device that is protected through one. Until the first one, `DevicesPublicEndpointUnverified` asks the owner to
try it.

## The license

The key is asked in the transaction that adds a device, and nowhere else
(`Status.CheckDevices` in `internal/license`):

| | DNS, settings, status and rotation of an enrolled device | Disable, revoke, take back a link | Edit, move, enable | Links, enrollment, approval, profiles |
|---|---|---|---|---|
| Key with devices, active or in grace | yes | yes | yes | up to the number of the key |
| No key, an expired one, or one without devices | yes | yes | yes | 402 `license_required` |
| More nodes than the license allows | yes | yes | 402 | 402 |

A stolen laptop can therefore be cut off whatever the license says. The page
about [licensing](licensing.md) has the numbers per plan.

## Through an edge or a proxy

A dnsdist edge with `edge.devices: allow` or `only` passes the credential on in
TLV `0xE2` of the PROXYv2 header (`0xE1` for the path form), next to the shared
secret. It looks only at the form. Its rule comes first, and such queries skip
the packet cache of the edge. The edge has no agent API: the endpoint names
another address for that, usually an ingress to the API server. The Helm chart
has a separate one, `agentIngress`, that routes nothing but `/kudurru-agent/v1/`
([deployment shapes](deployment.md)). Where the edge differs from a listener of
kudurru (two `Authorization` headers, a server name in the form of a credential
while `edge.devices` is `off`, no dnstap output for devices) is in the
[specification](../device-agent.md#513-through-a-dnsdist-edge).

## The agent

The core (`ee/agent/engine`, `stub`) has no system calls. It decides from the
facts that the adapter of a platform delivers, and one pure function,
`engine.Decide`, is the whole state table. Its first matching row wins:

```mermaid
flowchart TD
    A(["a fact changed"]) --> E{"enrolled, approved,<br/>not removed?"}
    E -- "no" --> U["unenrolled, pending, revoked<br/>DNS of the network, not steered"]
    E -- "yes" --> P{"pause or trusted<br/>network?"}
    P -- "yes" --> N["paused, trusted<br/>DNS of the network"]
    P -- "no" --> S{"server accepts<br/>this device?"}
    S -- "yes, and queries of the<br/>system arrive" --> OK["protected<br/>the server"]
    S -- "yes, but they do not" --> BY["bypassed<br/>steer again, name the program<br/>that took over DNS"]
    S -- "not tried yet" --> ST["starting<br/>hold a query up to 1.5 s"]
    S -- "no" --> F{"group"}
    F -- "open" --> DE["degraded, portal<br/>DNS of the network, unfiltered"]
    F -- "closed, or the network<br/>has no DNS" --> BL["blocked<br/>old answers, else SERVFAIL"]
    F -- "closed, sign-in page,<br/>window still open" --> PO["portal<br/>DNS of the network"]
```

- **Steering stays on** in every state but the first three. The stub forwards to
  the network's DNS when it has to; changing the settings of the system on each
  interruption is slow and breaks other software.
- **Finding the server** is a race over the endpoints, 150 ms apart, with the
  last winner first. The winner has passed the certificate check and the probe.
  So the same laptop uses the address of the LAN at home and the public name in
  a café, without a rule about networks.
- **When the server goes away**, one query waits at most 1.5 seconds. Then a
  breaker sends all the others the way of the new state at once, while retries
  run in the background and at every change of the network.
- **Every change to the system is in a journal first**, with what was there
  before. An agent that was killed, or its uninstaller, reads the journal and
  puts it back. On Linux systemd runs a small script for that, so it works
  without the program too.

| | Windows | Linux | macOS (preview) |
|---|---|---|---|
| Steering | a rule in the name resolution policy, in a volatile registry key | a link in systemd-resolved, or `/etc/resolv.conf` | the DNS setting of each network service |
| Service | service manager, LocalSystem | systemd, root with two capabilities and a read-only system | launchd, root |
| Strict mode | Windows Filtering Platform | nftables | none |

The tests run in containers and virtual machines: Linux, Windows Server 2025 and
macOS 15. No laptop has run the agent yet. What is still to be tried is in the
[specification](../device-agent.md#164-what-has-been-checked-so-far).
