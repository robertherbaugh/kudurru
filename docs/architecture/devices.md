# Managed devices

A laptop with the kudurru agent uses your node on every network, at home and away. This page shows how the node
recognizes a laptop, and what the laptop does when it cannot reach the node.

```mermaid
flowchart LR
    P["Programs on<br/>the laptop"] --> A["kudurru agent"]
    A -- "DNS over HTTPS<br/>with a credential" --> C{"Node, port 8443:<br/>credential correct?"}
    C -- "yes" --> G["Rules of the<br/>client group"]
    C -- "no" --> R["Refused, with<br/>the reason"]
    A -. "node not available" .-> F{"Does the client group<br/>permit other DNS?"}
    F -- "yes" --> L["DNS of the network,<br/>without your rules"]
    F -- "no" --> N["No answer"]
```

- The **agent** is a service on the laptop. It receives all DNS queries of the system and sends them to your node.
- The **node** checks the credential and answers. It gives settings to the agent, but it cannot start a program on the laptop.

Managed devices are off by default. They work with each [deployment shape](deployment.md).

## How a laptop connects

1. An administrator creates a link in the dashboard. It contains the addresses of the node, the fingerprint of its key and a secret.
2. The agent on the laptop reads the link, connects to the node and checks the fingerprint.
3. The agent makes its own credential. It sends only a digest to the node, so the node never saves the credential.
4. The node saves the device with its client group.
5. The agent sends a test query with the credential.
6. After the correct answer, the agent changes the DNS settings of the laptop.

A wrong link thus never stops the DNS of a laptop.

An administrator can also require an approval. The laptop then uses the DNS of its network until the approval.
In a company, a person can connect a laptop with a sign-in instead of a secret in the link.

## How the node recognizes a device

The credential is the identity. The node does not look at the IP address, the MAC address or the host name.
These belong to the network where the laptop is at that time.

- A device is in exactly one client group. The [other levels](policies-and-blocking.md#1-find-the-client-group) do not apply to it.
- The [query log](../guide/dashboard/query-log.md) shows the name of the device. A laptop is one client, also when its address changes.
- Each device has its own limit for queries. The [rate limit](query-path.md#the-rate-limit) for addresses and the list of permitted networks do not apply.
- If you disable, revoke or move a device, the change applies to its next query, also on an open connection.
- The node refuses a wrong credential with a reason. After 30 refusals in one minute, it stops the answers to this source.

A phone cannot run the agent. It can use a [profile](../deploy/devices-maintenance.md) with a credential instead.
This protection is weaker, because the phone decides when it uses the profile.

## The port for devices

Port 8443 has only DNS for devices and the functions that the agent needs. The dashboard and the API are not there.
Thus you can open this port to the internet. The node closes a connection without a correct credential after 30 seconds.

The node makes the certificate for this port from the encryption key. The link contains the fingerprint of this identity,
so you do not need a public certificate. All nodes with the same encryption key have the same identity,
and a laptop can use each of them.

A reverse proxy or the dnsdist edge can also pass the queries of devices to the node.
[Turn on devices](../deploy/devices.md) gives the steps.

If a different program uses the port, the node continues to answer all other clients. The dashboard shows the problem.

## When the laptop cannot reach the node

The client group decides what the laptop does.

| Situation | DNS of the laptop |
|---|---|
| The node answers | Your node, with your rules |
| The node is not available, and the group permits other DNS (default) | The network, without your rules |
| The node is not available, and the group does not permit other DNS | No names, except answers that the agent saved |
| The network has a sign-in page | The network. If the group does not permit other DNS, only for a short time |
| A person paused the agent, or the laptop is in a trusted network | The network |

The agent decides quickly: a query waits 1.5 seconds at most. The agent then tries the node again in the background,
and immediately when the network changes. When the node has more than one address, the agent uses the first one that answers.
A laptop can thus use the local address at home and the public address in a hotel.

The agent always shows if the laptop is protected. [What the colors mean](../guide/devices/status-colors.md) lists the messages.
Before each change of the system, the agent saves the old settings. It can restore them after a failure.

## Where the data is

| Data | Place |
|---|---|
| Devices, links and client groups | The store. On Kubernetes, devices and links are Secrets |
| Last contact and reports of the agent | On the node that received them |
| The credential | On the laptop only |

The **Devices** page asks all nodes for the last contact. If a node does not answer, the list of devices is still complete,
and the page tells you that a time is possibly too old.

| Store | Where a laptop can connect | Where you change devices |
|---|---|---|
| SQLite, one node | On the node | On the node |
| SQLite cluster | On each node. A follower sends the request to the primary | On the primary |
| Static twins | You create the device and copy its file to each node | In the files |
| Kubernetes | On each replica | On each replica |

If the Kubernetes API is away, the replicas continue to recognize the devices from memory.

NOTE: A report is only the statement of the laptop. A person with administrator rights on the laptop can stop the agent or change its report.

## License

A license key limits only how many devices you can add. A device that you added continues to work without a key.
You can also disable or revoke it at all times. [License keys](licensing.md) shows the numbers.

## Do it

- [Keep your filtering on a laptop](../guide/devices/README.md)
- [Turn on devices](../deploy/devices.md) and [the agent](../deploy/device-agent.md)
- [Connect many laptops](../deploy/devices-fleet.md)
- [Manage laptops with the agent](../guide/dashboard/devices.md)

Engineering detail: [Managed devices and the Kudurru Agent](../../dev-docs/architecture/devices.md).
