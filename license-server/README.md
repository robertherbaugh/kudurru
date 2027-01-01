# kudurru license portal

Copyright 2026 Robert Herbaugh. The project-controlled source is available
for inspection under the [Kudurru License Server Source-Viewing License](LICENSE.md).
Building, modifying, testing by execution, running or redistributing it
requires prior written authorization. A Kudurru community or commercial
license does not grant rights to operate this service. The development and
deployment instructions below are for authorized maintainers.

The licensor's service that issues kudurru license keys: the Ed25519
signed tokens of `internal/license` (`dev-docs/architecture/licensing.md`).
People sign in with OpenID Connect. Customers see and download their keys
and ask for a free personal key; license admins issue, renew, change and
withdraw licenses, approve personal keys, answer business requests and
draft Order Forms, which the customer's authorized contacts accept in the
portal ("Order Forms" below);
superadmins manage and delete users, change the portal's settings and see
the audit trail and the configuration. The kudurru.io form requests free
personal keys and sends business requests without an account. By default a
free personal key is signed and mailed at once, up to a number a day; the
few requests that need a review wait until a license admin approves them,
usually with one click from a mail ("Approving personal keys" below).

The portal issues and delivers keys and has a Downloads page for every
signed-in user. Downloads links to public GitHub Releases and GHCR packages
(Helm charts, container images, Compose bundles, binaries, Linux packages
and Kubernetes manifests), with pull commands and deployment guides. The
links assume the repository and packages are public; versioned archives
are selected on GitHub's release page. Files are downloaded directly from
GitHub, and the portal needs no GitHub credentials or release API calls.

No kudurru node ever contacts it: keys are verified offline on each node
against the public keys built into the binary (D163), and licensing never
touches DNS.

It is Bun, TypeScript and Postgres in one container, with a React and
Astryx UI that uses the same design system and Kudurru theme as the
dashboard. The working name in the repository is "license server"; the
product is "kudurru license portal".

```sh
make license-server-check   # typecheck, lint, server and UI tests, build (TEST_DATABASE_URL for the database tests)
make license-server-up      # the image with Postgres, Dex and Mailpit on http://localhost:8791/
make license-server-e2e     # the Playwright suite against a fresh compose stack
make license-server-dev     # server and Vite on the host (http://localhost:5174/), compose for the rest
```

Or inside `license-server/`: `bun install`, `bun run dev`, `bun run test`,
`bun run build`, `bun run lint`, `bun run typecheck`, `bunx playwright test`.

`bun run typecheck` runs TypeScript 7 via `typescript-native`. The `typescript`
package stays on 6 for type-aware ESLint until `typescript-eslint` supports 7.

Development users and secrets: [dev/README.md](dev/README.md). How it
works, with diagrams: [docs/architecture.md](docs/architecture.md).
Hosting on Cloudflare Containers: [cloudflare/README.md](cloudflare/README.md).

## Layout

