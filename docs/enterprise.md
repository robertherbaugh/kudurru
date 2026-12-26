# Enterprise

kudurru Enterprise is for organizations that run DNS on their own infrastructure.
It gives commercial production rights together with the enterprise features.

Commercial Core gives production rights for the core DNS server and dashboard without enterprise modules.
For licensing and deployment discussions, contact
[hello@kudurru.io](mailto:hello@kudurru.io?subject=kudurru%20Enterprise).

## Features

The following capabilities are available today. The accepted Order Form
identifies the Enterprise plan or the named modules included in a purchase.
The public Enterprise subscription includes all currently shipped `ee/`
modules together; named-module agreements remain available for exceptional
deployments.

| Capability | What it provides | Details |
|---|---|---|
| Core DNS and dashboard | Authoritative zones, forwarding, recursion with DNSSEC validation, encrypted DNS transports, blocking, the query log and short-term statistics | [How it works](architecture/README.md) |
| Multiple nodes and policies | The agreed node allowance, plus policies beyond the default for client groups and schedules | [Policies](guide/dashboard/policies.md) |
| Identity and access | OIDC single sign-on, role bindings, zone-scoped roles and Kubernetes RBAC | [Users and sign-in](guide/dashboard/identity.md) |
| Audit trail | Stored events, review of changes and audit export | [Audit log](guide/dashboard/audit.md) |
| Long-term statistics | Query statistics for periods older than 24 hours, using rollups without retaining every query | [Long-term statistics](guide/dashboard/history.md) |
| Unblock requests | A request-access form on the block page and an administrator review workflow | [Access requests](guide/dashboard/requests.md) |
| Edge and virtual IP | kudurru supervisors for dnsdist load balancing and keepalived VIP failover, with backend health and VIP visibility | [Three hosts with a virtual IP](deploy/compose-ha.md) |
| Integrations | The external-dns webhook provider for DNSRecordSet objects | [Webhooks](deploy/integrations-webhook.md#receive-records-from-external-dns) |

## Preview: Cloudflare and UniFi

The Cloudflare and UniFi integrations are a **preview** in v0.2.0.
They were not tested with a real Cloudflare account or a real UniFi controller, so do not use them in production.
[Background integrations](deploy/integrations.md) shows what they do on each store.

<a id="planned-active-directory-dns"></a>

## Preview: Active Directory DNS

AD DNS replacement remains **preview**, with implementation and Windows
qualification deferred to future work. The current release does not provide complete or production-qualified AD DNS
replacement. No supported Windows matrix is claimed.

The target is an existing single-domain forest, including multiple domain controllers and AD sites.
The goal is that kudurru is the authoritative source for the migrated zones, and that Windows DNS can remain stopped on every domain controller.
AD DS continues to provide authentication, directory services, Group Policy and directory replication.

The planned scope includes:

- Discovery and import of domain, forest locator (`_msdcs`) and reverse zones, with previews and comparisons before authority transfers.
- LDAP, Kerberos, global catalog and site-specific records, from secure registrations of domain controllers and members.
- Secure Windows client and DHCP registrations, record ownership rules, aging and scavenging.
- Durable updates, replication, failover, diagnostics, backup and restore, and a controlled cutover and rollback path.

Completion requires Windows qualification with all DC DNS services stopped
and no DNS forwarding or update proxy back to them for the migrated zones.

## Pricing

Both commercial editions are billed **annually in USD**. Each subscription
has one platform fee per legal organization, plus a fee for the aggregate
licensed production nodes across its covered clusters and environments.

| Edition | Annual platform fee | Annual per-node fee | Scope |
|---|---|---|---|
| Commercial Core | $99 | $99 | Commercial production rights for core DNS and its dashboard |
| Enterprise | $499 | $299 | Commercial production rights plus all currently shipped enterprise modules |

Neither commercial edition has DNS query, zone, CPU core or user limits.
Support contracts are separate. Eligible Community/Homelab use remains free.

The annual calculation is:

```text
Total = platform fee + (per-node fee × licensed nodes)
```

For 25–49 licensed nodes, the entire per-node component receives a 10%
discount; the platform fee is unchanged. Deployments of 50 or more nodes
are quoted individually.

| Licensed production nodes | Commercial Core/year | Enterprise/year |
|---|---|---|
| 1 | $198 | $798 |
| 3 | $396 | $1,396 |
| 5 | $594 | $1,994 |
| 10 | $1,089 | $3,489 |
| 25 | $2,326.50 | $7,226.50 |
| 50+ | Contact us | Contact us |

For example, 5 Enterprise nodes cost $499 + (5 × $299) = **$1,994/year**.
That is equivalent to $166.17/month, billed annually. Monthly equivalents
are illustrative; subscriptions are collected annually.

Use the [website pricing calculator](https://kudurru.io/enterprise/) to
compare editions and node counts. The accepted Order Form and
[commercial agreement](../COMMERCIAL_LICENSE_AGREEMENT.md) set the actual
fees, payment terms, node allowance, subscription term and included features.

## What counts as a node

A node is one independently running kudurru DNS server instance or replica,
whether on a physical host, VM, container or Kubernetes workload. A replica
that can actively serve or manage DNS is a node. DNS clients are not nodes.

- Three running Kubernetes replicas count as 3 nodes, even on one host.
- Concurrent production nodes count across the environments and clusters
  covered by the agreement.
- Stored images, stopped standbys and backups do not count as running nodes.
- Separate dnsdist and keepalived processes are not nodes merely by existing.
- Testing solely to evaluate a prospective license is permitted by the
  Community License (§2.3). This covers isolated, non-production tests and
  demonstrations; it does not authorize an operational DNS service.
  Continuously running staging, disaster recovery and failover nodes must be
  explicitly covered by the Order Form. Extra running nodes are not included
  by default.

The commercial agreement also permits up to 24 hours of overlap. This is solely for
replacement of a failed node or an ordinary rolling upgrade, without
increasing steady-state capacity. See
[counting nodes](../COMMERCIAL_LICENSE_AGREEMENT.md#4-licensing-plans-keys-and-node-limits)
for the full terms.

## Commercial Core and Enterprise

| Plan | Scope |
|---|---|
| Commercial Core | Business or government production rights for the core DNS server and dashboard, within the agreed node count and organizational scope |
| Enterprise | Commercial production rights plus all currently shipped enterprise modules and advanced entitlements, recorded in the Order Form |

A Commercial Core purchase does not automatically include enterprise
modules. MSP, service-provider, affiliate and government scope must be
expressly covered by the Order Form. Pooled client deployments need separate
service-provider authorization, using either commercial edition.

Optional business-hours assistance starts at **$1,200/year**, subject to
availability and a separate agreement. Software license prices include no
contractual support, 24/7 coverage or guaranteed response times. Support
scope, response times and any SLA depend on the Order Form or an
incorporated support schedule.

Eligible personal, homelab and qualifying nonprofit use remains free under
the Community License. A free personal/nonprofit key covers up to 3 nodes
and additional features for that eligible use. It does not grant business
or government production rights. The Kudurru Community License specifically
excludes government production use. See [Licensing](../LICENSING.md) for the
eligibility rules and the full feature comparison.

## Deployment and license keys

Nodes verify license keys locally with a signature check. They do not
contact a license server. DNS queries continue to be answered regardless
of key state; a missing or expired key can limit management features.
Technical grace periods do not extend the commercial subscription term.

Install kudurru with [Helm](deploy/helm.md), as [one container or package](deploy/docker.md), or on
[three hosts with a virtual IP](deploy/compose-ha.md). Then add the [license key](guide/dashboard/license.md).
[License keys](architecture/licensing.md) explains the verification and the expiry.

## Discuss your deployment

Email [hello@kudurru.io](mailto:hello@kudurru.io?subject=kudurru%20Enterprise)
with your organization, expected node count, deployment model, required
features and timeline. Include staging, failover, support and any
service-provider needs so the Order Form can cover the intended scope.
