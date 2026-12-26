# Zones and records

A zone is a part of the DNS name space that kudurru answers for.
Use this page to create zones, change records, and import or export a zone.
For your first local name, follow [Create a local DNS name](../local-dns/create-name.md).

**Before you start**

- You need the `admin` role to create zones.
- The `operator` role can change records.
- A `zone-admin` binding gives control of one zone or one zone group. See [Role bindings](../../deploy/rolebindings.md).

## Zone types

| Type | What kudurru does | Where you change the records |
|---|---|---|
| Primary | It answers from the records that you keep in kudurru. | In kudurru |
| Forward | It sends the queries for the zone to an upstream group. | On the external server |
| Secondary | Each node copies the zone from an external primary server. | On the external primary |
| Stub | Each node finds the name servers of the zone and asks them directly. | On the external server |

A block list cannot block a name in a primary zone.
The zone `.` is a forward zone that the system makes. It sends all other queries to the group `default`.
You cannot delete it.

On Kubernetes, kudurru can also fill a zone of the type `external` from Ingresses, Gateway API routes and LoadBalancer Services.
Set the Helm value `externalZones.enabled` to `true` for this. You edit those objects, not the records.

![The Zones page with a table of zones and the buttons Import zone file and New zone.](../images/zones.png)

*Figure 1. The Zones page shows the type, serial, availability and owner of each zone.*

## Create a zone

1. Open **DNS** > **Zones**.
2. Click **New zone**.
3. Select a type on **Type**, then click **Next**.
4. Enter the **Zone name** on **Apex**, for example `home.arpa`. Click **Next**.
5. Complete the step for your type. The sections below explain the fields.
6. Click **Next**.
7. Check the values on **Review**, then click **Create zone**.

### Create a primary zone

All fields on **Records and access** have a default.