| Path | What it is |
|---|---|
| `shared/` | What server and UI share: the wire types (`api.ts`), the route manifest (`routes.ts`, the one list of routes with their access rule), roles and permissions, the plan and feature catalog (checked against `internal/license/license.go` by a test), the commercial price list (`pricing.ts`, checked against the website's by a test), the Order Form's defaults, rules and document text (`orderForms.ts`) and UTC date helpers |
| `server/main.ts` | The entry point: `serve`, `migrate`, `grant-superadmin`; `server/healthcheck.ts` is the image's health check |
| `server/http/` | The router built from `shared/routes.ts`, the request pipeline (client address, security headers, CORS, CSRF, rate limits), body validation, the static UI |
| `server/auth/` | OIDC sign-in (openid-client), sessions in Postgres, identity and role mapping, member linking |
| `server/licensing/` | The JWS signer that matches `license.Sign` byte for byte, the keyring and the issuing policy |
| `server/services/`, `server/api/` | Customers, members, licenses, personal and public key requests, business requests, Order Forms, users, the block list, audit and system pages; `api/` holds the thin handlers |
| `server/mail/` | SMTP (nodemailer), mail texts and the shared branded HTML layout |
| `server/migrations/` | The schema; `0002` grants the runtime role exactly what the code uses (`0003` adds the approval links' table, `0004` deleting users, `0005` the business requests' table, `0006` the Order Forms' table and number sequence, each with its grant; `0007` adds the device numbers of licenses and business requests, which need none; `0008` adds the portal's settings, one row, with its grant) |
| `server/test/` | `bun test` against Postgres; the Go golden vectors and node oracle in `golden/` |
| `ui/` | The UI (Vite, React 19, Astryx 0.6.8); `ui/src/ui/` is the kit copied from `dashboard/src`, each file marked with where it came from |
| `e2e/` | Playwright: every role, the kudurru.io form and the one-click approval through Dex and Mailpit; every key handed out is judged by the node's own code |
| `deploy/postgres-roles.sql` | The one-time database role setup |
| `cloudflare/` | The Cloudflare Containers deployment (a package of its own) |
| `Dockerfile`, `compose.yaml`, `dev/` | The image, the development and e2e stack, its Dex configuration |

## Who signs in

Customers and staff sign in at the same OIDC issuer. Pick one that lets
customers register (or be invited) and that verifies email addresses
before it asserts `email_verified`, for example Zitadel, Keycloak or
Authentik with registration and email verification on, or Auth0. A
workforce-only IdP (Google Workspace, Entra for the team) shuts customers
out; the admin fallback then is "Email key" from a license's page.

- **Roles.** `customer`, `license_admin` and `superadmin`. A role comes from
  IdP groups (`ROLE_*_GROUPS`, read only from `OIDC_GROUPS_CLAIM`) or is
  granted in the portal by a superadmin; a sign-in that maps to nothing
  gets `DEFAULT_ROLE` (`customer`, or `none` to refuse it). superadmin can do
  everything a license admin can, and both everything a customer can.
- **Admin groups at a public IdP.** With `DEFAULT_ROLE=customer` anyone the
  IdP knows signs in, and on some IdPs outsiders can name their own groups.
  The server refuses to start with admin group mappings unless
  `OIDC_ADMIN_CLAIM_RULES` restricts them (for example `hd=kudurru.io` or
  `tid=<tenant id>`). With a self-registration IdP, grant admin roles in the
  portal instead.
- **Customer access.** A license admin adds a member to a customer; the
  person gets a one-time invite link (14 days, also mailed) and accepts it
  signed in. An IdP's `email_verified` alone never grants access, unless you
  set `MEMBER_AUTO_LINK=true` for an IdP that verifies every address itself.
- **Accounts for invited people.** With authentik as the identity provider,
  the sign-in page of an invite can offer "Create account"; see the next
  section.
- **The first superadmin.** Sign in once, then on any machine that reaches
  the database (only the database settings are needed):

  ```sh
  docker run --rm -e DATABASE_URL='postgres://…' ghcr.io/robertherbaugh/kudurru-license-server:<version> grant-superadmin --email you@example.org
  ```

  `--issuer` and `--subject` pick one user when an address is ambiguous;
  `--revoke` takes the role away. It also recovers access when the last
  superadmin is gone; the API never lets the last one lose the role.

### Accounts for invited people

An invite gives access in the portal, not an account at the identity
provider. With authentik, set `AUTHENTIK_ENROLLMENT_FLOW` to the slug of the
public enrollment flow (such as `kudurru-enrollment`). A person who opens an
invite signed out then gets "Create account" next to the sign-in button. It
opens the flow and comes back to the invite, which the person still accepts. The
button appears only for an invite, and only a working invite starts a
registration; it may take an hour instead of 10 minutes.

Invited people can have a flow of their own, `kudurru-invited`. It opens only
with an invitation, which the portal creates for the invited address and which
works for an hour. The person enters a name and chooses a passkey, a password
or both; the address is fixed and is also the username. If authentik does not
create the invitation, the portal logs `authentik invitation not created` and
the person gets the public flow instead.

Set it up once:

1. Import [deploy/authentik-invited.yaml](deploy/authentik-invited.yaml) as a
   blueprint. It makes the flow and the service account
   `kudurru-license-portal`, which may read that flow and create invitations,
   nothing else. It does not change your other flows.
2. In the admin interface, create a token for that user under Directory →
   Tokens and App passwords, with the intent **API Token** and no expiry. Copy
   it to `AUTHENTIK_API_TOKEN`, and set `AUTHENTIK_INVITATION_FLOW` to
   `kudurru-invited`.
3. Make sure that the sign-in flow offers a passkey (a passwordless flow on its
   identification stage). A person without a password has no other way in.

**The address is not confirmed.** Whoever holds the invite link gets the
account, and the link can be forwarded. Thus the email mapping of the portal's
provider must not send `email_verified: true` for these accounts. authentik's
own mapping never does. If you use another one, exclude the path
`users/kudurru-invited`:

```python
verified = request.user.path != "users/kudurru-invited"
```

The portal ignores an address that is not verified. These people see and
download the licenses they were invited to, but cannot ask for a personal key
in the portal; the kudurru.io form still works for them.

A person who leaves at the passkey has an account without a way in. The invite
link goes on with that account as long as it has neither passkey nor password.
In the public flow, a person who confirms the address on another device has to
open the invite link again there: a sign-in ends in the browser that started it.

## Keys

- **Format.** A compact JWS, header `{"alg":"EdDSA","kid":…,"typ":"JWT"}`,
  claims in `license.Claims` order, Go's HTML-safe escaping: identical to
  what `hack/licensegen` signs (`server/test/jws.test.ts` reproduces Go's
  golden vectors byte for byte).
- **Rules the node cannot enforce.** A key never lists `features: []` (that
  would mean all features available to the plan) and never carries `nbf`
  (a renewal installed early would otherwise drop the node to the free
  limits). A personal key covers up to 3 nodes and all features available
  to Personal. Every key is valid for more than a day from now; `exp` is 23:59:59 UTC of the chosen date, so `kudurru
  license status` prints the same date the portal shows. Nodes keep
  accepting a key for 30 days after it expires.
- **Managed devices.** A key may carry `devices`, the number of laptops and
  desktops that may be enrolled at one time
  (`dev-docs/device-agent.md` 10.1). A business, enterprise or trial key
  covers its number, 1 to 100000, and none without one; an explicit feature
  list and the number go together (`devices` in the list, or no list). A
  personal key always covers 100 devices, whatever it says, so the portal
  gives it no number: it offers no field for one, and refuses a number on
  request, issue, change, renewal, approval and import, in the database too. A
  personal key is therefore byte for byte what it was before devices
  existed. Nodes older than the claim ignore it.
- **Enterprise branding.** Custom branding requires the Enterprise plan.
  Terms validation and the final signer reject explicit `branding` on any
  other plan. An omitted feature list grants all features available to that
  plan. Nodes independently enforce this restriction, including for imported
  keys; the signed format and existing keys remain compatible.
- **Withdraw cannot stop a key.** It hides the key from the customer, blocks
  renewal and cancels open requests. The person's later personal requests
  wait for a signed-in license admin (their mail has no one-click link).
  Installed keys keep working until their expiry plus 30 days, and the
  dialog says so. Stopping keys everywhere means rotating the signing key
  (below).
- **Keys signed by hand.** "Import key" records a key `licensegen` signed
  before the portal existed, after verifying it against the trusted keys.

### The signing key

The private key never enters the database or the image. Give it as a file
(`LICENSE_SIGNING_KEY_FILE`, licensegen's format: standard base64 of the
32-byte seed) where secrets are files, or as `LICENSE_SIGNING_KEY` where the
platform passes secrets as environment variables only (Cloudflare
Containers). `LICENSE_SIGNING_KID` names its `<kid>.pub` in
`LICENSE_TRUSTED_KEYS_DIR`, which the image fills from
`internal/license/keys` at build time. The server refuses to start when the
kid is not trusted, when the seed does not derive the trusted public key,
or (outside dev mode) when it is a test key. Without a key it runs with
signing unavailable: issuing answers 503 and `/readyz` says why;
`REQUIRE_SIGNING_KEY=true` makes that fatal.

Code execution in the container means unrecallable forged keys, so keep
the container lean: no shell (distroless), read-only root, no capabilities,
no core dumps (`compose.yaml` shows the settings).

### Rotating the signing key

A node trusts only the kids built into its binary, and a node reads one
key: a key from a kid it does not know drops it to the free limits.

1. `go run ./hack/licensegen keygen -kid kudurru-<year>-<n> -dir .`; keep
   the `.key` in Infisical, commit the `.pub` to `internal/license/keys/`.
2. Ship a kudurru release with it. Record that version.
3. Rebuild the portal's image, mount the new key, set `LICENSE_SIGNING_KID`
   and `LICENSE_SIGNING_TRUSTED_SINCE` (the version from step 2; pages say
   "Works with kudurru vX or later").
4. Renew or change licenses as they come due; each new key uses the new
   kid. Nodes on older releases need an upgrade first.
5. Drop the old `.pub` in a later release, once no key it signed is in use
   (that also stops every key it signed on upgraded nodes, the only lever
   after a leak).

## Database roles

Two roles, created once by an administrator with
[deploy/postgres-roles.sql](deploy/postgres-roles.sql), before the first
migration:

- `license_portal_owner` owns the schema and is used only by
  `bun dist/server.js migrate` (CI, a workstation or a one-off container);
- `license_portal_app` is the only role the serving container holds.
  Migration `0002` grants it exactly what the server's SQL uses; `0003`
  adds the approval links' table, `0004` deleting users, `0005` the
  business requests' table, `0006` the Order Forms' table and `0008` the
  portal's settings. `0007` adds columns only, which the grants cover:

| Table | Runtime privileges |
|---|---|
| `users` | SELECT, INSERT, UPDATE, DELETE |
| `customers`, `licenses`, `license_keys`, `license_requests`, `business_requests`, `order_forms` | SELECT, INSERT, UPDATE |
| `sessions`, `customer_members`, `public_key_requests`, `request_approval_links` | SELECT, INSERT, UPDATE, DELETE |
| `oidc_logins`, `blocked_emails` | SELECT, INSERT, DELETE |
| `portal_settings` | SELECT, UPDATE (the migration inserts its one row) |
| `audit_events` | SELECT, INSERT (and USAGE on `audit_events_id_seq`) |
| `order_form_number_seq` | USAGE (the next Order Form No.) |
| `schema_migrations` | SELECT |

It cannot change the schema, truncate anything, delete a license, a key, a
request or an Order Form, or rewrite the audit trail (triggers also refuse UPDATE, DELETE and
TRUNCATE on `audit_events` for every role). `server/test/roles.test.ts`
runs every route as this role and proves what it cannot do.

The simpler single-role setup uses the cloud database's existing credentials
as `DATABASE_URL`; the role must be allowed to create and alter the portal's
schema. No role-creation SQL is needed. The two-role setup above limits the
serving container's database permissions and can be adopted later.

On Cloudflare, GitHub Actions runs migrations automatically before deploying
([cloudflare/README.md](cloudflare/README.md)): `DATABASE_MIGRATE_URL` is
optional and falls back to `DATABASE_URL`. Production runs with
`MIGRATE_ON_START=false`. For a deployment elsewhere, run the same migration
command as a separate release step:

```sh
docker run --rm -e DATABASE_MIGRATE_URL='postgres://license_portal_owner:…@<host>:5432/<db>' \
  ghcr.io/robertherbaugh/kudurru-license-server:<version> migrate
```

The server refuses to start against a schema newer than it knows, so fix
forward rather than rolling back across a migration. This matters most for
`0007`: a release before it that is still running, or was put back with the
schema changed by hand, renews a license with a device number without the
number, and shows an Order Form with devices as one without. Do not run old
and new instances side by side once a license or an Order Form names
devices. Use a direct
connection, not a transaction pooler (PlanetScale: port 5432, not 6432):
the migration lock and Bun's prepared statements need a session.
`DATABASE_TLS=verify-full` (the default) checks the certificate against
Bun's bundled roots or `DATABASE_CA_FILE`; `sslmode=verify-full` in the URL
means the same, and weaker `sslmode` values are refused because Bun's
`sslmode=require` does not verify the certificate.

## Mail

Every portal email includes a branded HTML version and a complete plain text
alternative. The HTML uses Kudurru's Ink, Paper and Clay palette, an embedded
logo, and buttons for confirmation, review and portal access. The logo travels
as an inline CID attachment; no external image or font host is needed. Key
emails still include the exact token and `license.key` attachment. The brand
assets are embedded in the server bundle; regenerate them from `branding`
with `python3 license-server/scripts/mail-brand.py` from the repository root
(Pillow 11.3.0, as for the brand exports).

Mail goes over SMTP (`SMTP_URL`): `smtps://user:pass@host:465` (implicit
TLS) or `smtp://user:pass@host:587` (STARTTLS required). With Cloudflare
Email Service: `smtps://api_token:<API token with Email Sending: Edit>@smtp.mx.cloudflare.net:465`,
with `MAIL_FROM` on a domain onboarded for Email Sending. Without
`SMTP_URL` the public form answers 503 for personal keys and the rest of
the portal works (keys are shown in the portal; "Email key" is
unavailable; no approval mail goes out, so license admins find waiting
requests on the Requests page; business requests are still taken and
listed there, without mail). Set up SPF, DKIM and DMARC for the `MAIL_FROM` domain: the public
flow delivers keys only by mail.

## The kudurru.io form

`POST /api/v1/public/key-requests` with `{"name", "email", "use",
"noncommercial": true, "website": ""}` (the last is a honeypot) from an
origin in `PUBLIC_FORM_ORIGINS`. It answers 202 for every valid request,
400 with `fields`, 429 with `Retry-After` (exposed to the page) or 503. The
portal mails a confirmation link, and the person confirms on `/verify`.
A confirmed request from an address whose personal key is not due for
renewal yet gets that key again by mail (nothing is signed). Any other
confirmed request, for a new key or for the renewal of one in its last 30
days, in grace or expired, gets the key by mail at once, with an invite
link to the portal. The page never shows the key; it says "Your free
personal key is ready". A request that needs a review, and every request
while automatic approval is off, waits for a license admin (below): the
page says "Your request is waiting for approval", a mail says so too, and
the key goes out once an admin approves it. The Community License
eligibility certification is recorded with the license, or with the request
that waits and then with the license.

## Business requests

The form's business choice posts `{"name", "email", "company", "edition",
"nodes", "devices", "details", "website": ""}` to `POST
/api/v1/public/business-requests` from an origin in
`PUBLIC_FORM_ORIGINS`: `edition` is `core` (Commercial Core) or
`enterprise`, `nodes` a whole number from 1 to 10000, `devices` optional
(laptops and desktops to manage, 0 to 100000), `details` optional
(up to 1500 characters), `website` the honeypot. It answers 202 for every
valid request, 400 with `fields` or 429 with `Retry-After`; when the
portal cannot be reached or answers anything else, the form opens an email
to hello@kudurru.io instead. There is no confirmation link (nothing is
signed until a license admin issues a license): the request is stored at
once, the requester gets "We have your kudurru business license request"
(fixed text plus the edition and the counts: the address is unconfirmed,
so the mail never repeats the name, company or details), and each address of `ADMIN_NOTIFY_EMAIL` (or, when it
is unset, every enabled license admin and superadmin with a verified
email) gets "Business license request from <company>" with a link to the
Requests page. The `PUBLIC_LIMIT_*` limits apply, counted apart from
personal requests.

On the Requests page, the Business tab lists them, open first. A license
admin replies to the requester by email, then either:

- **Issue license**: the issue wizard opens with a new organization
  customer named after the company, the requester's email as its contact,
  the plan of the edition (Commercial Core as `business`, Enterprise as
  `enterprise`) and the nodes and devices asked for, all editable. Signing marks the
  request issued, with a link to the license.
- **Close**: with a note for the record (nothing is mailed).

A request is decided once. The audit trail records
`business_request.received` (without the unconfirmed address),
`business_request.issued` and `business_request.closed`.

## Order Forms

An Order Form is Schedule A of the
[commercial agreement](../COMMERCIAL_LICENSE_AGREEMENT.md): the plan, the
included modules, the Licensed Production Nodes, the Licensed Devices, scope, the subscription
term, the fees and the legal terms of one customer's commercial license.
The portal drafts it, the customer accepts it electronically, the licensor
countersigns it, and a license is issued from it. License admins work on
the Order Forms page (`/orders`); customers find their forms on My
licenses.

- **Draft.** "New Order Form" (on Order Forms or a customer's page) or
  "Draft Order Form" on a business request (Requests, Business: a new
  organization customer named after the company, the requester as the
  first authorized contact, the edition, the nodes and the devices asked for). The fees
  start from the website's price list (`shared/pricing.ts`: platform fee
  plus nodes × the per-node fee, 10% off the node fee from 25 nodes, a quote
  from 50) and may be changed to what was agreed. An empty licensor address
  takes the last form's. A draft is changed on its page; it may have gaps
  (the customer's address, governing law, …), and the page lists them.
- **Managed devices.** Their number is part of the plan and needs the
  Managed devices module (all modules, or named). They have no list price:
  the device fee starts empty, nothing suggests an amount, and the form is
  not sent before a license admin types the agreed one (a typed zero is an
  answer: included). The annual fee is still what the license admin typed; the page
  shows the sum of the parts beside it. A form with devices refers to the
  Kudurru Device Terms. While `DEVICE_TERMS_URL` in `shared/catalog.ts` is
  null, because those terms are not published, such a form can be drafted
  but not sent, and the page says so. Setting the URL there, once counsel
  has approved the text, is the one change that opens it. A license issued
  by hand, a trial for example, does not wait for it.
- **Send.** Freezes the text: the portal renders the document
  (`orderFormDocument`, Markdown) and stores the text with its SHA-256;
  every copy and download is made from that stored text, so the hash stays
  verifiable whatever later versions of the template render. Every
  authorized contact becomes a member of the customer and gets a mail with
  a link to the form, and, when they have no access yet, an invite link.
- **Accept or decline.** Signed in, an authorized contact (a member whose
  membership address is listed on the form) reads the form, types their
  full name and title, confirms they may bind the customer and accepts the
  SHA-256 they read; the portal keeps the time, client address and user
  agent with it. Or they decline with a note. Either way the approvers
  (`ADMIN_NOTIFY_EMAIL`, or the license admins and superadmins) get a mail.
  Other members see the form but cannot answer it.
- **Revise.** A sent or declined form goes back to a draft as the next
  version; the earlier text can no longer be accepted (the hash differs).
- **Countersign.** A license admin types their name and title and accepts
  the same SHA-256: the form is executed, final, and the authorized
  contacts get the signed copy (`OF-<year>-<number>.md`, both acceptances
  and the hash) by mail. Either party downloads it from the form's page.
- **Issue license.** On an executed form: the issue wizard with the form's
  customer, the edition's plan, the nodes, the devices, the features of the included
  modules (all of them, the named ones, or, for none, the admin's choice:
  a key cannot list no feature), the subscription end as the expiry and
  the form's number as the agreement reference. The server refuses a key
  the form does not cover (another customer or plan, more nodes than its
  production plus nonproduction nodes, more devices than agreed or no
  device number when the form has one, other features, an expiry after the
  subscription end). One license per form; the business request it was
  drafted from becomes issued.
- **Void.** Any form that is not executed, with an internal reason. The
  contacts of a sent form are told it was withdrawn (never why).

Every step is audited (`order_form.created`, `.updated`, `.sent`,
`.revised`, `.accepted`, `.declined`, `.countersigned`, `.voided`,
`.licensed`). Forms are never deleted. Without mail nothing is mailed:
customers find sent forms on My licenses, and admins see answers on the
Order Forms page.

## Users

The Users page lists everyone who signed in. A superadmin grants roles,
disables and enables a user, ends their sessions and deletes them. Delete
removes the user, their sessions and their customer memberships; licenses,
keys, requests and the block list keep the name they recorded, and the
audit trail records `user.deleted` with the issuer, subject and email.
Nobody deletes themselves or the last enabled superadmin. Someone who signs
in again after a delete gets a new user without roles; to keep a person
out, disable them instead (and remove them at the identity provider).

## Approving personal keys

Two settings of the portal decide whether somebody has to approve a personal
key. A superadmin changes them on the System page ("Approval", Change);
license admins see them there:

- **Approve automatically**, on by default;
- **New keys a day**, 50 by default (0 to 1,000,000).

They are stored in the database, not in the environment. A change counts from
the next request on, without a restart, and the audit trail records it as
`settings.updated` with the old and the new value.

With automatic approval on, a new key or a renewal from the kudurru.io form,
from the portal's "Request a free personal key", or from the portal's "Renew"
on a personal license (with a fresh community-use certification) is signed and
mailed at once. These requests still wait for a license admin:

- a request from a blocked address;
- a request from a person with a withdrawn license;
- a request from a person whose earlier request was rejected, or from another
  member of the same customer, until a personal key is signed for them: a
  license admin approves a later request, or issues or renews their key. Time
  does not end it;
- a new key beyond the "New keys a day" already approved automatically today
  (UTC; renewals do not count).

The portal's "Renew" refuses the first two instead and asks the person to
write to us. With automatic approval off every new key and every renewal
waits, and the portal's button reads "Request renewal".

A request that waits is on the Requests page, and the requester gets a mail
saying it waits for approval. A second request while one is open is the
same request (and mails nobody again), unless the second one gets an
automatic key (the next day, or after approval became automatic): that key
closes the open request as approved by `automatic approval`, and its links
decide nothing any more. Turning automatic approval on does not decide the
requests that are open already: approve or reject them, or the person asks
again.

Approving renews the person's active personal key (to 365 days after the
later of today and its current expiry) or issues a new one (personal, 3
nodes, 100 managed devices, all features available to Personal, 365 days)
and mails it to the requester; rejecting needs a note, which is mailed to
the requester. When the same address was rejected before, the Requests page
shows the date and the note of that rejection with the open request; when it
was another member of the customer, the page says that. The requester is not
told why a request waits.

- **Who is told.** Each address in `ADMIN_NOTIFY_EMAIL` (a comma list), or,
  when it is unset, every enabled license admin and superadmin with a
  verified email. With nobody to tell the request still waits, and the
  server logs `request waiting for review, nobody notified`. The System
  page shows the list under "Approval".
- **The mail.** One per recipient, subject `Approve a free personal key for
  <name>?` (or `Approve the renewal of <license id> for <name>?`): the name,
  email, use and source, the certification (statement, time, IP), why it
  waits, the terms approving signs and, for a renewal, the license it
  would renew with its current expiry. It carries the one-click link and a
  link to the Requests page.
- **The one-click link.** `${PUBLIC_URL}/approve?token=…`: a token per
  recipient that decides once, within 7 days (the constant
  `APPROVAL_LINK_TTL_DAYS` in `shared/catalog.ts`, not a setting). The page
  needs no sign-in. Opening it changes nothing (mail scanners open links):
  it shows the request and the terms, with "Approve and send the key" and
  "Reject". A request decided another way makes its links useless, and a
  link stops working when its address no longer approves (it left
  `ADMIN_NOTIFY_EMAIL` or, when that is unset, its admin was disabled or
  lost the role). The audit trail records the decision with
  `via: approval_link` and the address the link went to, as the one
  enabled admin whose verified sign-in email that is, or else as
  `approval link (<address>)`. `ISSUE_MAX_PER_ACTOR_PER_DAY` counts for
  that admin, or else for the address.
- **No link for doubtful requests.** A request from a blocked address, from a
  person with a withdrawn license or after a rejection gets the mail too,
  saying why, but without the one-click link: a license admin decides on the
  Requests page, signed in.
- **What automatic approval relies on.** The key goes only to an address the
  person confirmed (the mailed link, or the identity provider's verified
  email in the portal), and one address holds one personal key: asking
  again sends the same one. The form's limits per network and address, the
  honeypot and the daily cap hold the number of keys down. Two addresses
  are two people to the portal unless they are members of the same customer:
  a rejection does not hold for another address that the portal does not know
  to belong to the person.

## Configuration

Environment variables; every secret also as `<NAME>_FILE` (a file whose
trimmed content is the value). `server/config.ts` `CONFIG_VARS` is the
source of this table (`server/test/readme.test.ts` keeps them in step) and
the System page shows the non-secret part. The approval of personal keys is
not configured here: it is a setting on the System page ("Approving personal
keys" above).

| Variable | Default | Meaning |
|---|---|---|
| `PUBLIC_URL` | unset | External URL of the portal: the bare origin (scheme, host, port; no path). Cookie Secure, `__Host-` and HSTS follow its scheme |
| `HOST` | `0.0.0.0` | Listen address |
| `PORT` | `8790` | Listen port |
| `LICENSE_SERVER_DEV` | `false` | Dev mode: test signing keys allowed, a development banner in the UI |
| `DATABASE_URL` | unset | Postgres URL of the runtime role (secret) |
| `DATABASE_MIGRATE_URL` | unset | Postgres URL of the owner role for migrations (secret) |
| `DATABASE_TLS` | `verify-full` | `verify-full` or `disable` |
| `DATABASE_CA_FILE` | unset | CA bundle for verify-full (else Bun's bundled roots) |
| `DATABASE_POOL_MAX` | `10` | Connection pool size |
| `MIGRATE_ON_START` | `true` | Run pending migrations at startup |
| `OIDC_ISSUER` | unset | OIDC issuer URL, exactly as the IdP writes it; https (http only for a loopback issuer while `PUBLIC_URL` is http) |
| `OIDC_CLIENT_ID` | unset | OIDC client id |
| `OIDC_CLIENT_SECRET` | unset | OIDC client secret (secret) |
| `OIDC_SCOPES` | `openid profile email` | Space-separated scopes; add `groups` for IdPs that support it |
| `OIDC_DISPLAY_NAME` | `Sign in` | Sign-in button label |
| `OIDC_GROUPS_CLAIM` | `groups` | The only claim read for groups (string or array) |
| `OIDC_ID_TOKEN_ALG` | unset | Pin the ID token algorithm (asymmetric only) |
| `OIDC_ADMIN_CLAIM_RULES` | unset | `claim=value` comma list; all must match before admin group mappings are honored |
| `ROLE_SUPERADMIN_GROUPS` | empty | IdP groups mapped to superadmin (comma list) |
| `ROLE_LICENSE_ADMIN_GROUPS` | empty | IdP groups mapped to license_admin (comma list) |
| `ROLE_CUSTOMER_GROUPS` | empty | IdP groups mapped to customer (comma list) |
| `DEFAULT_ROLE` | `customer` | `customer` or `none`: the role of a sign-in that maps to nothing |
| `MEMBER_AUTO_LINK` | `false` | Also link member rows by IdP-verified email at sign-in |
| `AUTHENTIK_ENROLLMENT_FLOW` | unset | Slug of the public authentik enrollment flow behind "Create account" on the sign-in page of an invite; unset: no such button ("Accounts for invited people") |
| `AUTHENTIK_INVITATION_FLOW` | unset | Slug of the authentik flow that opens only with an invitation (`kudurru-invited`); needs `AUTHENTIK_API_TOKEN`. The public flow is then the fallback |
| `AUTHENTIK_API_TOKEN` | unset | authentik API token that creates the invitations for `AUTHENTIK_INVITATION_FLOW` (secret) |
| `LICENSE_SIGNING_KEY_FILE` | unset | File with the signing seed (licensegen format) |
| `LICENSE_SIGNING_KID` | unset | Key id of the signing key (`<kid>.pub` in the trusted keys directory) |
| `LICENSE_SIGNING_KEY` | unset | The signing seed itself, for platforms that pass secrets as environment variables only (secret) |
| `LICENSE_TRUSTED_KEYS_DIR` | `internal/license/keys` (image: `/app/trusted-keys`) | Directory of `<kid>.pub` files kudurru releases embed |
| `LICENSE_SIGNING_TRUSTED_SINCE` | unset | First kudurru release that trusts the signing kid, for example `v0.1.0` |
| `REQUIRE_SIGNING_KEY` | `false` | Refuse to start without a usable signing key |
| `SESSION_IDLE_TIMEOUT` | `30m` | Session idle timeout |
| `SESSION_LIFETIME` | `12h` | Absolute session lifetime |
| `TRUSTED_PROXIES` | empty | CIDRs whose `X-Forwarded-For` is believed (comma list; the rightmost untrusted entry is the client) |
| `CLIENT_IP_HEADER` | unset | A header the only proxy in front of the server sets to the client address (`X-Client-IP` behind the Cloudflare Worker) |
| `SMTP_URL` | unset | `smtp://user:pass@host:587` (STARTTLS) or `smtps://…:465` (secret) |
| `MAIL_FROM` | `kudurru license portal <licenses@kudurru.io>` | From header of every mail |
| `MAIL_REPLY_TO` | `hello@kudurru.io` | Reply-To header of every mail |
| `ADMIN_NOTIFY_EMAIL` | unset | Who gets the approval mail of each personal key request that waits, with its one-click link, and the mail of each business request (comma list). Unset: every enabled license admin and superadmin with a verified email |
| `PUBLIC_FORM_ORIGINS` | `https://kudurru.io` | Exact origins of the public form (comma list); `-` disables the public routes |
| `PUBLIC_LIMIT_PER_IP_PER_HOUR` | `5` | Public form requests per IPv4 address or IPv6 /64 per hour (personal and business requests counted apart) |
| `PUBLIC_LIMIT_PER_EMAIL_PER_DAY` | `3` | Public form requests per email per day (silent 202 beyond; personal and business requests counted apart) |
| `ISSUE_MAX_PER_ACTOR_PER_DAY` | `50` | Admin signatures per person per 24 h (429 `issuing_quota`); approvals through a link that names no single admin count for its address |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |

