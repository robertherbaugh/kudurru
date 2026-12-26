# Licensing

kudurru is **source-available**. The core DNS server and dashboard use the
[Kudurru Community License](LICENSE); other areas have the folder-specific
licenses listed below.

| Use | Permission |
|---|---|
| Personal, household or homelab | Free under the Community License; a free key unlocks up to 3 nodes, up to 100 managed devices and additional features |
| A qualifying nonprofit | The same free entitlements, subject to Section 2.2 of the Community License |
| Isolated development, evaluation or security research | Permitted under Section 2.3, including for businesses and governments; this does not permit production DNS service |
| Business, government, MSP or contractor production | An accepted [Commercial Software License Agreement](COMMERCIAL_LICENSE_AGREEMENT.md) and Order Form are required, including for no-key features |

A nonprofit must be legally established, operate without distributing net
earnings for private benefit, be independent of government control, and not
provide managed DNS or similar services to businesses or governments. A
school or research organization's activity alone does not make it eligible.

You may modify and share Covered Software for the permitted community uses.
Keep the notices, include the license, identify changes, and provide the
source for changes in distributed executables. Those rights do not cover
`website/` or `license-server/`.

The Community License text is also on
[kudurru.io](https://kudurru.io/license/text/) and in the
[docs](https://docs.kudurru.io/project/license/), all from the one `LICENSE` file.

## Keys

The same rules, in short form, are on [kudurru.io/license](https://kudurru.io/license).
For commercial plans, enterprise features and annual platform-plus-node
pricing in USD, see the [enterprise overview](docs/enterprise.md).
Commercial Core is $99/year plus $99/node/year; Enterprise is $499/year plus
$299/node/year. Volume discounts apply to 25–49 nodes; 50+ nodes require a
quote. Managed devices are licensed by number and quoted in the Order Form.
Support contracts are separate.

A **license key** unlocks what a single free node does not have:

| | No key (community) | Personal/nonprofit key (free) | Business key | Enterprise key |
|---|---|---|---|---|
| DNS answering, blocking, zones, the block page, the dashboard, short-term statistics, API tokens, the built-in administrator | Yes | Yes | Yes | Yes |
| Nodes in one cluster | 1 | up to 3 | as agreed | as agreed |
| Policies | 1 (the seeded default) | unlimited | unlimited | unlimited |
| Roles beyond the one built-in administrator: role bindings, zone-scoped roles, Kubernetes RBAC (`ee/rbac`) | No | Yes | Yes* | Yes* |
| OIDC single sign-on (`ee/oidc`) | No | Yes | Yes* | Yes* |
| The audit trail: stored events, `GET /audit`, export (`ee/auditstore`); the audit log lines are always written | No | Yes | Yes* | Yes* |
| Long-term statistics: any window older than 24 hours (`ee/longterm`) | No | Yes | Yes* | Yes* |
| Unblock requests: the block page's request form and the review of requests (the block page itself is free) | No | Yes | Yes* | Yes* |
| Managed devices: laptops and desktops enrolled with the kudurru agent (`ee/devices`, `ee/agent`) | No | up to 100 | the number in the key* | the number in the key* |
| dnsdist and keepalived edge, VIP (`ee/edge`) | No | Yes | Yes* | Yes* |
| Integrations, such as the external-dns webhook (`ee/integration`) | No | Yes | Yes* | Yes* |
| Custom branding: name, logos, browser icon and accent color (`ee/branding`) | No | No | No | Yes* |
| Business or government production use | No | No | Only as granted by the agreement | Only as granted by the agreement |

\* If included in commercial license agreement.

Custom branding requires the Enterprise plan; Personal, Business and Trial keys
never unlock it, even if their feature list includes `branding`. An Enterprise
key with a restricted feature list must include it. Saved customization remains
configured on downgrade, while the default kudurru presentation returns.

Every free personal/nonprofit key covers 100 managed devices, also a key issued
before kudurru had them. A Business, Enterprise or Trial key covers the number
that it states, and none without one; if such a key has a feature list, the list
must include `devices` as well.

Free personal/nonprofit keys are only for eligible community use. A key
records an entitlement; it does not replace the license or agreement. A
Commercial Core agreement does not automatically authorize enterprise
features: the Order Form must include the Enterprise plan or named modules.
MSP, affiliate and government scopes must be authorized in the Order Form.
The 30-day technical grace period does not extend a commercial subscription.

Give kudurru the key in one of these ways, first match wins:

1. `kudurru serve --license-key <key>`
2. the environment variable `KUDURRU_LICENSE_KEY`
3. the file named by `KUDURRU_LICENSE_KEY_FILE` (use this with a Secret or a Docker secret)
4. `<node.dataDir>/license.key`

An administrator can also paste the key on the dashboard's License page
(`PUT /api/v1/license`). The node checks it, stores it in place 4 and uses it at
once, without a restart. A node that has a key from place 1, 2 or 3 refuses it,
because that key would win. Nodes on the Kubernetes store or on static files
refuse it too: give those the key by configuration. In a SQLite cluster every
node keeps its own key, so store it on each node.

`kudurru license status` shows what a node would run with and
`kudurru license verify <key>` checks a key without starting anything.
`GET /api/v1/license` reports the state of a running node.

## What a missing or expired key does

Licensing never touches DNS. Queries are answered the same with any key state,
with no key, with an expired key and with a key the node cannot verify. Keys
are verified on the node with a signature check; no node contacts a license
server.

Only the management plane changes:

- **No key, or an invalid key**: one node, one policy (the seeded default)
  and no licensed features. Role bindings grant nothing (the first-boot
  administrator, the bootstrap token and the admin socket still have full
  access), OIDC sign-in is switched off, the audit trail, long-term statistics
  and unblock requests answer `402 license_required`, the external-dns webhook
  is not started, no managed device can be added, and the dnsdist and keepalived
  supervisors refuse a first start that has no key (see below). DNS, blocking,
  zones, the block page and the dashboard are unchanged.
- **A second policy** cannot be created through the API while the limit is
  one. A new node starts with the policy `default`, so without a key that is
  the policy you have: edit it to change what clients get. The API counts every
  policy, whoever made it, and without a key it creates no policy but
  `default`: if the default is deleted, it can be created again under that
  name, and any other policy needs a key. Existing policies keep working and
  stay editable, and a key lifts the limit. This limit is best effort: it guards the API, not the data path, so
  policies made another way (`kubectl` or GitOps in Kubernetes, object files,
  another replica at the same moment) are not stopped by it, and the terms of
  the license apply either way.
- **More nodes than the key allows**: configuration writes through the API
  answer `402 license_required` until the cluster is back under the limit.
  Reads, sign-in, pausing blocking, flushing the cache, blocking a client at the
  edge, storing a new key, and disabling or revoking a managed device still work.
- **Managed devices** that are enrolled keep working with any key state: their
  DNS, their policy and the renewal of their credentials never look at the key.
  Without a key that covers devices, only adding one answers
  `402 license_required`: a new token, enrollment, approval or profile. You can
  still see, change, disable and revoke the devices you have, and enroll one of
  them again. Enabled and disabled devices count against the number; those that
  wait for approval, and tokens, do not. When more devices are enrolled than the
  key covers, all of them keep working, no other change is refused, and no
  further device can be added until enough are revoked or the number is raised.
  Devices in the object files of a static node are counted and not stopped; the
  terms of the license apply either way.
- **An expired key** keeps working for a 30-day grace period and logs a warning.
  After that the node runs as if it had no key.
- **The dnsdist and keepalived supervisors** sit in the DNS data path, so a
  lapse never stops them. They refuse only a start that has no key at all (or
  one that cannot be verified, or one that never included the edge): nothing
  was running, so nothing is lost. A key in its grace period, and a key that
  has expired since, still start them, with a warning in the log. They check the
  key once, at the start, and a running supervisor is never stopped by an
  expiry. Renew the key; the warning is the reminder.

The metrics `kudurru_license_info`, `kudurru_license_expires_timestamp_seconds`,
`kudurru_license_node_limit` and `kudurru_license_device_limit` let you alert
before a key runs out. `kudurru_devices` counts the managed devices by state.

## Layout

| Area | Terms |
|---|---|
| Core DNS server, binaries and dashboard | [Kudurru Community License](LICENSE), or an accepted commercial agreement for its authorized scope |
| `ee/` enterprise materials | [Enterprise notice](ee/LICENSE.md): eligible community entitlements, or Enterprise/named modules in the commercial Order Form |
| `docs-site/` documentation source and build system | [Documentation notice](docs-site/LICENSE.md): community previews and contributions; commercial private mirrors under Section 3.3 of the agreement |
| `website/` kudurru.io website | [Website Source-Viewing License](website/LICENSE.md), copyright kudurru project maintainers (the applicable copyright holders defined in that notice); inspection only unless separately authorized |
| `license-server/` issuance service | [License Server Source-Viewing License](license-server/LICENSE.md), copyright Robert Herbaugh; inspection only unless separately authorized |

Anyone may read and link to the published documentation without buying a
license. A commercial agreement does not grant rights to build, modify,
redistribute or host the website or license server.

The blocked-services and safe-search catalog in `internal/listdata/catalogue`
is separately licensed data under Apache-2.0; that license applies only to
the catalog. Third-party software keeps its own licenses ([NOTICE](NOTICE)).
Existing grants for historical releases remain in effect.

## Contributing

Contributions need the contributor agreement in [CONTRIBUTING.md](CONTRIBUTING.md)
so that the project can keep offering commercial licenses.

## Contact

Commercial licenses, free personal keys and licensing questions:
hello@kudurru.io
