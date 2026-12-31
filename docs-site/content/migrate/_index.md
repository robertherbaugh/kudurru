---
title: Move to kudurru
linkTitle: Migrate
description: Compare the features and move from your present DNS server.
weight: 30
---

You can run kudurru beside your present DNS server, copy the configuration and test it. The network changes only at the end.

| From | Lists, rules and clients | Zones and local names | How |
|---|---|---|---|
| [Pi-hole v6](/migrate/pihole/) | Yes | Local DNS records | From the running server |
| [Technitium](/migrate/technitium/) | Allowed and blocked names, lists | Unsigned primary zones | From the running server |
| [AdGuard Home](/migrate/adguard-home/) | Part | Exact rewrites | From the configuration file |
| [Blocky](/migrate/blocky/) | Part | IP mappings | From the configuration file |
| [CoreDNS](/migrate/coredns/) | Access rules | `hosts` entries. Zone files with a separate command | From the Corefile |

For all other servers, import standard zone files with `kudurru import bind`.

## How a migration goes

1. Install kudurru on a different address and make a backup of the old server: [Prepare](/migrate/cutover/#prepare).
2. Preview the import and read all warnings. Then import.
3. Add by hand what the import does not move. The page of your server lists it.
4. [Test](/migrate/cutover/#validate) with one real client from each group.
5. [Change the DNS address](/migrate/cutover/#switch-over) of the network. Keep the old server for a [rollback](/migrate/cutover/#roll-back).

These items never move: query history, statistics, passwords, API tokens and plugins.

## Feature comparison

The columns for the other products come from their documentation of October 16, 2026. Compare them with the version that you run.

| Feature | Pi-hole | AdGuard Home | Technitium | kudurru |
|---|---|---|---|---|
| Filter rules | Hosts, domains, regex | Adblock DNS syntax | Zones and lists, Advanced Blocking app | Hosts, domains, adblock DNS rules, regex (RE2) |
| Rules for client groups | Yes | Client settings | Advanced Blocking app | Yes, [policies](/guide/dashboard/policies/) |
| Local names | DNS and CNAME records | DNS rewrites | Full zones | Full zones and [rewrites](/deploy/response-processing/) |
| Zone types | Local records only | Rewrites only | Primary, secondary, stub, forwarder, catalog | Primary, secondary, stub, forward |
| Recursion | With a separate resolver | Forwarding only | Yes | [Yes](/guide/dashboard/upstreams/), for each upstream group |
| DNSSEC | Optional validation | Asks upstreams for DNSSEC data | Validation and signing | [Validation](/deploy/dnssec-validation/), no signing |
| Encrypted DNS for clients | With a separate proxy | DoT, DoH, DoQ | DoT, DoH, DoQ | DoT, DoH, DoQ, DoH3 |
| DHCP | Yes | Yes | Yes | [DHCPv4](/deploy/dhcp/) on Linux, no DHCPv6 |
| More than one server | Separate, with external tools | Separate, with external tools | Clustering | [SQLite cluster](/deploy/sqlite-cluster/), [shared files](/deploy/compose-ha/) or [Kubernetes](/deploy/helm/) |
| Kubernetes objects | No | No | No | Yes |
| Sign-in | Local | Local users | Roles, OIDC, LDAP | Local users. OIDC and scoped roles with a [license key](/guide/dashboard/license/). No LDAP |
| License | Open source | GPL-3.0 | GPL-3.0 | [Source available](/project/licensing/) |

Without a license key, kudurru has one node, one policy and one administrator.
A free key for personal use adds more policies, OIDC, roles and up to 3 nodes.
Some functions need the SQLite store or Kubernetes: see [What works where](/deploy/capabilities/).