| Field | Meaning |
|---|---|
| **Resolve missing names publicly** | See [Override local names](#override-local-names-and-resolve-the-rest-publicly) |
| **Name servers** | The NS records. If you add none, kudurru uses its own name. |
| **Default TTL** | The TTL of records that have no TTL of their own |
| **SOA** fields | Times for secondary servers and caches |
| **NOTIFY TSIG key**, **NOTIFY source address** | See [Send changes to secondary servers](#send-changes-to-secondary-servers) |
| **Who may query** | The clients that can query the zone. The default is **Everyone**. |

Two choices of **Who may query** use the **Query ACL**. It is a list of addresses or ranges, and the first match wins.
Put `!` before an entry to deny it, for example `!192.168.1.66`. kudurru refuses a client without a match.

### Create a forward zone

Use a forward zone for a company or Active Directory domain.

1. [Create an upstream group](upstreams.md#create-an-upstream-group) for the servers of the domain first.
2. Select it in **Upstream group** on **Upstream**.
3. Select **DNSSEC validation**. **Default** uses the setting `dnssec.enabled`, which is off after installation.

A recursive group ignores this choice. It uses its own [DNSSEC settings](../../deploy/dnssec-validation.md).

### Create a secondary zone

1. Add one or more servers in **Primary servers**, in the order of preference. The default port is 53.
2. Select **TCP** or **TLS** in **Transfer transport**.
3. Enter the **TSIG key name** if the primary needs a key. Every node must have [this key](../../deploy/tsig-keys.md).
4. Permit the source address of each kudurru node on the primary server.

With **TLS**, each node must trust the certificate of the primary. The certificate must contain the host name or address that you enter.
For the standard TLS port, add `:853` to the server.

If a transfer fails, the node keeps its last copy until the copy expires. Then it answers SERVFAIL for this zone.
Keep the data directory on persistent storage, because a new node must copy the zone again.
You cannot edit, import or export the records of a secondary zone.

### Create a stub zone

Add 1 to 16 servers in **Bootstrap servers**. Each node asks them for the name servers of the zone.
The default is UDP port 53. For TCP, use a form such as `tcp://ns.corp.example:5353`. Stub zones do not support TLS.

If a node cannot find the name servers again before the route expires, it answers SERVFAIL for the zone.

## Override local names and resolve the rest publicly

Use this when a public domain needs some local addresses. You do not change the public DNS records.

1. Create a primary zone for the public domain, for example `example.net`.
2. Select **Resolve missing names publicly** on **Records and access**.
3. Select a **Fallback upstream group**, or keep **Normal resolver routing**.
4. Create the zone and add the local records, for example `auth`.

For an existing zone, click **Edit** in **Zone settings**.
`auth.example.net` now gets your local answer, and `www.example.net` gets the public answer.

Know these limits:

- The fallback applies to missing names, not to missing types. If `auth` has only an A record, an AAAA query gets no data.
- Wildcard records also stop the fallback for the names that they match.
- If you disable or delete a local record, clients get the public answer again.
- SOA, NS and ANY queries for the zone name stay local. Zone transfers and NOTIFY are not available.
- Local answers have no DNSSEC signatures. A client that validates a signed domain itself can refuse them.
- A BIND export contains only the local records.

In YAML, an empty `fallback` object uses the normal routing:

```yaml
apiVersion: kudurru.io/v1alpha1
kind: DNSZone
metadata:
  name: example-net
spec:
  zoneName: example.net.
  type: primary
  fallback: {}          # or {upstreamGroup: public}
```

## Add a record

1. Open **DNS** > **Zones** and click the zone name.
2. Click **Add record**.
3. Enter the **Name** relative to the zone. Use `@` for the zone name itself.
4. Select the **Type**.
5. Keep **TTL** at **Zone default**, or select a time.
6. Enter the value under **Target 1**.
7. Click **Add target** if the name needs more values.
8. Click **Add record**.

![The Add a record dialog with Name, Type, TTL, a target and the switch Disabled.](../images/record-editor.png)

*Figure 2. One record can have more than one target.*

**Served to** selects who gets the record. A record for a client group replaces the default record of the same name and type for that group.
**Published only (public)** sends the record to integrations, and kudurru never answers with it.

## Edit or delete a record

1. Enter a name, type or value in the filter field of the zone page.
2. Click **Edit** or **Delete** in the row.
3. Change the values and click **Save record**, or confirm the deletion.

![A zone page with its owner, readiness, record table and import and export buttons.](../images/zone-detail.png)

*Figure 3. The table shows the record set that stores each record.*

To stop the answers for a record but keep it, turn on **Disabled**.
**Edit** is not available for a row without a record set, such as SOA, apex NS and [dynamic](../../deploy/dynamic-updates.md) or DHCP names.

CAUTION: **Delete** on a row without a record set removes that name and type from every record set of the zone.

## Import or export a zone

1. Click **Export** on the zone page, then click **Download**. Keep this copy.
2. Click **Import BIND**.
3. Select a **Zone file**, or paste the text.
4. Click **Import** and read the warnings.
5. Check the records in the table.

The import does not change the SOA record and the NS records of the zone name.
To create a zone from a file, click **Import zone file** on the **Zones** page.

## Send changes to secondary servers

Zone transfers and NOTIFY are off by default. Set them in the YAML of the zone:

```sh
kudurru zones options get home -o yaml > options.yaml
# edit spec.policy in options.yaml, then:
kudurru zones options set home -f options.yaml
```

```yaml
spec:
  policy:
    zoneTransfer: useNetworkACL
    transferACL: [192.0.2.20]
    notify: specified
    notifyTargets: [192.0.2.20]
    notifyTSIGKeyRef: notify-key.example.
    notifySource: 192.0.2.10
```

The last two fields are optional. Without a NOTIFY key, kudurru uses the first transfer key. Without any key, NOTIFY has no signature.
If the key or the source address is not available, the NOTIFY fails. kudurru does not use a different one.
The [zone reference](../../../docs-site/content/reference/crds/dnszone.md) has all fields.

**Send NOTIFY** on the zone page tells the secondary servers to look for changes now.

## Zones that you cannot change

The column **Managed by** shows the owner. If a file or Kubernetes manages a zone, its buttons are not available.
Change the file or the Kubernetes resource instead.

## Use the command line

`<zone>` is the object name. The dashboard uses the zone name without the last dot, for example `home.arpa`.
`kudurru zones list` shows the names.

| Task | Command |
|---|---|
| List zones | `kudurru zones list` |
| List the records of a zone | `kudurru records list <zone>` |
| Add a record | `kudurru records add <zone> nas.home.arpa A 192.168.1.10 --ttl 300` |
| Remove a record | `kudurru records rm <zone> nas.home.arpa A` |
| Add a record for one client group | `kudurru records add <zone> nas.home.arpa A 10.9.0.20 --view lan -n kids` |
| Remove only that record | `kudurru records rm <zone> nas.home.arpa A --view lan -n kids` |
| Import a file into a zone | `kudurru zones import <zone> -f home.zone` |
| Create a zone from a file | `kudurru zones import <zone> -f home.zone --origin home.arpa` |
| Export a zone | `kudurru zones export <zone> --out home.zone` |
| Send NOTIFY | `kudurru zones notify <zone>` |

`records rm` without `--view` removes the record for every client group too. Use `--view -` to remove only the default record.

## Check the result

Query the name from a client. The [query log](query-log.md) shows the zone as the source of the answer.
