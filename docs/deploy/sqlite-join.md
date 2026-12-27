# Join and recover members

Find the state of a member of a [SQLite cluster](sqlite-cluster.md) that does not work as you expect, and recover it.

| What you see | Go to |
|---|---|
| `cluster join` failed | [Recover an incomplete join](#recover-an-incomplete-join) |
| A follower answers `primary_required` | [What a follower does with a change](#what-a-follower-forwards-runs-itself-and-refuses) |
| The API answers `cluster_fenced` | [An old primary returns](#reconnecting-an-old-primary) |
| The API answers `cluster_conflict` | [Recover from two promotions](#recover-from-conflicting-promotions) |
| A member never follows the primary, or answers `SERVFAIL` | [Root trust anchors](#managed-root-anchors-on-fenced-and-conflicted-members) |

The offline commands need a stopped node. Give them the data directory of the node, for example `/var/lib/kudurru`.

CAUTION: Do not delete a data directory or its `member-identity.json` during a recovery, and never copy them to a different node.
Do not repeat a command after an unknown result. Read the state first.

## Recover an incomplete join

Use this when the primary shows the new member in `cluster enrollment`, but the join did not copy the data.
Do not create a new invitation and do not delete the directory. Keep kudurru stopped on the new node.

1. Use the same invitation file, encryption key and data directory. It does not matter if the invitation expired.
2. Run this command on the new node:

   ```sh
   kudurru cluster join-reconcile --offline \
     --data-dir /var/lib/kudurru/member \
     --invitation-file /run/private/node-b-invitation.json \
     --confirm-name node-b --confirm-address 10.0.0.12:8082
   ```

3. Check that the result has `"observed":true` and a `digest` in `installed`.
4. Start kudurru.

The command refuses if the primary changed, if the primary never accepted the member, or if the directory already has data.
Then keep the directory, [retire the member](sqlite-cluster.md#retire-a-follower) if the primary shows it, and join again with a new directory.

<a id="versions-of-the-members"></a>

All members must run the same version of kudurru. A member with a different database version keeps its last copy, answers DNS and waits.
See [Upgrade a SQLite cluster](upgrade.md#sqlite-cluster).

<a id="commands-through-a-follower"></a>

## What a follower forwards, runs itself and refuses

| Group | Changes |
|---|---|
| Sends to the primary | Zones, records, block lists, client groups, policies and integrations (objects). `kudurru apply` and deletes. The block switch and cluster settings. Password sign-in, sign-out, your own password, sessions and API tokens. A [laptop](devices.md) that enrolls, gets a new credential or leaves. |
| Does itself | Cache flush, purge of its query log, test queries, its DHCP server, its license key, the test of the device addresses and its own promotion |
| Refuses with `primary_required` | Everything else: users, role bindings, service accounts and identity providers. Allow and deny list entries, list refresh and access requests. Managed devices and their links. TSIG keys, authenticators, provider sign-in, imports, edge blocks, integration commands, node settings and member removal. |

The [endpoint index](../../docs-site/content/reference/api/endpoints.md) shows the group of each API route.
The dashboard of a follower shows a banner and turns off the controls that need the primary.
To change the log level of a follower, use its configuration file or environment.

A follower sends each change one time and does not repeat it:

| Answer | Meaning |
|---|---|
| Success | The primary has the change. The follower shows it after its next copy. |
| `409 conflict` | The settings or the state changed on the primary. Read again, then decide. |
| `503 unavailable` | The change was not made. |
| `503 completion_unknown` | It is possible that the change was made. Read the object on the primary before you send it again. |

`kudurru apply` gives a result for each object, and objects before a failure stay. A request through a follower has 30 seconds.
Send large files and each restore to the primary, where the limit is 5 minutes.

Without a primary, no laptop can enroll, but enrolled laptops continue to get DNS from each member.

## Reconnecting an old primary

An old primary that starts again learns that there is a newer primary. It then closes its API with `cluster_fenced` and refuses all changes.
Its next copy makes it a follower, usually in some seconds. You do nothing.

If `cluster_fenced` stays:

1. Check that the node reaches the new primary on TCP port 8082.
2. Check the time synchronization on both nodes.
3. Check that both nodes run the same version.
4. If you use managed root trust anchors, see [the member refuses the data](#a-member-returns-with-different-trust-anchor-state).

A fenced member answers DNS from its last data, but it is not ready: `/healthz/ready` answers 503. Load balancers that use readiness do not send queries to it.

CAUTION: The cluster does not keep changes that only the old primary accepted. Make them again on the new primary.

## Recover from conflicting promotions

If two followers become primary while they cannot reach each other, both record a conflict when they connect again.
Each one refuses changes, answers `cluster_conflict`, and continues to answer DNS from its own data. It is not ready for load balancers.

Select the one member whose data you want to keep.

CAUTION: You lose the changes of the other member. Resolve the conflict on one member only.

1. Stop kudurru on this member.
2. Save the review:

   ```sh
   kudurru cluster resolution --offline --data-dir /var/lib/kudurru > resolution.json
   ```

3. Read the file. Continue only when it has `"mode":"conflict"` and `"resolvable":true`.
4. Keep the data of this member:

   ```sh
   kudurru cluster resolve --offline --data-dir /var/lib/kudurru --review resolution.json \
     --confirm-node node-b --request-id resolve-1 --reason "keep the changes of node-b"
   ```

5. Start kudurru. This member is the primary again.
6. Check that the other members show `mode: follower`. They copy the data by themselves.
7. Make the lost changes again on the primary.

## Managed root anchors on fenced and conflicted members

This part applies only when `upstreams.recursion.anchorMode` is `managed` ([root trust anchors](managed-root-anchors.md)).

Only the primary updates the trust anchors. The other members still check the root keys about each hour, so they need outgoing TCP port 53.
If a member sees that the root revoked a trusted key, it answers `SERVFAIL` until it gets newer trust anchors from the primary.

Keep the clocks synchronized. If a clock is more than 5 minutes behind the primary, the root checks stop with `invalid clock continuity`.
Correct the clock, then restart kudurru.

### A member returns with different trust-anchor state

Usually, a member that returns takes the trust anchors of the primary, and you do nothing.
In some cases, it cannot take them. It then refuses all data of the primary and stays fenced.
It answers DNS from its old zones and records, and it accepts no changes. You cannot promote it.

#### Recognize a member that refuses the primary's data

1. The API of the member answers `cluster_fenced` for a long time, while the other members follow.
2. The metric `kudurru_root_anchor_adoption_refused` of the member is 1. Its label `reason` gives the cause.
3. To see more, stop the member, run these commands and start it again:

   ```sh
   kudurru cluster resolution --offline --data-dir /var/lib/kudurru
   kudurru anchors status --offline --database /var/lib/kudurru/state.db
   ```

   The first result has `"mode":"fenced"` and `"reason":"fenced_behind_term"`. The second shows the keys and the revocations.

CAUTION: `"resolvable":true` does not mean that you must resolve. While the primary runs, do not use `cluster resolve` on this member.

#### What ends the state

| `reason` | Cause | What to do |
|---|---|---|
| `carried_revocation` | The member knows that a root key is revoked, but the primary still trusts it. | Wait for the next root check of the primary, usually in one day. Check its clock and its TCP port 53. |
| `recovery_history` | `kudurru anchors recover` ran on one side only. | Replace the member. A second recovery does not help. |
| `dormant_owner` | The primary never started managed trust anchors. | Set `anchorMode: managed` on the primary with the same `trustAnchors`, or replace the member. |
| Other | The two nodes have different anchor settings or history. | Replace the member. |

If the primary logs `root anchor updater stopped for this writer term`, correct the cause in that line and restart the primary.

The primary can never record a revocation if the root does not publish the revoked key now, or if the primary never knew the key. Then replace the member.
In the first case, the replacement trusts the key again, as the primary does, and you cannot change this.

While a member answers `SERVFAIL`, remove it from the DNS settings of your clients.

#### Replace a member that cannot follow

The replacement is a new member with an empty data directory.

1. If the old member answers `SERVFAIL`, stop it. Otherwise it can continue to answer DNS.
2. Select a new name and address for the replacement. To use the old ones again, stop the old member and [retire it](sqlite-cluster.md#retire-a-follower) first.
3. [Add the replacement](sqlite-cluster.md#2-add-a-follower) as a follower. Behind managed edges, use [this order](runbooks.md#add-a-follower-behind-managed-edges).
4. Check that `cluster enrollment` on it shows `mode: follower`.
5. Stop the old member permanently, and retire it if it is still active.
6. Change the DNS settings and load balancers that use the old address.

CAUTION: Never start the old data directory again.

#### Keep a fenced member's data when its primary is lost for good

Use this only when the primary **and each member that followed it** are lost. If one follower remains, [promote it](sqlite-cluster.md#5-promote-a-follower) instead.

CAUTION: You lose all changes that this member did not copy before it was fenced.

1. Make sure that the lost nodes are stopped or isolated.
2. Stop kudurru on the fenced member and save the review:

   ```sh
   kudurru cluster resolution --offline --data-dir /var/lib/kudurru > resolution.json
   ```

3. Read the file. Continue only when it has `"reason":"fenced_behind_term"` and `"resolvable":true`.
4. Use the number in `term.epoch` as `TERM_EPOCH`. It is the term of the lost primary:

   ```sh
   kudurru cluster resolve --offline --data-dir /var/lib/kudurru --review resolution.json \
     --confirm-node node-a --abandon-term TERM_EPOCH \
     --request-id abandon-1 --reason "node-b and its followers are lost"
   ```

5. Start kudurru. This member is the primary. Add new followers to it.

If a lost node returns later, it becomes a follower of this member, and the cluster does not use its changes.

#### Other states in which a managed member answers `SERVFAIL`

| State | What to do |
|---|---|
| The member saw a revoked root key itself | Wait until it copies this revocation from the primary. Do not promote it: a promoted member stays in this state until its own check records the revocation. |
| You already promoted such a member, and the root does not publish the key now | Promote a member that answers, then replace this one. |
| The member saw a revocation while it installed new data | Restart kudurru on the member. |
| The member has a full list of 256 revocations | Replace the member. |
