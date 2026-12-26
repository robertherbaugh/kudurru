# Connect your own webhook

A webhook integration connects kudurru to an HTTPS service that you write or run.
Webhook integrations need the SQLite store.
On this page you also find the listener for external-dns, which works on both stores.

Read [Background integrations](integrations.md) first for the license, the permissions and the credentials.

## Connect a service

1. Allow the credential files in `credentials.allowedFiles` and restart the node.
2. Save this document as `webhook.yaml`:

   ```yaml
   apiVersion: kudurru.io/v1alpha1
   kind: Integration
   metadata: {name: records, namespace: default}
   spec:
     type: webhook
     credentials:
       bearerToken: {file: /run/secrets/webhook-token}
       ca: {file: /run/secrets/webhook-ca.pem}
     webhook:
       endpoint: https://records.example.com/provider
       timeout: 10s
     resync: 1m
     deletionPolicy: Retain
   ```

3. Apply it with `kudurru apply -f webhook.yaml`.
4. Look at the state with `kudurru integrations get records -n default`.

For a client certificate, use the credentials `clientCertificate` and `clientKey` instead of `bearerToken`.

The service tells kudurru what it can do:

| Capability | What kudurru does | You also need |
|---|---|---|
| Clients | Reads the client list each minute, or at a shorter `resync`. A client expires 3 minutes after the service last saw it. | Nothing |
| Actions | Lists the actions of the service. An action runs only on your command. | Nothing |
| Hooks | Sends events to the service | `hmacKey` |
| Records | Publishes records to the service | `domains` |

kudurru refuses a service with hooks when `hmacKey` is missing.
It also refuses a service that has only records when `domains` is missing.

## Send events to the service

Add a signing key of 32 to 4096 raw bytes. Do not write it as hexadecimal text:

```yaml
spec:
  credentials:
    hmacKey: {file: /run/secrets/webhook-hmac}
```

CAUTION: The service receives events for all namespaces, with names, error reasons and the ID of the primary node.
Connect only a service that has permission to see this data.

kudurru sends each event to `POST /events` below the endpoint:

```json
{"topic":"record.changed","time":"2026-11-10T12:00:00Z","payload":{}}
```

| Header | Content |
|---|---|
| `X-Kudurru-Delivery` | The ID of the event. A repeated event has the same ID. |
| `X-Kudurru-Signature` | `sha256=` and the HMAC-SHA256 of the exact body, in hexadecimal text |

The topics are `record.changed`, `zone.changed`, `blocking.toggled`, `integration.error` and `cluster.leader_changed`.

Write the service with these rules:

- Check the signature before you use the event.
- Answer `2xx` to accept an event. After a `5xx` or a timeout, kudurru tries again for 24 hours.
- A `4xx` answer drops the event. The integration then shows `EventDeadLettered`.
- Use the delivery ID to ignore an event that you already have. The order of events is not guaranteed.
- `zone.changed` with `change: "resync"` means that kudurru possibly missed changes. Read the zone again.
- There is no event when a timed pause of blocking ends. Use `disabledUntil` from the first event.

## Publish records to the service

Add the domains to `spec.webhook`:

```yaml
spec:
  webhook:
    endpoint: https://records.example.com/provider
    domains: [example.com]
    policy: sync        # or upsert-only, create-only
```

The service must have the record routes of an external-dns webhook provider: `GET /records`, `POST /records` and `POST /adjustendpoints`.
The external-dns listener of a different kudurru cluster is also possible.

- Each domain must be in the domain filter of the service. One name outside the filter stops the full sync.
- Do not use names that start with `_kudurru-`.
- A service can have 10,000 record sets.
- Each change uses about three requests, from a budget of 1,000 requests in 5 minutes.

CAUTION: Publication starts immediately, without a review. Use a test domain first.

### How kudurru knows its own records

For each record set, kudurru writes a TXT record at `_kudurru-<type>.<name>`. The service must store TXT records and names with an underscore.
kudurru changes only records with its own TXT record. All others are conflicts.

- If the service does not store the TXT record, the change stays open and the state is `ConflictsOrPending`.
- If the TXT record of a removed kudurru blocks a name, delete that TXT record at the service.
- If you remove one domain from `domains`, the policy `sync` deletes its records.
- If you remove all domains, the records stay. Use `deletionPolicy: Delete` to remove them with the integration.

## Test a service

`kudurru integrations webhook conformance` calls a service directly. It does not use your kudurru login.
Use it before you create the integration:

```sh
kudurru integrations webhook conformance https://webhook.example.test/provider \
  --ca-file /run/secrets/provider-ca.pem \
  --bearer-file /run/secrets/provider-token
```

The report is JSON. `passed: true` means that all tests that ran were successful.
`complete: false` means that a capability was not tested, for example because it changes data.

CAUTION: The next command changes data at the service, and kudurru does not undo the change. Use only a test service.

```sh
kudurru integrations webhook conformance https://webhook.example.test/provider \
  --ca-file /run/secrets/provider-ca.pem \
  --bearer-file /run/secrets/provider-token \
  --allow-mutations --changes-file reviewed-changes.json --expect-endpoints-file expected.json
```

| Option | Content |
|---|---|
| `--changes-file` | An external-dns `Changes` document |
| `--expect-endpoints-file` | `{"contain":[endpoints],"absent":[endpoints]}`, compared with the record list after the change |
| `--event-file` with `--hmac-file` | One event and the signing key |
| `--action` with `--params-file` | One action and its parameters |

`effect_uncertain` means that the service possibly made the change. Look at the service before you run the command again.

## Receive records from external-dns

external-dns can write the names of a Kubernetes cluster into your kudurru zones.
Turn on the listener in the configuration of the node:

```yaml
externalDNS:
  webhook:
    enabled: true
    listen: 127.0.0.1:8888
    tokenFile: /run/secrets/external-dns-token
```

With Helm, set two values. The first opens the port, and the second turns on the listener:

```yaml
externalDNS:
  webhook:
    enabled: true
config:
  node:
    externalDNS:
      webhook:
        enabled: true
        tokenFile: /run/secrets/external-dns-token
```

The [settings reference](/reference/configuration/#externalDNS.webhook.enabled) lists all keys, such as the namespace and the zone selector.
The token must have 16 characters or more. Restart the node after you change the token.

CAUTION: Without `tokenFile`, the listener accepts every client. The listener uses HTTP without encryption.
Keep it on the loopback address, or put an HTTPS proxy in front of it.

external-dns cannot send the token itself. Run the relay in the same pod:

```sh
kudurru externaldns-webhook \
  --listen 127.0.0.1:8888 \
  --upstream https://dns.example.com/external-dns \
  --upstream-token-file /run/secrets/external-dns-token \
  --upstream-ca-file /run/secrets/webhook-ca.pem
```

Start external-dns with `--provider=webhook` and `--webhook-provider-url=http://127.0.0.1:8888`.

- The relay listens only on a loopback address. It always checks the certificate of the upstream.
- Restart the relay after you change the token or the CA file.
- The relay does not repeat a failed request. Look at the records before you send a change again.

On Kubernetes, kudurru can also read `DNSEndpoint` objects without external-dns. Set `externalDNS.crd.enabled` for this.
