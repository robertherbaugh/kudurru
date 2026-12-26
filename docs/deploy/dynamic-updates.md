# Dynamic DNS updates

A program can add and remove records in a primary zone with the DNS UPDATE protocol (RFC 2136).
Examples are `nsupdate`, a DHCP server, an ACME client and external-dns.
Updates are off by default. A TSIG key identifies each program, and you select the names and types that the key can change.

**Before you start**

- You need the `admin` role.
- You need a primary zone. Other zone types do not accept updates.
- The program must send plain DNS on UDP or TCP, or DNS over TLS. kudurru refuses updates over HTTPS or QUIC.

## Create a key

Make a secret that only you can read:

```sh
umask 077
openssl rand -base64 32 > ddns-key.secret
```

Store the key. All nodes of the installation then use it without a restart:

```sh
kudurru tsigkeys create ddns-key --algorithm hmac-sha256 --secret-file ddns-key.secret
```

[TSIG keys](tsig-keys.md) explains how to replace a key, and how to put a key in the configuration file instead.

## Permit updates for a zone

Set `update` to `allow`, and add one grant for each key and name:

```yaml
apiVersion: kudurru.io/v1alpha1
kind: DNSZone
metadata:
  name: home
spec:
  type: primary
  zoneName: home.example.
  nameservers: [ns1.home.example.]
  policy:
    update: allow
    updatePolicies:
      - tsigKeyRef: ddns-key
        name: "*.home.example."
        types: [A, AAAA]
      - tsigKeyRef: ddns-key
        name: _acme-challenge.www.home.example.
        types: [TXT]
```

Apply it with `kudurru apply -f zone.yaml`, or with `kubectl apply` on Kubernetes.
For an existing zone, use `kudurru zones options get` and `kudurru zones options set`. The dashboard does not show these fields.

| Field | Meaning |
|---|---|
| `update` | `deny` (default) or `allow`. `allow` without a grant accepts nothing. |
| `tsigKeyRef` | The name of the key |
| `name` | One exact name, or `*.` and a name for all names below it. The name must end with a dot and must be in the zone. |
| `types` | The record types, for example `[A, AAAA]`. An empty list permits all types. |

`*.home.example.` includes `a.b.home.example.`, but not `home.example.` itself.
A zone can have 4,096 grants at most.

On SQLite, kudurru refuses a policy that it cannot use, and names the wrong field.
Kubernetes stores such a policy, but then each update for the zone gets `REFUSED`.

## Send an update

`nsupdate` reads the key from a file in the BIND format. Create `ddns-key.conf` with your secret, and let only your user read it:

```text
key "ddns-key" {
    algorithm hmac-sha256;
    secret "<content of ddns-key.secret>";
};
```

```sh
nsupdate -k ddns-key.conf <<'EOF'
server 192.168.1.2
zone home.example.
update delete printer.home.example. A
update add printer.home.example. 300 A 192.168.1.20
send
EOF
```

**Check the result**

```sh
dig @192.168.1.2 printer.home.example. A +short
```

The command prints `192.168.1.20`.

## What an update can change

kudurru applies a complete update or nothing. One message can have 4,096 records and 65,535 bytes at most.
It refuses an update for:

- the SOA record and the NS records of the zone name
- a name and type that a record set contains
- all types at a name where a record set has a CNAME, and names below a DNAME

To delete a full name, the key needs a grant for each type at that name.

## Read the answer

| Answer | Meaning |
|---|---|
| `NOERROR` | kudurru accepted the update. |
| `NOTAUTH` | The node has no primary zone with this name. |
| `NOTAUTH` with `BADKEY` or `BADSIG` | The node does not have the key, or the secret is different. |
| `NOTAUTH` with `BADTIME` | The clocks are different. |
| `REFUSED` | The message has no signature, the grants do not include the name and type, or the record has a different owner. |
| `SERVFAIL` | See the text below. |
| `YXDOMAIN`, `NXDOMAIN`, `YXRRSET`, `NXRRSET` | A prerequisite in the update was not true. Nothing changed. |
| `NOTZONE` | A record is not in the zone. |
| `FORMERR` | The message is not correct or too large. |

`nsupdate` can print `clocks are unsynchronized` for a wrong key name or secret. Check the key first.

`SERVFAIL` has these causes:

- On SQLite, the zone does not permit updates, or no grant names the key. Kubernetes answers `REFUSED` for these.
- The node could not store the change. Look at its log.
- On SQLite, the zone had more than 1,024 updates in the signature time, usually about 6 minutes. The log shows `retry ledger full`. Try again later.
- On a cluster, a follower could not pass the update to the primary.

After `SERVFAIL` or a timeout, the change can be complete. Send the same signed message again, or query the name first.
On SQLite, an exact repeat gets the original answer, and kudurru does not apply it again.

## SQLite

Dynamic records are not objects.

- The zone page, `kudurru records list` and `kudurru zones export` show them.
- A change to a record set does not remove them, and a restart keeps them.

CAUTION: `kudurru backup` does not contain dynamic records.
Copy the data directory of the stopped node, or keep the output of `kudurru zones export`.

### Enrolled SQLite cluster

A program can send updates to each member of an [enrolled cluster](sqlite-cluster.md). A follower checks the key and sends the update to the primary.
The primary decides, and the followers get the change with their next pull.

- The key must be the same on all members. Members copy stored keys from the primary. Put a key from a configuration file on each member.
- Add the primary to the server list of the program. A follower answers `SERVFAIL` if it cannot reach the primary.
- Keep the clocks of the members within 1 second. If the clock of the primary is 4 seconds ahead, updates through a follower fail.
- Do not change the transport when you repeat a message. A TCP message after a UDP message is a new update.

Independent nodes with the same configuration do not copy dynamic records. An update changes only the node that gets it.

## Kubernetes

kudurru stores the dynamic records of a zone in one `DNSRecordSet`. Its name is `rfc2136-` and the name of the zone object, for example `rfc2136-home`.
It is in the namespace of the release, or in the first namespace that the `recordSetSelector` of the zone permits.
Each replica accepts updates.

- Do not create, change or delete this object, and do not manage it with GitOps.
  If a different owner has an object with this name, each update for the zone gets `REFUSED`.
- The `recordSetSelector` of the zone must permit the object. If not, each update gets `REFUSED`.

CAUTION: After `kudurru restore` into a new cluster, updates for the zone get `REFUSED`, because the restored object has a different owner.
Delete it with `kudurru delete rrset rfc2136-home -n <namespace>`, then let the programs register again.
