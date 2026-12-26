---
title: Move from Pi-hole
linkTitle: From Pi-hole
description: Import lists, groups and local names from Pi-hole v6.
weight: 10
---

kudurru reads the configuration from a running Pi-hole v6 server. Pi-hole continues to answer the network during the import.

| Moves | Does not move |
|---|---|
| Lists and their groups | Clients by MAC address, hostname or interface |
| Exact domains and compatible regex rules, with comments | Pi-hole regex extensions, such as `;querytype=` |
| Clients by IP address or subnet | DHCP |
| Upstreams | Custom dnsmasq settings |
| Local A, AAAA and CNAME records | Conditional forwarding, query history, Teleporter archives |

## Before you start

1. [Prepare kudurru](/migrate/cutover/#prepare) on a different address.
2. In Pi-hole, open **Settings** > **Teleporter** and export a backup. Only Pi-hole can restore it.
3. Write down the DHCP settings, the conditional forwarding and the clients with a MAC address.
4. In Pi-hole, open **Settings** > **Web interface / API** and make an application password.

More than one policy needs a [license key](/guide/dashboard/license/). Pi-hole groups become policies.

## Import

CAUTION: The import replaces objects with the same names, the policy `default` and the upstream group `default`.

In the dashboard, open **System** > **Tools** and click **Import from DNS server**: see [Import in the dashboard](/guide/dashboard/import/).

With the command line, save the application password in a file. The first command shows a preview, and the second one imports:

```sh
kudurru import pihole --source-url http://pi.hole \
  --source-key-file ./pihole-app-password --local-zone home.arpa
kudurru import pihole --source-url http://pi.hole \
  --source-key-file ./pihole-app-password --local-zone home.arpa --apply --wait
```

- `-n` selects the namespace of your policy `default`.
- `--local-zone` selects the suffix of your local names. kudurru then answers for the full suffix and does not forward missing names.
- `--select-object`, `--select-setting` and `--skip-settings` limit the import.
- A failed object does not undo the others. Settings change only after all objects are correct.

Read the report again with `kudurru import runs`.

## Check the import

```sh
kudurru lists list
kudurru query ads.example.net A --client 192.168.1.23
kudurru query nas.home.arpa A
```

- `ENTRIES` must not be 0 for a block list. If it is 0, kudurru cannot download or use the list: see [Block lists](/guide/dashboard/lists/).
- The line `;; kudurru status:` shows `blocked_list` with the list and the rule for a blocked name. For an allowed name it shows `forwarded` or `cached`.

<a id="3-recreate-custom-groups"></a><a id="4-move-local-names-and-upstreams"></a>

## Add the rest by hand

| In Pi-hole | In kudurru |
|---|---|
| Client with a MAC address or hostname | Reserve an IP address for it and add the address to the [client group](/guide/dashboard/groups/). A MAC or hostname works only with a [source of client identity](/deploy/client-identity/). |
| Regex with an extension | Write a new rule, or a [policy](/guide/dashboard/policies/) with this effect. Do not only remove the extension. |
| Conditional forwarding | A route in [Upstreams](/guide/dashboard/upstreams/), also for the reverse zone |
| Unbound as a separate resolver | Keep it as an upstream, or set **Mode** of the group to **Recursive** |
| <a id="dhcp-handoff"></a>DHCP | [Move DHCP](/migrate/cutover/#move-dhcp) |

## Differences that can surprise you

- The policy of a group does not include the lists of the policy `default`. Add each list to each policy.
- An exact IP address has priority over a subnet when a client is in two groups.
- kudurru uses RE2 for regex. It rejects expressions that RE2 does not support.
- Local zones answer before blocking.
- The blocking mode NULL of Pi-hole is `zeroIP` in kudurru.
- There is no Pi-hole API. Change your scripts to the [REST API](/reference/api/).

## Switching over

[Test](/migrate/cutover/#validate) each group. Then follow [Change the network](/migrate/cutover/#switch-over).
Keep Pi-hole and its backup until the end of the observation period.
