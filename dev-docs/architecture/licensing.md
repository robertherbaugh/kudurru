# Licensing and license keys

kudurru is source-available under the Kudurru Community License.
Eligible personal and nonprofit use is free; business and government
production use needs an accepted commercial agreement and Order Form ([LICENSING.md](../../LICENSING.md)
has the rules for people). This page shows how a **license key** reaches a
node and what each state of the key changes. One promise holds in every
state: **licensing never touches the DNS data path**. Queries are answered
the same with no key, an expired key or a forged one.

Code: `internal/license` (verification, states, metrics), `ee/` (the licensed
features), `cmd/kudurru/license.go` (the CLI and the supervisor gate),
`internal/api/license.go` (the API and the node-limit gate),
`license-server/` (the license portal that issues keys) and
`hack/licensegen` (the licensor's signing tool); neither is in the binary.

## From a key to a decision

```mermaid
flowchart LR
    subgraph src["where a key comes from (first match wins)"]
        direction TB
        F["--license-key"] --> E["KUDURRU_LICENSE_KEY"] --> EF["file in KUDURRU_LICENSE_KEY_FILE"] --> DD["node.dataDir/license.key"]
    end
    PUT["License page:<br/>PUT /license"] -.->|"checks the key,<br/>then writes the file"| DD
    src --> V["verify: EdDSA signature against<br/>the keys embedded in the binary,<br/>claims, time window"]
    V --> S{"state"}
    S -->|"valid, in term"| A["active"]
    S -->|"expired < 30 days ago"| G["grace<br/>(works, warns)"]
    S -->|"no key / expired / invalid"| C["community<br/>1 node, 1 policy,<br/>no ee/ features"]
    A --> D["Status: nodes, devices, features"]
    G --> D
    C --> D
    D --> RB["roles beyond admin<br/>(ee/rbac)"]
    D --> OIDC["OIDC sign-in<br/>(ee/oidc)"]
    D --> AU["audit trail<br/>(ee/auditstore)"]
    D --> LT["statistics > 24 h<br/>(ee/longterm)"]
    D --> RQ["unblock requests"]
    D --> PL["policy limit:<br/>API writes"]
    D --> EDGE["edge and VIP supervisors<br/>(ee/edge)"]
    D --> INT["external-dns webhook,<br/>DNSEndpoint source<br/>(ee/integration)"]
    D --> BR["custom branding<br/>Enterprise plan + branding feature"]
    D --> DEV["device enrollment<br/>(ee/devices)"]
    D --> LIM["node limit:<br/>API writes"]
```

The manager rereads the sources every minute, so a renewed Secret or a key
written into the data directory takes effect without a restart, and it logs
every change of state. An invalid key never leaves the previous key in
force: a typo is visible at once.

An administrator can also paste a key on the dashboard's License page, which
sends `PUT /api/v1/license` (permission `settings.write`). The node checks the
key as `kudurru license verify` does and refuses one that does not verify, is not
valid yet or is expired past its grace period. It writes
`<node.dataDir>/license.key` with mode 0600 through a temporary file and a rename,
and the manager reads its sources again, so the answer already is the new
`GET /license`. The audit event `license.install` holds the license ID, the plan
and the expiry; the key is in no answer, log line or audit event.

- The key file is the last source. A node that reads its key from the flag or
  the environment answers `409 license_source_locked` and names that source.
- A node without a data directory of its own for the key answers 501: the
  Kubernetes store and static files. Give those the key by configuration.
- Every node of a SQLite cluster keeps its own key, so the request is answered by
  the node that gets it and is repeated on each.
- It stays open over the node limit, because a new key ends that state.

The v0.2 command assembly can retain an immutable `license.Cut` and exclude
`Set`/`Load` replacement through `Manager.WithCurrent`. The cut exposes detached
policy, a process-local installation identity and a lock-free deadline check.
Identical polling preserves the installation; removal, read failure and later
reactivation invalidate old cuts. A final transaction check still rejects grace
expiry while the replacement pin is held. This pin protects management commands
and complete publication, never ordinary DNS queries.

The installation identity is not durable entitlement history. Provider activation
still requires the registry's accepted receipt and transactional revocation floor;
restart and identical-byte loss/regain must follow that authority protocol. Root
production composition supplies the pin around the complete command, including
writer waits and successful no-op responses.

## The key

A key is a compact JWS signed with Ed25519 by the licensor. The header names
the signing key (`kid`); the binary embeds the matching public keys in
`internal/license/keys/<kid>.pub`, so verification needs no network and no
license server. The payload carries:

| Claim | Meaning |
|---|---|
| `jti` | license id |
| `iss` | always `kudurru` |
| `sub` | licensee, a person or a company |
| `plan` | `personal` (free, eligible community use), `business`, `enterprise` or `trial` |
| `nodes` | node limit |
| `devices` | how many managed devices the key covers; optional, and 0 is the same as absent. Without it a `personal` key covers 100 and every other plan none |
| `features` | licensed features; empty means every feature available to the plan; `branding` always requires `enterprise`; `devices` also needs the number, except in a `personal` key |
| `iat`, `nbf`, `exp` | issued, not before, expires (Unix seconds); `exp` is required |

The signature does not make a key a license: the license is the agreement,
and a free personal/nonprofit key does not widen the community grant.
Commercial Core rights and enterprise module entitlements are separate;
enterprise features must be authorized in the Order Form. The website and
license-server source have separate source-viewing licenses. Technical grace
periods never extend the contractual subscription.

The device limit comes from the plan, the number and the feature list
(`Claims.DeviceLimit`):

| Key | Managed devices |
|---|---|
| none, expired past its grace period, invalid or not valid yet | 0 |
| `personal`, with or without a feature list | 100 |
| `business`, `enterprise` or `trial` without a number | 0, whatever its feature list says |
| the same plans with a number, and no feature list or one that names `devices` | the number |
| the same plans with a number, and a feature list that does not name `devices` | 0 |

The personal number belongs to the plan, so a personal key issued before the
claim existed covers 100 devices too, and the portal never writes a number into
one. An older kudurru ignores the claim.

## What each state changes

| | community (no key, expired, invalid) | active or grace |
|---|---|---|
| DNS, blocking, zones, the block page, the dashboard, short-term statistics, local users, API tokens | unchanged | unchanged |
| Nodes | 1 | `nodes` of the key |
| Policies | 1, the seeded `Policy default` (existing ones are never removed) | unlimited |
| Roles beyond the built-in administrator (`ee/rbac`) | none: the engine allows the built-in administrator and peer nodes only; bindings stay configured and grant nothing, `GET /info/messages` says why | role bindings, scoped roles, Kubernetes RBAC |
| OIDC sign-in and bearer ID tokens (`ee/oidc`) | off; the providers stay configured, `GET /info/messages` says why | on |
| Audit trail (`ee/auditstore`) | the log lines are written; nothing is stored through the recorder, `GET /audit` answers 402 | stored, readable, exportable |
| Statistics older than 24 hours (`ee/longterm`) | `402 license_required`; rollups are still collected | readable |
| Unblock requests | the block page has no form and refuses the post; `/unblockrequests` answers 402 | on |
| `kudurru edge run` and `kudurru vip run` (`ee/edge`) | refuse a first start with no key; a key that has expired since (past the grace period) still starts them, with a warning | start |
| external-dns webhook (`ee/integration`) | not started, a warning is logged | started |
| DNSEndpoint source, `externalDNS.crd.enabled` (`ee/integration`) | inactive, a warning is logged; the node starts and answers DNS, and derived records are kept; starts again when a key is loaded (a key in an environment variable, as in the Helm chart, needs a restart) | reads `DNSEndpoint` objects and keeps their records current |
| [Managed devices](devices.md#the-license) (`ee/devices`) | none can be added: creating a token, enrolling, approving and creating a profile answer `402 license_required`. Enrolled devices keep their DNS, policy and credentials, and can be edited, disabled, revoked and enrolled again | up to `devices`, see above |
| Custom branding (`ee/branding`) | built-in name, artwork and accent; saved overrides remain | Enterprise plan with `branding` only; Personal, Business and Trial keys never enable it |

## Enterprise custom branding (v0.2)

The `branding.*` public cluster settings select an organization name, light and
dark PNG logos, PNG browser favicon and hexadecimal accent color. These apply
to the dashboard, sign-in and block page. Images are embedded data URLs: each
static PNG is at most 64 KiB, logos at most 1024 pixels per dimension and the
favicon at most 256. SVG, animation, remote URLs and arbitrary CSS are rejected.
Name, image and color validation also applies to file and canonical settings.

`GET /api/v1/branding` is public and `no-store`. It exposes only effective
presentation and a finite `validUntil`, never licensee, license source or saved
inactive artwork. `enabled` means customization is licensed even if all fields
are empty. The dashboard defaults on fetch failure, missing or expired validity,
or a denied entitlement; it reobserves periodically and on focus. It keeps the
selected theme, light/dark mode and contrast preference. The four shipped themes
remain built; an Enterprise accent uses Astryx's documented runtime child-theme
support without replacing semantic query/status colors.

SQLite reads retain the original HTTP auth/settings owner and its original
license deadline. Settings writes require current raw `settings.write` authority
and Enterprise entitlement within the elected writer transaction, including
successful no-ops and final commit. An old request cannot acquire a successor
license to authorize a write. The usual 30-day technical grace applies; at its
exact end new presentation falls back. A held read retains its original cut
until that original deadline. License replacement is observed by fresh requests.
Downgrade/removal hides customization without deleting it; restoration makes
saved settings available again. This changes presentation only and never DNS.

The block-page listener captures settings for branding and license together,
prepares bounded artwork outside guards and falls back to the built-in brand
when unavailable. Its other operational page details still use the existing
live sources. The complete API preview uses original canonical settings and
entitlements, and returns the CSP hash of the exact rendered stylesheet. Custom
PNG icons are inlined; no external asset request is introduced. The browser-tab
icon changes, while installed PWA/apple-touch metadata retains product identity.

See the [custom branding guide](../../docs/deploy/custom-branding.md).

These details matter for an operator:

- **The node and policy limits narrow only configuration writes.** The policy
  limit refuses to create a second `Policy` through the API (`402`) and never
  touches an existing one. `checkPolicyLimit` counts every `Policy` in the
  store, so on a node without a key the bootstrap's `Policy default` fills the
  limit, and without a key the only `Policy` the API creates is `default` in
  the server's default namespace (`default` in Docker, the release namespace in
  Kubernetes, where the bootstrap seeds its defaults since #40; `GET /license`
  reports it as `defaultNamespace`): deleting it lets it be made again, and
  nothing else.
  When the cluster has more nodes than the key allows (`Membership.Peers`,
  cached for 10 seconds), `POST`, `PUT`, `PATCH` and `DELETE` on `/api/v1`
  answer `402 license_required`, except sign-in (`/auth/*`), `/dns/query`,
  `/dns/blocking`, `/cache/flush`, `/queries/*` and `/edge/blocks`. A lapsed key
  puts a cluster in the same state, and its administrator must still be able to
  cut off a stolen laptop and to store a new key. So these single operations stay
  open too: `PUT /license`, `DELETE /devices/{id}`, `DELETE /devices/own/{id}`,
  `DELETE /devices/tokens/{id}`, `PATCH /devices/{id}`, `POST /devices/batch` and
  `POST /devices/tokens`. The last three check the node limit themselves for
  everything but disabling and revoking, and for a token unless it names a device
  that is already enrolled. Approving a device is not exempt. Reads always work.
  If membership cannot be read, the gate lets the request through: an outage
  never blocks an operator. Changes
  made outside the API (file-managed objects, `kubectl`) are not gated; the
  limit is a management-plane check, backed by the license terms.
- **Managed devices are counted when one is added, never while one works.**
  Active and disabled devices count, whoever made them; those that wait for
  approval, and tokens, do not. A disabled device counts because disabling would
  otherwise be a way to swap places. On SQLite the count and the new device are
  one writer transaction, held to the license it was checked against. On
  Kubernetes two replicas at the same moment can end one device over the number.
  Devices in the object files of a static node are counted and not stopped. More
  devices than the key covers change nothing for them: `GET /license` reports
  `devicesOverLimit`, `GET /info/messages` says so, no configuration write is
  refused for it, and no further device can be added. The DNS path of a device
  never reads the license.
- **The audit trail keeps being written and shipped.** The sqlite driver
  records one hash-chained row per store mutation in `state.db` whatever the
  license says, the spool and the shipper of the cluster-wide audit log
  (`AuditLog` objects, or the central database; D155 to D161) keep running, and
  every event goes to the log. What the license gates is the API recorder's
  extra rows (denials, runtime actions) and reading the trail back at the API
  (`GET /audit`, the export, the dashboard page), whichever store answers. A key
  that arrives later shows the history that was kept meanwhile.
- **The supervisors check once, at start, and never turn a lapse into an
  outage.** They are separate processes (the `kudurru-dnsdist` and
  `kudurru-keepalived` images), often PID 1 of a container, and dnsdist is in
  the data path. A key that expires later never stops a running one. At a
  start, `license.Manager.RequireStart` refuses only a deployment with no
  verifiable key that ever covered the edge (a first start has nothing to
  lose); a key in its grace period, and a key that has expired since, start
  with a loud warning, because a restart or a rollout after a lapse must never
  become a crash loop. The promise that licensing never touches DNS is about
  exactly this: a node that answers keeps answering.
- **The policy limit is best effort.** `writeObject` serializes the check with
  the create, so two concurrent creates through one API cannot both pass, but
  policies made by `kubectl` or GitOps (kube driver), object files, the
  bootstrap or another replica's API at the same moment are not stopped (they
  are counted once they exist). It guards the management plane and nothing
  else.

