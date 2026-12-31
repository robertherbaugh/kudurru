---
title: Move from CoreDNS
linkTitle: From CoreDNS
description: Convert a Corefile, import zone files and look for the losses.
weight: 23
---

kudurru converts a part of a Corefile on your computer. It opens no other file and does not contact CoreDNS.

## Import

1. [Prepare kudurru](/migrate/cutover/#prepare) and copy the Corefile and the zone files.
2. Make a preview and read its `warnings`:

   ```sh
   kudurru import coredns --file Corefile -n default -o json > preview.json
   ```

3. Import it as in [Convert offline](/migrate/offline-config/#import).
4. Import each zone file:

   ```sh
   kudurru import bind home-example -f db.home.example --origin home.example.
   ```

5. [Test and change the network](/migrate/cutover/#validate).

CAUTION: `hosts` and `rewrite` entries go into the policy `default`. The import replaces this policy and its block lists.

## What moves

| Corefile | kudurru |
|---|---|
| `forward .` in the root block | The upstream group `default` |
| `forward` for a different zone | An upstream group and a route in `upstreams.conditional` |
| `policy random`, `sequential`, `round_robin` | Strategy `random`, `strict`, `random` |
| `hosts` with entries in the Corefile | Rewrites in the policy `default`, with PTR answers |
| `rewrite name` with an exact name | A CNAME rewrite in the policy `default` |
| `cache` in the root block | The `cache` settings |
| `acl` in the root block: block types, allow networks, then block all | `control.blockedQTypes` and `control.allowedNetworks` |
| Snippets in the same file | kudurru expands them. |

The preview names each part that does not move:

| Corefile | What to do |
|---|---|
| `file`, `auto` | Import the zone file with `kudurru import bind`. |
| `secondary` | Create a [secondary zone](/guide/dashboard/zones/). |
| `tls://`, `https://`, `quic://` and `grpc://` blocks | Set up [encrypted DNS](/deploy/docker/#encrypted-transports). kudurru has no gRPC listener. |
| `forward` with `tls_servername`, `except` or a resolv.conf file | Write the upstream by hand, for example `tls://dns.example`. |
| Other `rewrite` forms, a hosts file, imported files | Write them again by hand. |
| `{$NAME}` variables | Put the value into a copy of the Corefile. |
| `kubernetes`, `template`, `dnssec` and other plugins | Keep CoreDNS for them, or use a different solution. |

<a id="server-block-routing"></a>

## Differences that can surprise you

- CoreDNS sends a name only to the most specific server block. The import omits entries that a different block hides, and counts them.
- kudurru gives the same answers on all ports. If two blocks answer the same name, the block with the lowest port has priority.
- The import refuses the same zone in two blocks. Convert one block at a time.
- If the import cannot read the key of a block, it omits all `hosts` and `rewrite` entries.
- A policy can have 128 rewrites. If there are more, the import omits all of them. Use a [zone](/guide/dashboard/zones/) instead.
- Rewrites use the TTL in `response.ttl`. A name rewrite shows a CNAME in the answer.
- `hosts` without `fallthrough` gave SERVFAIL for other names. kudurru forwards these names.
