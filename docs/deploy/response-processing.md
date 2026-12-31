# Response processing

kudurru can change an answer from an upstream before it sends the answer to the client.
Use this for NAT64 networks, IPv6 problems, private addresses in public names, and rewrites for some clients.

By default, kudurru changes nothing. You need the `admin` role for the global settings. The `operator` role can change policies.

| Task | Setting | For one policy |
|---|---|---|
| Make IPv6 answers for a NAT64 network (DNS64) | `response.dns64` | Yes |
| Remove IPv6 addresses | `response.filterAAAA` | Yes |
| Refuse private addresses in public names (rebinding) | `response.rebinding` | No |
| Change a redirect of an upstream back to NXDOMAIN | `response.bogusNXDOMAIN` | No |
| Replace NXDOMAIN with addresses | `response.nxdomainIPv4`, `response.nxdomainIPv6` | No |
| Give a name a different answer | None | Yes, with [rewrites](#per-policy-choices-and-rewrites) |

These settings do not change the answers of your own [zones](../guide/dashboard/zones.md).

## Change the global settings

Open **System** > **Settings** > **Expert** > **Response processing**, or use the configuration. Changes apply without a restart.

```yaml
response:
  dns64:
    prefix: "64:ff9b::/96"
    excludeDomains: [internal.example]
    excludeIPv4: [192.168.0.0/16]
  filterAAAA: false
  bogusNXDOMAIN: [203.0.113.66/32]
  ttl: 300
  rebinding:
    enabled: true
    privateDomains: [internal.example]
    bypassNetworks: []
```

The [settings reference](../../docs-site/content/reference/configuration.md#response.dns64.prefix) has the limits of each value.

### DNS64

You need a NAT64 translator on the network. Use its IPv6 prefix, with a length of /32, /40, /48, /56, /64 or /96.
When a name has no IPv6 address, kudurru makes one from the IPv4 address.

A client that asks for DNSSEC data gets the original answer. `filterAAAA` has priority over DNS64.

### Rebinding protection

A public name with a private address can let a website attack devices on your network.
With `rebinding.enabled`, kudurru refuses answers with private, loopback, link-local or multicast addresses. The client gets `REFUSED`.

CAUTION: This also stops company or router names that have private addresses, if they come from an upstream.
Add their domains to `privateDomains` before you turn it on.

If a permitted name is an alias, the domain of the target must be in the list too.
`bypassNetworks` lists clients without the protection.

## Per-policy choices and rewrites

Open a policy and edit **Response processing**. In the wizard for a new policy, these fields are on the step **How**.
More than one policy needs a [license key](../guide/dashboard/license.md).

```yaml
apiVersion: kudurru.io/v1alpha1
kind: Policy
metadata:
  name: nat64-clients
  namespace: default
spec:
  clientGroupRefs: [nat64]
  priority: 100
  response:
    dns64Prefix: "64:ff9b::/96"
    filterAAAA: false
  rewrites:
    - name: application.example
      targets: [192.0.2.8, "2001:db8::8"]
    - name: "*.alias.example"
      cname: application.example.
```

For each field, the policy with the highest priority that sets it applies. If no policy sets it, the global value applies.
An empty `dns64Prefix` turns DNS64 off for the policy.

Rules for rewrites:

- A name is exact, or `*.` and a domain. `*.alias.example` does not include `alias.example`.
- The policy with the highest priority applies first, then the most exact name.
- Without a type, kudurru uses A or AAAA from the address. For other types, set `type`.
- For a type that the rewrite does not have, the client gets no data.
- A policy can have 128 rewrites with 16 targets each.
- Rewrites stay active while you pause the blocking.

If kudurru reports `InvalidResponsePolicy` for a policy, clients get SERVFAIL for names outside your zones until you correct it.

## DNSSEC

A changed answer has no signatures and no AD bit. A client that checks signatures itself can refuse it.

If a DNS edge or a different cache is in front of kudurru, turn off its packet cache.
If you do not, one client can get the changed answer of a different client.

## Check the result

1. Open **System** > **Tools**.
2. Query the name with **As client** set to the address of a client.
3. Compare the answer with the setting.
