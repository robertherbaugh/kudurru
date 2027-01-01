# Policies and blocking

kudurru blocks names for each client separately. This page shows how it
identifies the client, how it combines policies, and how it makes the decision
for one name.

![From a client address to a decision: find the client group, collect its policies, combine them, then compare the name](diagrams/policy-decision.excalidraw.svg)

*Figure 1. From the address of a client to the decision for one name.*

## 1. Find the client group

kudurru compares the client with the client groups in this order. It stops at
the first level that matches.

1. The exact IP address
2. The MAC address
3. The network (CIDR) with the longest prefix
4. The exact host name
5. A name pattern
6. The client ID of an encrypted connection
7. The networks `0.0.0.0/0` and `::/0`
8. The group `default`

Only the groups of that level count. For example, a client that one group lists
by IP address does not also get the group of its network. When two groups match
at the same level, the client is in both.

A [managed device](devices.md) does not use this order. Its credential selects
one client group, on every network.

A device that uses IPv6 keeps the group of its IPv4 address when the node is in
the same network segment. Refer to
[IPv6 clients](../deploy/client-identity.md#ipv6-clients).

DNS does not contain a MAC address or a host name. These levels need a source,
for example DHCP leases or a client inventory. Refer to
[Client identity](../deploy/client-identity.md).

NOTE: A device can change its MAC address and its name. Do not use them as
proof of identity.

## 2. Combine the policies

All policies of the client groups apply, except policies whose schedule is not
active now. If no policy is left, the policy `default` applies. If that policy
does not exist, kudurru does not filter the client.

kudurru sorts the policies by priority, from high to low. It combines them as
follows:

| Part | Result |
|---|---|
| Lists and blocked services | The client gets the lists of all policies. |
| Block response, block TTL, upstream group, safe search, query log | The first policy that sets a value decides. |
| Allow-only mode | Only the policy with the highest priority decides. |

A schedule can continue after midnight. It then belongs to the day on which it
starts. The time zone is UTC when the schedule has none. If kudurru cannot read
a schedule, the policy is always active, and **Diagnosis** shows a message.

Without a license key, you can use one policy, `default`. Refer to
[License keys](licensing.md).

## 3. Decide for one name

kudurru does these checks in order:

1. **Allow list.** If an allow list of any policy matches, the query passes.
   No other check applies, and kudurru does not examine the answer.
2. **Allow-only mode.** If it is on, kudurru blocks each name that no allow
   list contains.
3. **RPZ feeds.** They apply when the policy uses a list with a feed.
4. **Rewrite rules** in the block lists (`$dnsrewrite`).
5. **Block lists.** kudurru blocks the name if a rule matches and the same list
   has no exception for it.
6. **Safe search.** The answer sends a search engine name to its safe version.
7. **The answer.** kudurru compares the names and addresses in the answer with
   the same lists.

Two results are important:

- An allow list is stronger than all block lists. An exception (`@@`) in a
  block list is weaker. It applies only to that list.
- kudurru can block a name that is not on a list, because the answer points to a
  blocked name. This block has the status `blocked_cname`. kudurru also blocks an
  answer with more than 64 names and addresses, because it cannot examine all
  of them.

Blocking does not apply to names in your own zones.

## What the client receives

The block list can set the response. If it does not, the policy decides, and
then the setting `blocking.defaultResponse`.

| Response | Answer for A and AAAA | Other types |
|---|---|---|
| `zeroIP` (default) | `0.0.0.0` and `::` | No data |
| `nxdomain` | The name does not exist | The name does not exist |
| `customIP` | Your address | No data |
| `blockPage` | The address of the block page | No data |
| `refused` | REFUSED | REFUSED |

A managed device gets `zeroIP` instead of `blockPage`, because it cannot always
reach the address of the block page.

Some names tell a browser or an Apple device to use the DNS server of the
network. When kudurru blocks one of these names, the answer is always that the
name does not exist. See [Blocked services](../deploy/blocked-services.md).

The client keeps a block for 10 minutes, unless you change the TTL. For this
reason, a device can continue to block a name for some minutes after you allow
it.

The query log shows the list and the rule for each block. The metric
`kudurru_block_decisions_total` counts the decisions for each client group, and
`kudurru_block_list_hits_total` counts the blocks of each list.

## Lists that the dashboard writes

**Allowlist** and **Denylist** do not change your policies one by one. They
write to lists that kudurru manages:

| List | Applies to |
|---|---|
| `ui-allow`, `ui-deny` | All clients |
| `ui-allow-<group>`, `ui-deny-<group>` | One client group |

kudurru adds these lists to the correct policies. It does not change a policy
that a file or an integration owns.

## Turn blocking off for some time

An administrator can turn blocking off with or without a time limit. The time
limit stays the same after a restart. In an enrolled SQLite cluster and on
Kubernetes, the change applies to all nodes. A static node changes only its own
state.

## The block page and access requests

With the response `blockPage`, a blocked web site opens the block page. The page
shows the reason. With a license key, it also has a form to request access. One client has one request for
each name. A new request for the same name updates the first one.

When an administrator approves a request, kudurru adds the name to an allow
list. An approval can have an end time, and kudurru then removes the name.
Requests that wait for a decision expire after 14 days.

## Do it

- [Client groups](../guide/dashboard/groups.md),
  [Clients](../guide/dashboard/clients.md) and
  [Policies](../guide/dashboard/policies.md)
- [Allow or deny a domain](../guide/dashboard/domains.md)
- [Services and safe search](../deploy/blocked-services.md)
- [Block page](../deploy/blocking-page.md) and
  [Access requests](../guide/dashboard/requests.md)

Engineering detail: [Clients, policies and blocking](../../dev-docs/architecture/policies-and-blocking.md).
