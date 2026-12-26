# Root trust anchors

A recursive group checks DNSSEC signatures from the root zone down. The root trust anchors are the start of this check.
This page explains how kudurru can follow a change of the root key without a software upgrade (RFC 5011).

| Mode | Behavior |
|---|---|
| `static` (default) | kudurru uses the anchors in the software, or your list, until you change them. |
| `managed` | kudurru asks for the root keys regularly. It accepts a new key after 30 days, and removes a revoked key immediately. |

Most installations do not need `managed`. Forwarded answers always use [static anchors](dnssec-validation.md#trust-anchors).

CAUTION: In the managed mode, a new node answers SERVFAIL to all queries until its first check of the root keys is successful.
This includes the queries for your own zones.

## Before you start

- You need the SQLite store. Kubernetes supports only `static`.
- You need a recursive upstream group with `upstreams.recursion.dnssec: true`.
- Each node must reach the root servers directly on TCP port 53.
- You need 1 to 64 root DS records. At least one must belong to the key that signs the root zone now.

These two records are correct on November 13, 2026. The key 38696 signs the root zone, and the key 20326 is still published:

```text
. IN DS 20326 8 2 E06D44B80B8F1D39A95C0B0D7C65D08458E880409BBC683457104237C7F8EC8D
. IN DS 38696 8 2 683D2D0ACB8C9B712A1948B27F741219298D0A450D612C483AF444A4C0FB2B16
```

CAUTION: Compare the records with `root-anchors.xml` from IANA on a trusted path before you use them.
You cannot change the records after the first successful start.

## Turn on managed anchors

### One node

1. Add this to the configuration file, with the verified records:

   ```yaml
   upstreams:
     groups:
       default: { mode: recursive }
     recursion:
       managedTopology: direct
       anchorMode: managed
       dnssec: true
       trustAnchors:
         - ". IN DS 20326 8 2 E06D44B80B8F1D39A95C0B0D7C65D08458E880409BBC683457104237C7F8EC8D"
         - ". IN DS 38696 8 2 683D2D0ACB8C9B712A1948B27F741219298D0A450D612C483AF444A4C0FB2B16"
   ```

2. Restart the node.
3. Run `kudurru cluster anchors`. The keys show their status, and `quarantined` is `false`.

`direct` means that clients send their queries to the node itself, without a DNS edge between them.

### SQLite cluster

1. Set `managedTopology: direct` in the configuration file of each follower, and restart it.
2. Do the same on the primary.
3. Set `anchorMode: managed`, `dnssec: true` and the records on the primary, and restart it.

The followers get the state of the anchors with their next pulls.
If a member has no `managedTopology` when it gets `anchorMode: managed`, it does not serve the new data.
Set `managedTopology` on a new member before its first start.

### Behind dnsdist edges

1. Set `edge.managedCacheBypass: true` and `edge.managedObservationAddress` on each edge, and restart it.
2. Set `managedTopology: edges` on each node.
3. List every edge in `upstreams.recursion.managedEdges` on each node. Read the value of `deployment` from `/status` on the edge.
4. Turn on the managed mode as above.

A node does not start if one edge is not available or does not agree with the list.
The [settings reference](../../docs-site/content/reference/configuration.md#upstreams.recursion.managedEdges) has the fields. To add a node later, see [Add a follower behind managed edges](runbooks.md#add-a-follower-behind-managed-edges).

## Monitor the anchors

| Where | What it shows |
|---|---|
| `kudurru cluster anchors` | The keys, their status, the remaining waiting time and the next check |
| `kudurru anchors status --offline --database /var/lib/kudurru/state.db` | The same state on a stopped node |
| `kudurru_root_anchor_updater_acquisitions_total` | The checks of the root keys, by result |

Set an alert for these conditions:

| Condition | What to do |
|---|---|
| `owner.quarantined` is `true` | The node has no trusted key and answers SERVFAIL. [Recover the anchor](runbooks.md#recover-a-quarantined-managed-root-anchor). |
| `updater.state` is `stopped` | The node keeps its current keys but does not check for new ones. Correct the cause, then restart the node. |
| A key stays `AddPend` for much longer than 30 days | The node restarts too often. See the next section. |

After a quarantine, the log also shows `root anchor updater stopped for this writer term`. This is normal.

## Limits

- **The first records are permanent.** If you change `trustAnchors` or go back to `static`, the state does not start again. For that you need a new database, or the recovery after a quarantine.
- **A wrong record stops the first start.** The node stays not ready. Correct the configuration and restart. Each start tries one time.
- **The 30 days are running time.** kudurru saves the time at each check, usually one time each day. A restart loses the time after the last check.
- **A revoked key never comes back.** kudurru does not trust it again, also if the root publishes it again.
- **A key that disappears stays trusted** until the root revokes it.

CAUTION: If a node restarts more than one time each day, a new key never becomes trusted. When the root revokes the old key, the node goes into quarantine.
Before a planned change of the root key, check that `holdDownRemainingSeconds` goes down.
