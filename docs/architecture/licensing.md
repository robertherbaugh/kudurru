# License keys

A license key turns on functions and permits more nodes. This page explains how a node checks a key,
and what changes when a key expires.

**Licensing never changes a DNS answer.** A node answers queries in the same way with no key, with an expired key
and with a key that it cannot verify.

A key is not the license. [The license terms](../../LICENSING.md) say who can use kudurru, and for what.
Business and government production use needs an accepted commercial agreement and Order Form.

## How a node checks a key

```mermaid
flowchart LR
    SRC["Key from the flag,<br/>the environment or a file"] --> V{"Signature<br/>and dates correct?"}
    V -- "yes" --> ON["active"]
    V -- "expired less than<br/>30 days ago" --> G["grace:<br/>all functions stay on"]
    V -- "expired more than<br/>30 days ago" --> E["expired:<br/>community limits"]
    V -- "no" --> I["invalid:<br/>community limits"]
    SRC -- "no key" --> C["community limits"]
```

The node checks the signature of the key with public keys that are part of the program.
It does not use the network, and it does not contact a license server.
A node without internet access can thus use a key.

A key contains the name of the licensee, the plan, the number of nodes and managed devices, the functions and the expiry date.
If the key has no list of functions, it permits all functions of its plan.

The node looks for the key in this order and uses the first one that it finds:

1. The `--license-key` flag.
2. The `KUDURRU_LICENSE_KEY` environment variable.
3. The file that `KUDURRU_LICENSE_KEY_FILE` names.
4. The file `license.key` in the data directory.

The **License** page of the dashboard can write this file. The node checks the key first and refuses an incorrect one.
The page cannot replace a key from sources 1 to 3. It also cannot store a key with the Kubernetes store or on a static node.
In a SQLite cluster, each node has its own key.

The node reads the sources again each minute. A new key in a file is active without a restart.
An environment variable or a flag changes only with a restart.
An invalid key does not leave the old key active. An error in the key is thus visible after one minute at most.

## The states of a key

| State | Meaning | Result |
|---|---|---|
| `community` | There is no key | Community limits |
| `active` | The key is valid | The nodes and functions of the key |
| `grace` | The key expired less than 30 days ago | The same as `active`, with a warning |
| `expired` | The key expired more than 30 days ago | Community limits |
| `invalid` | The signature, the content or the start date is not correct | Community limits |

The 30 days are a technical period. They do not extend a commercial subscription.

## What a key changes

| Function | Community limits | With a key |
|---|---|---|
| DNS, blocking, zones, block page, dashboard, API tokens | Yes | Yes |
| Nodes | 1 | The number in the key |
| Policies | 1, with the name `default` | No limit |
| Roles other than the built-in administrator | Off. The role bindings stay, but they grant nothing | On |
| OIDC sign-in | Off. The providers stay configured | On |
| Audit trail | The log lines continue. You cannot read the trail in kudurru | You can read, verify and export it |
| Statistics older than 24 hours | Not available. kudurru continues to collect them | Available |
| Access requests from the block page | Off | On |
| Edge and virtual IP address (dnsdist, keepalived) | The first start is refused | On |
| Integrations, the external-dns webhook and the `DNSEndpoint` source | Off | On |
| Custom branding | Off. The saved values stay | Only with an Enterprise key that includes branding |
| [Managed devices](devices.md) | You cannot add a device. Your devices continue to work | The number in the key |

A free personal key is valid for up to 3 nodes and 100 managed devices.
A key of a different plan permits managed devices only if it contains a number for them.

## What happens at a limit

- **Too many nodes.** The API refuses changes of the configuration with `402 license_required`.
  You can still read, sign in, turn blocking off and flush the cache.
  You can also install a new key, and disable or revoke a managed device.
  If kudurru cannot count the nodes, it permits the change.
- **Too many managed devices.** You cannot add a device. The devices that you have continue to work, and you can change them.
  Active and disabled devices count. Devices that wait for approval do not count.
- **A second policy.** The API refuses to create it.
  Policies that exist continue to work, and you can edit them.
- **A locked function.** The API answers `402 license_required`, and the dashboard page shows an explanation.

These limits apply to the API. kudurru does not stop a policy that comes from `kubectl` or from an object file.
The license terms apply to such a policy too.

## What happens when a key expires

1. On the expiry date, the state changes to `grace`. The node writes a warning to its log. All functions stay on.
2. After 30 days, the state changes to `expired`, and the community limits apply.
3. DNS, zones, block lists, policies and managed devices continue without a change.
4. kudurru does not delete data because of a license. Role bindings, statistics, branding and audit records stay.
5. After you install a new key, the functions and their data are available again.
   The external-dns webhook looks at the key only at the start of the node, so restart the node for it.

On Kubernetes, `externalDNS.crd.enabled` also needs a key that covers integrations. Without one, the node starts and answers DNS,
and it writes a warning to its log. The records from `DNSEndpoint` objects stay, but kudurru does not read changes of these objects.
After the node reads a valid key, it reads the objects again.

The edge is different, because it is in the path of the queries. A key that expires never stops an edge that runs.
An edge with an expired key also starts again, with a warning.
kudurru refuses the start of the edge in 3 cases:

- There is no key.
- The key is invalid.
- The key does not cover the edge.

To install a key and to look at its state, read [License](../guide/dashboard/license.md).
[Monitoring](../deploy/monitoring.md) explains how to get an alert before a key expires.

Engineering detail: [Licensing and license keys](../../dev-docs/architecture/licensing.md).
