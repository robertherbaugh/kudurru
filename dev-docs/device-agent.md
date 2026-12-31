# Managed devices: the kudurru agent

**Status:** built, December 26, 2026, and not released yet. The server and the
agent for Linux are proven by tests that run both real programs together. The
agent for Windows and the preview for macOS are proven by system tests on virtual
machines with Windows Server 2025 and macOS 15; **no laptop and no Windows 10 or
11 has run them yet** (16.4). The macOS system extension is deferred (14.2). This text follows the code; where the two
differ, the code is right and this text has a mistake. The wire protocol in
section 5 is the contract between the server and the agent, and a change of it
needs a new format number (5.4). The decisions are rows D431 to D448 and D452
of the [design record](design-record.md#16-decision-log);
[how it works](architecture/devices.md) has the diagrams.

In this document "the server" is a kudurru node or cluster that the owner
runs, "the agent" is the program on a laptop or desktop, and "a device" is one
such machine with a credential that the server issued to it. "NEW" marks a
package, file or key that did not exist before this work.

## Owner decisions, December 25, 2026

These are fixed. The rest of the document follows from them.

1. **For every kudurru user.** A home user must be able to deploy it with
   almost no effort. A company must get silent installation through device
   management (MDM), reusable enrollment tokens, approval, enrollment through
   single sign-on, tamper resistance and a strict mode.
2. **When the server cannot be reached, the group decides.** The default lets
   the laptop use the local network's DNS without filtering and shows a
   visible warning. A group can refuse to resolve instead (fail-closed).
3. **License.** A personal key includes 100 devices. A key of any other plan
   (business, enterprise, trial) must carry a device number; without one it
   gives no devices. Devices are charged per device. No price has been set.
   Staff enter the fee when they write an offer; no file, page or default in
   the repository names an amount.
4. **Code signing.** United States, legal entity "Kudurru Security, LLC".

## 1. Outcome and scope

A laptop with the agent sends its DNS to the owner's own kudurru server on
every network, encrypted, and gets the policy of its own client group there.
At home, in a hotel and on a phone hotspot the same names are blocked, the
same query log shows the device by name, and no third party is involved: the
agent talks to the owner's servers, to the current network's DNS and to one
connectivity-check address of the operating system vendor (11.6). It never
talks to Kudurru Security, LLC.

| ID | Function | Required behavior |
|---|---|---|
| DA1 | One-link enrollment | "Add a device" produces one link that holds the server's addresses, a one-time token and the server's key pin. A self-signed home server works without a public certificate authority. |
| DA2 | Same policy on every network | A verified device credential selects the device's group before any address, MAC, network or client-ID match. |
| DA3 | Home and away | LAN and public endpoints are tried in order; the user chooses no protocol, port or certificate option. |
| DA4 | Defined failure | Open and closed fail mode, sign-in pages (captive portals), pause, trusted networks. The current state is always visible. |
| DA5 | Fleet enrollment | Reusable tokens with limits and expiry, approval, browser sign-in with any dashboard login (OIDC included), silent MSI and package installation. |
| DA6 | Fleet operation | List, status, move, disable, revoke, batch actions, removal codes, audit, metrics, strict mode. |
| DA7 | Devices-only listener | A listener that may face the Internet and answers nobody without a device credential. |
| DA8 | License | New enrollment depends on the key. An enrolled device never does. |
| DA9 | Native profiles | An Apple or Windows DoH profile for a machine that cannot run the agent, weaker and labeled so. |
| DA10 | No remote code | The server can send settings from closed lists only. It cannot send a program, a script, a URL to download or a command. |

Supported in the first release: Linux (amd64, arm64) as a full product;
Windows 10 22H2, Windows 11 and, on request, Windows Server 2022 or later
(x64, arm64) as a full product that is an unsigned preview until the signing
certificate exists; macOS 15 or later as a preview that changes the system DNS
setting and runs a loopback resolver. The macOS product with a system
extension follows (14.2).

## 2. User journeys

### 2.1 A home user

Before the first device the server needs a license key; the free personal key
is enough. The administrator pastes it into the field on the **License** page and
clicks **Save key**; it works at once, without a file or a restart (8.1). Without
a key the Devices page says so and links there. A server that takes its key from
an environment variable or a file keeps doing that
([license guide](../docs/guide/dashboard/license.md)). Then:

| Step | Where | What the user does | What happens |
|---|---|---|---|
| 1 | Dashboard, **Devices** | Clicks **Add a device**. The dialog already holds the server's address in the home network, which the user can change (8.2). Clicks **Create link**. | If devices are off, the same click turns them on, saves the LAN endpoint and fixes the server's instance (8.3). The listener starts without a restart. A token for one use and one hour is created in the default group. |
| 2 | Laptop | Installs the agent: double-click the installer on Windows, `apt install ./…` or `dnf install ./…` on Linux, one command on macOS. The dialog links to the vendor's download page. | The service starts and changes nothing. |
| 3 | Laptop | Windows and macOS: opens **Kudurru Agent**, **Connect to a server…**; the link is read from the clipboard. Linux: pastes one command. The agent shows the server's address and asks once. | The agent enrolls, proves the connection and only then takes over DNS. |

The dialog then shows the device with its protection state. No step asks about
a protocol, a port, a certificate or a group. An advanced section holds the
group, the owner, the number of uses, the expiry and approval.

The link has to get from the browser to the laptop. The shortest way is to open
the dashboard on that laptop. **Copy link** must also work when the dashboard is
served over plain HTTP, where browsers have no clipboard interface: the dialog
then selects the text and says "Press Ctrl+C" (or Command+C). While the
installers are unsigned the dialog says that Windows and macOS will warn about
an unknown publisher, and names the checksum file.

Away from home the laptop needs a way in. The dialog has one optional field,
"Name or address of this server from outside". Skipping it is a valid result
and shows one sentence: "Away from home this laptop will use the local
network's DNS without filtering." Filling it in requires one TCP port forward
on the home router, from 443 (preferred, because some networks allow only that
port) or 8443 to port 8443 of the server. **Check** dials the address from the
server (8.2). Many routers cannot reach their own outside address from inside,
so a failed check of a public address is reported as "could not be tested from
here", never as broken. The honest proof comes from the laptop: on every
network change the agent reports which endpoints it reached, and the dialog
and the device page show "Reached from outside" with the time.

Most home connections change their public address from time to time. The field
therefore asks for a name. When it holds a bare address the dialog says: "This
address can change. A dynamic DNS name, which many routers offer, keeps
working." After a change nothing has to be done again on the laptop: it looks
the name up on each network (11.5), and the key pin depends on neither name nor
address. The old address may belong to a stranger by then. The pin fails there
and nothing is sent to it.

Two things the page must say plainly. Docker users who upgrade have to publish
port 8443 once; when the setup check finds the listener running but the
address in the browser unreachable, the dialog shows the line to add to the
Compose file. The server needs a fixed LAN address, which a DNS server for the
network already has. An owner who changes it adds the new address as an
endpoint first and removes the old one after the laptops have been at home
once. A laptop that missed this, and has no outside endpoint, needs
**Reconnect** on its device page: a link for the same device, which keeps its
name and group.

Safe behavior without any outside access: the LAN endpoint works at home. Away,
nothing answers, the group's fail mode applies, the agent says so once per
network, and it checks again only on a network change and every 5 minutes. On a
foreign network another machine may own the same private address. The key pin
fails there and nothing is sent to it.

### 2.2 A company fleet

1. The license key carries a device number. An administrator adds a public
   endpoint, either the devices listener or a DoH endpoint behind the existing
   edge with a separate host for the agent API (7.3).
2. The administrator sets the group's agent settings (4.3): fail mode, strict
   mode, removal code, internal domains, trusted networks, notice text.
3. The administrator creates a token: reusable up to a number, with an expiry
   and a group, with or without approval. One token per group is recommended.
4. MDM installs the package silently: `msiexec /i … /qn ENROLL_LINK="…"` on
   Windows, `/etc/kudurru-agent/managed.json` and the package on Linux (15.4).
   A machine without Internet access at that moment enrolls later by itself.
5. With approval, new devices wait on the Devices page and can be approved in
   one batch. Browser enrollment uses a link without a secret for the whole
   fleet: each person signs in to the dashboard and confirms a code, and the
   device is bound to that person. It needs an agent API and a dashboard that
   the laptop can reach at that moment.
6. Reimaged machine: with a reusable token the old record stays until somebody
   removes it, unless the token was created with "replace the same machine".
7. Employee leaves or laptop is lost: **Disable** or **Revoke** takes effect
   with the next query after the change reached the node, also on open
   connections: at once on the primary, after its next pull (5 seconds) on a
   follower. A reusable token that is still valid would let the same machine
   enroll again as a new device, so **Revoke** names the token that enrolled it
   and offers to delete it too.

### 2.3 What the person at the laptop sees

An icon and one sentence (11.3). "Protected by dns1." is green. Yellow means
the network's DNS is in use without filtering. Red means names are refused.
The menu offers a pause within the group's limit, the sign-in page of the
current Wi-Fi and a connection check. On Windows and macOS there is also a
window with the same functions, the server's address and its notice. Window and
menu state the server's real query log mode.

### 2.4 Leaving

`kudurru-agent uninstall`, or removing the package, restores the DNS settings
that were found at installation and tells the server, which removes the
device. In a protected group it needs the removal code. If the server is
unreachable the local removal still completes; the administrator sees a silent
device and removes it.

## 3. Threat model

### 3.1 Who may attack and what stops them

| Attacker | Can do | Defense | What remains |
|---|---|---|---|
| Someone on the same Wi-Fi, or who runs it | Watch, change and drop traffic, forge DNS and DHCP, fake a sign-in page, relay a TLS handshake | TLS with a pinned key or a public certificate; no credential is sent before trust is proven; forged addresses fail the trust check; a DHCP server cannot claim the company's suffix while a VPN link serves it (11.4); `wpad` is never asked in an unknown network | He can block the server. An open group then resolves without filtering, visibly and reported. A closed group stops, except for a bounded sign-in window. Without a VPN, `internalDomains` go to his DNS. He can imitate a trusted network whose `url` answers from the Internet (11.6) |
| Internet scanner at the open port | Connect, send requests | Devices-only listener: 403 or 404 without a body, no DNS parsing, no version; idle strangers closed after 30 seconds, and at once when a laptop needs the place; bounded connections and failure logging | He learns that a TLS server is there. Somebody who opens thousands of connections per second, again and again, can still delay new ones; laptops that are connected stay. Ending that is the task of a firewall |
| Stranger who can reach the agent API while browser enrollment is on | Start enrollments without a secret; send somebody a code and ask him to confirm it | At most 10 starts per minute and source and 5 open ones per source, 100 in total, 10 minutes each; `application/json` required, so a web page cannot start one; the confirmation page shows host name, platform and address, the address of the page never contains the code, approval is on by default | From many addresses he can keep the 100 places full. Then enrollment with a token still works |
| Someone with a stolen or copied link | Enroll one machine per remaining use until the token expires | One use and one hour by default, approval, audit, "replace the same machine" only for single-use tokens | A reusable token in an MDM profile is readable by whoever reads that profile |
| Thief of the laptop, or of its credential | Use the credential until revoked | Disk encryption is the user's; the credential opens DNS and the agent API only; it cannot rotate itself: the server accepts a new secret only when it asked for one (5.9.5) | Bearer secret: a copied file is the device until it is revoked. He can remove the device record in a group without `protected` |
| Standard user of the laptop | Use the status icon and the CLI; run installer repairs; prepare folders, ports and environment variables for a program with more rights | Separate status and admin endpoints with operating-system access control; the rules of 11.10; DNS settings are repaired within seconds | A pause up to the group's limit, again and again, each one reported; 0 forbids it. While the agent restarts he can hold its port on Windows (12) |
| Administrator of the laptop | Everything | Removal code, strict mode and reports raise the effort and leave a trace | He can always remove the agent. This is stated in the documentation |
| Malicious web page | Open localhost ports and custom URL schemes | No localhost TCP for control, no URL scheme handler | None known |
| Another enrolled device | Send its own credential | Rate limit per device; one device cannot name another; `machine` is a claim and never decides group or owner | Shares the server's capacity |
| Whoever controls the server | Answer anything, see every name, point the agent to other endpoints | Closed settings only, strict parsing, no code path that runs or downloads anything from the server; its text is shown as plain text and its sign-in address opens only by the user's click in the user's own session (11.10); the agent keeps its last working endpoint list until a new one has worked | Full control over the laptop's DNS. This is the purpose of the product. He can also make laptops try TLS connections to at most 8 endpoints and 20 trusted-network addresses and learn whether the endpoints answered |
| Operator of a proxy that ends TLS, or of the dnsdist edge | Read the Authorization header or the path | `webpki` trust is chosen by the administrator; the profile dialog warns that a path secret appears in access logs | He is trusted like the server |
| Someone with an old backup, or the encryption key | Restore revoked devices; with the key, imitate the server to every laptop | Backups and the key are secrets of the owner; after a leak of the key, a rotation without overlap and new links (7.2) | Restoring an older backup brings back credentials that were revoked since. The restore text says so |

Invariants that tests hold:

1. The raw credential and the raw token appear in no log, trace, metric, audit
   event, API reply after creation, database, process list or installer log.
   The server stores SHA-256 digests only. One exception for the token: an
   unattended MSI installation takes it as a property, so it is in the command
   lines of the installer while that runs. The other ways read it from standard
   input, a file, the clipboard or managed policy.
2. A credential that is presented and does not verify is refused. It is never
   treated as an anonymous client, so a revoked laptop does not become an
   ordinary LAN client.
3. An unknown credential ID and a wrong secret give the same answer.
4. Nothing that a standard user, the network or the server supplies becomes a
   path, a program, a library, a command line or a script that the agent
   service or its installer uses (11.10).
5. No failure on the server side can remove protection from the policy of
   other clients, and no number of devices can make the node refuse
   configuration writes.

### 3.2 What a DNS agent cannot enforce

The documentation states these limits in plain words.

- A browser or an app with its own encrypted DNS goes past the agent. Block
  lists for known resolvers and browser policy through MDM reduce this; the
  agent does not inspect traffic.
- A connection to an address that needs no name is not filtered.
- A VPN client may put its own DNS first. The agent reports it and does not
  fight it.
- A network can always force the unfiltered mode of an open group by blocking
  the server.
- A local administrator can stop, change or remove the agent.
- Containers and virtual machines on Linux, and any guest that brings its own
  resolver, keep the network's DNS.
- The agent proves which credential is used, not which person is typing.
- It is DNS filtering. It is not a VPN, a firewall or malware protection, and
  the laptop's address and traffic stay visible to the current network.

## 4. Object model

### 4.1 Private kinds

NEW package `api/devicekinds/v1alpha1`, built like
`api/tsigkinds/v1alpha1`: cluster-scoped, hand-written DeepCopy, `Validate()`,
registered in `api/runtimekinds`. Private means: no CRD, not in safe exports,
included in full replication images and in a copy of the data volume, not in
`kudurru backup`, not reachable through `kudurru apply` or kubectl.

`Device`, one record per device. `metadata.name` is the device ID, which is the
ID of its first credential.

| Field | Type | Rule |
|---|---|---|
| `name` | string | Unique slug `[a-z0-9-]{1,40}`, starts and ends with a letter or digit. Shown in logs |
| `displayName` | string | At most 128 characters, no control characters |
| `owner` | string | Principal ID or free text, at most 256 characters |
| `group` | string | `namespace/name` of exactly one ClientGroup |
| `state` | enum | `active`, `pending`, `disabled` |
| `kind` | enum | `agent`, `profile` |
| `platform` | enum | `macos`, `windows`, `linux`, `other` |
| `machineHash` | string | 64 lower-case hex digits or empty (5.9.2) |
| `credentials` | list, 1 to 4 | `id`, `form` (`header`, `path`), `sha256`, `createdAt`, `expiresAt` (only during rotation) |
| `activation` | object or absent | Browser enrollment only: `codeSHA256`, `expiresAt` |
| `enrolledAt`, `enrolledVia` | time, string | `token:<id>`, `browser`, `profile` or `file` |
| `approvedBy`, `approvedAt` | string, time | Set by approval |

`DeviceToken`, an enrollment token. `metadata.name` is the token ID.

| Field | Type | Rule |
|---|---|---|
| `sha256` | string | Digest of the complete token |
| `description`, `group`, `owner`, `createdBy` | string | Group and owner are copied to each device it enrolls |
| `maxUses`, `uses` | int | 0 as `maxUses` means no limit; the default is 1 |
| `lastDevice` | string | Device ID of the last use, so that a repeated request is not counted twice |
| `expiresAt` | time | Absent only when the creator asked for no expiry |
| `requireApproval`, `replaceSameMachine` | bool | `replaceSameMachine` defaults to true when `maxUses` is 1, else false |
| `device` | string | Set: single use, enrolls exactly this existing device again |

Limits: 20,000 devices in any state, of these at most 1,000 pending and of
these at most 100 browser enrollments; 1,000 tokens; 4 credentials per device.
An expired browser enrollment counts for no limit, also before the janitor has
deleted it. `(*Device).Counts()` is true for `active` and `disabled`, of either
kind; pending devices do not count. Revoking deletes the object; there are no
tombstones.

One private record per device, with the digest inside it, because group, state
and digest then change in one commit; because names, owners and platforms are
personal data; and because a public kind could be created with kubectl past the
license count. The cost is accepted: no `kubectl get devices`.

`AuditDocument()` of both kinds is an allowlist without `sha256`, `codeSHA256`
and `machineHash`.

### 4.2 Where it is stored

| Shape | Storage | Writes |
|---|---|---|
| SQLite, standalone or primary | Rows in `state.db`, decoded with the serving image | One writer transaction for token use, license count and device |
| SQLite follower | The replicated image; verification is fully local | Enrollment, rotation and leaving are forwarded to the primary (8.5). Administration happens on the primary |
| Static files | `Device` documents with digests in `objects.d`, made by `kudurru devices provision` | None. The API answers 503 `read_only`; config and status work |
| Kubernetes | Secrets of type `kudurru.io/internal-object`, named `kudurru-device.<id>` and `kudurru-devicetoken.<id>` | Direct writes with resourceVersion checks: first the token (`uses`, `lastDevice`), then the device. After a crash in between, the agent's repeated request is recognized by `lastDevice` and not charged again (5.9.2). It never grants an extra use |

The store schema goes from 9 to 10 with an empty migration step, so that a
mixed pair of SQLite members and a downgrade fail on the clear schema error.
Members of different versions refuse each other's images and keep serving their
last one, as [joining a cluster](../docs/deploy/sqlite-join.md) already
describes. On Kubernetes, turn `devices.enabled` on after the rollout. The
upgrade note for both: upgrade every node before enrolling the first device.

On Kubernetes the registry comes from the store's existing watch of its internal
Secrets. A full list every 10 seconds, as the smaller kinds have today, would
read up to 20,000 Secrets each time; the backstop here is one full list every 10
minutes.

On Kubernetes each node also keeps the last good device set as a blob in
`local.db`, under the conditions of the existing zone snapshot, so that a power
cut that takes the API server down does not lock out every laptop. The blob
holds digests, never secrets. A revocation made while a node has no contact to
the API server, or to the primary on SQLite, reaches that node when the contact
is back. On Kubernetes the maximum age of the snapshot bounds that time; a
SQLite follower serves its last image for as long as the primary is away.

An hourly leader-only task `devices-janitor` deletes tokens that expired more
than 7 days ago, browser enrollments past their expiry, and credentials past
`expiresAt`, in one command and only when there is something to delete.

### 4.3 Agent settings: `ClientGroup.spec.devices`

Public, optional, declarative. An absent object or field means the default.

| Field | Type | Default | Meaning |
|---|---|---|---|
| `failMode` | `open`, `closed` | `open` | Server unreachable: the network's DNS with a visible warning, or SERVFAIL |
| `portalBypass` | duration 0 to 30m | 5m | With `closed`: how long a Wi-Fi sign-in page may use the network's DNS. 0 forbids it. Ignored with `open` |
| `maxPause` | duration 0 to 24h | 1h | Longest pause a local user may ask for. 0 forbids it |
| `strict` | bool | false | The agent blocks other plain DNS and DNS over TLS leaving the machine |
| `protected` | bool | false | Stop, pause, leave and uninstall need the removal code |
| `internalDomains` | at most 100 DNS suffixes | none | Names sent to the current network's or VPN's DNS |
| `trustedNetworks` | at most 20 of `name`, `url` (https), `spki` | none | Where `url` presents this key, the network's own DNS is used. Never matched by Wi-Fi name or address, which anyone can copy. `url` must not answer from the Internet (11.6) |
| `updateChannel` | `stable`, `beta`, `manual` | `stable` | Stored for a later version; no effect yet (17) |
| `notice` | at most 500 characters | none | Text the agent shows with "What your server records" |
| `privateZones` | `follow`, `allow` | `follow` | Whether a verified device passes the `allowOnlyPrivate` rule of a zone (6.4) |

A home laptop gets the group `default/default` unless the administrator sets
`devices.defaultGroup`: the same policy as the home network, fail-open.

## 5. Wire protocol

This section is the contract. The Go types, constants and codecs for it live in
two leaf packages that import only the standard library and are used by both
sides: NEW `internal/devicecred` (5.2) and NEW `internal/deviceproto`
(everything else). "Must" is a requirement on the named side. All examples
belong together: they use the instance, keys and secrets of 5.2 and 5.3 and
double as test vectors. Long strings are not wrapped.

### 5.1 Conventions

- Two services share one origin: DNS over HTTPS at the endpoint's `dns` URL
  (5.6) and the agent API at its `api` URL, which ends in `/kudurru-agent/v1`
  (5.9). Without an `api` URL the agent API is on the same scheme, host and
  port as `dns`.
- HTTPS only, TLS 1.2 or later, HTTP/2 preferred, HTTP/1.1 accepted. The agent
  follows no redirect and uses no proxy.
- Agent API bodies are JSON in UTF-8 with `Content-Type: application/json`.
  A request is at most 16 KiB, `POST /status` at most 8 KiB, a reply at most
  128 KiB. Every reply has `Cache-Control: no-store`.
- Times are RFC 3339 in UTC with whole seconds and `Z`:
  `2026-12-25T08:00:00Z`. Digests are lower-case hexadecimal. "base64url" is
  RFC 4648 section 5 without padding.
- Every field shown is always present unless its table says "optional". Empty
  lists are `[]`. `null` appears only where a table allows it.
- **Strict parsing.** Both sides refuse a body with an unknown field, a wrong
  type or data after the end. The server answers 400 `invalid`; the agent
  drops the reply. Two exceptions: the agent ignores unknown fields in the
  reply of `GET /hello` and in error bodies.
- `Retry-After` is a whole number of seconds.

### 5.2 Credentials and tokens

| Kind | Form | Length | Random part |
|---|---|---|---|
| Agent credential (`header`) | `kdd_` + ID + `_` + base64url of 32 bytes | 60 | 256 bits |
| Profile credential (`path`) | `kdd-` + ID + `-` + lower-case base32 of 20 bytes | 49 | 160 bits |
| Enrollment token | `kde_` + ID + `_` + base64url of 32 bytes | 60 | 256 bits |

An ID is 12 characters of `a-z2-7` from the system's random source. The parts
are read by position, never by splitting, because base64url contains `_` and
`-`. The stored digest of all three is SHA-256 of the complete string as it
goes over the wire. A slow password hash is wrong here: the secrets are random
and the check runs once per query.

The agent creates its credential itself, with `crypto/rand`, and stores it
before it sends anything. The server sees only its digest at enrollment and
rotation, so a lost reply can be repeated and no reply, forwarded command or
log ever holds the secret. The device ID is the ID of the first credential and
stays the same when the credential is rotated.

Credentials travel in one header:

```http
Authorization: Bearer kdd_k7q2mfa5xw3c_ICEiIyQlJicoKSorLC0uLzAxMjM0NTY3ODk6Ozw9Pj8
```

The scheme is matched without case. A value of another scheme, or a bearer
token that does not start with `kdd_` or `kde_`, counts as not presented (a
proxy's own login may be there). A `kdd_` value of the wrong shape, two
Authorization headers, and an enrollment token on the DNS side count as
malformed.

Test vectors:

| Value | SHA-256 |
|---|---|
| `kdd_k7q2mfa5xw3c_ICEiIyQlJicoKSorLC0uLzAxMjM0NTY3ODk6Ozw9Pj8` | `9936b74d5c2b6f749ffd53a45b20672238398f3262a83fca350b7189ac17f8ad` |
| `kdd_r5dy7gsu4mqe_YGFiY2RlZmdoaWprbG1ub3BxcnN0dXZ3eHl6e3x9fn8` | `2cbb2592a34297b2ae78426363aea82a93eb772404b317f3ac846272874281eb` |
| `kde_t4m6zqp2hd7n_QEFCQ0RFRkdISUpLTE1OT1BRUlNUVVZXWFlaW1xdXl8` | `b0a468669bc1d7d9529c5e951cccc50cfecf405696cf976cdcfc842fc8e0a6df` |
| `kdd-p3xw6rbn2kfa-qcayfa4eqwdipcejrkfyzdmor6ijdeut` | `b512566a83509f759e6a4989d37b15d13ab9d350e8da83ed45c7f612c4bd12e3` |

### 5.3 The enrollment link

A link is `kudurru-agent://enroll#` followed by a bundle. A bundle is `kdl1_`
followed by base64url of a compact JSON object. The agent accepts the link or
the bare bundle, trims white space around it, and refuses more than 8 KiB. The
number in the prefix is the bundle format; the agent refuses another one with
"this link needs a newer agent". The part after `#` is never sent to a server
if somebody opens the link in a browser. No program registers the
`kudurru-agent` scheme: a web page could otherwise offer a stranger's DNS
server with one click.

| Key | Type | Meaning |
|---|---|---|
| `i` | string, 8 to 64 of `[A-Za-z0-9-]` | Instance of the server (5.9.1) |
| `t` | string, optional | Enrollment token |
| `c` | string, optional | A ready credential, only for static nodes. The agent skips enrollment |
| `p` | list, optional | Key pins, `sha256/` + standard base64 of 32 bytes |
| `e` | list, 1 to 8 | Endpoints in the order to try |
| `x` | integer, optional | Unix time after which `t` is refused. The agent shows it and does not enforce it |

`t` and `c` exclude each other. A bundle with neither starts browser
enrollment (5.9.2) and holds no secret. Each entry of `e`:

| Key | Type | Meaning |
|---|---|---|
| `n` | label `[a-z0-9-]{1,32}` | Endpoint ID, unique in the list |
| `d` | https URL | DoH URL |
| `a` | https URL, optional | Agent API URL; absent: same origin as `d` |
| `b` | list of IP addresses, optional | Fixed addresses for the host name |
| `u` | `pin`, `webpki` | Trust rule (5.5) |
| `s` | `lan`, `public` | Used for texts and the routing of private names (11.4), never for trust |

`p` must have an entry when an endpoint uses `pin`. The rule in `u` applies to
both URLs of the entry. The server resolves its own setting `auto` (7.3) before
it writes a bundle or a config; `auto` never appears on the wire.

Example, JSON and the resulting link:

```json
{"i":"6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914","t":"kde_t4m6zqp2hd7n_QEFCQ0RFRkdISUpLTE1OT1BRUlNUVVZXWFlaW1xdXl8","p":["sha256/ZX9bW/aC4RkfWwf9CpQ6Jbh12SyHGhUxOGJRJLIyvdI="],"e":[{"n":"home","d":"https://192.168.1.10:8443/dns-query","u":"pin","s":"lan"},{"n":"away","d":"https://dns.home.example:8443/dns-query","u":"pin","s":"public"}],"x":1798189200}
```

```text
kudurru-agent://enroll#kdl1_eyJpIjoiNmYxZDJjM2EtOGI0ZS00ZjdhLTljMjEtNWRlMGE3YjNjOTE0IiwidCI6ImtkZV90NG02enFwMmhkN25fUUVGQ1EwUkZSa2RJU1VwTFRFMU9UMUJSVWxOVVZWWlhXRmxhVzF4ZFhsOCIsInAiOlsic2hhMjU2L1pYOWJXL2FDNFJrZld3ZjlDcFE2SmJoMTJTeUhHaFV4T0dKUkpMSXl2ZEk9Il0sImUiOlt7Im4iOiJob21lIiwiZCI6Imh0dHBzOi8vMTkyLjE2OC4xLjEwOjg0NDMvZG5zLXF1ZXJ5IiwidSI6InBpbiIsInMiOiJsYW4ifSx7Im4iOiJhd2F5IiwiZCI6Imh0dHBzOi8vZG5zLmhvbWUuZXhhbXBsZTo4NDQzL2Rucy1xdWVyeSIsInUiOiJwaW4iLCJzIjoicHVibGljIn1dLCJ4IjoxNzk4MTg5MjAwfQ
```

### 5.4 Version negotiation

Two numbers exist. The path `/kudurru-agent/v1` names the major version: how
requests are authenticated and framed. A new path is needed only when those
change. The **format** is a whole number that fixes the exact fields of every
JSON body, in both directions. This document defines format 1.

1. `GET /hello` needs no format. Its reply holds `protocolMin` and `protocol`,
   the lowest and highest format the server accepts. Every config repeats
   `protocol`.
2. The agent supports formats `aMin` to `aMax` and uses
   `N = min(aMax, protocol)`. If `N` is below `protocolMin` it is too old and
   says "update the agent"; if `N` is below `aMin` the server is too old and it
   says "update the server". Both are reported as reason `config_unsupported`
   where the connection still allows it. The last good config stays in use.
3. The agent sends `Kudurru-Agent-Format: N` with `POST /enroll`,
   `GET /config`, `POST /status` and `POST /rotate`. `N` is the format of the
   request body and of the reply. A missing, malformed or unsupported number is
   400 `format_unsupported`.
4. After 400 `format_unsupported` the agent calls `GET /hello` on the same
   endpoint, computes `N` again and repeats the request once. This covers a
   cluster in the middle of an upgrade and a downgrade.
5. The server never adds, removes or changes a field inside a format. Any
   change is a new format. A release supports its newest format and the one
   before it. Agent and server therefore work together one minor version apart
   in either direction.
6. New values in a closed list (5.11) are a new format too. New `key` values
   of error bodies are not: the agent treats an unknown key by its HTTP status.
7. An agent that changes its format drops its stored `ETag`.

The DNS side has no version. Unknown EDE texts are ignored.

### 5.5 Trust

The agent must prove the server before it sends a credential or a token. There
are two rules, chosen per endpoint. An endpoint never falls back from one to
the other, and pins do not apply to `webpki` endpoints.

`webpki`: the operating system's roots, host name and dates, as in a browser.

`pin`: with the pin list of the bundle, later of the current config,

1. accept when the key of the server's own certificate is pinned; else
2. take a certificate from the presented chain whose key is pinned as the only
   root, the others as intermediates, and verify the server certificate for
   server authentication against it; else
3. refuse with `pin_mismatch`.

A pin is SHA-256 of the certificate's SubjectPublicKeyInfo. The rule checks
neither the host name nor the validity dates. The key is the identity; a small
server without a clock battery, or a laptop whose clock is wrong, must not lock
out its owner. SNI is the host of the URL. The check also runs for resumed
sessions. A new config replaces the whole pin list, and there is no "accept
anyway" button. No request, a probe included, is sent as TLS early data, and the
devices listener does not accept early data (7.1).

### 5.6 DNS queries

One query is one RFC 8484 request:

```http
POST /dns-query HTTP/2
Host: 192.168.1.10:8443
Authorization: Bearer kdd_k7q2mfa5xw3c_ICEiIyQlJicoKSorLC0uLzAxMjM0NTY3ODk6Ozw9Pj8
Content-Type: application/dns-message
Accept: application/dns-message

(40 bytes, hex) 000001000001000000000001076578616d706c6503636f6d000001000100002904d0000000000000
```

```http
HTTP/2 200
Content-Type: application/dns-message
Kudurru-Config: 5f0c91d2a7b34e68

(DNS message)
```

Agent: uses POST so that names stay out of proxy logs, sends DNS ID 0, always
sends EDNS (it needs the Extended DNS Errors of 5.8), and removes client
cookies and client subnet options. Server: also accepts GET.

`Kudurru-Config` is the tag of the device's current config (5.9.3). It is set
only for a verified device. If it differs from the stored tag, the agent
fetches the config. It cannot pass a dnsdist edge; there, and wherever it is
missing, the agent relies on `refreshSeconds`.

| What was presented | Listener key `devices` | Answer |
|---|---|---|
| Nothing | `off`, `allow` | As before this feature: an anonymous client |
| Nothing | `only` | HTTP 403, empty body, loopback included |
| Anything | `off` | The header is not looked at; a device-shaped path is 404 |
| Malformed credential | `allow`, `only` | HTTP 403, empty body |
| Well-formed, does not verify | `allow`, `only`, edge | HTTP 200 with a DNS refusal (5.8) |
| Verified | `allow`, `only`, edge | HTTP 200 with the answer |

A header wins over a path credential when both are present.

### 5.7 Probe

The probe is an ordinary query with the credential for the existing health
name, `TXT health.kudurru.internal.`. The server must verify the device before
it answers any built-in name, also for queries through the edge. To a verified
device it adds a third word, `device`, to the text. Every kudurru answers this
name, also an older one, one whose DoH listener has `devices: off`, and one
behind an edge that drops the header; they would treat the laptop as an
anonymous client with some other policy. Only the third word shows that the
credential was looked at.

| Reply | Meaning for the agent |
|---|---|
| NOERROR with one TXT string `<node> <epoch> device` | Usable. The first word is the name shown to the user |
| NOERROR with one TXT string `<node> <epoch>` | A kudurru that did not look at the credential. Not usable, reason `credential_ignored` |
| SERVFAIL without a text of 5.8 | The node is draining; try the next endpoint |
| SERVFAIL, EDE 14 `kudurru:device-unavailable` | Not usable now |
| REFUSED, EDE 18 `kudurru:device-<x>` | Reached and refused with code `<x>` |
| Anything else | Not a usable kudurru endpoint, reason `http_error` |

The agent sends the probe on every new connection and again with every config
refresh, so that a listener whose `devices` key was changed is noticed.

### 5.8 Refusals inside DNS

The HTTP status stays 200, so the result is the same through an edge. The EDE
option holds a fixed text that is part of the protocol:

| Case | RCODE | EDE | Text |
|---|---|---|---|
| Unknown ID, wrong secret or wrong form | REFUSED | 18 | `kudurru:device-unknown` |
| Disabled | REFUSED | 18 | `kudurru:device-disabled` |
| Waiting for approval | REFUSED | 18 | `kudurru:device-pending` |
| Rotated credential after its overlap | REFUSED | 18 | `kudurru:device-expired` |
| Over the device's rate limit | REFUSED | 18 | `kudurru:device-rate-limited` |
| Registry not ready, or devices are turned off | SERVFAIL | 14 | `kudurru:device-unavailable` |

State is looked at only after the secret matched, so only the holder learns
"disabled". `device-rate-limited` applies to that one query and is not a sign
of a broken server. Every other RCODE, SERVFAIL included, is a valid answer: a
server with broken upstreams is reachable, and hiding that behind unfiltered
DNS would be wrong.

Example, the refusal of the query in 5.6 for an unknown credential, in hex
(the RA and AA bits are not significant):

```text
000081050001000000000001076578616d706c6503636f6d000001000100002904d000000000001c000f001800126b7564757272753a6465766963652d756e6b6e6f776e
```

`device-unknown` can be wrong for a short time on a follower that has not
pulled a new device. The agent treats it as removal only when every reachable
endpoint has said so for 5 minutes and `GET /config` answers 401
`device_unknown`. Removal is not final either, because a server restored from a
backup may forget a device and learn it again: the agent releases DNS, keeps its
files for 30 days and asks `GET /config` at start, on a network change and every
hour. 200 brings protection back. After 30 days it deletes the credential.

### 5.9 Agent API

| Method and path | Credential | Format header | Success |
|---|---|---|---|
| GET `/hello` | Device credential in any state, a token whose secret matches, check header, or none while browser enrollment is on | no | 200 |
| POST `/enroll` | Token, or none for browser enrollment | yes | 201, 200 |
| GET `/config` | Device credential | yes | 200, 304 |
| POST `/status` | Device credential | yes | 204 |
| POST `/rotate` | Device credential | yes | 200 |
| DELETE `/device` | Device credential | no | 204 |

Only `header` credentials are accepted here. A request that presents nothing
usable gets 404 with an empty body, whatever the path, so that a scan does not
learn what this is. While `devices.enabled` is false every path answers so. The
other answers use the error body of 5.10. The agent API works the same on a
follower, which forwards `enroll`, `rotate` and `device` to the primary.

Limits: 60 requests per minute and device; one status per 30 seconds and
device; 10 failed enrollments per minute and source (IPv4 /32, IPv6 /64); 10
starts of a browser enrollment per minute and source and 5 open ones per source.
A valid token is never limited by the failures of others. Two more limits hold
for a whole node, because each of these requests costs the primary a
transaction: 120 starts of a browser enrollment per minute from all sources
together, and 30 commands per minute with a token that this node does not know
and that the primary therefore has to judge. Beyond a limit: 429
`rate_limited` with `Retry-After`. `POST` with another content type than
`application/json` is 400 `invalid`: a web page could otherwise send one from a
visitor's browser without asking the server first. The API sends no CORS header.

#### 5.9.1 `GET /hello`

```http
GET /kudurru-agent/v1/hello HTTP/2
Authorization: Bearer kde_t4m6zqp2hd7n_QEFCQ0RFRkdISUpLTE1OT1BRUlNUVVZXWFlaW1xdXl8
```

```json
{"instance":"6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914","node":"dns1",
 "protocolMin":1,"protocol":1,"time":"2026-12-25T08:00:00Z"}
```

`instance` identifies the server or cluster. It is the setting
`devices.instance`, or the store's cluster ID when that is empty; static twins
must set it, because each has its own store, and must share the encryption key,
because the pins come from it. An endpoint that passes the trust check and
answers with another instance than the bundle's or the stored one is
`wrong_server`: the agent does not use it. `time` lets the agent notice a wrong
clock. Uses and expiry of a token are not looked at here, only by `/enroll`;
otherwise a repeated enrollment would fail before it is recognized.

The server uses the same call to test its own endpoints (8.2). It then sends
`Kudurru-Check: <unix time>.<nonce>.<mac>` instead of an Authorization header:
`nonce` is base64url of 16 random bytes, `mac` is base64url of HMAC-SHA256 over
`<unix time>.<nonce>` with a 32-byte key derived from the encryption key (HKDF
with SHA-256, no salt, info `kudurru/devices-check/v1`). It is valid for 60
seconds either way, opens only `/hello`, and any node of the cluster can check
it. For the encryption key `000102…1e1f`:

```http
Kudurru-Check: 1798185600.oKGio6SlpqeoqaqrrK2urw.oaWs9DTkKnlKbBjjFiMH1XSopJgZXuA2WFh9Uo73zEM
```

#### 5.9.2 `POST /enroll`

```http
POST /kudurru-agent/v1/enroll HTTP/2
Authorization: Bearer kde_t4m6zqp2hd7n_QEFCQ0RFRkdISUpLTE1OT1BRUlNUVVZXWFlaW1xdXl8
Kudurru-Agent-Format: 1
Content-Type: application/json
```

```json
{"credential":{"id":"k7q2mfa5xw3c",
   "sha256":"9936b74d5c2b6f749ffd53a45b20672238398f3262a83fca350b7189ac17f8ad"},
 "activation":"token",
 "device":{"hostname":"Danas Laptop","platform":"windows","osVersion":"10.0.26200",
   "arch":"amd64","agentVersion":"0.3.0",
   "machine":"cf1031cb81147cca113357e2481c8abea021685d32e30e412deed696f7b4d485"}}
```

| Field | Rule |
|---|---|
| `credential.id` | A new ID as in 5.2 |
| `credential.sha256` | Digest of the complete credential |
| `activation` | `token` with a token, `browser` without an Authorization header |
| `device.hostname` | 1 to 255 characters, no control characters |
| `device.platform`, `device.arch` | `macos`, `windows`, `linux`; `amd64`, `arm64` |
| `device.osVersion`, `device.agentVersion` | 1 to 64 printable ASCII characters |
| `device.machine` | SHA-256 of `kudurru-device:<instance>:<machine ID of the operating system>`. Different per server, so two servers cannot match a laptop. Here the machine ID is `4c4c4544-0042-3510-8052-b4c04f564433` |

201 for a new device, 200 for a repeated request:

```json
{"device":{"id":"k7q2mfa5xw3c","name":"danas-laptop","displayName":"Danas Laptop",
   "state":"active"},
 "activation":null,
 "config":{"format":1,"…":"as in 5.9.3"}}
```

`config` is null while `state` is `pending`. `activation` is null except for
browser enrollment:

```json
{"device":{"id":"k7q2mfa5xw3c","name":"danas-laptop","displayName":"Danas Laptop",
   "state":"pending"},
 "activation":{"url":"https://dns.home.example/devices/activate","code":"7QKM-2XPA",
   "expiresAt":"2026-12-25T08:10:00Z"},
 "config":null}
```

The server checks in this order:

1. Format, then body: 400 `format_unsupported`, 400 `invalid`.
2. Token ID and secret: 401 `enrollment_token_invalid` for both failures.
3. Repetition: a device already holds a credential with this ID and this
   digest and was enrolled with this token, or is the one the token names, or is
   a browser enrollment repeated without a token. Answer 200 with its current
   state. Uses and expiry of the token are not looked at, so a repeated request
   always succeeds. A repeated browser enrollment that is still open gets a new
   code and the old one stops working, because the server keeps only a digest of
   it. It then counts for the source from which it comes now, and is 429 when
   that source has 5 open ones already.
4. Expiry and uses: 401 `enrollment_token_expired`, `enrollment_token_used`. A
   token whose `lastDevice` is this ID was charged by a Kubernetes request that
   broke off (4.2): it is not "used" and is not charged again. Revoking or
   leaving clears `lastDevice` first, so a revoked device cannot come back this
   way.
5. The credential ID exists in any other way: 409 `credential_conflict`.
6. The limits of 4.1: 429 `rate_limited` with `Retry-After: 600`.
7. License (10.3), unless the token names an existing device: 402
   `license_required`. The message is fixed: "this server cannot enroll another
   device; ask its administrator". It names no number, plan or licensee. The
   details go to the audit trail and the log.
8. Create: device, token use and audit event in one transaction.

Name: the host name in lower case, each run of other characters than `a-z0-9`
becomes `-`, trimmed, cut to 40 characters, `device` if nothing is left; if
taken, `-2`, `-3` and so on. `displayName` is the host name as sent.

`replaceSameMachine`: an existing device with the same `machine` and platform
is removed in the same transaction and its name reused; the license check counts
its seat as free, so a reimaged laptop fits into a full license. With approval
this happens at approval, and then only to records that are not newer than the
approved one. A device that an administrator has disabled is never removed this
way: whoever holds a link could otherwise clear that record away. Group and owner
always come from the token, never from the old device, because `machine` is a
claim and not a proof.

A token with `device` set replaces all credentials of that device at once; its
ID, name, group, owner and state stay. The reply then is 200 and carries the old
device ID, which differs from `credential.id`. The agent must store the ID it
receives. For a disabled device the answer is 403 `device_disabled` and the token
keeps its use; for one that is gone it is 401 `enrollment_token_invalid`.

Browser enrollment exists only while `devices.enrollment.browser` is on. The
user opens `url`, signs in to the dashboard in any way it offers, compares host
name and platform, and confirms the code. The device then gets that person as
owner and becomes `active`, or stays `pending` until an administrator approves
it (`devices.enrollment.requireApproval`). Codes are 8 characters of `A-Z2-7`,
shown as two groups of four, valid for 10 minutes; the hyphen and case do not
matter on input. Beyond 100 pending browser enrollments the answer is 429.
`url` never contains the code, and the page asks for it even when it was opened
with one: a link that somebody else sent must not confirm his machine. The page
says "Confirm only a computer that is in front of you."

Agent rules for repeating:

- Network error, 429, 503: the same body again after 1, 2, 4 … 60 seconds or
  after `Retry-After`, without an end, also after a reboot.
- 400, 401, 402, 409 and 503 `read_only` are final. On 409 the agent makes a
  new credential and tries once more.
- A final answer to a link from managed policy is remembered with a digest of
  the link. The service does not use the same link again by itself, so a revoked
  machine does not enroll itself again; an administrator's `enroll`, or a new
  link, does.
- A link that managed policy holds at the moment in which the machine is taken off
  its server counts as used, whether it was or not.
- A follower learns of a new token or device some seconds after its primary. So
  401 `enrollment_token_invalid` from `GET /hello` during the first 60 seconds of
  an enrollment, and 401 `device_unknown` during the first 60 seconds of the wait
  for approval, are tried again. From `POST /enroll`, where the primary decides,
  401 is final at once.
- Before it accepts 401 as final after an earlier attempt with an unknown
  outcome, the agent calls `GET /config` with the new credential. 200, or 403
  `device_pending` or `device_unconfirmed`, means that the earlier attempt succeeded.
- While pending: `GET /config` every 5 seconds with a browser code, otherwise
  every 60 seconds and after one hour every 10 minutes. 200 ends the wait; 401
  `device_unknown` after the first 60 seconds means that the request was declined
  or the code expired. After a browser enrollment the answer changes from
  `device_unconfirmed` to `device_pending` when somebody has entered the code and an
  administrator has to approve: the agent then takes address and code off the screen,
  because the code is used.

#### 5.9.3 `GET /config`

`If-None-Match` with the stored tag is optional. 304 has no body and is never
sent while `rotate` is true, because the tag does not cover it.

```http
GET /kudurru-agent/v1/config HTTP/2
Authorization: Bearer kdd_k7q2mfa5xw3c_ICEiIyQlJicoKSorLC0uLzAxMjM0NTY3ODk6Ozw9Pj8
Kudurru-Agent-Format: 1
If-None-Match: "0b7de1f25a9c4433"
```

```http
HTTP/2 200
Content-Type: application/json
ETag: "5f0c91d2a7b34e68"
```

```json
{"format":1,"protocol":1,
 "instance":"6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914","tag":"5f0c91d2a7b34e68",
 "device":{"id":"k7q2mfa5xw3c","name":"danas-laptop","displayName":"Danas Laptop"},
 "endpoints":[
   {"id":"home","dns":"https://192.168.1.10:8443/dns-query",
    "api":"https://192.168.1.10:8443/kudurru-agent/v1","addresses":[],
    "trust":"pin","scope":"lan","http3":false},
   {"id":"away","dns":"https://dns.home.example:8443/dns-query",
    "api":"https://dns.home.example:8443/kudurru-agent/v1","addresses":[],
    "trust":"pin","scope":"public","http3":false}],
 "pins":["sha256/ZX9bW/aC4RkfWwf9CpQ6Jbh12SyHGhUxOGJRJLIyvdI="],
 "policy":{"failMode":"open","portalBypassSeconds":300,"maxPauseSeconds":3600,
   "strict":false,"protected":false,"removalCodeHash":"","internalDomains":[],
   "trustedNetworks":[],"updateChannel":"stable"},
 "logging":{"mode":"full","address":true,"notice":""},
 "refreshSeconds":900,"statusSeconds":300,"rotate":false}
```

| Field | Rule |
|---|---|
| `format` | Equals the requested number |
| `protocol` | Highest format this node accepts |
| `tag` | 16 lower-case hex digits; opaque to the agent. It covers the instance, endpoints, pins, logging, the group's settings, the device's names and its credential IDs, and is equal on every node for equal content |
| `endpoints` | 1 to 8, in the order to try, unique `id`. `api` is always present. `http3` is true when the endpoint also serves DoH3 on the same port; the first agent ignores it |
| `pins` | 0 to 4; at least one when an endpoint uses `pin` |
| `policy` | The group's settings of 4.3 in seconds and closed lists. `trustedNetworks` entries are `{"name","url","spki"}` with `spki` in the form of a pin |
| `removalCodeHash` | Empty unless `protected` (5.12) |
| `logging.mode` | What the server really stores: `off`, or the value of `querylog.privacy` (`full`, `anonymize_client`, `hide_domains`, `hide_domains_clients`, `nothing`). `full` whenever a query log sink receives raw messages |
| `logging.address` | Whether the device's network address is stored |
| `refreshSeconds` | Longest time between two config requests, 60 to 86,400 |
| `statusSeconds` | Time between two status reports while DNS is in use, 60 to 86,400 |
| `rotate` | The agent makes a new credential now (5.9.5). Always false on a static node, which cannot store one |

The config holds numbers, names, endpoint data and values of closed lists.
There is no field for a program, a script, a download address or a command,
and unknown fields are refused. That keeps "the server never supplies code"
checkable. Before use the agent checks format, instance, limits, https and a
host without user name in every URL, the syntax of every DNS name and address,
and the presence of pins. An invalid config is dropped, the last good one stays,
and `config_unsupported` is reported. A new endpoint list is used only
after one connection through it succeeded; until then the old list stays in
the race, so that a typing error in the dashboard does not cut off a fleet. A
server without a configured endpoint has no config to give and answers 503
`unavailable`.

#### 5.9.4 `POST /status`

```json
{"agentVersion":"0.3.0","osVersion":"10.0.26200","protection":"protected","reason":"",
 "since":"2026-12-25T08:01:12Z","strict":"off","endpoint":"home",
 "endpoints":[
   {"id":"home","ok":true,"reason":"","checkedAt":"2026-12-25T08:01:12Z"},
   {"id":"away","ok":false,"reason":"timeout","checkedAt":"2026-12-25T08:01:15Z"}],
 "gaps":[{"from":"2026-12-24T19:03:00Z","to":"2026-12-24T19:41:00Z",
   "reason":"server_unreachable"}],
 "tamper":[{"at":"2026-12-24T18:55:10Z","kind":"dns_settings_changed"}]}
```

204 without a body. `endpoint` is the endpoint in use or empty. `endpoints`
lists those tried since the last network change, at most 8. `gaps` and
`tamper` hold at most 16 entries each, oldest first, and only entries that no
earlier accepted status carried. The values come from 5.11. No DNS name, Wi-Fi
name or network address is in a report.

The agent sends it after a change of state, reason, endpoint or strict mode
that lasted 3 seconds, and every `statusSeconds` while DNS is in use. An idle
laptop sends nothing. The report is a claim of the device, shown as such.

#### 5.9.5 `POST /rotate`

Authenticated with the old credential:

```json
{"credential":{"id":"r5dy7gsu4mqe",
  "sha256":"2cbb2592a34297b2ae78426363aea82a93eb772404b317f3ac846272874281eb"}}
```

200 with the config of 5.9.3, in which `rotate` is false. The new credential
works at once; the presented one expires after 24 hours. The same body again
gives the same answer. More than 4 credentials: the oldest rotated one is
dropped. 409 `credential_conflict` when the ID exists with another digest. The
agent stores the new credential before it sends the request and keeps the old
one until the reply. A credential never stops working because of its age alone,
so a laptop from the drawer still connects.

The server accepts a rotation only when it is due by its own clock, with one
hour of tolerance, that is while the config it would send says `rotate: true`.
Otherwise the answer is 409 `rotation_not_due`; the agent keeps the old
credential and deletes the new one. Without this rule a thief of a credential
could move the device to a secret only he knows, lock the laptop out, and cause
one commit per request. The remedy for a credential that may have been copied is
a re-enrollment link for the device (8.1) or revocation.

#### 5.9.6 `DELETE /device`

204 and the device is removed. Allowed in the states `active` and `pending`.
403 `device_disabled` for a disabled device, because the administrator wants to
keep the record, and 403 `device_protected` in a group with `protected`. The
agent sends it once, waits at most 3 seconds and finishes the local removal
whatever the answer is. A device whose removal the server refused stays in the list and
counts for the license until an administrator revokes it. In such a group the agent sends
a last report before, with the reason `not_running`. The server takes that one also
within the 30 seconds after another report, because nobody repeats it.

### 5.10 Errors of the agent API

```http
HTTP/2 402
Content-Type: application/json
```

```json
{"error":{"key":"license_required",
  "message":"this server cannot enroll another device; ask its administrator"}}
```

The body may hold more fields (`hint`, `took_ms`). The agent uses the status,
`key` and `message` only.

| Status | Key | Where | Agent |
|---|---|---|---|
| 400 | `invalid` | all with a body | Final; a defect of one side |
| 400 | `format_unsupported` | all with the format header | 5.4 |
| 401 | `enrollment_token_invalid` | hello, enroll | enroll: final; hello: tried again during the first 60 seconds of an enrollment, then final. Ask for a new link |
| 401 | `enrollment_token_expired`, `enrollment_token_used` | enroll | Final; ask for a new link |
| 401 | `device_unknown` | all with a device credential | 5.8, last paragraph |
| 402 | `license_required` | enroll | Final |
| 403 | `device_pending` | config, status, rotate | Wait for approval |
| 403 | `device_unconfirmed` | config, status, rotate | Nobody has entered the code of a browser enrollment yet. Show address and code, and ask again |
| 403 | `device_disabled` | config, status, rotate, device; enroll with a link for a disabled device | Fail mode applies; ask again. enroll: final |
| 403 | `device_expired` | config, status, rotate, device | Fail mode applies; ask again |
| 403 | `device_protected` | device | Local removal goes on |
| 404 | empty body | nothing usable presented | `http_error` |
| 405 | empty body | wrong method with a valid credential | Defect |
| 409 | `credential_conflict` | enroll, rotate | New credential, once |
| 409 | `rotation_not_due` | rotate | Keep the old credential |
| 413 | `too_large` | all with a body | Final; a defect |
| 429 | `rate_limited`, with `Retry-After` | all | Repeat later |
| 503 | `read_only` | enroll, rotate, device on a static node | Final |
| 503 | `unavailable`, `generation_pending`, `completion_unknown` | all | Repeat the same body |
| 500 | `internal` | all | Repeat like 503 |

### 5.11 Closed lists

Defined once, in `internal/deviceproto`.

- `protection`: `protected`, `unprotected`, `blocked`, `portal`, `paused`,
  `trusted_network`.
- `reason` of a status and a gap: empty, `server_unreachable`, `lan_only`,
  `server_draining`, `server_unavailable`, `device_unknown`,
  `device_disabled`, `device_expired`, `pin_mismatch`, `bad_certificate`,
  `clock_wrong`, `wrong_server`, `no_network`, `no_network_dns`,
  `captive_portal`, `paused_by_user`, `trusted_network`, `dns_bypassed`,
  `port53_busy`, `loopback_blocked`, `config_unsupported`,
  `credential_ignored`, `not_running`.
- `reason` of an endpoint: empty, `resolve_failed`, `timeout`, `refused`,
  `pin_mismatch`, `bad_certificate`, `wrong_server`, `denied`, `unavailable`,
  `credential_ignored`, `http_error`.
- `strict`: `off`, `active`, `failed`.
- `tamper.kind`: `dns_settings_changed`, `service_stopped`, `agent_killed`,
  `clock_set_back`, `state_restored`, `uninstall_refused`.
- `failMode`: `open`, `closed`. `updateChannel`: `stable`, `beta`, `manual`.
  `trust`: `pin`, `webpki`. `scope`: `lan`, `public`.

A gap is a period without `protected` or `trusted_network`. After an unclean
stop the agent adds one with `not_running` from its last heartbeat.

### 5.12 Removal code

`k` is 32 bytes from HKDF-SHA256 of the encryption key, no salt, info
`kudurru/devices-removal/v1`.

- Code: the first 10 characters of upper-case base32 of
  HMAC-SHA256(k, `code:<device ID>`), shown as two groups of five.
- Salt: the first 16 bytes of HMAC-SHA256(k, `salt:<device ID>`). It is
  derived, not random, so that every node writes the same config.
- `removalCodeHash`: `v1$` + hex salt + `$` + hex SHA-256(salt bytes + code
  without a separator).

The agent checks the code offline: it removes spaces and hyphens, converts to
upper case, compares in constant time and allows 5 tries per hour. The code
guards against curiosity, not against an administrator of the laptop. For the
encryption key `000102…1e1f` and device `k7q2mfa5xw3c` the code is
`YQTPC-WDH5Z` and the hash is

```text
v1$cf7fab26d1bd657fc771c7ee3b52bc94$4ae9c43afeb0ac2f471a1d2ba02dec6209bfb8f1760f04dde5752867f88f9fec
```

### 5.13 Through a dnsdist edge

The edge reads the Authorization header of a DoH request, accepts only the
exact shape of an agent credential, and forwards it to the backend in a private
PROXY protocol v2 TLV, type `0xE2`, value: the 60 bytes of the credential. It
skips its shared cache for such a query. The backend accepts the TLV only
together with the configured secret TLV `0xE0`. A duplicate or malformed
`0xE2` drops the connection as malformed. A device-shaped label in the
client-ID TLV `0xE1` is a path credential, never a client ID. With both, `0xE2`
wins.

What 5.2 calls malformed gets 403 from the edge itself, and with `only` a
request without a credential does too. Forwarding such a query without the TLV
would make it an anonymous one, against invariant 2 of 3.1. The body of this 403
is a text or a DNS message that dnsdist writes, so a client judges the status and
never the body. For the same reason the edge configuration has to be rendered
again and the edge restarted before a device uses it: an older one ignores the
header, and answers a path credential with 404 unless client IDs are on.

Tried with dnsdist 2.1.4 and both configuration formats
(`TestDevicesLiveDnsdist`): header and path credentials work over DoH and DoH3.
DoH needs the option `keepIncomingHeaders`, which `kudurru edge` renders. What an
owner has to know:

- dnsdist shows a rule one of several `Authorization` headers, the last over DoH
  and the first over DoH3, and not that there are more. A listener of kudurru
  answers two headers with 403; the edge judges the one it sees.
- With devices on, every path other than a DoH path and one label below it is
  404.
- The access list of the edge (`--acl`) must admit the networks of the laptops.
  Dynamic blocks count per address and can stop a whole office behind one NAT.
- Queries of devices skip the packet cache and are left out of the edge's own
  dnstap output.
- An edge with a client-ID domain and `edge.devices: off` still forwards a
  device-shaped server name as a client ID, and the backend takes it for a path
  credential. With `allow` or `only` the edge drops such a name (5.14).

The edge cannot forward the agent API. Its `api` URL must therefore name
another host, normally the ingress of the API server, which serves the same
handler (7.3). The credential crosses the link from edge to backend in clear
text, like the existing secret TLV; that link must stay on one host or a
trusted network.

### 5.14 Native profiles

For machines that cannot run the agent the server writes a profile with a path
credential:
`https://dns.home.example/dns-query/kdd-p3xw6rbn2kfa-qcayfa4eqwdipcejrkfyzdmor6ijdeut`.
Apple: a `.mobileconfig` with one `com.apple.dnsSettings.managed` payload
(`DNSProtocol` `HTTPS`, `ServerURL`). Windows: the DoH template, the server
addresses and the `netsh` and registry lines as text. Only `webpki` endpoints
qualify, because neither system accepts a pin.

This is the weaker way and labeled so in the dialog: no fail mode, no captive
portal handling, no report, and a secret inside a URL, visible to a proxy that
ends TLS and to anyone who can read the profile. The secret is removed from the
path before anything is logged; only the device ID travels on. The same label
as a TLS server name (DoT, DoQ) is ignored, because a server name is sent in
clear text.

## 6. Server: query path

### 6.1 Placement

Verification, tier, admission, listener, certificate and status run for
enrolled devices without a license key, so they live in `internal/` and never
import `internal/license` or `ee/`. Enrollment, tokens, config projection,
fleet actions, profiles and the agent live in `ee/devices` and `ee/agent`.

`ee/README.md` says that code a node without a key runs does not belong in
`ee/`. The config, status, rotation and leave handlers of `ee/devices` are a
stated exception, written there with this work: they serve only machines that a
licensed node enrolled, they have no license gate, and no DNS answer depends on
them. If they fail, an enrolled device keeps resolving with its last config.

| Package | Content |
|---|---|
| NEW `internal/devicecred` | Formats, parsing, creation, digests (5.2). Standard library only |
| NEW `internal/deviceproto` | JSON types, strict decoding, bundle codec, closed lists, EDE texts, header names (5). Standard library only |
| NEW `internal/devicegate` | Rate limits and the refusal table (6.3) |
| NEW `internal/devicestatus` | Node-local last seen and reports (9.1) |
| NEW `internal/devicetls` | Derived CA, server certificate, pins (7.2) |
| NEW `internal/policy/device.go` | Credential index, device tier (6.2) |
| NEW `ee/devices` | Service, agent API handler, config projection, profiles |

### 6.2 Identification

`pipeline.Client` gets one pointer, `Device *pipeline.Device`, which is nil for
every other query. `Request` then has exactly 448 bytes, the limit of its size
class; the next field must go behind a pointer.

The transport or an authenticated edge fills the presented credential (ID,
digest and form; the raw string is dropped there). The identify stage captures
the policy index first and verifies against that same index, so one query never
mixes two generations and a revocation applies to the first query after its
publication on that node, also on an open connection. The cost is one SHA-256 of
60 bytes, a map lookup and a constant-time comparison. For an unknown ID it
compares with a fixed digest.

A verified device:

- gets the membership of its one group through `TierDevice`, the first tier,
  before IP, MAC, network and client-ID matches. No other tier is consulted;
- has the name `<name>.devices.internal` for `$client` rules, no client ID, no
  MAC, no tags and no inventory lookups, because behind a NAT those describe
  another machine;
- is never matched to a LAN host by its address.

A device whose group is missing gets the default group and a
`MissingReference` diagnosis; it stays filtered. When two devices claim one
credential ID, the one enrolled first keeps it and the other gets the diagnosis
`DuplicateCredential`.

The shared edge cache is bypassed (`device-scope`) and packet-cache answers are
client-dependent while any device exists. A block mode `blockPage` answers
`zeroIP` for a device: the page has a LAN address and identifies visitors by
address.

### 6.3 Admission

| Presented | Result |
|---|---|
| Nothing | `control.allowedNetworks` decides, as today; with `only` the transport answers 403 |
| Verified | Allowed. `control.allowedNetworks` is not consulted |
| Not verified | Refused by 5.8 |

`control.allowedNetworks` therefore means "networks that may ask without a
device credential". Blocked query types, ingress checks and the rules for
malformed queries still apply to devices. Ingress must verify a device before
it answers a health name or ANY. The control stage answers `version.bind` after
its rules (D453).

Limits: a token bucket per device, `devices.rateLimit.qps` (100) with
`devices.rateLimit.burst` (1000), charged once per request; and 30 failed
credentials per minute and source, after which failing queries are dropped. A
valid credential from the same address is never affected. Both tables hold at
most 65,536 entries and evict the oldest. The failure limit bounds work and
noise; the secrets are too long to guess.

### 6.4 Private zones

`queryAccess: allowOnlyPrivate` looks at the source address and refuses a
laptop in a hotel. That stays the default (`privateZones: follow`). With
`allow` a verified device passes where only that rule stands in the way.
Explicit access lists and `deny` are never overridden.

## 7. Server: listener, certificate, endpoints

### 7.1 The devices listener

| Listener | `/dns-query` | `/kudurru-agent/v1/*` | `/api/v1/devices*` |
|---|---|---|---|
| Devices listener, TCP 8443, may face the Internet | Devices only | yes | no |
| API server, 8080 | no | yes | yes |
| `listeners.doh[]`, `listeners.doh3[]` | By their `devices` key | no | no |
| dnsdist edge | By `edge.devices` | not possible | no |

`listeners.devices.address` defaults to `0.0.0.0:8443`. The listener runs while
the cluster setting `devices.enabled` is true and follows it without a
restart, because the dialog turns it on. A bind failure never stops the
process and does not affect readiness; the node retries every 30 seconds and
reports `DevicesListenerFailed`. Port 8443 is also a common choice of network
controllers on home servers; the message names the owner's option to change the
address.

It keeps idle connections for 5 minutes (QUIC 2 minutes), because the agent
sends no keepalives; it has at most 4,096 connections; and it closes a
connection that has not shown a valid device credential or token within 30
seconds. When all places are taken, a new connection takes that of the oldest
one without a credential, so a stranger who holds them open keeps no laptop out.
There is no limit per source address: behind one router, or behind the port
forwarding of a container, all laptops can have the same one. When devices hold
every place, a new connection waits. QUIC has 4,096 connections of its own, and
there it is refused. A request to the agent API gets
30 seconds in place of the few that a DNS answer gets, because an enrollment ends
only when the node serves the new device. For other DoH listeners with devices,
and for proxies, the documentation recommends a longer
`listeners.limits.idleTimeout`. The global default stays.

The default address also takes IPv6 where the machine has it, because Go opens
one socket for both. `0.0.0.0` is therefore no way to keep IPv6 out; the address
of one interface is. For laptops on networks without IPv4 the owner publishes an
IPv6 address; otherwise they depend on the NAT64 of their network (11.4).

It accepts no TLS early data, on TCP or QUIC. The existing DoH3 listener allows
0-RTT, which somebody on the way can replay; for DNS that is harmless, for the
agent API and for the per-device rate limit it is not.

Containers must publish the port. The images name it (`EXPOSE`). The Compose files
hold the line as a comment and the `docker run` examples leave it out, because on a
host where another program has the port, no new container could start, and with it
no DNS. The guide for the first laptop adds it. Helm (`dns.devices.enabled`, `dns.devices.port`).

### 7.2 Certificate

- CA key: HKDF-SHA256 of the encryption key, no salt, info
  `kudurru/devices-ca/v1`, 48 bytes read as a big-endian integer, modulo
  (n - 1), plus 1, is the P-256 private key. The same key exists on every node
  of a cluster. For the encryption key `000102…1e1f` the pin is
  `sha256/ZX9bW/aC4RkfWwf9CpQ6Jbh12SyHGhUxOGJRJLIyvdI=`.
- Server certificate: random P-256 key in memory, 90 days, renewed 30 days
  before its end, names and addresses of all endpoints plus
  `devices.kudurru.invalid`. The CA is sent along.
- Rotation of the encryption key: while `KUDURRU_ENCRYPTION_KEY_PREVIOUS` is
  set, the node presents server certificate, new CA signed by the old CA, old
  CA. Old pins match, and the next config carries both. A laptop that does not
  connect before the previous key is dropped needs a new link; the
  documentation recommends 90 days. That overlap is for a routine change. After
  a leak of the key it would keep the thief's pin valid: replace the key without
  `_PREVIOUS` and send every device a re-enrollment link, which the agent takes
  with `--replace` (11.8).
- `listeners.devices.tls.certFile` and `keyFile` replace the derived
  certificate for owners with their own. Endpoints of this listener are then
  `webpki`; `pin` works with the derived certificate only.

A backup without the encryption key loses the pin and with it every
enrollment. `kudurru backup` holds no devices, like users and tokens; moving a
server means copying the data volume and the key. With both, and with
`devices.instance` saved (8.3), every laptop reconnects by itself to the new
server under the old address. The backup documentation and the last step of the
dialog say so.

### 7.3 Endpoints

`devices.endpoints` is a cluster list of at most 8 entries in the order to try:

```yaml
devices:
  enabled: true
  endpoints:
    - id: home
      dns: https://192.168.1.10:8443/dns-query
      scope: lan
    - id: away
      dns: https://dns.home.example:8443/dns-query
      scope: public
```

`trust` is `pin`, `webpki` or `auto` (default). The server cannot know from a
URL what answers there: a router may forward port 443 to the devices listener.
`auto` is therefore `pin` when the entry has no `api` of another origin and
`listeners.devices` runs with its derived certificate, and `webpki` otherwise.
An owner whose proxy ends TLS in front of the devices listener under one name
has to write `webpki`; the check of 8.2 reports `bad_certificate` with exactly
that hint when the pin fails and the certificate is valid for the name.
`addresses` are optional fixed addresses for a host name; they are never filled
in automatically from a dynamic DNS name.

Behind an edge or an ingress: `dns` is the edge's name, `api` the ingress host
of the API server, both `webpki`; the API server mounts the same agent handler
at `/kudurru-agent/v1/`, outside `/api/v1`, so neither the dashboard's sign-in
nor the node-limit check sees it. The Helm chart's existing Ingress publishes
the whole dashboard. For laptops outside the company the chart therefore gets a
second, separate Ingress (`agentIngress`) that routes only the path prefix
`/kudurru-agent/v1/`, and the documentation gives the same rule for other
proxies.

A server that nobody can reach from outside, for example behind carrier-grade
NAT, is a supported state. The documentation names the ways out: a tunnel or a
proxy that ends TLS (`webpki`), a VPN the household already has, or a second
node on a small cloud host.

`GET /info/messages` gains `DevicesListenerFailed`,
`DevicesPublicEndpointUnverified` (no device arrived from outside yet, see `outside`
in 8.2),
`DevicesClosedWithoutPublicEndpoint` (a closed group would lose DNS away from
home; saving the group and creating a token warn too), `DevicesOverLimit` and
`DevicesNotLicensed` (10.4).

## 8. Server: administration

### 8.1 Admin API, `/api/v1`

| Method and path | operationId | Permission | Follower |
|---|---|---|---|
| GET `/devices?state=&group=&q=&limit=&continue=` | `listDevices` | `devices.read` | |
| GET `/devices/{id}` | `getDevice` | `devices.read` | |
| PATCH `/devices/{id}` | `updateDevice` | `devices.write` | primary |
| DELETE `/devices/{id}` | `revokeDevice` | `devices.delete` | primary |
| POST `/devices/{id}/approve` | `approveDevice` | `devices.approve` | primary |
| GET `/devices/{id}/removal-code` | `getDeviceRemovalCode` | `devices.write` | |
| POST `/devices/batch` | `batchDevices` | `devices.write` and the verb of the action | primary |
| GET `/devices/tokens` | `listDeviceTokens` | `devices.read` | |
| POST `/devices/tokens` | `createDeviceToken` | `devices.enroll` | primary |
| DELETE `/devices/tokens/{id}` | `deleteDeviceToken` | `devices.enroll` | primary |
| POST `/devices/profiles` | `createDeviceProfile` | `devices.enroll` | primary |
| GET `/devices/setup` | `getDeviceSetup` | `devices.read` | |
| POST `/devices/setup/check` | `checkDeviceSetup` | `settings.write` | local |
| GET `/devices/own` | `listOwnDevices` | `devices.own` | |
| DELETE `/devices/own/{id}` | `removeOwnDevice` | `devices.own` | primary |
| POST `/devices/activation/lookup` | `lookupDeviceActivation` | `devices.own` | local |
| POST `/devices/activation` | `activateDevice` | `devices.own` | primary |
| PUT `/license` | `putLicense` | `settings.write` | local |

`{id}` never matches the words `tokens`, `profiles`, `setup`, `own`,
`activation` or `batch`: an ID has 12 characters of `a-z2-7`, checked by the
route's pattern. `POST /dns/query` gains an optional `device` (an ID) that asks
as that device; it needs `devices.read` as well.

`GET /devices` answers the usual list envelope with three more fields. Each
item is a `DeviceInfo`; a digest never appears:

```json
{"items":[{"id":"k7q2mfa5xw3c","name":"danas-laptop","displayName":"Danas Laptop",
   "owner":"dana","group":"default/default","state":"active","kind":"agent",
   "platform":"windows","enrolledAt":"2026-12-25T08:00:03Z",
   "enrolledVia":"token:t4m6zqp2hd7n","approvedBy":"",
   "credentials":[{"id":"k7q2mfa5xw3c","form":"header",
     "createdAt":"2026-12-25T08:00:03Z"}],
   "uid":"0b1f6c9e-5d3a-4c55-8f0e-2f1f6f6b7a10","resourceVersion":"4711",
   "status":{"lastSeen":"2026-12-25T08:15:40Z","address":"192.168.1.57",
     "transport":"doh","node":"dns1","agentVersion":"0.3.0",
     "osVersion":"10.0.26200","protection":"protected","reason":"",
     "since":"2026-12-25T08:01:12Z","strict":"off","endpoint":"home",
     "endpoints":[],"gaps":[],"tamper":[]}}],
 "enrollment":{"allowed":true,"inUse":3,"limit":100,"reason":""},
 "nodes":[{"node":"dns1","ok":true}],"partial":false,"took_ms":2.1}
```

`status` is null for a device that no node has seen. `enrollment` tells a user
who may not read the license why the button is off; `reason` is empty,
`no_license`, `expired`, `invalid`, `not_included` or `limit_reached`.

| Request | Body |
|---|---|
| PATCH device | `{"uid","resourceVersion","name?","displayName?","owner?","group?","state?"}`; `state` is `active` or `disabled`. A pending device leaves that state only by approval |
| approve | `{"uid","name?","owner?","group?"}` |
| batch | `{"action":"approve\|disable\|enable\|revoke\|move","group?","items":[{"id","uid"}]}`, at most 500, one commit on SQLite; the reply is the existing `processed` envelope with the ID as `item` |
| activation, lookup | `{"code":"7QKM-2XPA"}`, 10 tries per minute and principal, counted together. Lookup answers host name, platform, address and time. While browser enrollment is off, a right code is 409 `conflict` and a wrong one 404 as always |

Creating a token. All fields are optional; the defaults suit "Add a device":

```json
{"description":"Dana","group":"default/default","owner":"dana","maxUses":1,
 "expiresIn":"1h","requireApproval":false,"replaceSameMachine":true,"device":""}
```

`device` with the ID of an existing agent device makes a re-enrollment link
(**Reconnect** on the device page): one use, no license seat, and `group`,
`owner`, `maxUses`, `requireApproval` and `replaceSameMachine` must be absent.
Without a configured endpoint the answer is 409 `conflict` with the hint to add
one, because a link would lead nowhere.

201; the secret appears once, here:

```json
{"id":"t4m6zqp2hd7n","description":"Dana","group":"default/default","owner":"dana",
 "createdBy":"admin","maxUses":1,"uses":0,"expiresAt":"2026-12-25T09:00:00Z",
 "requireApproval":false,"replaceSameMachine":true,"device":"",
 "secret":"kde_t4m6zqp2hd7n_QEFCQ0RFRkdISUpLTE1OT1BRUlNUVVZXWFlaW1xdXl8",
 "bundle":"kdl1_…","link":"kudurru-agent://enroll#kdl1_…",
 "commands":{"linux":"printf %s 'kudurru-agent://enroll#kdl1_…' | sudo kudurru-agent enroll -",
   "macos":"printf %s 'kudurru-agent://enroll#kdl1_…' | sudo '/Library/Kudurru Agent/kudurru-agent' enroll -",
   "windows":"'kudurru-agent://enroll#kdl1_…' | & \"$env:ProgramFiles\\Kudurru Agent\\kudurru-agent.exe\" enroll -",
   "msi":"msiexec /i kudurru-agent_0.3.0_windows_x64.msi /qn ENROLL_LINK=\"kdl1_…\""},
 "warnings":[],"took_ms":14.0}
```

The commands hand the link over on standard input, because an argument is
visible to every user in the process list and `sudo` writes it to the system
log. The question of `enroll` is then read from the terminal, not from standard
input. The `windows` line is for PowerShell as administrator. `msi` is for
unattended installation and the one exception (invariant 1 of 3.1). A link
holds only characters that no shell treats specially inside single quotes; the
server builds the lines from fixed text and the link alone.

The version in `msi` is the server's own. Until the installers are signed (15.3)
the name in it ends in `_unsigned.msi`, like the file itself; the constant
`InstallersSigned` in `ee/devices/installers.go` decides both. `expiresIn` is a duration or
`"never"`; a token without an expiry needs `maxUses` and `expiresIn` given
explicitly. While devices are off a token is 409 `conflict` as well. A profile request is
`{"displayName","group?","owner?","platform":"apple|windows","endpoint":"<id>"}`
and creates a device of kind `profile`; 409 `conflict` for an endpoint that is
not `webpki`.

| Reply | Body, besides `took_ms` |
|---|---|
| PATCH, approve, activation | The `DeviceInfo` |
| removal code | `{"code":"YQTPC-WDH5Z"}` |
| activation lookup | `{"hostname":"Danas Laptop","platform":"windows","address":"192.168.1.57","createdAt":"2026-12-25T08:00:00Z","expiresAt":"2026-12-25T08:10:00Z"}` |
| profile, Apple | `{"device":DeviceInfo,"filename":"danas-laptop.mobileconfig","contentType":"application/x-apple-aspen-config","contentBase64":"…","template":"","addresses":[],"instructions":""}` |
| profile, Windows | The same fields with empty file fields, `template` holding the DoH URL, `addresses` the server's addresses and `instructions` the `netsh` and registry lines |

**Storing a license key.** `PUT /license` with `{"key":"…"}` puts a key on the
node that answers. It is there for the first step of 2.1 and works for every
plan. The node checks the key as `kudurru license verify` does and refuses one
that does not verify, is not valid yet or is expired past its grace period, with
400 `invalid`. It writes the key to `<node.dataDir>/license.key`, mode 0600,
through a temporary file and a rename, and the license manager reads its sources
again, so the reply already is the new `GET /license` and no restart is needed.

- 409 `license_source_locked` when the node reads its key from a source that wins
  over that file: the flag, `KUDURRU_LICENSE_KEY` or `KUDURRU_LICENSE_KEY_FILE`.
  The message names the source and never the key.
- 501 `not_implemented` with a hint on a node without a writable data directory of
  its own for the key: the Kubernetes store and file-managed (static) nodes.
- `local` on a follower. Every node of a SQLite cluster keeps its own key, so the
  administrator repeats the request on each; the License page says so.
- Open while the cluster is over its node limit (10.3), because a new key is the
  way out of that state.
- The audit event `license.install` holds license ID, plan and expiry. The key
  is in no reply, log line, audit event or error.

### 8.2 Setup and the reachability check

`GET /devices/setup`:

```json
{"enabled":true,
 "listener":{"state":"listening","address":"0.0.0.0:8443","error":"","http3":false},
 "endpoints":[{"id":"home","dns":"https://192.168.1.10:8443/dns-query","api":"",
   "addresses":[],"trust":"auto","scope":"lan"}],
 "candidates":[{"dns":"https://192.168.1.10:8443/dns-query","source":"browser"}],
 "pins":["sha256/ZX9bW/aC4RkfWwf9CpQ6Jbh12SyHGhUxOGJRJLIyvdI="],
 "enrollment":{"allowed":true,"inUse":3,"limit":100,"reason":""},
 "warnings":[{"key":"no_public_endpoint",
   "message":"Away from home devices use the local network's DNS without filtering."}],
 "outside":{"lastSeen":null,"endpoint":""},
 "bundle":"","instance":"6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914",
 "instanceSaved":true,"took_ms":0.8}
```

`listener.state` is `off`, `listening` or `failed`. `candidates` come from the
host name of the administrator's own request with port 8443 (`browser`) and from
the node's private interface addresses (`interface`). In a container with a network
of its own the second kind would be addresses that no laptop can reach, so they are
left out. When that host is a name, the server
resolves it and also offers the private address behind it, first: a laptop at
home may use a resolver that does not know the name yet. Loopback addresses,
`localhost` and names under `.local` are never offered, because they lead to the
laptop itself or need multicast DNS. The field stays editable in every case.
`outside` is the last time a verified device arrived from an address that is not
private, or reported that it is protected through an endpoint with scope `public`.
The report counts because a proxy or the port forwarding of a container can hide the
address. `bundle` is the link content without a secret and filled only while
browser enrollment is on.

`POST /devices/setup/check` with `{"endpoints":[…]}` (optional; default: the
saved ones) makes this node dial each endpoint, apply the trust rule of 5.5 and
call `/hello` with the check header:

```json
{"results":[{"id":"home","result":"ok","inconclusive":false},
  {"id":"away","result":"unreachable","inconclusive":true}],"took_ms":5003.0}
```

`result` is `ok`, `wrong_server`, `bad_certificate` or `unreachable`. A
`bad_certificate` of a `pin` endpoint whose certificate is valid for the name
gets the hint "Something in front of kudurru ends TLS here. Set `trust: webpki`
for this endpoint." The optional field `hint` of a result holds such a sentence.
`inconclusive` is true for an unreachable `public` endpoint. The hint is then:
"Turn off Wi-Fi on the laptop and use a phone's hotspot. The agent reports the
result." The call uses https only, follows no redirect, ends after 5 seconds,
returns no body or address, and needs `settings.write`, because it makes the
server dial out. No third-party service is involved.

### 8.3 Config keys

| Key | Type | Scope | Default |
|---|---|---|---|
| `devices.enabled` | bool | cluster, live | false |
| `devices.instance` | string of 5.3 `i`, empty: the store's cluster ID | cluster | empty; saved by the dialog and `kudurru devices setup --enable` |
| `devices.endpoints` | list of `id`, `dns`, `api`, `addresses`, `trust`, `scope` | cluster | none |
| `devices.defaultGroup` | `namespace/name` | cluster | `default/default` |
| `devices.credentialMaxAge` | duration, 0: never, else at least 24h | cluster | 0 |
| `devices.recordAddress` | bool | cluster | true |
| `devices.rateLimit.qps`, `devices.rateLimit.burst` | int, 0: no limit | cluster | 100, 1000 |
| `devices.enrollment.browser` | bool | cluster | false |
| `devices.enrollment.dashboardURL` | URL; empty: `blockPage.dashboardURL` | cluster | empty |
| `devices.enrollment.group` | `namespace/name`, empty: default group | cluster | empty |
| `devices.enrollment.requireApproval` | bool; after the code, a browser enrollment also waits for approval, unless the person holds `devices.approve` | cluster | true |
| `listeners.devices.address` | host:port, empty: none on this node | node, host-only, restart | `0.0.0.0:8443` |
| `listeners.devices.http3` | bool | node, host-only, restart | false |
| `listeners.devices.tls.certFile`, `listeners.devices.tls.keyFile` | path | node, host-only, restart | empty |
| `listeners.doh[].devices`, `listeners.doh3[].devices` | `off`, `allow`, `only` | node | `off` |
| `edge.devices` | `off`, `allow`, `only` | node, host-only | `off` |

The store's cluster ID belongs to the store. A move to a new store or to
Kubernetes changes it, and every laptop would refuse the server as
`wrong_server`. The click that turns devices on therefore saves the present ID
as `devices.instance` in the same settings write; the setup warning
`instance_not_saved` names the line for owners who configure with files.
Changing the value later cuts off every enrolled device; the settings page and
the configuration reference say so.

On Kubernetes the settings come from the chart, and `PATCH /settings` answers 409
`managed_by`. `dns.devices.enabled` turns devices on there, and
`config.settings.devices` holds the endpoints; `kudurru devices setup --enable`
and the click in the dashboard need the SQLite store and a node that is not
`static`.

Validation: URLs are https with a host and no user name or query, the dashboard
URL of browser enrollment too; endpoint IDs are unique; the devices address
differs from every other TCP listener; a `pin` endpoint may not point at the
edge; browser enrollment needs a dashboard URL from one of the two keys; a node
with `cluster.role: static` and devices on needs `devices.instance`;
`trust: pin` is refused together with `listeners.devices.tls.certFile`.
`credentialMaxAge` is 0 by default because each rotation is a commit and
replacing a 256-bit random secret buys little unless a company's rules ask for
it. All nodes of a cluster use the same `listeners.devices` settings; otherwise
their config tags differ and agents fetch the config again each time they change
nodes.

### 8.4 Permissions and audit

`devices: [read, write, delete, enroll, approve, own]`. Viewer and zone-admin
get `devices.own`; auditor `devices.read` and `devices.own`; operator
`devices.*`; admin everything as today. A viewer does not get `devices.read`:
the list names people's machines and addresses. `devices.own` lists and removes
the devices of the person; adding one with a code also needs browser enrollment.
The release notes mention the new grant.

Audit actions: `device.enroll` and `device.enroll-refused` (first per source
prefix and hour, then counted; actor `device-token:<id>` or the principal),
`device.approve`, `device.activate`, `device.update`, `device.disable`,
`device.enable`, `device.revoke`, `device.removal-code`, `device.profile`,
`device.replace`, `device.rotate` and `device.leave` (actor `device:<id>`),
`devicetoken.create`, `devicetoken.delete`. On SQLite the event is part of the
transaction; reading a removal code is recorded by the node that answers. A
failed DNS credential is a metric, not an audit event.

`PUT /license` needs `settings.write`, which only the built-in admin role has, and
writes `license.install` with license ID, plan and expiry on the node that stored
the key. A refused key is recorded too, without its content.

### 8.5 Cluster behavior

Agent requests work on every node: a follower forwards `enroll`, `rotate` and
`leave` as the member command `devices.agent` (version 1, no principal,
subject `SubjectDevice`) that carries digests only. The primary checks digest,
state, uses and license again in its own transaction, with its own license. The
402 of 5.9.2 comes back as the result of that command.
After an enrollment the follower waits for its own pull before it answers, so
the laptop's first query to that node succeeds.

On the node that writes, the commands of machines share transactions (18). On
Kubernetes nothing is forwarded: every replica writes the Secrets itself, with
their `resourceVersion` as the condition. It serves devices from a copy in memory
that follows the Secrets by watch, and saves that copy in `local.db`, so a replica
that restarts while the API server is away still knows the enrolled devices. A
replica without a usable copy answers `kudurru:device-unavailable` and never
`device-unknown`, because the agent would take the latter for a removal. Static
nodes read `Device` documents from files and answer every write with 503
`read_only`.

Administration in the first version happens on the primary: the mutating admin
operations are `primary` in the table of 8.1 and answer 503
`primary_required` with the primary's name on a follower, as other operations
do. `docs/deploy/capabilities.md` gets one row, "Devices: enroll, approve,
revoke, tokens".

Three operations work on the node that is asked: `checkDeviceSetup`, because each
node has its own way out, `lookupDeviceActivation`, which reads only, and
`putLicense`, because each node has its own key file.

### 8.6 Command line

```text
kudurru devices list|get|approve|disable|enable|revoke|move [flags]
kudurru devices add [--group ns/name] [--description TEXT] [--uses 1] [--expires 1h] [--approval]
kudurru devices add --device ID            a new link for an existing device
kudurru devices tokens list|create|delete
kudurru devices profile create --name N --platform apple|windows --endpoint ID [-o FILE]
kudurru devices setup [--check] [--enable --endpoint URL [--public-endpoint URL]]
kudurru devices removal-code ID
kudurru devices provision --offline --name N --group ns/name --instance I \
    --endpoint URL --encryption-key-file FILE -o device.yaml
kudurru query NAME --device ID
```

The [reference](../docs-site/content/reference/cli.md) has every flag. `add` prints
the enrollment commands. `provision` is for static nodes: it
writes a `Device` document with the digest for `objects.d` and prints a bundle
with the ready credential (`c`). It reads the key file only to compute the pin.
Secrets go to standard output or a file with mode 0600, never into an
argument. Devices from files count against the license and are never refused.

## 9. Status, query log and metrics

### 9.1 Status

Last seen, address and the agent's report stay in the memory of the node that
received them and are written to `local.db` every 5 minutes. They never enter
the object store: every SQLite commit prepares the whole serving image. The
admin API gathers them from all nodes over the internal listener
(`/internal/devices`), 2 seconds per node; the newest wins, and a node that
does not answer sets `partial`. The list itself is complete in any case. A
crash loses at most 5 minutes.

### 9.2 Query log and Clients

A verified device is logged with the client name `device:<name>`. The colon
cannot occur in a client ID, so nobody can forge it, and no table changes. On
the Clients page and in every ranking such rows are merged by name instead of
address, so a roaming laptop is one client and several laptops behind one NAT
are several. Pseudonyms are derived from the name for these rows.
`querylog.exclude.clients: ["device:danas-laptop"]` excludes a device. A query
with a credential that does not verify is counted and not logged; an open port
would otherwise fill the log with strangers.

These rows record what a person looked up on every network, and with the
address also where. `devices.recordAddress: false` removes the address. The
agent shows the real logging mode and the group's notice. Log modes per group
are deferred (17).

### 9.3 Metrics

`kudurru_devices{state}`, `kudurru_device_auth_total{result}`,
`kudurru_device_rate_limited_total`, `kudurru_devices_listener_up`,
`kudurru_license_device_limit`. No label names a device.

## 10. License

### 10.1 The key

NEW feature `devices` and NEW optional claim `devices`, a whole number between
`nodes` and `features` in the claim order. `Claims.DeviceLimit()`:

| Key | Devices |
|---|---|
| None, expired past grace, invalid, not yet valid | 0, feature off |
| Personal, no number (every personal key), with or without a feature list | 100 |
| Business, enterprise or trial, no number | 0, feature off, whatever the feature list says |
| Business, enterprise or trial with number 40, no feature list or one that names `devices` | 40 |
| Business, enterprise or trial with number 40 and a feature list that does not name `devices` | 0, feature off |

The owner's rule is that personal keys include devices, 100 of them, neither more
nor fewer. The portal holds it: it offers no number for a personal key, refuses
one on every path (issue, approve, renew, import) and never writes the claim into
such a key. The node only makes sure that a personal key never gives less:
`Claims.Allows(FeatureDevices)` is true for every personal key, whatever its
feature list says, and the limit is the larger of 100 and a number, should a key
ever carry one.

A literal 0 equals an absent claim. Older nodes ignore the claim, so the portal
may be deployed first. The claim and the feature ship in the same kudurru
release; otherwise a node would grant the feature without a number. The
feature is left out of the provider entitlement profile (v1), or a rolling
upgrade would fence the OIDC providers of followers.

### 10.2 Counting

`active` and `disabled` devices of both kinds count, whoever created them.
Disabled devices count because disabling would otherwise be a way to swap
seats. Pending devices and tokens do not count. On SQLite the count and the
creation are one writer transaction with the license pinned by a commit check;
on Kubernetes two replicas at the same moment can end one over.

### 10.3 What each state allows

| Operation | Valid or in grace | Lapsed, removed, or without a number |
|---|---|---|
| DNS of an enrolled device with its policy | yes | yes |
| Config, status, rotation, leaving | yes | yes |
| Every read, fleet status included | yes | yes |
| Edit, disable, enable, revoke; delete a token | yes | yes |
| Enroll an existing device again with a token made for it | yes | yes |
| Create a token | yes, also when the number is used up | 402 |
| Enroll without approval, approve, activate, create a profile | while a seat is free | 402 |
| Enroll with approval, start a browser enrollment (the device is pending) | yes, within the limits of 4.1 | 402 |

A lower number than the devices in use changes nothing for them. The number of
devices never triggers the node-limit behavior. An administrator's 402 names
the numbers and the way out; the agent's does not (5.9.2).

Over the node limit, which is also what a cluster with a lapsed key looks like,
the API refuses configuration writes with 402. An administrator must still be
able to cut off a stolen laptop, so these exact operations stay open:
`DELETE /devices/{id}`, `DELETE /devices/own/{id}`,
`DELETE /devices/tokens/{id}`, `PATCH /devices/{id}`, `POST /devices/batch` and
`POST /devices/tokens`. The handlers of the last three check the node limit
themselves for everything but disabling and revoking, and for a token unless it
names an existing device. `PUT /license` stays open as well, because a new key ends
this state. Approval is not exempt. The enrollment handler, which
the node-limit middleware never sees, checks it whenever a new seat is taken.

### 10.4 Where the numbers appear

`GET /license` gains `devices` (the limit; 0 means none), `devicesInUse` and
`devicesOverLimit`; `overLimit` keeps meaning nodes. Messages:
`DevicesOverLimit` (more in use than licensed) and `DevicesNotLicensed`
(devices exist and the license covers none). `kudurru license status` prints
the number. The reply of `PUT /license` is the same object.

### 10.5 Portal and sales

The [license portal](../license-server/README.md) signs the claim, shows a
"Managed devices" field for every plan but personal (10.1), and adds Licensed Devices and a device fee per year to
Order Forms. The fee has no default, placeholder, suggestion or list price; a
form with devices cannot be sent while it is empty. It also cannot be sent
while the address of the device terms is not set, because the agreement in
force defines neither a device nor the right to install software on end-user
machines. The draft for counsel is `dev-docs/device-agent-legal-draft.md`; the
license texts themselves are not edited by this work.

## 11. Agent architecture

### 11.1 Shape

One small Go service per operating system, separate from the server binary, in
the same module. `CGO_ENABLED=0` everywhere except the later macOS bridge.
Budget: 12,000,000 bytes per binary; probe builds had 5.6 to 6.4 MB.

```text
ee/agent/
  cmd/kudurru-agent/        main and service host
  cmd/kudurru-agent-tray/   main: icon and menu; a window on Windows and macOS
  cli/                      commands, texts, output
  engine/                   run loop, state, health, race, enroll, config, status,
                            portal, trusted networks, steering and its proof, doctor
  pin/                      the trust rule of 5.5
  stub/                     loopback listener, routing, caches, forwarder, NAT64
  store/                    files, journal, managed policy
  ipc/                      protocol, server, client, transports
  platform/                 the operating system interface, findings
  platform/fake/            an operating system in memory, for tests
  platform/desktop/         what the adapters share: event collection, the watchdog
  platform/oslinux/ oswin/ osdarwin/
  agenttest/                a fake server that speaks internal/deviceproto
  e2e/                      the real server and the real agent together (16.1)
  systemtest/               the test on a real Windows or macOS (16.2)
  packaging/                linux/, windows/, mdm/
  macos/                    later: Swift app, system extension, bridge
```

From this repository the agent imports only `ee/agent/...`,
`internal/deviceproto`, `internal/devicecred` and `internal/version`; the
server never imports `ee/agent`. A Go test holds both rules for all three
operating systems and holds third-party modules to a reviewed list:
`miekg/dns`, `golang.org/x/sys`, `golang.org/x/net`, `godbus/dbus/v5`,
`Microsoft/go-winio`, `tailscale/wf` with `go4.org/netipx`,
`fyne.io/systray` for the Linux tray, and `ebitengine/purego` for the macOS one,
which calls AppKit without cgo. No third-party source file is copied.
GPL and EUPL code is neither copied nor ported.

The DoH client is the agent's own, on `net/http` with HTTP/2. The feasibility
study suggested the dnsproxy library; the own client halves the binary and
gives exact control over pin, race and breaker. DoH3 is left out of the first
version (17); a connection seam lets it in later.

The core knows the operating system only through one interface: read the
network (links, resolvers, VPN domains), deliver change events, `Steer` the
system to the stub, `Release` it, flush the DNS cache, open a socket on a given
link that is exempt from steering, seal and open secrets, read the machine ID,
and list findings. `engine` and `stub` have no build tags and start no
processes.

### 11.2 State

The state is a pure function of its inputs, so every combination is a table
test. The first matching row wins:

| # | Condition | State | Queries go to | Steered |
|---|---|---|---|---|
| 1 | Not enrolled | `unenrolled` | network | no |
| 2 | Approval or browser sign-in outstanding | `pending` | network | no |
| 3 | Removal confirmed (5.8) | `revoked` | network | no |
| 4 | Pause running | `paused` | network | yes |
| 5 | Trusted network proven, and it has DNS | `trusted` | network | yes |
| 6 | Server usable, but system queries do not arrive at the stub | `bypassed` | server | yes |
| 7 | Server usable | `protected` | server | yes |
| 8 | No connection attempt finished since start, wake or network change | `starting` | held, at most 1.5 s | yes |
| 9 | Sign-in page seen, the network has DNS, and the group is open or its window is still running | `portal` | network | yes |
| 10 | Group closed, or no network DNS | `blocked` | expired answers up to 24 hours old, else SERVFAIL | yes |
| 11 | Otherwise | `degraded` | network, unfiltered | yes |

Steering stays on in all states from 4 to 11 and the stub forwards, because
changing the system's DNS on every interruption is slow and breaks other
software. The first steering happens only after enrollment, approval and one
successful connection, so a bad link never costs anybody their DNS.

Entering `protected` from a state that used the network drops the network cache
and flushes the system's. A pause is stored as an end time and cut to the
group's limit, so neither a restart nor a clock set backward extends it.

### 11.3 What the user sees

| State | `protection` | Color | Sentence |
|---|---|---|---|
| `protected` | `protected` | green | "Protected by dns1." |
| `trusted` | `trusted_network` | green | "This network (office) protects you." |
| `starting` | not sent | gray | "Connecting…" |
| `degraded` | `unprotected` | yellow | "Not protected: your server cannot be reached. This network's DNS is in use." |
| `portal` | `portal` | yellow | "This network wants you to sign in. Protection returns afterwards." |
| `bypassed` | `unprotected` | yellow | "Another program (name) handles DNS." |
| `blocked` | `blocked` | red | "Internet names are blocked until your server can be reached." or "No network." |
| `paused` | `paused` | gray | "Paused until 14:30." |
| `pending` | not sent | gray | "Waiting for approval by an administrator." or, until the code was entered, "Sign in: (address), code (code)." The address opens in the user's own browser after a click (11.10) |
| `revoked`, `unenrolled` | not sent | gray | "This computer is not connected to a server." |

Changes other than a pause are held back for 3 seconds. Notifications: leaving
and returning to protection, sign-in page, approval, revocation; at most one
per state and network in 10 minutes. When every endpoint has the scope `lan`
and none answers, the reason is `lan_only`: one notification per network, no
more. Away from the networks in which the server answered before, that is so also when
another machine answers at the address with its own key. macOS shows no
notifications yet (17).

**The window** of Windows and macOS shows what `kudurru-agent status` prints: the
sentence with its color, since when, the name of this computer, the server's
address, what the server records while names go to it, and the administrator's notice. It has a button
for everything that a person without administrator rights may do: sign in, open
the page of the network, pause for a time up to the group's limit, end the
pause, and check the connection, with each finding of `doctor` and what to do
about it. In a protected group it asks for the removal code before a pause; the
menu has no place for one and offers no pause there. A computer without a server
gets three steps and **Connect to a server…** (11.10, rule 7). There are no
settings in it: the group decides them on the server.

Content, order and layout are decided once, in `window.go`, which knows no
system and is tested without a desktop. `window_windows.go` and
`window_darwin.go` draw the pieces with the system's own controls, so keyboard,
screen reader, large print and dark mode (macOS) come from the system. Both are
in the one program `kudurru-agent-tray`. Without an argument it opens the
window, also that of the instance that already runs; with `icon`, which is how
the system starts it at a login, only the icon.

### 11.4 Queries

The stub listens on UDP and TCP `127.0.0.55:53` and falls back to another free
address of `127.0.0.0/8`; macOS has `127.0.0.1` only. At most 512 queries run at
once; equal questions share one exchange. Block reasons (EDE) from the server
pass through. Names are routed by the first match:

| # | Names | Way |
|---|---|---|
| 1 | `*.probe.kudurru-agent.internal.` | Answered by the stub (11.7) |
| 2 | The group's `internalDomains` | A VPN link that lists the suffix, else any VPN link, else another link that lists it, else the default link. A name that starts with `wpad` only over a VPN link, else by rule 4 |
| 3 | Suffixes announced by a VPN link | That link |
| 4 | `wpad` as the first label | The server, never the network; NXDOMAIN while the server is not in use. A stranger's network could otherwise set a proxy for the machine |
| 5 | Private names: single labels, `lan`, `home`, `home.arpa`, `internal`, `intranet`, `private`, `corp`, `localdomain`, `local`, the network's own suffix when it is one of these, reverse zones of private addresses | The server when its endpoint has scope `lan` or the group is closed, else the default link |
| 6 | A compiled-in list of time servers | The network, while the server is not in use |
| 7 | Everything else | By state (11.2) |

A VPN that claims all names does not win over the server; it is reported as a
finding. A network that announces a public suffix such as `com` as its own does
not get those names. In rule 2 the VPN comes first, because a DHCP server in a
hotel can announce the company's suffix too. Without a VPN these names do go to
the hotel's DNS, in a closed group as well; the group page says "List only names
that are useless without the VPN or the office network". Rule 6 exists because a
wrong clock breaks `webpki` endpoints and the correct time needs DNS; the server
cannot extend the list, because each entry is a small hole in fail-closed.

Server answers are cached at most 60 seconds (negative 30), so policy changes
show quickly; a changed config tag empties the cache. Network answers are
cached 10 seconds at most and separately. Caches live in memory; no query name
is ever written to disk. On IPv6-only networks the stub learns the NAT64 prefix
and synthesizes AAAA answers itself, because the owner's server cannot know it.

### 11.5 Reaching the server

- **Race.** Endpoints start 150 ms apart in the config's order, or as soon as
  the earlier ones failed; the one that won last on this network goes first. At
  most 4 addresses per endpoint, IPv6 and IPv4 alternating 100 ms apart. Of these
  at most 1 is a remembered address while the name can be resolved; the fresh
  answers have the other places. The winner has finished TCP, trust (5.5) and the
  probe (5.7). After a network change the losers finish too and fill `endpoints`
  of the status report. The error of an endpoint is that of an address which this
  network has a way to: on a network without IPv6, the unreachable IPv6 address says
  nothing about the server.
- **Slow lines.** An address has 1.5 s in a race that a query waits for, and 6 s
  in one that nobody waits for: after a start, a wake or a network change, in the
  background, and during an enrollment. Such a patient race lasts at most 8 s. A
  satellite with a round trip of 700 ms needs that. It holds up nobody: the next
  address and the next endpoint start as early as in a quick race, a fast address
  wins at once, and a query whose connection has died meanwhile gets a race of its
  own after 3 s. After the same 3 s the fail mode decides about queries, as after a
  failed race. People read "Not protected" another 3 s later, and until then
  `starting`, because the race may still be won.
- **Server name.** The agent is the system's resolver and must not ask itself.
  It uses `addresses`, the last 8 addresses that worked, and in parallel the
  current network's resolvers for that one name. A forged answer fails the
  trust check. The remembered addresses start at once and help where the
  network's resolver is broken; they never keep out the fresh answer, or a home
  connection with a new public address would stay unreachable until the old
  ones are forgotten. One that failed the trust check is forgotten. A name whose
  record has expired is looked up again before each background retry.
- **Breaker.** One query waits at most `clamp(4 × round trip, 300 ms, 1 s)`
  before all waiting queries share one check of the connection. A slow
  connection is kept. A dead one is replaced by one new race; if that fails the
  breaker opens, all waiting queries take the way of the new state, and later
  queries do not wait at all. A query never lasts longer than 4 s. Retries run
  in the background after 1, 2, 4 … 30 s, and at once on a network change, wake
  or user request.
- **Flapping.** After 3 openings within 5 minutes on one network the server
  counts as usable only after two good races 5 s apart. Another network starts the
  count anew: how bad the last one was says nothing about it.
- **Which network.** A network is known by the gateway of its default route, the
  gateway's hardware address and its DHCP server. On an IPv6-only network with
  464XLAT, such as a phone's hotspot, the IPv4 gateway is an address of
  `192.0.0.0/29` on every network; there the IPv6 router counts instead, and on
  macOS the DHCPv6 server when there is no DHCPv4 server.
- **Server far away.** After ten failures in a row the pause is 5 minutes where
  success is not expected: every endpoint has the scope `lan` and none of them has
  ever answered on this network, or the server refuses the device. It never
  outlasts the 5 minutes of 5.8 after which a removal is believed.
- **Idle.** Connections close after 4 minutes without use, before the server's
  5. There are no keepalives, which would wake the radio.

### 11.6 Sign-in pages and trusted networks

When a race failed and a default route exists, the agent fetches the address
that the operating system itself uses for its connectivity check, once, over
HTTP, through the network's resolvers. It reads at most 64 KiB, follows no
redirect, runs nothing and keeps no text of the page. A different answer means a
sign-in page. The `Date` of a genuine answer, plus its `Age` when a cache
answers (Apple's has days of it), tells whether the computer's clock is wrong.
The page itself opens only in the user's browser. Open groups need no limit, the
network's DNS is in use anyway. Closed groups allow the network's DNS for
`portalBypass`, at most 3 times per network in 24 hours, and every
window is reported as a gap. A hostile network can fake a sign-in page and gain
that window; that is why it is bounded and reported.

A trusted network proves itself with a TLS handshake: the host of `url`,
resolved by that network, presents the key in `spki`. The result holds until
the next network change or for 15 minutes. The key proves the host, not the
place: if `url` can be reached from the Internet, any network can pass the
handshake on to it and would count as trusted. The host must therefore answer
only inside the trusted network. The group page says so next to the field. The
API refuses the host of one of the server's own endpoints, in both writes that
could bring the two together: that of the client group and that of
`devices.endpoints`. What comes from files, `kubectl` or the chart is not checked
against it.

### 11.7 Is DNS really steered?

The agent asks the system's resolver for a random name under
`probe.kudurru-agent.internal.` and watches whether the query arrives at the
stub: after steering, on network changes, and every 60 seconds. Two misses:
steer again, at most 5 repairs in 10 minutes, and show `bypassed` with the name
of the program that owns DNS.

### 11.8 Files, local policy, control

| | Linux | Windows | macOS |
|---|---|---|---|
| State folder | `/var/lib/kudurru-agent`, 0700 root | `%ProgramData%\Kudurru Agent`, SYSTEM and Administrators only | `/Library/Application Support/Kudurru Agent`, 0700 root |
| Secret at rest | File mode 0600 | DPAPI, machine scope | File mode 0600; system keychain in the extension |
| Machine ID | `/etc/machine-id` | `MachineGuid` | `IOPlatformUUID` |
| Managed policy | `/etc/kudurru-agent/managed.json` | `HKLM\SOFTWARE\Policies\Kudurru\Agent` | Managed preferences `io.kudurru.agent` |
| Control | `/run/kudurru-agent/status.sock` 0666, `admin.sock` 0600 | Named pipes `status` and `admin` under `ProtectedPrefix\Administrators\KudurruAgent` | `/var/run/kudurru-agent/` like Linux |

| File | Content |
|---|---|
| `secret.bin`, `secret.good.bin` | The enrollment with its credential, sealed, and a copy |
| `pending.bin` | An enrollment that has not ended, sealed |
| `config.json`, `config.good.json`, `config.prev.json` | The settings of the server, a copy, and the settings before them |
| `state.json` | What the agent remembers: crashes, a pause, the end of a rest after crashes (`steerHold`), whether strict mode was on (`strict`), networks by hash, server addresses that worked, gaps |
| `journal.json`, `journal.damaged.json` | What has to be undone, and one that could not be read |

Every file is written to a temporary file, synced and renamed. A copy is written
after the file itself, so one of the two is always whole. When both copies of the
settings are damaged, the agent does not know whether its group is closed. It
then behaves as in a closed group, keeps strict mode when it was on, shows the
finding `config_lost`, and fetches the settings at once. A damaged file must never
open a closed group.

Every change to the system is written to a journal with the previous value
before it is made. `Release` undoes the journal in reverse and works offline, in
a new process and after a crash. It restores only what still holds the agent's
value. Without a journal it finds the agent's changes by their names; a damaged
journal is set aside and a new one begins. What is lost then is what other
settings were before, where no second copy of them exists: on Linux the domains of
other links, until their network changes. A copied disk is noticed by the machine
ID; the copy does not use the credential, so two laptops never share an identity.

Managed policy keys: `EnrollmentLink`, `AllowPause`, `MaxPauseMinutes`,
`HideTray`, `LogLevel`. The stricter of managed policy and server config wins.
No key loosens the server's config or changes the server after enrollment.

A standard user can read the status, pause within the limit, resume, ask for a
new check and run the diagnosis. The limit is the length of one pause; he may
start another one, and every pause is reported as a gap. A group that does not
want this sets `maxPause` to 0. Enroll, leave, stop, trace and the diagnosis
bundle need administrator rights through the operating system's access control.
There is no localhost TCP port, because any web page could reach it.

```text
kudurru-agent install [--preview] [--link @FILE | -] [--yes] [--name NAME]
kudurru-agent enroll - | @FILE | --clipboard | LINK  [--yes] [--replace] [--code CODE] [--name NAME] [--wait 1m]
kudurru-agent status [--json] [--watch]     exit 0 protected or trusted, 3 other, 4 not running
kudurru-agent pause [MINUTES] [--code CODE]
kudurru-agent resume
kudurru-agent doctor [--json] [--bundle FILE] [--trace 2m]
kudurru-agent uninstall [--code CODE] [--keep-state]
kudurru-agent restore [--code CODE]         undo the journal without the service (11.9)
kudurru-agent run | version
```

`enroll` shows the server's addresses and the start of its pin and asks before
it goes on. The answer is read from the terminal, also when the link comes from
standard input; without a terminal it needs `--yes`. White space and a byte
order mark around the link are ignored. A link given as an argument works and
prints a warning, because every local user can read it in the process list.
Enrolling again at the same server with a live credential keeps the enrollment
and exits 0, so management tools may repeat it; with a refused
credential the link repairs the device. Another server needs `--replace`, and
the old enrollment stays in use until the new one is active; leaving a protected
group this way also needs `--code`. The instance in a link does not make it the
same server, because it is no secret (5.9.1): the link must have a pin of the
present settings, or the origin of a present `webpki` endpoint. The stored
credential goes only to what fits in this way, and without `--replace` the
enrollment uses nothing else of the link. A server whose key was replaced without
an overlap (7.2) therefore counts as another one. The exit codes of all commands are 0 for
success, 1 for a failure, 2 for wrong use, 3 for "not protected" or "not finished
yet", and 4 when the service does not run. `doctor` checks
from the service to the browser's own DNS setting and ends with one sentence
and one fix. Logs hold server addresses and never a query name, credential,
token, link or Wi-Fi name; a diagnosis bundle is written locally and sent
nowhere.

### 11.9 When something breaks

| Event | Open group | Closed group |
|---|---|---|
| Process killed | Restart after 1 s; no DNS for that second, on Linux with systemd-resolved the network's DNS | Restart after 1 s, no DNS meanwhile |
| 5 crashes within 3 minutes | Start with `Release`, steer again after 5 minutes. Another crash does not end that rest, a clean restart of the service does | Keep trying |
| Reboot with a broken agent | Network DNS; on Windows after **Restart**, not after "Shut down" with fast startup (12); on macOS only after `kudurru-agent restore` | No DNS until `kudurru-agent restore` as administrator; Linux with systemd-resolved: network DNS |
| Service stopped by an administrator | DNS as before the installation | No names until the service starts, or `kudurru-agent restore`: a stop must not be a way around the group |
| Uninstall | DNS as before the installation | The same |
| Power cut while steering | Journal completed or undone at start | The same |

The window is 3 minutes because an agent that hangs lives for up to 30 seconds
until the watchdog ends it. A service that ends itself because a control endpoint
has failed counts as a crash, too: nobody asked for that end.

`strict` blocks UDP and TCP to ports 53 and 853 of other servers for everything
but the agent. `protected` asks for the removal code on pause, leave, stop and
uninstall. It covers the agent's own commands and its packages. An administrator
can still stop the service with the tools of the operating system; that is
reported as `service_stopped` (3.2). An installer that runs as the system
account, which is MDM, may remove a protected agent without the code. The Linux
package removal never blocks, because a half-removed package is worse; it
reports.

### 11.10 Rules for the privileged part

The service runs with the highest rights of the machine and takes input from
three sides that have fewer: the local user, the network and the server. A
mistake here would turn a DNS filter into a way to take over the laptop. These
rules hold on every system, and each has a test (16.1, 16.2).

1. **Program.** The binary that the service starts, its folder and every folder
   above it can be written only by root, or by SYSTEM, Administrators and
   TrustedInstaller. `install` copies the binary into
   `%ProgramFiles%\Kudurru Agent`, `/Library/Kudurru Agent` or
   `/opt/kudurru-agent/bin`, checks owner and rights up to the root of the disk,
   and refuses to register the service otherwise. It never registers the file it
   was started from: a download folder, or one that a package manager gave to
   the user, can be changed by him.
2. **State folder.** On Windows every user may create folders in
   `%ProgramData%`. Setup refuses a folder that is a reparse point or not owned
   by SYSTEM or Administrators, sets owner and access list before it writes the
   first file, and opens files without following links. The other systems use
   folders that only root can create.
3. **Paths of callers.** The service never opens, writes, runs or loads a path
   that a caller of its control endpoints names. `enroll @FILE` is read and
   `doctor --bundle FILE` is written by the command, with the rights of whoever
   started it; the bytes cross the endpoint.
4. **Other programs.** The service starts only a fixed list of programs of the
   operating system, by absolute path, with an argument list and an empty
   environment, never through a shell. What `enroll --clipboard` starts on macOS
   follows the same rule. The icon uses absolute paths as well; the only shell is
   the one of the constant text in rule 7. Windows libraries are loaded only from
   the system folder. The restore script on Linux copies saved bytes back; it
   never sources or evaluates the journal.
5. **Foreign values.** Names, addresses and suffixes from the server, DHCP or a
   VPN are parsed as DNS names or addresses before they reach a configuration
   file, the registry, D-Bus or a program's arguments. A value that does not
   parse is dropped.
6. **Installer.** A user may start the repair of an installed MSI package
   without administrator rights, and the repair runs as SYSTEM. The custom
   actions therefore run only on the first installation, an upgrade and a
   removal, never on a repair or a change. The properties of 15.2 count only in
   an installation that an administrator or the system account started. No
   custom action opens a window.
7. **Elevation from the icon.** The status icon runs as the user and passes no
   link to a program with more rights. **Connect to a server…** starts
   `kudurru-agent enroll --clipboard` with administrator rights; that process
   reads the clipboard once, shows server address and key in a message box of
   its own, and asks. What the administrator confirms is what is used. On macOS
   the icon starts it with `osascript` and `with administrator privileges`, a
   constant text without a value in it. macOS runs it outside of the person's
   session, where there is no clipboard and no screen. So it starts `pbpaste` and
   the question in the session of the person who owns `/dev/console`, with that
   person's rights (`launchctl asuser` and `sudo -u`). Only a clear "Yes" counts;
   "No" is the default. That person's other programs could answer the question,
   as they could type into any window of that session, but only after the
   administrator's password.
8. **Browser.** The service never opens one. A sign-in address from the server
   must be https; the user's own process shows it as text and opens it after a
   click, as an argument to the system's URL opener and never through a shell.
9. **Foreign text.** The notice, messages, names and node names from a server
   are plain text with a length limit. Control characters, terminal escape
   sequences included, and direction marks are removed; markup is escaped where
   the display interprets it.
10. **Managed policy.** On Linux and macOS a policy file counts only when root
    owns it, nobody else can write to it and it is not a link. It holds a token,
    so its mode should be 0600; `doctor` warns when others can read it.
11. **Control endpoints.** The caller is identified by the operating system, not
    by the message. Sizes, connections and changes per minute are limited per
    user, so that one user cannot block the icon of another.

## 12. Windows

- Service `KudurruAgent`, LocalSystem, automatic start, and a self-check every 5
  seconds that ends the process after three failures in a row. Windows starts it
  again after 1 second, from the sixth failure of a day after 5 seconds. The
  pauses stay short, because the agent has to live to count its crashes (11.9) and
  because nobody holds its port in between.
- Windows Server: `install` and the MSI refuse one before they write anything,
  unless they are told to go on (`--allow-server`, `ALLOW_SERVER=1`), because the
  agent changes DNS for every service and user of the machine.
- Steering: one Name Resolution Policy Table (NRPT) rule for all names with the
  stub as server, under a fixed key. In an open group the key is volatile, so a
  restart clears it even if the agent never starts again. "Shut down" with fast
  startup keeps the registry in memory and with it the key. In a closed
  group it is permanent. When Group Policy already holds rules of others,
  Windows ignores the local table; the rule is then written there as well. A
  foreign rule for all names is never overwritten: finding
  `nrpt_foreign_catchall`, state `bypassed`.
- The DNS client keeps the rules in its memory. It reads them again after the
  message `PARAMCHANGE`, but not while the key of the Group Policy exists, even an
  empty one: then only the notification that the Group Policy has changed counts
  (`GenerateGPNotification`), and Windows takes that from the system account only.
  Without it, a removed rule stays in use until the next restart and every name
  goes to a program that does not run. The service sends it. `restore` and
  `uninstall`, which an administrator runs, rename that key for one second and
  send `PARAMCHANGE` meanwhile; the client then uses the rules of others from the
  Group Policy again after its next change or a restart. Every look at the rules
  first gives a key back that a killed command has left with the other name; when
  Group Policy has written its rules anew since, those count. `gpupdate /force` had
  no effect. All this was seen on Windows Server 2025, and the system test proves it.
- Windows Filtering Platform: permits for loopback port 53, so that a VPN's
  "block outside DNS" does not cut the stub off, and the blocks of strict mode.
  The exemption for the agent needs both its file and the LocalSystem account:
  any user can start the same file. The filters are dynamic and vanish with the
  process. No driver.
- Changes of addresses, routes, adapters and power state arrive as events.
- Windows has no privileged ports: any user's program can take port 53 of a
  loopback address while the agent is not running, and would then answer DNS for
  every account of the machine. The stub therefore binds exclusively. If its
  address is taken, it first removes its rule, then takes another address of
  `127.0.0.0/8` and points the rule there; it never points a rule at a port that
  it does not hold. It reports `port53_busy` with the program's name, and steers
  nothing if no address is free. What remains is the second in which a crashed
  service restarts.
- Tray program `kudurru-agent-tray.exe` per user, own code on the Windows API,
  no GUI toolkit: an icon with a menu, and a window (11.3). A click on the icon
  opens the window, a right click the menu. Windows starts the program at a
  sign-in with the argument `icon`, the Start menu without one. **Connect to a
  server…** starts the enrollment with administrator rights (11.10, rule 7).

The system test proves the service, the rule, the permits, strict mode and the change
of the address on Windows Server 2025, with a firewall block of port 53 in the place
of a VPN (16.4). Not proven there: the tray program on a desktop that somebody sees, and
the events of real adapters and of sleep. A restart and a real VPN with a full tunnel are still to be tried (16.3).

## 13. Linux

- With systemd-resolved: a link `kudurru0` with the stub as DNS server and the
  domain `~.`. In an open group it is a TUN device that is not persistent and
  whose file descriptor the agent holds. When the process dies, even by SIGKILL,
  the kernel removes the link and the network's DNS works at once. In a closed
  group that would open the way to the network, so there the link is of the kind
  `dummy`, which outlasts a crash but not a reboot. A kernel without that driver
  gets the TUN device and the finding `opens_in_crash`.
- systemd-resolved prefers a longer domain of another link to `~.`. The agent takes
  such domains away, with the previous values in the journal, and marks the link
  with `~taken.kudurru-agent.internal`. Domains that 11.4 sends to a link stay
  there, except in strict mode: the packet filter would stop systemd-resolved, so
  the stub asks those servers itself. The agent looks for changes once a second.
  Until it has taken a new `~.`, systemd-resolved asks that link as well; strict
  mode has no such gap. A link of systemd-networkd refuses the change: finding
  `networkd_domains`.
- Without it, or when `/etc/resolv.conf` is not resolved's stub file: the agent
  owns `/etc/resolv.conf`. The original is in the journal, in the state folder for
  the restore script, and as a comment in the agent's own file, so even a deleted
  state folder does not leave the machine without DNS. Foreign writes are read as
  the new network's resolvers, and the agent puts its own back, at most 5 times a
  minute; then it reports `resolvconf_fight` with the name of the program. When
  systemd-resolved goes away, the agent waits 10 seconds before it takes the file,
  because that is mostly a restart.
- A udev rule and a `.network` file keep NetworkManager and systemd-networkd away
  from `kudurru0`.
- Unit `kudurru-agent.service`: `Type=notify`, restart after 1 second, watchdog,
  only `CAP_NET_ADMIN` and `CAP_NET_BIND_SERVICE`, read-only file system except
  its state and `/etc`. A POSIX shell script restores DNS on stop without the
  binary. Readiness never waits for the network, or it would delay the boot.
- Strict mode: one nftables table, `inet kudurru_agent`, replaced as a whole.
  Without nft: `strict_unavailable`, status `failed`. In a closed group the table
  lasts over a crash until the agent runs again, a reboot, `restore` or the
  removal.
- Findings of Linux: `opens_in_crash`, `networkd_domains`, `resolvconf_fight`,
  `resolved_catchall` (the settings of systemd-resolved send every name to servers
  of their own as well), `tunnel_missing` (no `/dev/net/tun`, so only programs that
  read `/etc/resolv.conf` reach the stub) and `strict_unavailable`.
- Limits, stated in the documentation: a closed group with systemd-resolved
  survives a crash and not a reboot with a broken agent; containers and virtual
  machines keep the network's DNS; GNOME without the AppIndicator extension
  shows no icon, notifications and `kudurru-agent status` still work.

## 14. macOS

### 14.1 Preview, in the first release

The same Go binary as a launchd daemon with the stub on `127.0.0.1:53`. It sets
the DNS server of each active network service and restores the previous values
from the journal. While it does, macOS shows only the stub, so the network's own
servers come from the DHCPv4 lease, DHCPv6 and the router advertisement
(`ipconfig getpacket`, `getv6packet`, `getra`); a link-local server is asked with
its link as the zone. Installed with `kudurru-agent install --preview`, which says:
"Preview: for testing, not for managed computers." The program goes to
`/Library/Kudurru Agent`, not to `/usr/local`, which belongs to the user on many
Macs. Known gaps: a VPN's own DNS wins, no strict mode, no notifications, no
installer. On the runner
(macOS 15) the program of a normal user could not listen on `127.0.0.1:53`, but
on port 53 of all addresses it could. Such a program may answer in the second
between a crash of the agent and its next start.

`install` also makes an application from `kudurru-agent-tray`, which the archive
holds beside the agent:

| Place | What |
|---|---|
| `/Library/Kudurru Agent/Kudurru Agent.app` | The application: the program, an `Info.plist` and the icon. Only root can change it, because launchd starts it for every user (11.10, rule 1). The program is copied only when it is a regular file of the same owner as the agent beside it |
| `/Library/LaunchAgents/io.kudurru.agent.icon.plist` | Starts it with `icon` at each login. `install` starts it at once for the person at the screen |
| `/Applications/Kudurru Agent.app` | A link to it, so that people find it in the Finder. `install` leaves alone what is there already. Spotlight does not find a link |

It has an icon in the menu bar and none in the Dock (`LSUIElement`). A failure
of this part is a warning: the service protects without it. `uninstall` removes
all three. The application is not signed; its program has only the ad-hoc
signature that Go writes for Apple silicon.

### 14.2 Product, deferred

A signed and notarized package with the menu bar app of 14.1 or one in Swift, and a
system extension (`NEDNSProxyProvider`) that hosts the Go core through a C bridge, for macOS 15
and later. The system hands DNS flows to the extension; there is no loopback
listener. Bundle IDs `io.kudurru.agent` and `io.kudurru.agent.dnsproxy`. It
needs the Apple developer account of Kudurru Security, LLC, the DNS proxy
entitlement and a real Mac: an extension cannot be activated on a hosted
runner. The first task is a spike on four questions: the control socket of the
extension, behavior under iCloud Private Relay, a silent update of the
extension, and another DNS proxy on the same machine.

## 15. Packaging and signing

### 15.1 Artifacts

The agent shares version and release with the server and is a separate download.
It never comes from the owner's server.

| File | Built by | Signed by |
|---|---|---|
| `kudurru-agent_<version>_<os>_<arch>.tar.gz`, `.zip` for Windows | GoReleaser, build id `kudurru-agent`; the tray is a second id `kudurru-agent-tray` | cosign over `checksums.txt` |
| `kudurru-agent` as `.deb` and `.rpm` for amd64 and arm64, with the usual file names of each format | nfpm in GoReleaser. No apk: there is no OpenRC service file yet | cosign over `checksums.txt` |
| `kudurru-agent_<version>_windows_{x64,arm64}.msi`, with `_unsigned` before the ending until signing is on (15.3) | `agent-installers.yml`: wixl on Linux, from the programs of the release | Azure Artifact Signing through jsign; cosign over `checksums-installers.txt` |
| `kudurru-agent_<version>_macos.pkg` (later) | Apple's tools on a macOS runner | Developer ID, notarized |

Installing a package starts an idle service and changes no DNS setting; only
enrollment does. Removing it restores the settings. A deb or rpm on a machine with
`kudurru-agent install` takes over: it removes that copy and its unit and keeps
the enrollment.

Releases are immutable: GitHub takes no more files once one is published. So
`publish.yml` makes a draft with all archives, deb and rpm, and hands the Windows
programs to `agent-installers.yml` as an artifact of the run. That checks their
signature, builds the MSI files and adds them to the draft. The last job,
`publish-release`, publishes the draft when it is complete (D450). The installers
have a list of checksums of their own, `checksums-installers.txt`, whose signature
carries the identity of `agent-installers.yml` and not that of `publish.yml`.

### 15.2 MSI

Per machine, no dialogs, fixed upgrade code, upgrades keep the enrollment.
Properties: `ENROLL_LINK`, `REENROLL=1`, `HIDE_TRAY=1`, `ALLOW_SERVER=1`,
`REMOVAL_CODE`. The installer does not use the network; the service enrolls.
`HIDE_TRAY` and `ALLOW_SERVER` are remembered in `HKLM\SOFTWARE\Kudurru\Agent`, so
an upgrade need not repeat them. A Start menu entry opens the window and with it
the icon at once after an installation; by itself the icon comes with the next
sign-in, without the window. The package cannot be
advertised (`AllowAdvertise="no"`): `msiexec /i … ADVERTISE=ALL` would take the
service away from an installed agent without any action, so without the code and
with DNS still pointing at the agent. With the attribute Windows makes a complete
removal of it, with the actions and the code of one.

The custom actions follow rule 6 of 11.10: the action that installs has the
condition `NOT Installed AND NOT REMOVE`, so a repair (`msiexec /fa`) runs
none. A removal has two actions. One run by a person needs the code of a protected
group; one run by the system account, which is Intune or Group Policy, does not
(11.9). Both stand before the service is stopped, so a wrong code stops nothing. No
action ever asks for a code: Windows Installer gives it a console that nobody
sees, so it would wait forever, and every other installation with it. A new link for an installed agent goes through `enroll` or an upgrade with
`REENROLL=1`, or through managed policy when the agent is not enrolled any more.

The build reads all tables of the finished package back and compares them with
`tables.txt`. It fails when an action, its condition or its place differs, or when
`ENROLL_LINK` or `REMOVAL_CODE` would appear in an installer log.

Limits: an administrator can skip the code with an internal property of Windows
Installer, as they can stop any service (3.2). When an installation fails after its
action, the state folder stays with the sealed link, and the next one uses it.

### 15.3 Signing

Publisher in every certificate: "Kudurru Security, LLC", United States.
Windows signing uses short-lived cloud access from the workflow's own identity;
no certificate file exists. The signing jobs run in a protected GitHub
environment that no pull request code can reach, and are skipped until the
repository variable `AGENT_SIGNING_ENABLED` is true. With no credentials the
scripts add `_unsigned` to the file name; with some but not all they fail; the
publish job refuses `_unsigned` files once signing is enabled. Until then the
Windows and macOS files are called preview builds. Linux does not wait.

The environment is `agent-signing`, for the branches `release` and
`release-candidate`, with an approval. It holds five variables and no secret:
`AZURE_TENANT_ID`, `AZURE_CLIENT_ID`, `AZURE_SIGNING_ENDPOINT`,
`AZURE_SIGNING_ACCOUNT` and `AZURE_SIGNING_PROFILE`. In Azure the identity of that
environment gets the right to sign. The server names the installer in its commands
(8.1), so the constant `InstallersSigned` in `ee/devices/installers.go` changes
together with the variable; `publish.yml` stops a release in which the two differ.
The steps are in the
[release checklist](release-checklist.md#the-kudurru-agent).

Before anybody other than the licensor publishes signed binaries, counsel has
to settle that the publisher (Kudurru Security, LLC) holds the right to do so
from the licensor named in the license texts today.

### 15.4 Device management

Text examples with placeholders, no secrets: Intune and Group Policy (MSI with
`ENROLL_LINK`, or the policy key `EnrollmentLink`), Linux configuration tools
(`managed.json` `{"EnrollmentLink":"kdl1_…"}`, owner root, mode 0600), and for
the later macOS product the system extension and DNS proxy payloads. Each
example recommends one token per group with an expiry or approval, because
whoever reads the file can enroll.

### 15.5 Updates

The first version does not update itself. Linux uses the package manager,
Windows MDM or a newer MSI over the old one. The agent asks nobody for
versions; the Devices page shows each device's version. `updateChannel` is
stored and has no effect yet.

## 16. Test plan

### 16.1 Sandbox: any Linux with Docker and root

| What | How |
|---|---|
| Protocol | Test vectors of section 5 on both sides; strict decoding, size limits; fuzzing of bundle, config, credential and DNS parsing |
| Server query path | Verification, tier before every other tier, refusals, limits, edge TLV, no secret in any output, unchanged time and allocations for a query without a device |
| Enrollment | Repetition after a lost reply on standalone, follower and Kubernetes (envtest); 20 parallel enrollments at a limit of 5 give exactly 5; every row of 10.3 |
| Agent core | State table, breaker, race, pins, routing, caches, sign-in budget; kill after every journal step, then `Release` gives the original; the whole agent on the fake system against `agenttest` |
| Agent and server together | `hack/agent-server-e2e.sh` (`ee/agent/e2e`): real binaries, LAN and public endpoint in network namespaces of a container, drop, reject, delay and forgotten NAT with nftables; revoke on an open connection; encryption key rotation; an agent one format older and newer; a cluster, static nodes and a live dnsdist edge |
| Server in its production container | `test/e2e/devices-container.sh`: read-only root, no capability, curl in place of the agent |
| Linux system | `hack/agent-linux-e2e.sh`: a link with systemd-resolved, `/etc/resolv.conf` as a file and as a mount, strict rules, `kill -9`, a full disk; the unit, its sandbox and the watchdog on a machine with systemd |
| Privileged part | Every rule of 11.10 that Linux has: a program folder others can write, links in state and policy files, hostile suffixes from DHCP and the server, terminal escapes in the notice, no link in `/proc/*/cmdline` or the sudo log, IPC as another user; MSI conditions read back |
| Unwanted trust | An endpoint that ignores the credential, an old edge, a relayed trusted network, a changed public address with 8 remembered ones, a rotation that is not due, a malformed credential at the edge, full pending places |
| Edge | Header credential through a live dnsdist on DoH and DoH3, both config formats |
| Build | All targets, size budget, MSI tables, import boundary, licenses |
| Portal, dashboard, website | Their existing suites, golden vectors and node oracle with the new claim, one browser test for a form with devices and one for "Add a device" |

### 16.2 Hosted CI

`agent.yml` has the jobs for the agent on each system, `ci.yml` has `devices-e2e`
for the two sides together, and `packages.yml` tests deb and rpm.

| Runner | What |
|---|---|
| Linux VM | systemd as process 1: sandbox options, watchdog, deb and rpm installation, upgrade and removal with DNS unchanged |
| `windows-2025` | The system test: install the service, enroll against the fake server, resolve through the system, both NRPT stores, volatile key, filters, MSI install, upgrade and removal with and without code, kill, and DNS settings equal before and after. With a second standard user: pipe rights, an MSI repair with a foreign link, a state folder made before the installation, the stub's port taken during a restart, port 53 to a foreign server from a copy of the agent in strict mode |
| `macos-15` | The same for the preview adapter; later the bridge and extension build without activation |

The system test runs only with `KUDURRU_AGENT_SYSTEM_TESTS=1` on a disposable
machine. A path filter keeps these runners off for changes that do not touch
the agent.

### 16.3 Real machines, by hand, before a release leaves preview

Sleep and wake; Wi-Fi with a sign-in page; a phone hotspot with IPv6 only; a
home router with a real port forward; WireGuard, OpenVPN, Tailscale and at
least one corporate VPN in both start orders; a domain-joined Windows machine;
Hyper-V, WSL and Docker Desktop; other endpoint security software; installer
reputation warnings; an MDM installation. For the macOS product also extension
approval and Private Relay.

### 16.4 What has been checked so far

On Linux amd64, December 26, 2026, with the real programs of both sides. The tests
are in `ee/agent/e2e`; each runs in a container of its own, in which network
namespaces are the server, the home router, a café and a network without IPv4.

| Test | What it proves |
|---|---|
| `TestHome` | A server that is not set up, a key, a link, `enroll`; the same policy at home and in the café, although the address belongs to another group there; one row in the query log; another group; disabled and enabled; revoked; added again; removed; no secret in any log or file of either side |
| `TestOutage` | An open and a closed group: packets dropped, connections reset or rejected, connections that a router forgot, the server stopped, killed and back with the next network, the agent started without its server; a network with a sign-in page; the gaps in the report |
| `TestCredentials` | A deleted link, approval, a new credential, a new encryption key with and without the overlap, a link that connects a wiped laptop as the same device, the removal code |
| `TestBrowserEnrollment` | Sign-in with a code, without a secret in the link |
| `TestLicenseLapse` | A key ends while the laptop is enrolled. It resolves, moves, restarts, gets new settings and a new credential, is disabled, enabled, connected again and revoked; another device is refused; a new key works without a restart |
| `TestCluster` | Two SQLite nodes: enrollment through the follower, a change on the primary, either node gone, both without a key, revoked on the primary while it uses the follower |
| `TestStatic` | Two nodes from files without a key: a provisioned credential, either node gone, a node built again, the file taken away |
| `TestEdge` | The dnsdist edge in front, DNS and agent API under two names with certificates that the system trusts; an edge with devices off is never "Protected"; other clients get 403 |
| `TestIPv6Only` | A network without IPv4: once the server has an IPv6 address, once only IPv4 behind NAT64 and DNS64 |
| `TestSlowLine` | A line with a round trip of 700 ms |
| `TestFormats` | Agent and server one protocol format apart, both ways, and a server that dropped the old format |

Measured there: the first name after a loss took at most 1.5 s and the later ones a
few milliseconds. Protection was back 0.1 to 0.4 s after a change of the network and
1 to 6 s without one. A laptop that is revoked while no other endpoint answers
says so after 5 minutes (5.8).

Also run: the agent by itself on Linux with systemd-resolved and with
`/etc/resolv.conf`, in containers and on virtual machines with systemd
(`TestLinux`); deb and rpm (`TestPackage`); the device rule in a live dnsdist 2.1.4
(`TestDevicesLiveDnsdist`); enrollment on Kubernetes against a real API server
(`TestRunServeKubeDevices`, envtest); the dashboard in a browser
(`dashboard/e2e/devices.spec.ts`).

On Windows and macOS, since December 26, 2026, with every change of the agent, on the
virtual machines of GitHub (16.2):

| Test | What it proves |
|---|---|
| `TestWindows`, Windows Server 2025 x64 | Installation, the rights of a normal user, enrollment, the rule, its volatile key, the filters beside a block of port 53, rules of others in the place of the group policy, also one for all names, `restore` while the service does not run, a rule that somebody takes away, a pause, a kill, a crash loop, the port taken by another program, a closed and strict group, the removal code, and DNS settings as before |
| `TestWindowsInstaller`, the same machine | The MSI: installation, a repair with a foreign link, an upgrade, an upgrade that fails, removal with and without a code, what a normal user can do, and no link or code in a log |
| `TestMac`, macOS 15 on Apple silicon | The preview: installation, the application with its link, its icon that launchd starts, its rights and its removal, rights, enrollment, settings that somebody changes, a kill, a crash loop, strict mode refused, the removal code, and DNS settings as before |
| `TestDesktop` of the tray program, both machines | The window with the controls of the system and a stand-in for the service: its texts, a pause with the code, a check, closing and opening it again, and on macOS the icon that a policy hides |

Nobody has looked at the window there. Its look was checked on Linux only, in each
state: the Windows program under Wine and the macOS code on GNUstep. Every message
to AppKit was compared with the declarations of Apple.

**Never run:**

- Windows 10 and 11, Windows on ARM and an Intel Mac; a laptop with Windows or macOS, and
  with it sleep, a restart, a change of the Wi-Fi and a real VPN. The rest of the lists in
  the [release checklist](release-checklist.md#the-kudurru-agent).
- The status icon and the window on a real desktop, on any system, and with them the
  enrollment that starts there.
- Enrollment through Intune, Group Policy or another device management.
- Signing, and `agent-installers.yml`, which starts with a release.
- A real Kubernetes cluster, ingress controller or load balancer in front of a real
  agent.
- A real home router, NAT64 gateway, satellite line or sign-in page; the tests have
  stand-ins.
- arm64: the packages are built, not started. SELinux in enforcing mode.
- An agent during a rolling upgrade of a cluster.

### 16.5 Acceptance gates

A gate is proven by the tests that it names; `TestWindows`, `TestWindowsInstaller` and
`TestMac` run on the machines of 16.4 and the others on Linux. "Open" names what is still
missing.

| Gate | Requirement | State |
|---|---|---|
| DG1 | A home user with a license key adds a laptop with the three steps of 2.1 and without choosing a protocol, port, certificate or group. | Proven by `TestHome` and `dashboard/e2e/devices.spec.ts`. Open: a person with a laptop, on Windows and macOS (the window, `enroll --clipboard`) |
| DG2 | The device keeps its policy at home, on a foreign network and behind an address that is itself an IP, MAC or network match of another group. | Proven by `TestHome`, `TestEdge` and `TestDeviceTierBeatsEveryOther` |
| DG3 | Revoke, disable and a group change apply to the next query after the change reached the node, on an open connection too; a connected follower has it after its next pull. | Proven by `TestHome`, `TestDeviceRevokedOnAnOpenConnection`, `TestCluster` and `TestRunServeDevicesFollower` |
| DG4 | The credential and the token appear in no log, audit event, trace, metric, export, database, process list, diagnosis bundle or installer log, except the token in the command lines of an unattended MSI installation while it runs. | Proven by `TestHome`, `TestCredentials`, `TestNoSecretsAnywhere`, `TestDeviceSecretsAreNotLogged`, `TestLinux` for the process list and the log of `sudo`, and `TestWindowsInstaller` for the log of the installer and the event log, also of an action that fails |
| DG5 | With the server gone, no query after the first waits longer than 1.5 s; protection returns within 5 s after a network event and within 30 s without one. | Proven by `TestOutage` (engine and end to end), `TestIPv6Only`, `TestSlowLine` and `TestSatellite` |
| DG6 | Killing the agent at any point of steering and removal, and a reboot, leaves an open-group machine with working DNS. | Proven by `TestKilled` on Linux, `TestKilledAtEveryStep` for the core and the Windows rules in memory, and `TestLinux`, `TestWindows` and `TestMac` for a kill and a crash loop. Open: a reboot of a real machine on each system |
| DG7 | Every row of 10.3 holds, also over the node limit and on a static node rebuilt after a lapse. An enrolled device resolves, refreshes, reports, rotates and can be revoked without a key. | Proven by `TestLicenseLapse`, `TestCluster`, `TestStatic`, `TestDeviceLicenseMatrix`, `TestOverNodeLimit` and `TestLicenseExemptOps`. An enrolled SQLite cluster counts as one node, so the node limit is proven with a stand-in there ([follow-ups](followups.md)) |
| DG8 | A config from another instance, or with an unknown field, changes nothing. The agent has no code path that runs or downloads anything named by the server. | Proven by `TestWrongInstance`, `TestUnknownFields`, `TestNoSystem`, `TestProgramsOfTheSystem` and `TestAgentImportsAllowlist` |
| DG9 | A standard user cannot lower protection other than by pauses within the limit, and gains no right through the service, its files, its port or its installer. | Proven by `TestStandardUser`, `TestLinux` ("rights of another user"), `TestWindows`, `TestWindowsInstaller` and `TestMac`. Open: between a crash of the agent and its next start a normal user's program can take port 53, on Windows the address of the stub (12) and on macOS all addresses (14.1) |
| DG10 | Agent and server one minor version apart work in both directions; a follower upgraded first keeps serving and catches up. | Proven by `TestFormats` (end to end) for one server. Open: needs a rolling upgrade of a cluster with an agent, once two releases have devices |
| DG11 | A query without a device credential costs the same time and allocations as before, and dnsdist output without devices is byte-identical. | Proven by `TestRequestKeepsItsSizeClass`, `TestTracedChainAllocations`, and `TestRenderGolden`, whose older files are unchanged. The time per query was measured once with the benchmarks against the commit before |
| DG12 | Existing business, enterprise and trial keys gain no devices; every personal key covers 100; no amount appears in the server, portal, documentation or website. | Proven by `TestDeviceLimit`, `TestExistingKeysDoNotGainDevices`, `license-server/server/test/devices-policy.test.ts` and `website/test/pricing.test.ts` |
| DG13 | Uninstalling restores the DNS settings found at installation, on each system. | Proven by `TestLinux`, `TestPackage`, `TestHome`, `TestWindows`, `TestWindowsInstaller` and `TestMac` |
| DG14 | The agent never shows "Protected" for an endpoint that did not verify its credential. | Proven by `TestEdge`, `TestNeverProtectedWithoutTheWord`, `TestProtectedIsProven` and `TestProtectedNeedsTheServer` |

A platform leaves preview when all gates that apply to it have passed on the
hosted runner and on a real machine. For Linux the real machines of 16.3 are
still to do.

## 17. Deliberately deferred

| Item | Why, and what is prepared |
|---|---|
| macOS system extension and a signed app (14.2) | Needs the Apple account, the entitlement and a real Mac. The core has the seam |
| Notifications on macOS | `UNUserNotificationCenter` takes an Objective-C block, and blocks made by `purego` 0.11.3 can corrupt memory (its issue 581). It also wants an application with a seal. The icon and the window say the same. Go 1.28 needs a newer `purego` in any case (its issue 574): update that first |
| Self-update for Windows and macOS | Needs signed releases first. Design: vendor manifest at an address compiled into the agent, offline root key, staged rollout, rollback. The server only ever names a channel |
| DoH3 in the agent | Would link the patched QUIC library. `http3` is in the config |
| Client certificates or signed requests instead of a bearer secret | The credential list and its `form` leave room |
| Administration from a follower | Operations are `primary` first; a member command can move them to `forwarded` without an API change |
| Query log privacy per group | The privacy filter has one mode per node. The right default for company laptops; owner decision |
| Block page for remote devices | The page has a LAN address and identifies by address |
| Phones and tablets | Native profiles cover them in part |
| Devices in the Grafana dashboard and the Prometheus alerts | The metrics exist (9.3); nobody has asked for panels |
| Commands of machines through a follower in one transaction | They are one commit each; only those that reach the primary directly share one (18) |
| A hosted relay for servers behind carrier-grade NAT | A service with its own cost and privacy questions; owner decision |
| apk package, winget, Homebrew | Follow the first signed release; apk needs an OpenRC file |
| Networks that allow the Internet only through an HTTP proxy | Fail mode applies |
| Alert for one device at two addresses at once | Status shows a changing address only |

## 18. Unresolved design

Three questions of the draft have an answer:

- **Commit cost.** Each SQLite commit prepares the full image, so 500 devices at
  once waited for each other. Up to 100 commands of machines (enroll, rotate,
  revoke) now share one transaction, their commits are published once a second,
  and the next group gives way to administrators for up to 2 seconds (D444).
  `KUDURRU_DEVICES_SCALE=10000 go test -v -timeout 60m -run 'Test.*DevicesScale' ./cmd/kudurru/`
  measures it. On 8 cores with SQLite: 500 enrollments one after another took
  about a minute, 50 machines at a time made 113 enrollments a second up to 2,000
  devices and 31 on average up to 10,000. One more enrollment takes 0.5 s with
  2,000 devices and 2.2 s with 10,000. On Kubernetes 50 machines at a time made
  76 a second up to 1,000 devices.
- **Edge.** The header reaches the node through dnsdist with DoH and with DoH3
  (`TestDevicesLiveDnsdist`).
- **Volatile NRPT key.** The DNS client of Windows uses such a key like any other
  (`TestWindows`).

Still open:

- **More than 10,000 devices.** While 120 machines enroll at once into such a
  node, about every other change by an administrator gets 503
  `generation_pending` with `Retry-After: 1`. The dashboard and the CLI say so;
  a cure needs a publication that costs less than the full image.
- **VPNs.** A full tunnel started before the agent may block loopback port 53.
  The agent can only report it.
- **The free key is a step in the home flow.** A node without a key has no
  devices, and the personal key needs an email confirmation. The key is then
  pasted into the dashboard (8.1, D443), except on Kubernetes and on static nodes.
- **Windows Installer hides the reason.** When the agent refuses an installation or
  a removal, `msiexec` shows a general error, and the sentence of the agent is
  only in the installer log. A dialog needs a custom action that reads a result
  file.
- **Restart window on Windows.** Between a crash and the restart another user's
  program can take the stub's address (12). A closed group could keep a filter
  that blocks foreign listeners, but dynamic filters vanish with the process.
  Measure the window on the runner first.
- **Device terms and publisher.** See 10.5, 15.3 and the
  [open questions](open-questions.md).

## Sources and existing seams

- How it works today, with diagrams:
  [managed devices](architecture/devices.md).
- Agent and server packages: section 6.1 and 11.1.
- Server: [`internal/deviceproto`](../internal/deviceproto),
  [`internal/devicecred`](../internal/devicecred),
  [`internal/devicegate`](../internal/devicegate),
  [`internal/devicestatus`](../internal/devicestatus),
  [`internal/devicetls`](../internal/devicetls),
  [`internal/policy/device.go`](../internal/policy/device.go),
  [`ee/devices`](../ee/devices),
  [`cmd/kudurru/serving_devices.go`](../cmd/kudurru/serving_devices.go) (SQLite),
  [`cmd/kudurru/serving_member_devices.go`](../cmd/kudurru/serving_member_devices.go)
  (followers) and
  [`cmd/kudurru/devices_kube.go`](../cmd/kudurru/devices_kube.go) (Kubernetes).
- Agent: [`ee/agent`](../ee/agent/README.md).
- Identity and policy tiers: [client identity](../docs/deploy/client-identity.md),
  [`internal/policy/index.go`](../internal/policy/index.go),
  [`internal/stages/identify`](../internal/stages/identify/identify.go),
  [`internal/stages/control`](../internal/stages/control/control.go).
- DoH, client-ID paths and the PROXY protocol:
  [`internal/dnsserver/doh.go`](../internal/dnsserver/doh.go),
  [`internal/clientid`](../internal/clientid/clientid.go),
  [`internal/dnsserver/proxyproto`](../internal/dnsserver/proxyproto/header.go),
  [`ee/edge/dnsdist`](../ee/edge/dnsdist/render_lua.go).
- Private kinds and derived keys:
  [`api/runtimekinds`](../api/runtimekinds/register.go),
  [`api/tsigkinds/v1alpha1`](../api/tsigkinds/v1alpha1/types.go),
  [`internal/cluster/internalapi/credentials.go`](../internal/cluster/internalapi/credentials.go).
- License: [LICENSING.md](../LICENSING.md),
  [`internal/license`](../internal/license/license.go),
  [architecture](architecture/licensing.md),
  [license portal](../license-server/README.md).
- Member commands and follower classes:
  [joining a cluster](../docs/deploy/sqlite-join.md),
  [`internal/api/follower.go`](../internal/api/follower.go).
- [RFC 8484](https://www.rfc-editor.org/rfc/rfc8484) (DNS over HTTPS),
  [RFC 8914](https://www.rfc-editor.org/rfc/rfc8914) (Extended DNS Errors),
  [RFC 7050](https://www.rfc-editor.org/rfc/rfc7050) and
  [RFC 6147](https://www.rfc-editor.org/rfc/rfc6147) (NAT64 and DNS64).
