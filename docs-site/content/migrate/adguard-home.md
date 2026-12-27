---
title: Move from AdGuard Home
linkTitle: From AdGuard Home
description: Convert the AdGuard Home configuration file and rebuild the rest.
weight: 20
---

kudurru converts a part of `AdGuardHome.yaml` on your computer. AdGuard Home continues to answer the network.

| Moves | Does not move |
|---|---|
| Block list and allow list addresses | Modifiers and complex custom rules |
| Simple domain and RE2 rules, with global exceptions | Blocked services, safe search and schedules |
| Clients by IP address or subnet, with one upstream | Clients by ClientID, MAC address or name |
| Exact IP and CNAME rewrites in a zone that you select | Wildcard rewrites |
| Bootstrap servers, one upstream, or two in parallel mode | Conditional and file upstreams, DHCP, certificates, users, history |

## Before you start

1. [Prepare kudurru](/migrate/cutover/#prepare) on a different address.
2. Copy `AdGuardHome.yaml` and the data directory of AdGuard Home. Keep them for a rollback.
3. Write down the blocked services, the schedules, the encrypted DNS names and the DHCP leases.

Clients with their own settings need more than one policy, and thus a [license key](/guide/dashboard/license/).

## Import

CAUTION: The import replaces objects with the same names, the policy `default` and the upstream group `default`.

1. Make a preview:

   ```sh
   kudurru import adguard --file AdGuardHome.yaml -n default --local-zone home.arpa -o json > preview.json
   ```

2. Read `warnings` in the preview. It lists the losses.
3. Import the same file with the same options:

   ```sh
   kudurru import adguard --file AdGuardHome.yaml -n default --local-zone home.arpa --apply --wait
   ```

`--local-zone` selects the suffix of your local names. kudurru then answers for the full suffix and does not forward missing names.
[Convert offline](/migrate/offline-config/) explains the limits and how to import only some objects.

## Check the import

```sh
kudurru lists list
kudurru get blocklists -n default -o yaml
kudurru query ads.example.net A --client 192.168.1.23
```

- `ENTRIES` must not be 0 for a block list. If it is 0, kudurru cannot download or use the list: see [Block lists](/guide/dashboard/lists/).
- `status.invalid` and `status.unsupported` count the rules that kudurru does not use.
- The line `;; kudurru status:` shows `blocked_list` with the list and the rule for a blocked name.

<a id="2-audit-filtering-rules-before-moving-them"></a>

## Filter rules that are different

| Rule | In kudurru |
|---|---|
| `\|\|tracker.example^` | The same: the domain and its subdomains |
| `tracker.example` or `0.0.0.0 tracker.example` | Only this exact name |
| `*.tracker.example` | The subdomains and the domain itself |
| `/^ads[0-9]+\./` | Regex with RE2, 1,000 in each list |
| `$important`, `$badfilter`, `$dnstype`, `$client`, `$ctag`, `$denyallow`, `$dnsrewrite` | They work. Test each rule. |
| A different modifier, or a cosmetic rule | kudurru ignores the full rule. |

CAUTION: `@@` and `$badfilter` work only in the same block list object. In AdGuard Home, they work for all filters.
Put an exception for all lists into an [allow list](/guide/dashboard/domains/).

<a id="5-recreate-upstreams-local-rewrites-and-encryption"></a>

## Add the rest by hand

| In AdGuard Home | In kudurru |
|---|---|
| Client settings | A [client group](/guide/dashboard/groups/) and a [policy](/guide/dashboard/policies/). The policy does not include the lists of the policy `default`. |
| Client with a MAC address or name | An IP address, or a [source of client identity](/deploy/client-identity/) |
| ClientID | A client ID on the DoT, DoQ or DoH listener: [Client identity](/deploy/client-identity/). An IP or subnet match has priority. |
| Blocked services, safe search | [Services and safe search](/deploy/blocked-services/). The catalog and its names are different. |
| A client that the query log ignores | The import turns off **Log these clients' queries** in the [policy](/guide/dashboard/policies/) of the client. Without a policy, use [`querylog.exclude.clients`](/guide/dashboard/query-log/#record-less). |
| Schedule | `spec.schedule` of a policy. The policy applies during this time, not outside it. |
| Wildcard rewrite, or a rewrite for one client | A [policy rewrite](/deploy/response-processing/) |
| Conditional upstream, private reverse DNS | A route in [Upstreams](/guide/dashboard/upstreams/) |
| DoT, DoH and DoQ for clients | [Encrypted DNS](/deploy/docker/#encrypted-transports) with your certificate |
| Safe browsing and parental control | No equal service. Select suitable block lists. |
| DHCP | [Move DHCP](/migrate/cutover/#move-dhcp) |

## Change the network

[Test](/migrate/cutover/#validate) the exceptions, each client group and the encrypted DNS names.
Then follow [Change the network](/migrate/cutover/#switch-over).
