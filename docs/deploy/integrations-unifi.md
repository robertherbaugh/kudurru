# Connect a UniFi controller

This integration reads the clients of a UniFi controller. It can give them local names and put them into client groups.
It writes to the controller only when you run a command.
Read [Background integrations](integrations.md) first for the license, the permissions and the credentials.

NOTE: This integration is a preview in v0.2.0. It was not tested with a real UniFi controller.
Do not use it in production.

## Before you start

- You need a controller with HTTPS. The integration uses the UniFi Network 10.6.106 API.
- Create an API key in UniFi and [allow its file](integrations.md#grant-the-credentials) on the node.
- For local names, create a primary zone, for example `home`. It must accept record sets from the namespace of the integration.

On Kubernetes, only client groups and client names are available. Local records and all writes are refused.
The settings that only the writes use have no effect there: `dnsServers`, `networks`, and the filters of `mirrorRecords`.
kudurru stores the names, addresses and MAC addresses in Secrets in its namespace. Limit who can read them.

## Read clients

1. Save this document as `unifi.yaml`:

   ```yaml
   apiVersion: kudurru.io/v1alpha1
   kind: Integration
   metadata: {name: inventory, namespace: default}
   spec:
     type: unifi
     credentials:
       apiKey: {file: /run/secrets/unifi-api-key}
     unifi:
       endpoint: https://controller.example.com
       poll: 1m
       inventory:
         zoneRef: {name: home}
         reverseZones: disabled
         nameTemplate: '{{ .Name | slug }}'
       groups:
         byNetwork: {LAN: devices}
     deletionPolicy: Retain
   ---
   apiVersion: kudurru.io/v1alpha1
   kind: ClientGroup
   metadata: {name: devices, namespace: default}
   spec:
     sources:
       integrationRef: {name: inventory}
   ```

2. Apply it:

   ```sh
   kudurru apply -f unifi.yaml
   ```

| Field | Effect |
|---|---|
| `inventory` | Makes a local record for each client in the zone. Remove this block when you want only groups. |
| `inventory.reverseZones` | `auto` also makes reverse zones and PTR records. |
| `groups.byNetwork` | Puts the clients of a UniFi network into a client group |
| `groups.byNote` | A prefix. With `group:`, a client with `group:kids` in its note goes into the group `kids`. |
| `tlsFingerprint` | Accepts a controller certificate with this `sha256:` fingerprint, for example from a private CA |

The client group must name the integration in `sources.integrationRef`, as in the example. Without it, the group gets no members.
A client without a MAC address cannot get a group from UniFi.

### Check the result

```sh
kudurru integrations get inventory -n default
kudurru records list home
```

Open **Filtering** > **Inventory** and **Filtering** > **Groups** to see the clients.

### How long the data stays valid

- kudurru reads the controller at each `poll` or `resync`, whichever is shorter. For a `poll` of more than 10 minutes, set `resync` too.
- The data expires after three `poll` intervals without a successful read. Then the local records and the group members go away.
- On Kubernetes, use a `poll` of 2 seconds or more. A shorter value can interrupt the groups.

## Write to the controller

All writes are off by default. Turn on only the ones that you use:

```yaml
spec:
  type: unifi
  unifi:
    endpoint: https://controller.example.com
    legacy: true                 # only for clientActions
    push:
      dhcpDNSServers: true
      dnsServers: [192.0.2.53, 192.0.2.54]
      networks: [LAN, IoT]
      clientActions: true
      mirrorRecords:
        enabled: true
        domains: [example.com]
        types: [A, CNAME]
        labels: {mirror: unifi}
        exclude: ["*.internal.example.com"]
```

In the commands below, the integration has the name `gateway`.
Read the UID and the revision with `kudurru integrations get`, as in [Review and run](integrations.md#review-and-run).
The actions need the permission `integrations.act`. The page of the integration shows them after **Load actions**.

### Set the DNS servers of DHCP

The action writes `dnsServers` into the DHCP settings of the networks. Use one to four IPv4 addresses.

1. Preview the change:

   ```sh
   kudurru integrations act gateway dhcp-dns-servers -n default --uid <uid> --revision <revision> --params '{"mode":"preview"}'
   ```

2. Write down the current servers from the preview. kudurru does not restore them.
3. Apply the plan with its digest:

   ```sh
   kudurru integrations act gateway dhcp-dns-servers -n default --uid <uid> --revision <revision> --params '{"mode":"apply","digest":"<digest>"}'
   ```

kudurru refuses the plan when a network changed after the preview, is missing or has no DHCP server.

### Copy records to the gateway

`mirrorRecords` writes A and CNAME records as DNS policies of the site. The gateway can then answer when kudurru is down.
Use `preview` and `sync --mode publish` as for Cloudflare. kudurru never writes them in the background.

- A policy that kudurru did not create is a conflict. kudurru does not change it.
- Records with the view `public`, wildcards and names of more than 127 characters stop the preview. Put them in `exclude`.
- If you turn off `mirrorRecords`, the policies stay in UniFi. `deletionPolicy: Delete` removes them with the integration.

If the sync answers `integration_uncertain`, kudurru refuses the next sync until the state is clear:

1. Look at the DNS policies in UniFi.
2. After a create, remove the new policies.
3. After an update or a delete, finish the change by hand, as the preview shows it.
4. Wait for the next poll, then preview again.

### Block a client

With `clientActions` and `legacy: true`, you can block and unblock a client by its MAC address:

```sh
kudurru integrations act gateway block-client -n default --uid <uid> --revision <revision> --params '{"mac":"02:ab:cd:00:00:01"}'
kudurru integrations act gateway unblock-client -n default --uid <uid> --revision <revision> --params '{"mac":"02:ab:cd:00:00:01"}'
```

The audit log records each action. If an action answers `integration_uncertain`, look at the client in UniFi first.
kudurru does not repeat it.
