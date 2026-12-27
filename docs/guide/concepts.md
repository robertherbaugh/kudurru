# How kudurru decides

This page explains the terms of kudurru and the steps from a query to an answer.
Read it before you make your first policy.

## The parts

```mermaid
flowchart LR
    C["Clients"] --> G["Client group"]
    P["Policy"] -->|"applies to"| G
    P -->|"uses"| L["Block lists and allow lists"]
    P -->|"can select"| U["Upstream group"]
    Z["Zone with records"] -->|"answers local names"| A["Answer"]
    P --> A
    U --> A
```

| Term | Meaning |
|---|---|
| Node | One running kudurru server. |
| Client | A device that sends queries to kudurru. |
| Client group | A set of clients. It finds them by address, address range, MAC address, name or client ID. |
| Managed device | A laptop or a desktop with the kudurru agent. It uses kudurru on each network. See [Laptops](devices/README.md). |
| Block list | A list of names that kudurru blocks. |
| Allow list | A list of names that kudurru never blocks. |
| Policy | The rules for one or more client groups: lists, services, the block response and a time window. |
| Zone | A part of the DNS name space that kudurru answers for. |
| Record | One DNS entry in a zone. |
| Upstream | A DNS server that kudurru asks for an answer. |
| Upstream group | A set of upstreams with a strategy. A recursive group asks the root servers instead. |

A new node has the client group `default`, which contains all clients.
It also has the policy `default` and the block list `starter`.

## The order of the steps

For each query, kudurru does these steps in this order:

1. **Client.** kudurru finds the client group. An exact address has priority over a MAC address, and that has priority over an address range. A managed device always belongs to the group in its device record.
2. **Limits.** kudurru refuses the query if a [client or query limit](../deploy/dns-controls.md) does not permit it.
3. **Your zones.** If one of your zones has the name, kudurru answers from the zone. Block lists do not apply. A forward zone only selects the upstream group, and the next steps continue.
4. **Allow lists.** If an allow list contains the name, kudurru skips the block lists.
5. **Block lists and services.** If one matches, kudurru gives the block response.
6. **Safe search and rewrites.** A policy can replace the answer for a search engine or a name.
7. **Cache.** kudurru uses a stored answer if it has one.
8. **Upstream.** kudurru asks an upstream group. A recursive group also validates DNSSEC.

kudurru also compares the names and addresses in the answer with the block lists.
Thus a clean name that points to a blocked name is also blocked.

The [query log](dashboard/query-log.md) shows which step gave the answer.
[The path of a query](../architecture/query-path.md) has more detail.

## When more than one policy applies

A client group can have more than one policy.
kudurru uses all policies whose time window is active, and combines them:

- An allow list of one policy has priority over the block lists of all policies.
- The block lists and services of all policies apply together.
- For each other setting, the policy with the highest **Priority** that sets a value decides.

If no policy matches the group, the policy `default` applies.
[Give each group its rules](dashboard/policies.md) shows how to make a policy.

<a id="who-manages-an-object"></a>

## Who can change an object

Zones, records, lists, groups and policies are objects. Each object has one owner.
The dashboard shows the owner as a badge.

| Badge | Where the object comes from | How to change it |
|---|---|---|
| **API** | The dashboard, the command line or the API | Use one of these. |
| **default** | The first start of kudurru | Use the dashboard, the command line or the API. |
| **managed by file** | A file in the directory `objects.d` | Change the file. |
| **managed by Kubernetes** | A custom resource in a cluster | Use `kubectl` or your GitOps tool. |
| **managed by** and a name | An integration | Change it at the source of the integration. |

The dashboard shows objects of the last three rows as read-only. The buttons are gray.

## Roles

A role decides what a person or a program can do.

| Role | Can read | Can change |
|---|---|---|
| Viewer | Statistics, zones, records, lists, policies, groups, clients, settings and DHCP scopes | Its own API tokens and laptops |
| Auditor | The same as a viewer, and the query log, requests, DHCP leases, managed devices and the audit log | Its own API tokens and laptops |
| Operator | The same as an auditor, but not the audit log. It cannot download the query log. | Records, lists, policies, groups, managed devices, requests, the blocking switch and the cache |
| Zone admin | Statistics, and the zones in its scope | The zones and records in its scope, and its own laptops |
| Admin | Everything | Everything |

A person can see and remove their own [laptops with the agent](devices/README.md).
To add one, they need a link from an administrator, or an administrator turns on the [sign-in for laptops](../deploy/devices-fleet.md#enroll-with-a-sign-in).

Without a license key, only the first administrator has access. The other roles need a [license key](dashboard/license.md).
[Role bindings](../deploy/rolebindings.md) give a role to a person, a group or a program.

## Where the data is

| Data | Docker and Linux | Kubernetes |
|---|---|---|
| Zones, records, lists, groups and policies | `state.db` in the data directory | Custom resources |
| Users, tokens, managed devices and sessions | `state.db` | Secrets in the release namespace |
| Cluster settings | `state.db` | A ConfigMap |
| Audit log | `state.db` | AuditLog objects |
| Query log | `querylog.db` in the data directory | `querylog.db` on each pod |

[Back up and restore](maintenance.md) shows how to keep this data safe.
