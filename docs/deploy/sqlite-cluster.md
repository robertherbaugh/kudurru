# SQLite cluster

Run several SQLite nodes without Kubernetes that share one configuration. One node, the **primary**, accepts the changes.
The other nodes, the **followers**, copy its data every 5 seconds. Each node answers DNS from its own copy, also when the primary is not available.

kudurru never selects a new primary by itself. When the primary is lost, you promote a follower.

You can do steps 1, 2 and 5 in the dashboard on **Nodes** (**Activate cluster**, **Invite a member**, **Review promotion**).
This page shows the commands. [Join and recover members](sqlite-join.md) helps when a step fails.

## Before you start

- **License:** a [license key](../guide/dashboard/license.md) for the number of nodes, on each node.
- **Encryption key:** the same key on each node, in `KUDURRU_ENCRYPTION_KEY_FILE`.
  If the first node generated its key, copy the text of `keys/encryption.key` from its data directory.
- **Version:** the same kudurru version on each node.
- **Name and address:** a different `node.name` for each node, in lowercase letters, digits and hyphens.
  Each node must reach the others on TCP port 8082. No command changes a name or an address later.
- **Store:** the default SQLite store, and not `cluster.role: static`.
- **Clocks:** synchronized on all nodes.
- **Role:** `admin`, with an API token. Save one CLI context for each node:

  ```sh
  kudurru login --server https://node-a.example:8080 --name node-a --token-stdin
  ```

NOTE: Use a token, not a password sign-in. A follower sends a password sign-in to the primary, and this fails when the primary is lost.
A follower checks a token itself.

The examples use `node-a` (10.0.0.11), `node-b` (10.0.0.12) and `node-c` (10.0.0.13).

## 1. Activate the first primary

Start with the node that has the data that you want to keep. Select a quiet time, because some queries can fail for a moment.

1. Read the enrollment:

   ```sh
   kudurru --context node-a cluster enrollment
   ```

   The result has `mode: standalone` and `dormant: true`.

2. Send the four values from this result, together with the name, the address and a reason:

   ```sh
   kudurru --context node-a cluster activate \
     --cluster-id "$CLUSTER_ID" --member-id "$MEMBER_ID" \
     --source-digest "$SOURCE_DIGEST" --owner-digest "$OWNER_DIGEST" \
     --name node-a --address 10.0.0.11:8082 \
     --reason "start the cluster"
   ```

   The result has `committed: true` and `restartRequired: true`.

3. Restart kudurru on the node.
4. Read the enrollment again. It shows `mode: primary`.

CAUTION: The file `member-identity.json` in the data directory is the identity of the node.
Include it in the backup of the data directory. Never copy it to a different node.

## 2. Add a follower

1. On the primary, read the enrollment. Its digests change with each change of the data, so read it immediately before the next step.

   ```sh
   umask 077
   kudurru --context node-a cluster enrollment
   ```

2. Create an invitation. It is valid for 10 minutes at most:

   ```sh
   kudurru --context node-a -o json cluster join-token \
     --cluster-id "$CLUSTER_ID" --member-id "$MEMBER_ID" \
     --source-digest "$SOURCE_DIGEST" --owner-digest "$OWNER_DIGEST" \
     --name node-b --address 10.0.0.12:8082 \
     --expires-at "$(date -u -d '+5 minutes' +%Y-%m-%dT%H:%M:%SZ)" \
     --reason "add node-b" > node-b-invitation.json
   ```

3. Send the file to the new node over a private channel. The file contains a secret.
4. On the new node, stop kudurru and set `KUDURRU_ENCRYPTION_KEY_FILE`.
5. Join the cluster. The data directory must not exist, and the user that runs kudurru must own it:

   ```sh
   kudurru cluster join --offline \
     --data-dir /var/lib/kudurru/member \
     --invitation-file /run/private/node-b-invitation.json \
     --confirm-name node-b --confirm-address 10.0.0.12:8082
   ```

   The result has `"committed":true` in `primary`, and a `digest` in `installed`.

6. Start kudurru with `node.dataDir` set to this directory, and with the same name, address, encryption key and license key.
7. Delete the invitation file.

