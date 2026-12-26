# Background integrations

An integration connects kudurru to an external service and runs in the background.
DNS answers never wait for it.

| Provider | What it does |
|---|---|
| <a id="cloudflare-publication"></a>[Cloudflare](integrations-cloudflare.md) (preview) | Publishes the records that you select to a Cloudflare zone |
| <a id="unifi-inventory"></a><a id="unifi-optional-writes"></a>[UniFi](integrations-unifi.md) (preview) | Reads clients for local names and client groups. Writes to the controller only on your command |
| <a id="tier-b-webhook-clients-and-actions"></a><a id="hook-events"></a><a id="tier-b-webhook-records"></a><a id="external-dns-webhook-sidecar"></a><a id="check-an-external-webhook"></a>[Webhook](integrations-webhook.md) | Exchanges clients, records, actions and events with your own HTTPS service |

NOTE: The Cloudflare and UniFi integrations are a preview in v0.2.0. They were not tested with the real services.
Do not use them in production.

The [external-dns webhook](integrations-webhook.md#receive-records-from-external-dns) is a separate listener that receives records.

## Before you start

- Get a [license key](../guide/dashboard/license.md) that covers integrations.
- Use an account with the `admin` role, or a Kubernetes ClusterRole with the `integrations.*` permissions.
- Compare your store with this table.

| Capability | SQLite | Kubernetes |
|---|---|---|
| Cloudflare publication | Yes | Yes |
| UniFi clients and client groups | Yes | Yes |
| UniFi records (`spec.unifi.inventory`) and writes (`spec.unifi.push`) | Yes | Refused |
| Webhook | Yes | Refused |
| Where it runs | The primary node | One elected replica, only for objects in the release namespace |

`kudurru integrations manifests` lists the providers, their credentials and the fields that your node refuses.

## Grant the credentials

An integration names a file or an environment variable. It never contains the secret.
Allow each name in the configuration of the node, then restart the node:

```yaml
credentials:
  allowedFiles:
    - /run/secrets/unifi-api-key
  allowedEnvironment:
    - CLOUDFLARE_API_TOKEN
```

- Use `file: /run/secrets/unifi-api-key` or `env: CLOUDFLARE_API_TOKEN` in the object.
- Use absolute paths. When the content of a file changes, kudurru reads it again and restarts the integration.
- `secretRef` does not work. On Kubernetes, mount the Secret as a file.

CAUTION: Any person who can create an integration can use every credential in this list.
Give `integrations.write` and `integrations.secrets` only to persons whom you trust with these secrets.

## Create an integration

In the dashboard, open **System** > **Integrations** and click **New integration**.
You can also apply a YAML document with `kudurru apply -f`, or put it in the objects directory.
On Kubernetes, use `kubectl apply`.

An integration starts immediately. Set `spec.suspend: true` to store it without a start.

- A change of a credential, the type or the destination also needs `integrations.secrets`.
- Without a license, you can change, suspend and delete an integration, but you cannot create one.

## Review and run

Each command names the exact object that you reviewed. Read its UID and revision first:

```sh
kudurru integrations list -n default
kudurru integrations get publisher -n default -o json
kudurru integrations check publisher -n default --uid <uid> --revision <revision>
kudurru integrations preview publisher -n default --uid <uid> --revision <revision>
kudurru integrations sync publisher -n default --uid <uid> --revision <revision> --mode publish --preview-digest <digest>
```

`check` tests the endpoint and the credential. `preview` shows the changes and prints the digest.
Use `sync --mode observe` without a digest for a UniFi integration that only reads clients.
The page of the integration has the same functions: **Check**, **Preview**, **Publish this plan** and **Sync now**.

| Answer | What to do |
|---|---|
| `409` | The object, the source or the provider changed. Read the object and preview again. |
| `integration_uncertain` | The provider possibly applied the change. Look at the provider before you send a new command. |
| `503` with `hint.holder` (Kubernetes) | Send the command to the replica that the hint names. |
| `primary_required` (SQLite follower) | Send the command to the primary. |

<a id="deleting-an-integration"></a>

## Delete an integration

`spec.deletionPolicy` decides what happens to the published records.

| Policy | Result |
|---|---|
| `Retain` (default) | kudurru removes the object immediately. The records stay at the provider. A new integration cannot take them over. |
| `Delete` | The object shows `Terminating` while kudurru removes its own records and the local data of the integration. Then the object goes away. |

`Delete` removes only records that kudurru can prove are its own. It also overrides `upsert-only` and `create-only`.
With `Retain`, local records from UniFi can stay until they expire.

Click **Delete** on the page, use `kudurru delete integrations publisher -n default`, or remove the document from the objects directory.
On Kubernetes, use `kubectl delete`.
A cleanup continues after a restart, and it can take several minutes for a large zone.

### If the cleanup stops

`kudurru integrations get publisher -n default` shows the reason.

| Reason | What to do |
|---|---|
| `LicenseUnavailable` | Install a valid license key. |
| `Suspended` | Remove `spec.suspend`. |
| `CredentialsUnavailable` | Restore the file or the variable. |
| `RecordsConflict` | Remove or move the record of the other owner. |
| `OwnershipUnproven` | Look at the record at the provider. Remove it if it is not necessary. |
| `DestinationRemoved` | Add the zone to the object again. |
| `LocalStateRemains` | Look at the finalizers of the record sets and zones that the integration made. |
| `PendingRecovery`, `CapacityExceeded` | Release the integration. Then check the provider. |
| `ProviderFailed`, `ProvisionFailed`, `RateLimited`, `BudgetExhausted`, `SnapshotIncomplete`, `CleanupFailed` | Wait. kudurru tries again. Read the server log if the reason stays. |

### Release without cleanup

CAUTION: A release leaves the records at the provider. You must remove them by hand.

```sh
kudurru integrations release publisher -n default --uid <uid> --revision <revision>
```

The command needs `integrations.release` and no license.
A document with `deletionPolicy: Retain`, or without this line, has the same effect when you apply it to a `Terminating` object.

<a id="sqlite-integration-sizing"></a>

## Size limits on SQLite

- Plan for about 1,000 stored objects of all kinds. Test larger installations with your own data and query load.
- At 100,000 objects or 256 MiB of documents, all integrations stop, and so does replication.
- Each record change of an integration stores one more object until a `Delete` cleanup.
- kudurru must read the full store in 10 seconds. If not, the status shows `CaptureDeadlineExceeded` and no integration runs.
- One destination can have 10,000 records.

Watch `kudurru_integration_captures_total` and `kudurru_integration_capture_seconds` by `result`.
