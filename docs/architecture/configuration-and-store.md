# Configuration and the store

This page explains where kudurru keeps its configuration, how a change gets to the query path,
and who owns a setting.

## Three kinds of data

| Kind | Examples | Where it is | Who has it |
|---|---|---|---|
| Objects | Zones, records, block lists, client groups, policies, users, tokens, managed devices | The store | All nodes that use the store |
| Settings | Upstreams, cache, blocking defaults, listeners | The configuration file, the environment and the store | Cluster settings: all nodes. Node settings: one node |
| Runtime data | Query log, cache, downloaded lists | Files on the node | One node |

## The two stores

| | SQLite | Kubernetes |
|---|---|---|
| Used by | Docker, Linux packages, static twins, clusters with a primary | The Helm chart in its default mode, and Kustomize |
| Objects | In the file `state.db` | Custom resources |
| Users, tokens and [managed devices](devices.md) | In the file `state.db` | Secrets |
| Leader | The node that can write | The holder of a Kubernetes Lease |

Both stores use the same schema. Thus Docker and Kubernetes accept the same YAML, and refuse the same errors.
The [object reference](../../docs-site/content/reference/crds/_index.md) lists each field.

## From a change to an answer

```mermaid
flowchart LR
    W["Dashboard, CLI,<br/>object files, kubectl"] --> V["Check the schema<br/>and the owner"]
    V --> S[("Store")]
    S --> N["Each node reads<br/>the change"]
    N --> C["Build a new copy<br/>in memory"]
    C --> Q["The next query<br/>uses the new copy"]
    S --> L["The leader writes<br/>status and serials"]
```

1. The server checks the full document. It refuses an incorrect document and names the field.
2. The store saves the change.
3. Each node builds a new copy of the configuration and replaces the old copy in one step.
   A query uses the old copy or the new copy, but never a mixture.
4. The leader writes the result to the status of the object.

A node usually uses a change after about 1 second. A large configuration needs more time. A follower in a SQLite cluster reads the primary every 5 seconds.
If a node cannot build the new copy, it continues with the old copy and reports the problem.

### Problems that are not errors

Some problems depend on more than one object, for example two record sets with the same name.
The store accepts these objects. kudurru serves the correct part and shows the problem in the status of the object.
The [Diagnosis page](../guide/dashboard/diagnosis.md) collects these problems.

## One owner for each object

Each object that kudurru writes has one owner: the API, a file, an integration or the first start.
A different writer gets the answer `409 managed_by`, and the message names the owner.
This rule prevents two sources that change the same object again and again.

- An object from a file is read-only in the dashboard. kudurru applies the files again every 60 seconds,
  and it deletes an object that you remove from the files.
- The first start creates 4 objects: the root zone, the client group `default`, the block list `starter`
  and the policy `default`. The dashboard can take them over.
- An object that you write with `kubectl` has no owner. The dashboard can change it.

## The leader

One node at a time is the leader. It downloads block lists, writes status and zone serials,
sends NOTIFY messages and removes old audit records.
All nodes answer queries, with or without a leader.

On Kubernetes, a different replica becomes the leader after about 15 seconds.
In a SQLite cluster, the primary is the leader, and only an administrator can promote a follower.
Each static twin is its own leader.

<a id="cluster-settings-object-foundation"></a>

## Settings

Each setting has a scope and flags. The [settings reference](../../docs-site/content/reference/configuration.md) shows them.

| Scope | Examples | Where you change it |
|---|---|---|
| Node | Listeners, data directory, store | The configuration file or the environment, then restart. On SQLite, the API can also change `log.level` and `log.format` |
| Cluster | Upstreams, cache, blocking, query log | See the table below. Most keys need no restart |
| Cluster, host only | Identity providers in the file, audit store, bindings in the file | The configuration file or the environment, then restart |

An environment variable always wins. It locks the key in the dashboard.

### Who owns a cluster setting

| Shape | Owner | How you change it |
|---|---|---|
| SQLite, one node or a cluster | The store | The dashboard, the CLI or the API. A follower sends the change to its primary |
| Static twins | The store of each node | Not possible after the first start |
| Kubernetes | GitOps: the Helm values and their ConfigMap | Change the values. The replicas read the ConfigMap again without a restart |
| Kubernetes, `upstreams` after adoption | The dashboard | The dashboard, the CLI or the API |

CAUTION: On SQLite, kudurru copies the cluster settings from `kudurru.yaml` to the store at the first start only.
A later change of these keys in the file has no effect. The server log names the keys that it ignores.
On static twins, the API also refuses the change. Set the correct values before the first start.

### UI adoption and GitOps on Kubernetes

GitOps owns all sections by default. The API answers `409 managed_by` to a change of a cluster setting.
You can give one section to the dashboard: `upstreams`.

![The Helm ConfigMap has the sections that GitOps owns. A second ConfigMap has the upstreams that the API owns. Each replica selects the owner of the section and applies the values](diagrams/settings-ownership.svg)

- **Adoption** copies all current upstream settings into a second ConfigMap, `<release>-ui-settings`.
  The routing does not change. Helm never changes this ConfigMap.
- After the adoption, kudurru ignores `upstreams` in the Helm values. If the values still contain this section,
  the dashboard shows a conflict.
- **Release** gives the section back to GitOps. kudurru refuses it if the Helm values are different from the active values.
  It compares only the replica that you use. Make sure that all replicas have the new values.
- The other sections always stay with GitOps.

Include the second ConfigMap in your Kubernetes backup. An export of the kudurru objects does not contain it.
[Upstreams](../guide/dashboard/upstreams.md) gives the steps.

## When the store is away

| Situation | Result |
|---|---|
| Kubernetes API away, node runs | DNS continues from memory. Changes and new sign-ins fail |
| Kubernetes API away, container restarts, cluster ID configured | The node uses its saved copy. When the copy is older than 24 hours, primary zones answer SERVFAIL, and forwarding continues |
| Kubernetes API away, container restarts, no cluster ID configured | The node does not start until the API is available |
| `state.db` damaged | The node does not start. Restore a backup |
| `state.db` missing | The node starts as a new installation, without your objects |

You must configure the cluster ID, because a node must not serve the saved data of a different cluster.
By default, the saved copy also goes away with its pod.
[Recovery procedures](../deploy/runbooks.md) explain how to prepare for this failure.

Engineering detail: [Configuration and the store](../../dev-docs/architecture/configuration-and-store.md).
