# ee: the features that need a license key

| Directory | Feature (`license.Feature`) | Needs the key where |
|---|---|---|
| [`oidc/`](oidc/) | `oidc`: OpenID Connect sign-in and bearer ID tokens | `internal/auth/stack` (`Options.OIDCAllowed`), re-checked on every request |
| [`rbac/`](rbac/) | `rbac`: role bindings, scoped roles, Kubernetes SubjectAccessReview delegation, the ClusterRole generator | `internal/rbac.Engine` (`EngineOptions.Licensed`) and `internal/auth/stack`, re-checked on every request |
| [`auditstore/`](auditstore/) | `audit`: the persisted audit trail | `audit.Gated` in `cmd/kudurru/serve.go` and `internal/api` (`/audit`) |
| [`longterm/`](longterm/) | `longterm`: statistics windows older than 24 hours | `internal/api` (`window()`), on every request |
| [`edge/`](edge/) | `edge`: the dnsdist and keepalived supervisors, the VIP providers | `kudurru edge run` and `kudurru vip run` (`cmd/kudurru/license.go`, `Manager.RequireStart`), once at start; refuses only a start with no key that ever covered the edge |
| [`integration/`](integration/) | `integrations`: the integration framework and the external-dns webhook | `cmd/kudurru/serve.go`, at start |
| [`devices/`](devices/) | `devices`: managed devices, that is enrollment links, enrollment, administration, the agent API and profiles | where a device is added: `License.CheckNew` in the transaction that creates, approves or activates it. Nothing else asks |
| [`agent/`](agent/README.md) | the Kudurru Agent for laptops, two programs of their own that share only the protocol with the server | nowhere; the server that enrolls the machine asks |
| [`branding/`](branding/) | `branding`: organization name, logos, browser icon and accent color | Enterprise plan only; settings commands and every public presentation check entitlement and its original deadline |

Two more features have no code of their own to move, so they have no
directory here: `requests` (the unblock request workflow; `internal/blockpage`
and `internal/api/unblock.go` check it) and the policy limit, one policy (the
seeded default) without a key (checked in `internal/api/write.go`). Both live
in `internal/license` as rules.

What stays outside `ee/` is what a node runs without a key: the permissions
table, the engine and the built-in administrator (`internal/rbac`), the audit
event types and the log recorder (`internal/audit`), the rollups and the short
windows of the statistics, and the block page.

One exception to that line, on purpose: the config, status, rotation and leave
handlers of `devices/` run on a node without a key too. They serve only machines
that a licensed node enrolled, no DNS answer depends on them, and an enrolled
laptop must never lose its settings because a key ended. Verifying a device and
admitting its queries is query-path code and stays in `internal/`
(`internal/devicecred`, `internal/devicegate`, `internal/policy`,
`internal/devicetls`, `internal/devicestatus`); `TestDevicePathImportsNoLicense`
in `internal/boundary` holds that.

The [enterprise license notice](LICENSE.md) governs this directory. Eligible
community users may use these features with a valid free entitlement under
the [Community License](../LICENSE). Business and government production use
requires an accepted [commercial agreement](../COMMERCIAL_LICENSE_AGREEMENT.md)
and an Order Form authorizing the Enterprise plan or named modules.
A Commercial Core purchase alone does not unlock `ee/`.
Custom branding is an exception to the general community feature entitlement:
it requires an Enterprise key, even if another plan explicitly lists `branding`.

The code builds into the same binary as the core, the agent excepted; keys are
checked at run time. How keys work, and the design that preserves DNS answering
when a key lapses, is in
[docs/architecture/licensing.md](../docs/architecture/licensing.md).

Rules for code in this directory:

- It may import `internal/...`. `internal/...` may import it only where a
  feature is wired or gated (today `internal/auth/stack`, `internal/api`,
  `internal/health`, `internal/integrationconformance` and `cmd/kudurru`;
  `TestEEImportersAreReviewed` has the list); query-path code
  (`internal/dnsserver`, `internal/pipeline`, `internal/stages`) never does.
- `ee/agent` is the other way around: it imports nothing from this repository
  but its own packages, `internal/deviceproto`, `internal/devicecred` and
  `internal/version`, and the server never imports it.
- Code that a node without a key runs does not belong here. A feature is
  split along that line: the part every node needs stays in `internal/`, the
  part the key unlocks goes here (`internal/rbac` and `ee/rbac`).
- Do not move something here from the query path. DNS answering, zones,
  blocking, DNS NOTIFY and AXFR stay outside `ee/`.
- A new gate must fail soft: switch the feature off and say why in the log or
  in `GET /api/v1/info/messages`, never stop DNS.
- Add the feature to `license.Features()` and to the table in
  [LICENSING.md](../LICENSING.md).