If the join fails, do not repeat it and do not delete the directory. See [Recover an incomplete join](sqlite-join.md#recover-an-incomplete-join).

### Join with Docker Compose

Start from `deploy/compose/single` with the encryption key of the primary, and add these lines to the service `kudurru`:

```yaml
services:
  kudurru:
    environment:
      KUDURRU_NODE__NAME: node-b
      KUDURRU_NODE__DATADIR: /var/lib/kudurru/member
    ports:
      - "8082:8082"
```

Then use these commands for steps 5 and 6:

```sh
docker compose run -T --rm --no-deps kudurru cluster join --offline \
  --data-dir /var/lib/kudurru/member --invitation-file /dev/stdin \
  --confirm-name node-b --confirm-address 10.0.0.12:8082 < node-b-invitation.json
docker compose up -d
```

## 3. Check the members

```sh
kudurru --context node-b cluster enrollment
kudurru --context node-b cluster promotion
```

- `mode` is `follower`, and `clusterID` is the same on each node.
- `missedPulls` is 0, and `reason` is `awaiting_missed_pulls`.
- `dig @10.0.0.12 nas.home.example` gives the same answer as the primary, for a name in one of your zones.

`kudurru nodes` and `kudurru cluster status` show only the node that answers. The list `members` in the enrollment shows all of them.

## 4. Changes through a follower

Send changes to the primary when you can. A follower sends the usual changes to the primary and gives you its answer.
Some changes work only on the primary, for example users, role bindings, TSIG keys and managed devices. A follower refuses them with `primary_required`.
See [what a follower does with a change](sqlite-join.md#what-a-follower-forwards-runs-itself-and-refuses).

The follower shows the change after its next copy, some seconds later.
Send a file with many objects, and each `kudurru restore`, to the primary. A request through a follower stops after 30 seconds.

Laptops with the agent can use every member. See [Managed devices on a SQLite cluster](devices.md#sqlite-cluster).

## 5. Promote a follower

Promote a follower when the primary is lost and does not come back soon.

CAUTION: Stop or isolate the old primary first, and promote only one follower.
If two nodes become primary at the same time, you lose the changes of one of them.

1. Save the review of the follower:

   ```sh
   kudurru --context node-b -o json cluster promotion > promotion-review.json
   ```

2. Read the file. Continue only when `eligible` is `true`.
3. Promote the follower:

   ```sh
   kudurru --context node-b cluster promote --review promotion-review.json \
     --confirm-node node-b --request-id promote-node-b-1 \
     --reason "node-a lost its disk"
   ```

4. Read the enrollment. It shows `mode: primary`. A restart is not necessary.
5. Point the dashboard, the CLI and your automation to the new primary. The other followers find it by themselves.

| `reason` in the review | Meaning |
|---|---|
| `eligible` | The primary did not answer for 10 seconds and two attempts. |
| `awaiting_missed_pulls` | The primary still answers, or you must wait. A wrong encryption key also gives this reason. |
| `serving_generation_pending` | The follower does not use its newest copy yet. Wait and read again. |
| `no_installed_image` | The follower has no full copy of the data. You cannot promote it. |
| `not_follower` | The node is not a follower. |
| `fenced` | The node knows a newer primary or a conflict. You cannot promote it. |

<a id="6-when-the-old-primary-returns"></a>

## 6. The old primary returns

Start the old primary with its own data directory. Do not join it again. In some seconds, it becomes a follower and copies the data of the new primary.

CAUTION: The new primary does not have the last changes that only the old primary accepted. Make them again on the new primary.

<a id="7-after-two-promotions"></a>

If two nodes were promoted, see [Recover from two promotions](sqlite-join.md#recover-from-conflicting-promotions).

## Retire a follower

1. Remove the node from the DNS settings of your clients, and stop it. After this procedure, a node that still runs continues to answer with old data.
2. On the primary, read the enrollment. Find the `memberID` of the node in `members`. A name is not sufficient, because names can occur again.
3. Remove the member:

   ```sh
   kudurru --context node-a cluster remove-member \
     --cluster-id "$CLUSTER_ID" --member-id "$PRIMARY_ID" \
     --source-digest "$SOURCE_DIGEST" --owner-digest "$OWNER_DIGEST" \
     --target-member-id "$FOLLOWER_ID" --confirm-node node-b \
     --reason "replace the hardware of node-b"
   ```

4. Read the enrollment again. The member shows `revoked: true`.

The old identity can never join again. You can use the name and the address for a new member. To retire a primary, promote a follower first.

## When a command does not succeed

CAUTION: Do not repeat a cluster command after a lost answer or `completion_unknown`. It is possible that the command was successful. Read the enrollment first.

| Answer | What to do |
|---|---|
| `409 conflict` | The data changed after your review, the name or address is in use, or the expiry is more than 10 minutes ahead. Read the enrollment again and use its new values. |
| `503 primary_required` | Send the command to the primary. |
| `503 unavailable` | The node is static, uses Kubernetes, or needs the restart after its activation. |
| `503 committed_output_unavailable` | The invitation exists, but its secret is lost. Create a new invitation. |
| `503 generation_pending` | Wait a second and read again. |

A cluster has a limit of 64 active members, 256 members in its history, and 64 invitations in total.
Used and expired invitations count, and no command removes them.
A follower does not read its own `objects.d/` files. Put them on the primary.
