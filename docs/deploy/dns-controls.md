# Client and query limits

These cluster settings control which clients can send queries, and which queries kudurru answers.
By default, there are no limits. Changes apply without a restart.

You need the `admin` role.

```yaml
control:
  allowedNetworks: [192.168.1.0/24, "fd00::/64"]
  blockedQTypes: [HINFO, TYPE65280]
```

| Setting | Value |
|---|---|
| `control.allowedNetworks` | 1,024 IPv4 or IPv6 networks at most |
| `control.blockedQTypes` | 256 types at most, as a name or as `TYPE1` to `TYPE65535` |
| `control.answerIdentity` | `true` (default) or `false`: see [Version and host name](#version-and-host-name) |
| `control.nonRecursiveQueries` | `resolve` (default) or `refuse`: see [Queries without recursion](#queries-without-recursion) |

CAUTION: When the first network is in the list, all clients in other networks lose DNS.
Add every client network, also those of VPN and IPv6 clients, in one change.

## Change the limits

In the dashboard, open **System** > **Settings** > **Expert** > **DNS controls**. Or use the command:

```sh
kudurru settings set control.allowedNetworks=192.168.1.0/24,fd00::/64
kudurru settings set control.blockedQTypes=HINFO
```

To remove a limit, put `-` after the key:

```sh
kudurru settings set control.allowedNetworks- control.blockedQTypes-
```

## What clients get

A client outside the networks, or with a blocked type, gets `REFUSED`. If the query has EDNS, the answer has the extended error `18 (Prohibited)`.
The query log shows the status `refused_acl`.

- Clients on the node itself (loopback) are always in the permitted networks. So is a [managed device](devices.md) with a correct credential, on each network. The blocked types apply to them too.
- The limits apply before zones, rewrites, the cache and upstreams.
- If you block type A, kudurru also cannot make DNS64 answers.
- The limits do not replace the access rules of a [zone](../guide/dashboard/zones.md#create-a-primary-zone).

## Version and host name

A client can ask for the kudurru version (`version.bind`, `version.server`) and for the host name (`hostname.bind`, `id.server`) in the class CHAOS.
On Kubernetes, the host name is the name of the pod. The networks and the blocked types apply to these names too.

To refuse these names for all clients, turn off the answers:

```sh
kudurru settings set control.answerIdentity=false
```

NOTE: The name `health.kudurru.internal` always answers with the node name, also for a client outside the networks.
DNS edges and VIP checks use this name to find a node that works.

## Queries without recursion

A client can send a query without the flag "recursion desired" (RD=0), for example with `dig +norecurse`.
With `resolve`, kudurru answers it as all other queries, with the same block lists and RPZ feeds.

With `refuse`, kudurru answers such a query only from its own data:

| Name | Answer with `refuse` |
|---|---|
| In a primary, secondary or stub zone, or the name of a DHCP client | The same as with `resolve` |
| `health.kudurru.internal` | The same as with `resolve` |
| In a forward zone or in no zone | `REFUSED`, also if the answer is in the cache or a block list has the name |

Thus a client cannot use these queries to find out which names other clients asked for.

```sh
kudurru settings set control.nonRecursiveQueries=refuse
```

Before you change the value, make sure that no other DNS server sends queries without the flag to kudurru and expects a full answer.

## Caches in front of kudurru

If a separate cache or DNS edge is in front of kudurru, it can continue to answer from its cache until the TTL ends.

## Check the result

```sh
dig @192.168.1.2 example.com HINFO
```

The answer has the status `REFUSED`.
