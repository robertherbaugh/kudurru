---
title: Move from Technitium
linkTitle: From Technitium
description: Import zones, blocking and forwarders, then replace the rest.
weight: 30
---

kudurru reads the configuration from a running Technitium server. Technitium continues to answer the network during the import.

| Moves | Does not move |
|---|---|
| Unsigned primary zones, with their query access policy | Signed, disabled, secondary, stub, forwarder and catalog zones |
| Allowed and blocked names, list addresses | DNS Apps and their records (`APP`, `ANAME`), Advanced Blocking |
| Default forwarders | Conditional forwarders (`FWD`), proxies |
| | Transfer and update permissions, NOTIFY, TSIG keys |
| | DHCP, users, clustering, server backups |

The import also skips a zone with a disabled, expiring or app record. The preview names each zone that it skips.

CAUTION: Keep Technitium for each signed zone and each DNS App until you have a tested replacement.
kudurru does not sign zones and does not serve catalog zones.

## Before you start

1. [Prepare kudurru](/migrate/cutover/#prepare) on a different address.
2. Make a backup of Technitium. Only Technitium can restore it.
3. Write down the DNS Apps, the zone permissions, the secondary servers and the DHCP scopes.
4. Create an API token with access to **Settings**, **Allowed**, **Blocked** and **Zones**, and permission to change the zones.

The token needs the permission to change zones because Technitium shows the zone options only with it. The test version was Technitium 15.6.1.

## Import

CAUTION: The import replaces objects with the same names, the policy `default` and the upstream group `default`.

In the dashboard, open **System** > **Tools** and click **Import from DNS server**: see [Import in the dashboard](/guide/dashboard/import/).

With the command line, save the token in a file. The first command shows a preview, and the second one imports:

```sh
kudurru import technitium --source-url http://dns.local:5380 \
  --source-key-file ./technitium-token
kudurru import technitium --source-url http://dns.local:5380 \
  --source-key-file ./technitium-token --apply --wait
```

- `-n` selects the namespace of your policy `default`.
- `--select-object`, `--select-setting` and `--skip-settings` limit the import.
- A failed object does not undo the others. Settings change only after all objects are correct.
- The zones keep their NS names. Change them later: see [Name servers of imported zones](/migrate/cutover/#replace-imported-authoritative-nameservers).

## Check the import

```sh
kudurru get zones
kudurru records list <zone>
kudurru query nas.home.arpa A
kudurru query ads.example.net A --client 192.168.1.23
```

- Compare each zone with an export from Technitium: names, types, targets and TTL. The serial number is different.
- The line `;; kudurru status:` shows `authoritative` for a local name and `blocked_list` with the list and the rule for a blocked name.
- Read the report again with `kudurru import runs`.

<a id="2-import-an-unsigned-primary-zone"></a>

## Import one zone from a file

Export the zone from Technitium as a standard zone file. Use a new object name in kudurru:

```sh
kudurru import bind home-arpa -f home.arpa.zone --origin home.arpa.
kudurru records list home-arpa
```

- The import skips DNSSEC records. `APP`, `FWD` and `ANAME` records have no replacement in a zone file.
- Set the permissions for queries and transfers by hand on the page of the [zone](/guide/dashboard/zones/).
- If the second command answers `unavailable`, wait some seconds and run it again.

<a id="3-recreate-secondary-and-stub-zones"></a>

## Add the rest by hand

| In Technitium | In kudurru |
|---|---|
| Secondary or stub zone | A zone of the same type: [Zones and records](/guide/dashboard/zones/). Allow the address of each kudurru node on the primary. |
| Conditional forwarder | A zone of the type `forward`, or a route in [Upstreams](/guide/dashboard/upstreams/) |
| Recursion | Set **Mode** of the upstream group to **Recursive**. It needs UDP and TCP port 53 to the internet. |
| DNSSEC validation | Recursive groups validate. For forwarded answers, [turn it on](/deploy/dnssec-validation/). |
| Signed zone | Keep the signer as primary and make a secondary zone in kudurru. kudurru serves its signatures. |
| Dynamic updates | A [TSIG key](/deploy/tsig-keys/) and an [update policy](/deploy/dynamic-updates/) |
| Advanced Blocking | [Client groups](/guide/dashboard/groups/), [policies](/guide/dashboard/policies/) and [blocked services](/deploy/blocked-services/). More than one policy needs a [license key](/guide/dashboard/license/). |
| Split-horizon app | A [policy rewrite](/deploy/response-processing/) or a record for one client group. Test it with each group. |
| DoT, DoH and DoQ for clients | [Encrypted DNS](/deploy/docker/#encrypted-transports) with your certificate |
| Clustering | A [SQLite cluster](/deploy/sqlite-cluster/), [three hosts with shared files](/deploy/compose-ha/) or [Kubernetes](/deploy/helm/) |
| Users and LDAP | [Local users or OIDC](/guide/dashboard/identity/). There is no LDAP. |
| DHCP | [Move DHCP](/migrate/cutover/#move-dhcp) |

## Differences that can surprise you

- Local zones answer before blocking.
- The policy of a group does not include the lists of the policy `default`. Add each list to each policy.
- kudurru does not make a PTR record for an A record. Import the reverse zones too.
- kudurru answers an incremental transfer request (IXFR) with the full zone.
- The blocked answer can be different. Set **Block response** in the policy.

## Change the network

[Test](/migrate/cutover/#validate) all record types, the reverse zones, the forwarders and the zone transfers.
Then follow [Change the network](/migrate/cutover/#switch-over).

A public zone also needs new NS and glue records at the parent zone. A change of DHCP does not move it.
Move a signed public zone only with a plan for the DS records.