## Operating it

| Task | How |
|---|---|
| Give a node its key | `KUDURRU_LICENSE_KEY`, or `KUDURRU_LICENSE_KEY_FILE`, or `license.key` in the data dir, or `--license-key`; Helm: `license.key` or `license.existingSecret`; Compose: `KUDURRU_LICENSE_KEY` in the environment |
| See what a node would run with | `kudurru license status [--json]`, `kudurru license verify KEY` (offline) |
| See what a running node runs with | `GET /api/v1/license` (needs `settings.read`), the `kudurru_license_*` metrics |
| Give a running node a key | the License page of the dashboard, or `PUT /api/v1/license`; on a SQLite cluster, on each node |
| Alert before expiry | `kudurru_license_expires_timestamp_seconds - time()` |
| Alert before the devices run out | `kudurru_devices` (the states `active` and `disabled`) against `kudurru_license_device_limit` |

The edge supervisors read the key from their own environment, so Helm and
Compose pass `KUDURRU_LICENSE_KEY` to every kudurru container. Without it a
first start of an edge deployment is refused; a lapsed key never stops a restart.

## The dashboard

`GET /api/v1/license` feeds the License page and the banner
(`dashboard/src/pages/LicensePage.tsx`, `components/LicenseBanner.tsx`; see
dev-docs/milestones/m3/ui.md, "Licensed features"). A page whose feature is locked shows a
short explanation instead of its content and makes none of the requests the
server would refuse with 402. The license text is published from the one `LICENSE` file on kudurru.io
(`/license/text/`, rendered by `website/src/markdown.ts`, with a plain text
download) and in the docs (`docs-site/hugo.yaml` mounts `LICENSE` and `LICENSING.md`
as `/project/license/` and `/project/licensing/`); the dashboard, the README and
the key form link to them. The public page is [kudurru.io/license](https://kudurru.io/license)
(`website/src/pages/license.ts`, content in `website/src/content.ts`); its "Request a
key" form sends a personal request and a business request (with the selected
Commercial Core or Enterprise edition) to the license server, and opens a mail
to hello@kudurru.io for a business request the server cannot take
(`website/README.md`, "The Request a key form"; D181), and the
administrator guide has a chapter on it (`docs/guide/dashboard/license.md`).

