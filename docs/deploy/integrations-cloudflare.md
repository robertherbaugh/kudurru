# Publish records to Cloudflare

This integration copies the records that you select from your kudurru zones to a Cloudflare zone.
Read [Background integrations](integrations.md) first for the license, the permissions and the credentials.

NOTE: This integration is a preview in v0.2.0. It was not tested with a real Cloudflare account.
Use a test zone, not a production zone.

## Before you start

- The names must be in a primary zone in kudurru. See [Zones and records](../guide/dashboard/zones.md).
- Create a Cloudflare API token that can read the zone and edit its DNS records.
- Write the token to a file or an environment variable, and [allow that name](integrations.md#grant-the-credentials) on the node.

CAUTION: A publisher starts immediately and writes to Cloudflare without a review.
Use a label that only one test record set has for your first integration.

## Create the integration

1. Put a label on the record sets that you want to publish, for example `kudurru.io/publish: cloudflare`.
2. Save this document as `cloudflare.yaml`:

   ```yaml
   apiVersion: kudurru.io/v1alpha1
   kind: Integration
   metadata: {name: publisher, namespace: default}
   spec:
     type: cloudflare
     credentials:
       apiToken: {env: CLOUDFLARE_API_TOKEN}
     cloudflare:
       zones:
         - zone: example.com
           select:
             labels: {kudurru.io/publish: cloudflare}
             types: [A, AAAA, CNAME, TXT, MX]
           defaults: {proxied: false, ttl: 1}
           policy: sync
     deletionPolicy: Retain
     resync: 10m
   ```

3. Apply it:

   ```sh
   kudurru apply -f cloudflare.yaml
   ```

On Kubernetes, use the release namespace and `kubectl apply`.
The dashboard has the same fields: **System** > **Integrations** > **New integration**.

## Check the result

```sh
kudurru integrations get publisher -n default
kudurru get integrations publisher -n default -o yaml
```

The phase is `Ready` when the records at Cloudflare agree with kudurru.
`status.records` counts the records that kudurru manages, the conflicts and the open changes.
Then add the label to more record sets.

To send a change before the next `resync`, [preview and publish](integrations.md#review-and-run) it.

## Select the records

| Field | Effect |
|---|---|
| `select.labels` | Publishes only records with all these labels. Without labels, kudurru publishes all records in the zone. |
| `select.types` | Limits the record types. |
| `select.exclude` | Exact names or `*.suffix` patterns that kudurru never publishes |
| `policy` | `sync` creates, changes and deletes. `upsert-only` does not delete. `create-only` only creates. |
| `defaults` | The proxy setting, the TTL and the comment of each record. A TTL of 1 is the automatic TTL of Cloudflare. |
| `translate` | Changes an address prefix into another prefix of the same size, for example a private one into a public one |

Two more settings are in the zones and records:

- `spec.publish` of a zone names an integration and selects more records for it, with its own policy.
- An endpoint with `kudurru.view: public` goes to Cloudflare, but kudurru does not serve it to local clients. A record for one client group never goes to Cloudflare.

The [Integration reference](/reference/crds/integration/) lists all fields.

## Records of other owners

kudurru adds a marker to the comment of each record that it creates.
It changes and deletes only records with its own marker. It reports all others as conflicts and does not touch them.

To take over records that exist, set one of these fields for the zone:

| Field | Takes over |
|---|---|
| `adoptUnowned: true` | Records at the selected names that have no owner marker |
| `adoptFrom.externalDNSOwner` | Records of the external-dns owner with this ID |

CAUTION: Stop external-dns for these names before you take over its records. Two programs must not manage the same record.

## If the state is not Ready

| Reason | Meaning | What to do |
|---|---|---|
| `CredentialsUnavailable` | The node cannot read the token. | Check the path or the name in `credentials.allowedFiles` or `credentials.allowedEnvironment`. |
| `ConflictsOrPending` | A record has another owner, or kudurru does not know the result of a change. | Open **Preview**. It lists the records that kudurru does not touch. |
| `ReconcileFailed` | The last synchronization failed. | Run `kudurru integrations check` and read the server log. |
| `SourceConflicted` (Kubernetes) | A zone has a record set that is `Duplicated`, `Occluded` or `Invalid`. | Correct the record sets that the message names. |

`SourceConflicted` stops all Cloudflare publication until you correct the record set.
Thus, a person who can create record sets in a published zone can also stop the publication.
Limit who can create them, or make the record set selector of the zone smaller.

## Limits

- All Cloudflare integrations of a cluster share a budget of 1,000 requests in 5 minutes. A large first publication takes some time.
- A zone can have 10,000 records.
- When Cloudflare is not available, kudurru continues to answer DNS and tries again later.
- To stop the publication but keep the records, set `spec.suspend: true`. To remove them, [delete the integration](integrations.md#delete-an-integration) with `deletionPolicy: Delete`.
