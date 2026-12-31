# Runbooks

For other faults, use [Troubleshooting](../guide/troubleshooting.md).

<a id="upgrading"></a>
<a id="upgrading-from-01x"></a>

For upgrades and the change from 0.1.x, see [Upgrade](upgrade.md).

## Clients show only the gateway

**Symptom:** The query log shows the address of a router for many devices. Client groups do not work for single devices.

**Cause:** Something between the device and kudurru changes the source address.

1. Send a different name from each of two devices, and find both names in the query log:

   ```sh
   dig @10.0.0.53 device-a.identity-check.invalid
   ```

2. If the query arrives from the router, turn off its DNS proxy, DNS redirect or source NAT for DNS.
3. On Kubernetes, set `service.dns.externalTrafficPolicy: Local`.
4. Behind dnsdist, make sure that the DNS Service selects the edge pods. Check that both sides have the same proxy secret, and check the metric `kudurru_dns_dropped_total`.

If you cannot change the router, use a [client ID](client-identity.md).

## Block an abusive client at the edge

**Symptom:** One client or network floods dnsdist with queries. You need the role `operator` or `admin`.

1. Block the address for 1 minute to 7 days. On a SQLite cluster, send the command to the primary:

   ```sh
   kudurru edge block 192.0.2.7 30m --reason "query flood"
   ```

2. Check the block: `kudurru edge blocks -o wide`. dnsdist drops the queries after some seconds.
3. To end the block early, run `kudurru edge unblock <id>`.

The largest network is /16 for IPv4 and /32 for IPv6. A block continues when dnsdist restarts.

NOTE: After you restore an old backup or promote a follower, dnsdist can ignore new blocks for 5 minutes or longer.
To stop this wait, stop dnsdist, delete `edge-blocks.json` from its configuration directory, and start it again. This also deletes the saved blocks.

## The primary of an enrolled SQLite cluster is lost

**Symptom:** The primary does not answer. The followers answer DNS, but changes and password sign-in fail with 503.