## Test builds

The dashboard's Playwright suite needs a node with a license, and it cannot
have the licensor's signing key. A binary built with `-tags licensetest`
(`make dashboard-e2e` does it) also trusts two throwaway keys, whose private
halves were discarded after each signed one license key in
`internal/license/testdata/`. `e2e-test` signed `e2e-license.key` (Enterprise, no
feature list, 10 nodes, no number of devices, expires in 2126), which is what a
key from before managed devices looks like. `e2e-test-2` signed
`e2e-devices.key`, the same with 5 devices. A default build trusts only the
keys in `internal/license/keys/`, and `TestDefaultBuildTrustsNoTestKey` fails
if that ever changes. Never build a release with the tag.

## For the licensor

Keys are issued by the license portal, `license-server/` (D165): license
admins issue, renew, change and withdraw licenses there after an OIDC
sign-in, customers download their keys, and the kudurru.io form requests
free personal keys and sends business requests, which license admins answer
on its Requests page (D181). Commercial licenses follow an Order Form that
license admins draft and send there, an authorized contact of the customer
accepts signed in and a license admin countersigns before the license is
issued from it (D183). It signs with the same key and in the same format as
`hack/licensegen`, and no node ever contacts it (D163). How it works:
`license-server/docs/architecture.md`; how to run it:
`license-server/README.md`.

`hack/licensegen` stays the tool for signing keys and for checking one by
hand:

```sh
go run ./hack/licensegen keygen -kid kudurru-2027-1 -dir .   # once per signing key
go run ./hack/licensegen sign -key kudurru-2027-1.key -kid kudurru-2027-1 \
    -licensee "Homelab Hank" -plan personal -nodes 3 -days 1095 > hank.key
# without the private key touching disk: -key - reads it from stdin
# (or set KUDURRU_LICENSE_SIGNING_KEY), e.g. piped from Infisical
go run ./hack/licensegen inspect "$(cat hank.key)"            # inspect takes the key, not a file name
```

A key signed by hand can be recorded in the portal with "Import key".
Commit only `<kid>.pub`, into `internal/license/keys/`. The `.key` file is the
private signing key and lives in Infisical. To rotate, add the new
public key, ship a release, start signing with the new key (in the portal:
`LICENSE_SIGNING_KID` and `LICENSE_SIGNING_TRUSTED_SINCE`), and remove the
old public key only when no key signed with it is in the field. A leaked
private key means shipping a release that drops its public key; keys it
signed stop verifying with it.
