# Use RPZ feeds

A response policy zone (RPZ) is a DNS zone that contains blocking rules. Many threat-intelligence
vendors publish their data in this format. kudurru transfers the zone from the vendor and applies the rules to queries.

**Before you start:**

- You need the `operator` or `admin` role. Only an `admin` can store a TSIG key.
- Get the zone name and the server addresses from the vendor. Some vendors also give you a TSIG key.
- Each node must reach the servers of the vendor, because each node transfers its own copy.

CAUTION: If a feed is not available, clients of its policy get `SERVFAIL` for all names on the internet that no allow list permits.
This includes the time before the first transfer. Test a new feed with a small client group.

## Add a feed

1. If the vendor uses a key, [store the TSIG key](tsig-keys.md).
2. Open **Filtering** > **Lists** and click the block list.
3. Click **Add source** and select **RPZ feed**.
4. Enter the **Policy zone** and the **Primary servers**.
5. Select **TCP** or **TLS** in **Transfer transport**.
6. Enter the **TSIG key name** if you have one.
7. Click **Add source**.

For a new list, turn on **Add an RPZ feed** in the [New list](../guide/dashboard/lists.md#add-a-list) wizard.

You can also use a file:

```yaml
apiVersion: kudurru.io/v1alpha1
kind: BlockList
metadata:
  name: threats
  namespace: default
spec:
  mode: block
  sources:
    - name: vendor
      format: rpz
      rpz:
        zoneName: rpz.vendor.example.
        primaries: ["192.0.2.53", "[2001:db8::53]:5353"]
        transferProtocol: tcp
        tsigKeyRef: vendor-xfr.
```

Then add `threats` to `blockListRefs` of a [policy](../guide/dashboard/policies.md).

- kudurru tries the primary servers in order. The default port is 53.
- With TLS, the certificate must be valid for the host name that you enter.
- To turn off single rules, put their full owner names in `exclude` of the source.

## Check a feed

```sh
kudurru lists rpz -A
kudurru lists rpz threats -o wide
```

The state must be `serving`. The page of the list shows the same data below **RPZ feeds on this node**.
Each node reports only its own copy, so check each node.

| State | Meaning | Effect on clients |
|---|---|---|
| `pending` | The first transfer is not complete. | `SERVFAIL` |
| `serving` | The node uses the feed. A refresh can still have an error. | The rules apply. |
| `expired` | The copy is older than the expiry time of the zone. | `SERVFAIL` |
| `unavailable` | The transfer, the configuration or the key has an error. | `SERVFAIL` |

If a feed stays unavailable, turn off its source or correct the error. [Diagnosis](../guide/dashboard/diagnosis.md)
and `kudurru doctor` give the reason. Blocked queries have the status `blocked_rpz` in the
[query log](../guide/dashboard/query-log.md).

## Order of the rules

1. Allow lists apply first. An RPZ feed does not check a name that an allow list permits.
2. kudurru makes sure that all feeds of the policy are available.
3. The feeds apply in the order of the lists in the policy. The first feed with a match decides.
4. In one feed, the client address applies first, then the name, then the addresses in the answer.
5. If no feed matches, the usual block lists apply.

## Supported rules

| Trigger | Matches |
|---|---|
| QNAME | The name of the query and each CNAME target in the answer |
| CLIENT-IP (`rpz-client-ip`) | The address of the client |
| RESPONSE-IP (`rpz-ip`) | Each A and AAAA address in the answer |

In an RPZ, `*.name.example` matches only the names below `name.example`, not `name.example` itself.

| Action | RPZ data | Answer |
|---|---|---|
| NXDOMAIN | `CNAME .` | The name does not exist. |
| NODATA | `CNAME *.` | No records |
| PASSTHRU | `CNAME rpz-passthru.` | The real answer. The other feeds do not apply, but the usual block lists do. |
| DROP | `CNAME rpz-drop.` | No response |
| TCP-only | `CNAME rpz-tcp-only.` | The client must ask again with TCP. |
| Local data | Other records | These records |

kudurru ignores NSDNAME and NSIP triggers, DNAME actions, unknown `rpz-` names and incorrect rules.
The other rules of the feed still apply. `kudurru lists rpz threats -o wide` shows how many rules it ignored, and why.

## Refresh and restart

The times in the SOA record of the zone control the refresh, the retry and the expiry.
The refresh interval of the list has no effect on a feed.

A node keeps its copy on disk and uses it after a restart until it expires. On Kubernetes, a pod that starts
while the API server is not reachable can use only feeds without a TSIG key.

## Limits

- One transfer has 1,000,000 records and 64 MiB at most.
- A list can have RPZ feeds and other sources together. An allow list cannot have a feed.
- You cannot edit single rules in the dashboard. Change them at the vendor or use `exclude`.
- On Kubernetes, a dnsdist edge can keep an old answer until its TTL ends after a feed changes.

## Monitor feeds

This query finds feeds that expire in less than 1 hour. See [Metrics and alerts](monitoring.md).

```promql
kudurru_rpz_feed_expires_timestamp_seconds > 0
  and (kudurru_rpz_feed_expires_timestamp_seconds - time()) < 3600
```

`kudurru_rpz_feed_available` shows if a feed is available. The API gives the full state in
`GET /api/v1/blocklists/{namespace}/{name}/rpz`.
