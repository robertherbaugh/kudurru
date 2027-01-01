# Block lists

A block list is a named set of rules from one or more sources. This page shows
how the rules get from a web address to each node, and what happens when a
download fails.

```mermaid
flowchart LR
    W[Web address] -->|download| L[Leader node]
    L -->|same content| N[Each other node]
    L --> CL[Compile]
    N --> CN[Compile]
    CL --> Q[Answer queries]
    CN --> Q
```

## Sources

A list has 1 to 256 sources. Each source has one of these types:

| Source | Content |
|---|---|
| URL | A file that kudurru downloads |
| Inline text or entries | Rules that you type. They are part of the list. |
| ConfigMap | Rules in a Kubernetes ConfigMap |
| RPZ | A DNS zone with policy rules, from a DNS server |

A list is a block list or an allow list. The mode of the list decides, not the
policy that uses it.

A new installation has the list `starter` with approximately 2,850 names. It is
part of the program, so blocking operates without an internet connection.

## Download and distribution

Only the leader downloads a list. The other nodes copy the content from the
leader and check that it is identical. Thus all nodes use the same rules, and
the list provider receives one download.

- The leader refreshes a list each 24 hours, unless you set a different
  interval. The minimum is 1 minute.
- It asks the provider only for changes. If the file is the same, there is no
  new download.
- The maximum size of one file is 64 MiB.
- kudurru refuses addresses on the node itself and link-local addresses. This
  prevents the use of a list to read internal services.

Each node keeps a copy on disk and compiles it. It then replaces the old rules
in one step. A query uses the old rules or the new rules, never a mix.

## When a download fails

A failed download does not remove rules. kudurru keeps the last good content.

| Situation | Result |
|---|---|
| The provider does not answer | The leader tries again after 1 minute. The interval increases to 1 hour. |
| The first download of a source fails | The list operates without this source and shows an error. |
| A node cannot get the content from the leader for 10 minutes | The node downloads the source itself. |
| A node restarts | It uses the copies on its disk immediately. |

A node with the SQLite store changes its configuration only when it has all
published lists. Until then, it keeps the full previous configuration.

By default, a node reports ready while lists load. Set
`blocking.allowDegraded: false` if a node must wait for all lists that a policy
uses when it starts. After the start, a new list loads while the node stays ready.

A list that failed to load, and that has no older copy, does not make a node wait.
The policy shows `LoadFailed` and does not apply that list until it loads.

If you change a list and the new version does not load, the node keeps the previous
version. **Diagnosis** shows `LoadFailed` on the list. All other changes of the
configuration continue to apply.

A node keeps the previous version in memory only. After a restart, a SQLite node uses
the sources of the list that do load. A Kubernetes node does not apply the list.

## Rules

kudurru reads hosts files, lists of names, AdGuard filters and regular
expressions. It finds the format automatically.

| Rule | Effect |
|---|---|
| `example.com` or `0.0.0.0 example.com` | Blocks this name only |
| `\|\|example.com^` or `*.example.com` | Blocks the name and all names below it |
| `@@\|\|example.com^` | An exception in this list |
| `/regex/` | Blocks each name that the expression matches |

A list can have 1,000 regular expressions. kudurru ignores the others.

With the SQLite store, the regular expressions of all lists together can use 128 MiB
of memory. If a list does not fit, **Diagnosis** shows `LoadFailed` on it. Lists that
are already in use keep their memory. After a restart, the oldest lists are first.

kudurru also
applies the common DNS modifiers of AdGuard, for example `$important`,
`$client`, `$dnstype` and `$dnsrewrite`. A rule with `$important` is stronger
than a usual exception in the same list. It is not stronger than an allow list.

The list page shows the number of rules, and the number of rules that are
incorrect or not supported.

A list can contain IP addresses. kudurru compares them with the addresses in an
answer.

## RPZ feeds

An RPZ feed is different. Each node transfers the feed directly from your DNS
server, as a secondary server does. There is no copy from the leader. The feed
sets its own refresh and expiry times.

A feed is a security control. If a feed is not available, kudurru does not
continue without it. Clients of a policy that uses the feed receive SERVFAIL.
This does not apply to your own zones, or to names on an allow list.

| State of the feed | Meaning |
|---|---|
| `pending` | The first transfer is not complete. |
| `serving` | The feed is in use. |
| `expired` | The copy is older than the feed permits. |
| `unavailable` | The node has no usable copy. The error gives the reason. |

Each node has its own state. The metric `kudurru_rpz_feed_available` and the
list page show it. [RPZ feeds](../deploy/rpz.md) tells you how to add one.

## What you can monitor

| Metric | Meaning |
|---|---|
| `kudurru_blocklist_entries` | The number of rules in use, for each list |
| `kudurru_blocklist_stale` | 1 when the node uses an older copy of the list |
| `kudurru_blocklist_failed` | 1 when the stored version of the list did not load completely |
| `kudurru_blocklist_pending_sources` | Sources that the node waits for |
| `kudurru_blocklist_update_failures_total` | Failed downloads |

## Do it

- [Add and change block lists](../guide/dashboard/lists.md)
- [Permit only HTTPS downloads](../deploy/download-policy.md)
- [How a policy uses its lists](policies-and-blocking.md)

Engineering detail: [Block lists](../../dev-docs/architecture/block-lists.md).
