# Client and query limits

Two cluster settings control which clients can send queries, and which query types kudurru answers.
Both lists are empty by default, and then kudurru has no limits. Changes apply without a restart.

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

If a separate cache or DNS edge is in front of kudurru, it can continue to answer from its cache until the TTL ends.

## Check the result

```sh
dig @192.168.1.2 example.com HINFO
```

The answer has the status `REFUSED`.