The server refuses to start on a configuration it must not run with, with
one sentence naming the variable; it never repeats a secret.

## Deploying

The image is `ghcr.io/robertherbaugh/kudurru-license-server`, published by
`.github/workflows/license-server.yml` on `license-server-v*` tags
(linux/amd64 and linux/arm64, cosign-signed). It runs Bun 1.4.5 as uid 65532 on
`gcr.io/distroless/base-nossl-debian13:nonroot`, listens on 8790, answers `GET /healthz` and
`GET /readyz`, and drains on SIGTERM. Put it behind a TLS-terminating proxy
with `PUBLIC_URL=https://…` and `TRUSTED_PROXIES` (or `CLIENT_IP_HEADER`).
One instance is the supported topology; several work, but the sign-in rate
limit counts per instance.

- **Cloudflare Containers**: [cloudflare/README.md](cloudflare/README.md).
- **Anywhere else**: the image with the variables above, secrets as files;
  `compose.yaml` shows the hardening (`read_only`, `cap_drop: [ALL]`,
  `no-new-privileges`, no core dumps).

### Backups and upgrades

Postgres holds who holds which license, the agreement references, the
community-use attestations and the audit trail; keys keep working on the
nodes without it, but the record does not. Take a nightly `pg_dump` (or
the provider's point-in-time recovery) to storage off the host, and test a
restore. The signing key is backed up separately (Infisical) and is never
in the database. An upgrade is: migrate, deploy, check `/readyz`.

## Security notes

- Sign-in is a server-side authorization code flow with PKCE, state and
  nonce bound to a `__Host-` cookie; the ID token signature is verified.
  Sessions live in Postgres (idle 30 minutes, at most 12 hours) and end on
  sign-out, role changes and disabling.
- Every unsafe request needs a same-origin `Sec-Fetch-Site` (or `Origin`)
  and the session's `X-Kudurru-CSRF` token. Only the public form's routes
  are cross-origin, without cookies. The anonymous POSTs of `/verify` and
  `/approve` read no session; the token in the body is the credential.
- A one-click approve link lets whoever holds it decide that one request,
  so point `ADMIN_NOTIFY_EMAIL` only at mailboxes that license admins alone
  read. Each token is 32 random bytes; only its SHA-256 is stored. It
  decides once within 7 days, and opening it changes nothing. Until the
  link is deleted (30 days after it expires) it still shows the request's
  name, email and use to whoever holds it. Its routes are rate limited per
  client address. It never shows the key (the key goes to the requester by
  mail). A blocked address, a withdrawn history or an earlier rejection never
  gets a link.
- An approval through a link sent to an address that is not one license
  admin's verified sign-in email is recorded as `approval link (<address>)`
  and has a quota of `ISSUE_MAX_PER_ACTOR_PER_DAY` of its own for each
  address.
- Every mutation is audited in the same transaction; key tokens never reach
  the audit trail or the logs. One log line per signature lets an outside
  log store keep an issuing record the database cannot rewrite.
- Issuing has a per-person daily quota (people only, see above); the public
  form has per-network and per-address limits, a honeypot and email
  confirmation. Personal keys are signed without an admin by default, at
  most 50 new ones a day, never for a blocked address, a person with a
  withdrawn license or one whose earlier request was rejected, and never
  before the address is confirmed. Only a superadmin changes the number or
  makes each key wait for an admin, and the change is audited.
