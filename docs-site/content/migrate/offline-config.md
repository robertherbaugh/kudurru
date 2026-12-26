---
title: Convert a configuration offline
linkTitle: Convert offline
description: Preview and import AdGuard Home, Blocky or CoreDNS files.
weight: 25
---

`kudurru import adguard`, `blocky` and `coredns` convert a configuration file into kudurru objects.
The conversion is partial. The preview lists what does not move.

## Preview

1. Convert the file. This step changes nothing and does not contact a server:

   ```sh
   kudurru import adguard --file AdGuardHome.yaml -n default -o json > preview.json
   ```

2. Read `warnings`. If there are many losses, the list stops after 96 messages.
3. Look at `objects` and `settings`.

`-n` is the namespace of your policy `default`. Use `--file -` to read from standard input.

The converter does not download lists and does not read other files.
It omits passwords, certificates, listeners, DHCP, users and history. It also omits addresses that contain a credential.

## Import

CAUTION: The import replaces objects with the same names, the policy `default` and the upstream group `default`.

Run the same command with the same options, and add `--apply --wait`:

```sh
kudurru import adguard --file AdGuardHome.yaml -n default --apply --wait
```

To import only a part, name the objects and the settings:

```sh
kudurru import adguard --file AdGuardHome.yaml -n default \
  --select-object Policy/default/default --select-setting upstreams --apply --wait
kudurru import blocky --file config.yaml -n default --skip-settings --apply --wait
```

kudurru does not add the objects that a selected object needs. Select the lists and client groups of a policy too.

## Check the result

```sh
kudurru import runs
kudurru lists list
```

- The import continues on the server when you stop the command. `kudurru import runs <run-id>` shows the report.
- A failed object does not undo the others. Settings change only after all selected objects are correct.
- Without `--wait`, a successful exit means only that the server accepted the import.
- If a list has 0 entries, kudurru cannot download or use it: see [Block lists](/guide/dashboard/lists/).

## Local names

| Source | How local names move |
|---|---|
| AdGuard Home | Add `--local-zone home.arpa`. Exact rewrites below this suffix become a zone. |
| Blocky | Each `customDNS.mapping` becomes a zone, with the subdomains. It needs `filterUnmappedTypes: true`. |
| CoreDNS | `hosts` entries become rewrites in the policy `default`. |

kudurru answers for the full suffix of a new zone. It does not forward missing names, and block lists do not apply to them.
Use `--nameserver` to set the NS names of the new zones: see [Name servers of imported zones](/migrate/cutover/#replace-imported-authoritative-nameservers).

## Limits

| Limit | Value |
|---|---|
| Size of the source file | 4 MiB |
| Objects in one import | 1,000 |
| YAML input | One document, without anchors, aliases, merge keys and duplicate keys |
| Corefile | One plain DNS server block for each zone |

If the file is too large, divide it and import the parts one after the other.

The pages of the products list the details: [AdGuard Home](/migrate/adguard-home/), [Blocky](/migrate/blocky/) and [CoreDNS](/migrate/coredns/).