1. If the primary comes back soon, wait. The followers continue by themselves.
2. Otherwise stop or isolate the old primary, and [promote one follower](sqlite-cluster.md#5-promote-a-follower).
3. Send the dashboard, the CLI, automation and dynamic updates to the new primary.
4. When the old primary is repaired, [start it with its own data](sqlite-cluster.md#6-when-the-old-primary-returns).

If only fenced members remain, see [Keep the data of a fenced member](sqlite-join.md#keep-a-fenced-members-data-when-its-primary-is-lost-for-good).

## A member with managed root anchors stays fenced or answers SERVFAIL

See [a member returns with different trust anchors](sqlite-join.md#a-member-returns-with-different-trust-anchor-state).

## Add a follower behind managed edges

Use this order when `upstreams.recursion.managedTopology` is `edges`:

1. Add the new node to `--backends` of each dnsdist, and restart dnsdist.
2. [Join the follower](sqlite-cluster.md#2-add-a-follower), but do not start it.
3. On the follower, set `managedTopology: edges`, and one entry in `managedEdges` for each dnsdist.
   `node.name` must agree with the name in `--backends`.
4. Start the follower.

If the node does not start with `this node has no installed cluster image`, the join is not complete. See [Recover an incomplete join](sqlite-join.md#recover-an-incomplete-join).

## Recover a quarantined managed root anchor

**Symptom:** `kudurru cluster anchors` shows `quarantined: true`, and recursion answers `SERVFAIL`. The node has no trusted root key.

You need the new root DS record from a source that you checked independently, for example [IANA](https://www.iana.org/dnssec/files).

CAUTION: This command changes what the node trusts. A wrong DS record lets an attacker forge DNS answers. Do not use the command for a damaged database.

1. Stop kudurru on the standalone node or on the primary. Do not recover followers.
2. Back up the data directory.
3. Read the state:

   ```sh
   kudurru anchors status --offline --database /var/lib/kudurru/state.db
   ```

   Continue only when `quarantined` is `true` and `authority.mode` is `primary` or `standalone`.

4. Use `version.digest` from the result and the new DS record:

   ```sh
   kudurru anchors recover --offline --database /var/lib/kudurru/state.db \
     --expected-digest "$DIGEST" \
     --reason "new root key, checked with IANA" \
     --ds '. 0 IN DS KEYTAG ALGORITHM DIGEST_TYPE DIGEST' \
     --root-server 198.41.0.4:53
   ```

5. Read `outcome`. Continue when it is `committed`. For `unknown`, read the status again before you repeat the command.
6. Start kudurru with the same `anchorMode` and `trustAnchors` as before. Do not put the new record into the settings.

The followers copy the result. If the root check of a follower stopped, restart it after it answers again.

## Cold start without the apiserver

A running pod continues to answer DNS when the Kubernetes API server is not available.
A pod that starts at this time uses its saved copy, `local.db`, only if `store.kube.expectedClusterID` is set.

**Prepare, while the API server is available:**

1. Read the ID of the cluster:

   ```sh
   kubectl get namespace kube-system -o jsonpath='{.metadata.uid}'
   ```

2. Set the ID and a volume in the Helm values:

   ```yaml
   priorityClassName: system-cluster-critical
   persistence:
     local:
       enabled: true
   config:
     node:
       store:
         kube:
           expectedClusterID: "REPLACE_WITH_THE_UID"
   ```

Without the ID, a pod that starts during the outage stops with an error and starts again in a loop.
Without the volume, a pod that moves to a different host has no saved copy and answers `SERVFAIL`.

**During the outage:**

1. Do not delete kudurru pods.
2. Check a pod: `curl -s http://<pod-ip>:8081/healthz`.
3. The saved copy is valid for 24 hours. After that, your own zones answer `SERVFAIL`, and other names continue to work.
   If you need more time, increase `store.kube.snapshot.maxAge` in `config.node`. Do this only with the volume, because it restarts the pods.

A pod that starts during the outage cannot read TSIG keys.
Clients whose policy uses a signed RPZ feed get `SERVFAIL` until you restart the pod with the API server available.

## Rotating the encryption key

CAUTION: Do not replace the key without the old one. kudurru then cannot read its stored secrets, and the nodes refuse each other.

Encrypt stored TSIG keys and authenticators again while both keys are set.
First read about [managed devices](devices-maintenance.md#change-the-encryption-key).

**Docker:** Follow [Change the encryption key](../guide/maintenance.md#change-the-encryption-key).
In a SQLite cluster, do each step on all nodes before the next step. Reseal the TSIG keys on the primary.

**Helm** (Kubernetes has no authenticators in kudurru):

1. If audit events from 0.1 exist, complete the [import of the audit keys](#auditlog-key-provisioning-and-upgrades) first.
2. Save the old key in a second Secret, and write a new key:

   ```sh
   umask 077
   kubectl -n kudurru-system get secret kudurru-encryption-key -o jsonpath='{.data.key}' | base64 -d > old.key
   kubectl -n kudurru-system create secret generic kudurru-encryption-key-previous --from-file=key=old.key
   kubectl -n kudurru-system create secret generic kudurru-encryption-key \
     --from-literal=key="$(openssl rand -base64 32)" --dry-run=client -o yaml | kubectl apply -f -
   ```

3. Set `auth.encryptionKeyPreviousSecret: kudurru-encryption-key-previous` in your values and run `helm upgrade` with your current chart version. The pods restart.
4. Run `kudurru tsigkeys list`. For each key with the source `store`, use its UID and resource version:

   ```sh
   kudurru tsigkeys reseal transfer-key. --uid UID --resource-version VERSION
   ```

5. Wait for 12 hours, or for your value of `auth.session.lifetime`. Old sessions end in this time.

CAUTION: If a stored TSIG key still needs the old key, its removal stops all signed transfers and updates. On SQLite, the node answers `SERVFAIL`.

6. Remove the value, run `helm upgrade` again, and delete the second Secret.
7. Keep `old.key` in a safe place as long as you keep a backup from before the change.

The proxy secret between dnsdist and kudurru has no old value. Change it on both sides at the same time. kudurru drops queries until both sides agree.

## AuditLog key provisioning and upgrades

On Kubernetes without a central database, kudurru signs the shared audit log. You create the keys. Without them, each replica keeps its events and does not share them. DNS continues.

**New installation:**

```sh
umask 077
CLUSTER_ID=$(kubectl get namespace kube-system -o jsonpath='{.metadata.uid}')
kudurru audit keys init --file audit-ring.json --cluster-id "$CLUSTER_ID" --namespace kudurru-system
kubectl -n kudurru-system create secret generic kudurru-audit-keys --from-file=ring.json=audit-ring.json
```

**Installation with audit events from 0.1:**

1. Set `audit.store: local` in the settings of all replicas, and wait until all of them restarted.
2. Save each old encryption key that signed events in a file with mode 0600.
3. Create the ring with these keys and a time after the last old event. The time must be in the past, in full seconds:

   ```sh
   kudurru audit keys init --file audit-ring.json --cluster-id "$CLUSTER_ID" --namespace kudurru-system \
     --legacy-master-file old-current.key --legacy-master-file old-previous.key \
     --legacy-before 2026-10-30T12:00:00Z
   ```

4. Create the Secret as above, and set `audit.store: auditlog`.
5. Check the events: `kudurru audit verify`. This needs a license key with the audit trail.

**Rotate or revoke a key:**

1. Rotate with `kudurru audit keys rotate --file audit-ring.json`. The old public keys stay, so that old events remain valid.
2. If a key is stolen, also revoke it with `kudurru audit keys revoke --file audit-ring.json --key-id <id>`.
3. Update the Secret:

   ```sh
   kubectl -n kudurru-system create secret generic kudurru-audit-keys --from-file=ring.json=audit-ring.json \
     --dry-run=client -o yaml | kubectl apply --server-side -f -
   ```

CAUTION: Back up `audit-ring.json` in a safe place. Other backups do not contain it. If you lose it, kudurru cannot verify the old events.

## Upgrade refused: stored objects are not valid in this release

**Symptom:** After an upgrade from 0.1, the log shows `state.db was written by an earlier kudurru` and a list of objects. The node does not start, and the data did not change.

1. Start the old version again with the same data.
2. Correct or delete each object in the list. If a file manages the object, change the file.
3. Stop the old version, and start the new version. Repeat if the message shows more objects.

| Object | What to do |
|---|---|
| Zone of type `secondary` or `stub` without servers | Add the servers, or delete the zone. |
| Zone of type `external`, `catalog` or `secondaryCatalog` | Delete the zone. SQLite does not have these types. |
| Two zones with one `spec.zoneName` | Keep one. |
| Zone with an incorrect address in `queryACL`, `transferACL` or `notifyTargets` | Correct the address. |
| Zone with an incorrect `spec.policy.update` or `updatePolicies` | Use `deny`, or `allow` with correct [update policies](dynamic-updates.md). |
| Policy with an incorrect entry in `spec.rewrites` | Give `targets` or `cname`, not both, and a correct `type`. |

A correct secondary or stub zone that 0.1 did not serve starts to work after the upgrade. Delete it first if you do not want it.

## Central database unavailable

**Symptom:** The alert `KudurruCentralDatabaseDown`, or `CentralUnreachable`. DNS continues, and the nodes keep their data.

1. Run `kudurru doctor` on a node. It shows the cause.
2. Correct the database or the network. The nodes connect again in about one minute.
3. Until then, select the name of the node that you use in the query log, not **All nodes**.

`CentralMigrating` is not a failure: [wait](postgres.md#upgrades).

`CentralIncompatible` means that this node is too old for the database. Upgrade the node.

## Inspect the NOTIFY source address

**Symptom:** A secondary server refuses the NOTIFY messages of kudurru because of their address.

Run this command on the node. `secondary-key` is the name of a TSIG key in the configuration file of the node:

```sh
kudurru doctor --notify --notify-key secondary-key --notify-target dns.example:53
```

The result shows the source address. The target is this kudurru node, at an address that is not loopback.
The route to your secondary server can be different, so also read the log of that server.

## Secondary refresh reports a non-authoritative response

**Symptom:** The log shows `secondary: non-authoritative response`. The zone continues to answer from its last copy until this copy expires.

1. Check the serial number of the zone on each primary server.
2. If they are different, correct the copy between the primary servers, or use one of them only.

Do not turn off TSIG.

## Recursive group gets no answers

**Symptom:** All names of a recursive group answer `SERVFAIL` with EDE 22, and the metric `kudurru_upstream_healthy` is 0.

1. Ask a root server from the node, over UDP and TCP:

   ```sh
   dig @198.41.0.4 . NS +norec
   dig @198.41.0.4 . NS +norec +tcp
   ```

2. If there is no answer, open outgoing UDP and TCP port 53 to all addresses.
3. If your provider redirects port 53, recursion cannot work. Use upstream servers with DNS over TLS or HTTPS.
4. If only IPv6 fails, set `upstreams.recursion.ipv6` to `off`.

## External zone stays empty or stale

**Symptom:** A zone of type `external` does not show the names of your Ingresses, routes or Services.

Read the conditions with `kubectl describe dnszone <name>`:

| Reason | What to do |
|---|---|
| `SourcesNotRead` | Set the Helm value [`externalZones.enabled`](helm.md#external-zones-externalzonesenabled). |
| `SourcesIncomplete` | The message names the kind. Check the permissions, and check that the Gateway API CRDs are installed. |
| Log: `record set name held by another writer` | Delete the other record set if you do not need it. |

Limits: 4,096 objects or 32 MiB for each kind, 8 zones for each source and 1,000 addresses for each name.
If a kind is too large, the old records stay. Turn off this kind in `spec.external` of each zone.

## AuditLog CRD missing

**Symptom:** The log shows `the AuditLog CRD is not installed`, and each replica shows only its own events.

[Upgrade the chart `kudurru-crds`](upgrade.md#helm), then restart the kudurru pods.

## License key expired or invalid

**Symptom:** The dashboard shows a banner, or a function answers `402 license_required`. DNS continues.

1. Run `kudurru license status` on the node. For an incorrect key, `kudurru license verify <key>` shows the reason.
2. Put the new key where the node reads the old one. The node reads it in about one minute.

An expired key works for 30 more days. After that, the [limits without a key](../guide/dashboard/license.md) apply.
dnsdist and keepalived continue with an expired key, also after a restart. They refuse to start only without a valid key that includes the edge.

With `externalDNS.crd.enabled`, kudurru does not read changes of `DNSEndpoint` objects after these 30 days. The records that exist stay.
