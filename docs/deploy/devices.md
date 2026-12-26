# Managed devices: laptops on any network

A laptop with the Kudurru Agent sends its DNS queries to your kudurru on every
network, over DNS over HTTPS and with a credential of its own. The credential
selects its client group, so the same policy applies in the office, at home and
in a hotel, whatever address the laptop has there.

This page is for people who run the server or a fleet of laptops. For one or two
laptops at home, follow [Keep your filtering on a laptop](../guide/devices/README.md).
The program on the laptop is described in [device-agent.md](device-agent.md), and
how both work together in [the architecture tour](../architecture/devices.md).

**What is ready.** The agent for Linux with systemd is available today; it has not
been tried on arm64 or with SELinux in enforcing mode. The agents for Windows and
macOS are previews: automatic tests install, use and remove them on virtual machines with
Windows Server 2025 and macOS 15, but **nobody has tried them on a laptop yet, nor on
Windows 10 or 11**. Do not put them on computers that people need. The parts of this page about Intune and Group Policy describe how the
preview is meant to be deployed; nobody has tried them with a real tenant or
domain.

## What you need

- A kudurru server of this version on every node. In a cluster, upgrade every
  node before you enroll the first device.
- An encryption key (`KUDURRU_ENCRYPTION_KEY_FILE`). The certificate that the
  laptops recognize is derived from it.
- A license key that covers managed devices. A free personal key covers 100 for
  eligible personal and nonprofit use; other keys state a number
  ([License](#license)).
- TCP port 8443 of the server, reachable for the laptops. For laptops that are
  away: one forwarded port, or another [way in](#addresses).

## Before the commands

You can do nearly everything on this page in the dashboard. The commands need a
sign-in first. With the certificate that kudurru makes itself, use the server's own
address `localhost` and its certificate file, because no other computer trusts it.

**Docker.** Sign in inside the container, then let the word `kudurru` mean the
program there:

```sh
docker exec -it -e KUDURRU_CLI_CONFIG=/tmp/kudurru-cli.yaml kudurru \
  kudurru login --server https://localhost:8080 \
  --ca-file /var/lib/kudurru/keys/api.crt --username admin
alias kudurru='docker exec -i -e KUDURRU_CLI_CONFIG=/tmp/kudurru-cli.yaml kudurru kudurru'
```

**Compose.** The same in the directory of the Compose file, with
`docker compose exec` in place of `docker exec -it` and `docker compose exec -T` in
place of `docker exec -i`.

The token of this sign-in is in `/tmp` of the container. After the container was
created again, sign in again. A command reads and writes the files of the container, so use
`-f - < file` to read a file of yours and `> file` to write one.

**Linux package.** The certificate file belongs to the service:

```sh
sudo cat /var/lib/kudurru/keys/api.crt > api.crt
kudurru login --server https://localhost:8080 --ca-file "$PWD/api.crt" --username admin
```

**From another computer** the server needs a certificate for the address that you use
([command line](../guide/admin/10-command-line.md#connect-to-a-server)).

### Make a client group for the laptops

A device belongs to a client group, which decides its policies. Without another
choice that is `default/default`. This page uses the group `default/laptops`. Create it
under **Filtering** > **Groups**, or:

```sh
kudurru apply -f - <<'EOF'
apiVersion: kudurru.io/v1alpha1
kind: ClientGroup
metadata: {name: laptops, namespace: default}
spec: {}
EOF
```

[The settings of the group](#settings-of-a-client-group) can follow later.

## Turn it on

Nothing listens on port 8443 until the setting `devices.enabled` is on. After
that the listener starts, stops and follows changes without a restart. If the
port is taken, the node keeps running, says so on **Devices** and **Diagnosis**, and
tries again every 30 seconds.

| Shape | Port | Turn it on with |
|---|---|---|
| Docker, Compose, Linux package | `listeners.devices.address`, default `0.0.0.0:8443` | The first **Add a device** in the dashboard, or `kudurru devices setup --enable` |
| Enrolled SQLite cluster | The same on every node | The same, on the primary |
| Static nodes | The same on every node | `kudurru.yaml` ([below](#static-nodes)) |
| Kubernetes | `dns.devices.port` | Chart values ([below](#kubernetes)) |

### Docker, Compose and Linux packages

Publish the port. Add `-p 8443:8443` to `docker run`, or take the `#` off the line
`"8443:8443/tcp"` in the Compose file, and create the container again. Its data stays in the
volume. If host port 8443 is taken, for example by a network
controller, publish `9443:8443` and use `:9443` in the addresses below.

Give the node a name with `--hostname dns1`, or in Compose with `KUDURRU_NODE__NAME: dns1`
in `environment`. The agent shows it: "Protected by dns1". Without it the name is the ID of the
container.

In the dashboard, open it at the address of the host, not at `localhost`: the
dialog suggests the address that you used. Then click **Devices** > **Add a
device**. On the command line:

```sh
kudurru devices setup --enable --endpoint https://192.168.1.10:8443 --check
```

`--check` lets the server call its own addresses as a device would. `kudurru devices
setup` alone shows the state of the listener, the license, the server's identity
and pin, and the addresses.

### SQLite cluster

Do the setup and every change of a device on the primary; a follower answers
`primary_required`. A laptop can use any node: a follower answers its queries and
forwards its enrollment. List every node that laptops can reach in
`devices.endpoints`, so that one can fail:

```sh
kudurru settings set 'devices.endpoints=[
  {"id":"dns1","dns":"https://192.168.1.10:8443/dns-query","scope":"lan"},
  {"id":"dns2","dns":"https://192.168.1.11:8443/dns-query","scope":"lan"},
  {"id":"away","dns":"https://dns.home.example/dns-query","scope":"public"}]'
```

All nodes need the same encryption key, the same `listeners.devices` settings,
and each its own copy of the license key.

### Static nodes

A node with `cluster.role: static` takes no enrollment, because it stores
nothing. You make each device on your own computer and distribute it like the
other object files.

1. Put the settings in the `kudurru.yaml` of every node. `instance` is an
   identity that you choose once, 8 to 64 letters, digits and hyphens:

   ```yaml
   devices:
     enabled: true
     instance: 6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914
     endpoints:
       - {id: dns1, dns: "https://192.168.1.10:8443/dns-query", scope: lan}
       - {id: dns2, dns: "https://192.168.1.11:8443/dns-query", scope: lan}
   ```

2. Make the device. The command asks no server. It reads the encryption key only
   to compute the pin:

   ```sh
   kudurru devices provision --offline --name anna-laptop --group default/laptops \
     --instance 6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914 \
     --endpoint https://192.168.1.10:8443 --endpoint https://192.168.1.11:8443 \
     --encryption-key-file secrets/encryption_key -o anna-laptop.yaml
   ```

3. Copy `anna-laptop.yaml` into `objects.d` of every node. It holds a digest, not
   the credential. The command writes it with mode 0600: make it readable for the
   user that runs kudurru, uid 65532 in the container.
4. Run the printed command on the laptop. The link holds the credential itself
   and works as long as the file is in place, so treat it like a password.

To cut a laptop off, delete its file on every node. These laptops cannot replace
their credential, and `kudurru-agent uninstall` cannot remove the file.

### Kubernetes

The settings file of a pod is read-only, so `kudurru devices setup --enable` and the
address fields of the dashboard answer `managed_by` there. Set the values
instead ([helm.md](helm.md#managed-devices)):

```yaml
dns:
  devices:
    enabled: true
config:
  settings:
    devices:
      defaultGroup: default/laptops
      endpoints:
        - {id: office, dns: "https://192.0.2.53:8443/dns-query", scope: lan}
        - {id: away, dns: "https://dns.example.com:8443/dns-query", scope: public}
```

Enrollment, approval and every other command on this page work as elsewhere. The
license key comes from the Secret. These values were rendered and checked
against the Kubernetes schemas, and the server part is tested against a real API
server; a laptop has not used a real cluster yet.

## Addresses

`devices.endpoints` lists at most 8 addresses, in the order to try. The agent tries
them side by side on every new network and stays with the first that answers.

| Field | Meaning |
|---|---|
| `id` | A short name for it |
| `dns` | The https address, with the path `/dns-query` |
| `scope` | `lan` for an address that works only in your own network, `public` for one that works everywhere |
| `trust` | How the agent recognizes the server. `auto` (default) and `pin`: by the key of the server, also with a self-made certificate. `webpki`: by a certificate of a public authority, for a proxy that ends TLS |
| `api` | Only when the agent API has another address than DNS, as with an edge |
| `addresses` | Optional fixed IP addresses for a host name |

The dialog and `kudurru devices setup --enable` set one address of each scope and
leave the others alone. Everything else is changed with `kudurru settings set` or
on **System** > **Settings**.

A laptop learns a new address with its next query, as long as it still reaches the
server at an old one. A laptop that was off the network for longer needs a new
link (**Reconnect**).

### From the Internet

Forward one port of your router to TCP port 8443 of the server. Prefer port 443
outside, because hotels and offices often block other ports. The address is
then `https://dns.home.example/dns-query`; with another port,
`https://dns.home.example:8443/dns-query`.

The devices listener is made to face the Internet: it answers nothing without the
credential of a device or an enrollment link, closes a connection that shows
neither within 30 seconds, and drops queries after 30 wrong credentials in a minute from one
source. Never forward port 53 (an open resolver is used for attacks) or port 8080
(the dashboard).

Many routers cannot reach their own public address from inside. So the check of
the dashboard often says "could not be tested from here". Test with the hotspot
of a phone. The device page shows **Reached from outside** when a
device came in that way.

### No public address

Behind carrier-grade NAT nobody can connect to your network. The agent then
works at home, and away from home the group decides: the network's DNS, or no
names. Ways out:

- IPv6, if your provider gives you addresses. The listener accepts IPv6 where
  the machine has it. Allow TCP port 8443 of the server in the router's IPv6
  firewall, and give the name an AAAA record. A network without IPv6 then does not
  reach it.
- A tunnel or a small cloud host that forwards TCP to your server, or that runs a
  second node.
- A VPN that the laptop has already. Then the address at home is enough.

### Behind a reverse proxy

**A proxy that passes TCP through** (by port, or by server name) changes nothing:
the agent still sees the certificate of kudurru, and `trust` stays `auto`.

**A proxy that ends TLS** needs `trust: webpki`, because the agent then sees the
proxy's certificate:

- Pass the paths `/dns-query` and `/kudurru-agent/v1/` to `https://<server>:8443`, and
  nothing else.
- Pass the `Authorization` header on. Do not let the proxy ask for a login of its own.
- The certificate of kudurru at port 8443 is self-made: let the proxy accept it, or give
  the listener your own with `listeners.devices.tls`.
- Keep idle connections for more than 4 minutes.

```sh
kudurru settings set 'devices.endpoints=[
  {"id":"home","dns":"https://192.168.1.10:8443/dns-query","scope":"lan"},
  {"id":"away","dns":"https://dns.example.com/dns-query","scope":"public","trust":"webpki"}]'
```

kudurru then sees the address of the proxy: the device page shows it as **From
address**, and all laptops behind the proxy share its limit of wrong credentials. This was
tried with a small HTTP/2 proxy of our own, not with a named product.

### Behind the dnsdist edge

Laptops do not need the edge: port 8443 goes to kudurru itself, also in the shapes
with dnsdist. To take them through the edge's DNS over HTTPS, set `edge.devices`:

| `edge.devices` | A query with a device credential | Every other query |
|---|---|---|
| `off` (default) | The credential is ignored, so do not name this edge in `devices.endpoints` | Served as before |
| `allow` | Passed to kudurru, which verifies it | Served as before |
| `only` | The same | Refused with 403 |

The edge serves no agent API, so its entry needs `api`, a second name that leads to
the API server (port 8080), with only the path `/kudurru-agent/v1/` open to the
outside. [client-identity.md](client-identity.md#managed-devices-through-the-dnsdist-edge)
has the details, among them the access list and what to restart after a change.

### Your own certificate

`listeners.devices.tls.certFile` and `keyFile` replace the derived certificate. The
endpoints of this listener are then recognized by the certificate (`webpki`).
Changing between the two cuts off the laptops that are enrolled, until each gets a new
link. The derived certificate needs no care: kudurru renews it.

## Enroll laptops

A laptop enrolls with a **link**. The link holds the addresses, the pin and a
secret token. The first use, or as many uses as you allow, turns the token into
a credential that never leaves the laptop. The server stores only a digest.

```sh
kudurru devices add --group default/laptops
```

The command prints the link and the commands for Linux, macOS and Windows. The
dashboard shows the same in **Add a device**, with these fields under **Advanced**:

| Field | Flag | Default |
|---|---|---|
| **Description** | `--description` | none |
| **Group** | `--group` | `devices.defaultGroup` |
| **Owner** | `--owner` | none. A person who signs in with this user name sees the device under **My devices** |
| **Number of devices** | `--uses` | 1; 0 is no limit |
| **The link works for** | `--expires` | 1 hour; `never` needs a number of devices |
| **Wait for approval** | `--approval` | off |
| **Replace the same machine** | `--replace-same-machine` | on for a link of one use: the old record of a machine that enrolls again is removed |

![The Add a device dialog with the advanced options open.](../guide/images/device-link-advanced.png)

`kudurru devices tokens list` shows the links and how often each was used;
`kudurru devices tokens delete ID` ends one. Enrolled devices do not depend on
their link.

### Many laptops with one link

```sh
kudurru devices add --group default/laptops --uses 50 --expires 168h --approval \
  --description "Company laptops"
```

Such a link ends up in places that many people can read: the policy of a
management tool, its logs, a disk image. Make one per group, limit the number and the
time, or use `--approval`: a stranger with the link then only gets into the list of
waiting devices. Take the link out of the tool and delete it when the laptops are
enrolled.

### Approval

A device that waits has the state **Waiting for approval**, gets no answers, uses no
place in the license and keeps the DNS of its network. Approve it on **Devices** (select
several rows for **Approve**), or:

```sh
kudurru devices list --state pending
kudurru devices approve di2zdhb5hgm5
```

The laptop notices within a minute, or within 10 minutes when it has waited for
more than an hour. At most 1,000 devices can wait.

### With a sign-in (single sign-on)

People can enroll their own laptop without any secret in the link: the agent shows a
code, the person signs in to the dashboard, with the company's identity provider if you
use one ([people and tokens](../guide/admin/09-people-and-tokens.md#single-sign-on)),
and enters the code.

1. Turn it on, with the address of the dashboard that the laptops can reach:

   ```sh
   kudurru settings set devices.enrollment.browser=true \
     devices.enrollment.dashboardURL=https://dns.example.com:8080 \
     devices.enrollment.group=default/laptops
   ```

2. Read the link for everybody. It holds the addresses and the pin, and no secret. It is
   the line `link:` of `kudurru devices setup`, and the dashboard shows it under
   **Devices** > **Links**.

3. On the laptop: `sudo kudurru-agent enroll 'kdl1_…'` (or put it in the managed
   settings below). The agent answers with an address and a code:
   "Sign in with your browser: https://dns.example.com:8080/devices/activate. The code
   is AA4Z-4AQ7."
4. The person opens the address, signs in, enters the code, compares the name of the
   computer and clicks **Yes, add this computer**. A code works for 10 minutes.

![The page Add this computer, which shows the name, system and address of the computer that waits.](../guide/images/device-activate.png)

The person becomes the owner. The roles Viewer, Zone admin, Auditor and Operator all
hold the permission for it (`devices.own`). With `devices.enrollment.requireApproval`,
which is on by default, the device then waits for an administrator, unless the person
can approve devices. This was tried with local accounts, as Viewer and as Admin.

### Linux without a person

Put the managed settings in place before you install the package. The first start
then enrolls the computer:

```sh
sudo install -d -m 0755 /etc/kudurru-agent
sudo install -m 0600 -o root -g root managed.json /etc/kudurru-agent/managed.json
sudo apt-get install -y ./kudurru-agent_*_amd64.deb
```

`managed.json`:

```json
{
  "EnrollmentLink": "kdl1_REPLACE_ME",
  "MaxPauseMinutes": 5
}
```

| Key | Meaning |
|---|---|
| `EnrollmentLink` | The link, or the text that starts with `kdl1_` |
| `AllowPause` | `false` forbids a pause |
| `MaxPauseMinutes` | The longest pause; 0 forbids it |
| `HideTray` | `true` hides the status icon |
| `LogLevel` | `info` or `debug` |

The stricter of these settings and those of the client group counts. The file must
belong to root and be writable by nobody else; otherwise, or with a key that it does not
know, the agent ignores all of it and `kudurru-agent doctor` says so. It notices a
change without a restart. A link here enrolls a computer that is not enrolled. It never moves an
enrolled one to another server, and it is not used twice, so a revoked laptop stays
out until it gets a new link.

An example for Ansible is in
[`ee/agent/packaging/mdm/linux/ansible.yml`](../../ee/agent/packaging/mdm/linux/ansible.yml).
It has not been run against a real fleet.

### Windows with Intune

*Not tried: no Intune tenant and no computer with Windows 10 or 11 has run this preview.*

Use the type "Windows app (Win32)" with the `.msi` file, or "Line-of-business app",
with the install behavior System.

| Field | Value |
|---|---|
| Install command | `msiexec /i "kudurru-agent_<version>_windows_x64_unsigned.msi" /qn` |
| Uninstall command | The one that Intune proposes: `msiexec /x "{PRODUCT CODE}" /qn` |
| Detection rule | File, path `%ProgramFiles%\Kudurru Agent`, file `kudurru-agent.exe`, version greater than or equal to `<version>.0` |

The product code differs in each version, so detect the file. Give the link by policy
and not in the install command, because the logs of Intune hold that command:

1. **Devices** > **Configuration** > **Import ADMX**: upload `KudurruAgent.admx` and
   `KudurruAgent.adml` from
   [`ee/agent/packaging/mdm/windows`](../../ee/agent/packaging/mdm/windows).
2. Create a profile of the type "Imported Administrative templates", set **Enrollment
   link** and assign it to the group of computers.

### Windows with Group Policy

*Not tried: no Windows domain has run this preview.*

1. Copy `KudurruAgent.admx` to `\\DOMAIN\SYSVOL\DOMAIN\Policies\PolicyDefinitions` and
   `KudurruAgent.adml` to the folder `en-US` below it.
2. In a new policy object for the computers, under Computer Configuration > Policies >
   Software Settings > Software installation, add the `.msi` file from a share that the
   computers can read, and choose "Assigned".
3. In the same object, under Administrative Templates > Kudurru Agent, set
   **Enrollment link**.
4. Each computer installs the agent and enrolls at its next start.

Without templates, set the same names as in `managed.json` below
`HKLM\SOFTWARE\Policies\Kudurru\Agent`: `EnrollmentLink` and `LogLevel` as `REG_SZ`,
`AllowPause`, `MaxPauseMinutes` and `HideTray` as `REG_DWORD`. Every user of the
computer can read this key. [device-agent.md](device-agent.md#windows-installer-preview)
lists the properties of the installer.

macOS has no way for fleets yet.

## Settings of a client group

The group of a device decides its policies, like the group of any client, and how the
agent behaves. A device belongs to exactly the group in its record; matchers by address do not
apply to it. Move it with **Move** or `kudurru devices move ID... --group default/laptops`.

Open **Filtering** > **Groups**, the group, **Managed devices**, or use the object:

```yaml
apiVersion: kudurru.io/v1alpha1
kind: ClientGroup
metadata: {name: laptops, namespace: default}
spec:
  devices:
    failMode: closed
    portalBypass: 5m
    maxPause: 15m
    strict: true
    protected: true
    notice: "Questions? Ask the help desk."
    internalDomains: [corp.example]
```

| Dashboard | Field | Default | Meaning |
|---|---|---|---|
| **When this server is out of reach** | `failMode` | `open` | `open`: the DNS of the network the laptop is in, without your rules, and the laptop says so. `closed`: no names |
| **Sign-in pages of a Wi-Fi** | `portalBypass` | `5m` | With `closed`: how long a sign-in page can use the network's DNS, at most 30 minutes and 3 times per network in 24 hours. A network can fake such a page to gain this time; every use is reported |
| **Longest pause** | `maxPause` | `1h` | 0 to 24 hours; 0 forbids a pause |
| **Strict mode** | `strict` | off | [Below](#strict-mode) |
| **Ask for a code** | `protected` | off | [Below](#removal-code) |
| **Internal domains** | `internalDomains` | none | Names below these are asked of the VPN, or of the network the laptop is in |
| **Trusted networks** | `trustedNetworks` | none | [Below](#trusted-networks) |
| **Private zones** | `privateZones` | `follow` | `allow` lets a device read zones with `queryAccess: allowOnlyPrivate` from outside |
| **Notice** | `notice` | none | A text that `kudurru-agent status` shows beside what this server records |
| **Updates** | `updateChannel` | `stable` | Stored for a later version, without effect |

**Before you choose `closed`:** check that a laptop is protected on a phone hotspot.
Without a public address it has no names in any other network.

List as internal only names that are useless without the VPN or the office network. In a
hotel, the hotel's DNS server sees them.

### Strict mode

The agent blocks DNS and DNS over TLS (ports 53 and 853) to every other server, so a
program with a fixed DNS server gets no answer. It does not stop DNS over HTTPS inside
a browser: block the names of public resolvers with a list, and turn the browser's own
DNS off by policy. Linux needs `nft` (package `nftables`); the page of the device shows
if strict mode is active. macOS has no strict mode.

### Removal code

With **Ask for a code**, `kudurru-agent` asks for a code before a pause, `uninstall`,
`restore` and a move to another server. Show the code on the page of the device, or with
`kudurru devices removal-code ID`; that is written to the audit log. For example:
`kudurru-agent pause 5 --code 7GUGX-TWQQM`.

It guards against curiosity, not against an administrator of the laptop. Anybody with
root rights can still stop the service or remove the package; `apt-get remove` works
without the code and tells the server. Do not give people administrator rights if they
must not remove the agent. A device in such a group stays in the list after its agent was
removed, and keeps its place in the license, until you revoke it.

### Trusted networks

In an office that already filters DNS, laptops can use the DNS of that network. The
agent recognizes the network by a host that presents a known key over TLS:

```yaml
spec:
  devices:
    trustedNetworks:
      - name: Office
        url: https://intranet.corp.example
        spki: sha256/VSOUIfvWJ1VSAM7sCqliM82bF/xxvqwVQhi/eU3xYSI=
```

Compute `spki` in the office:

```sh
openssl s_client -connect intranet.corp.example:443 -servername intranet.corp.example </dev/null 2>/dev/null \
  | openssl x509 -pubkey -noout | openssl pkey -pubin -outform der \
  | openssl dgst -sha256 -binary | base64
```

**The host must answer only inside that network.** If it can be reached from the
Internet, any network can pass for the trusted one, and laptops there are not filtered.
The host of one of your own `devices.endpoints` is refused for the same reason. Renew
the certificate with the same key, or change the pin with it. A laptop checks again on
every change of the network and every 15 minutes.

## Everyday work

![The Devices page with the state, group, owner and last contact of each device.](../guide/images/devices.png)

| Task | Dashboard | Command |
|---|---|---|
| See all devices | **Devices** | `kudurru devices list`, `get ID` |
| Refuse one for now | **Disable** | `kudurru devices disable ID` |
| Let it in again | **Enable** | `kudurru devices enable ID` |
| Delete it for good | **Revoke** | `kudurru devices revoke ID` |
| Connect the same laptop again | **Reconnect** | `kudurru devices add --device ID` |
| Ask a name as a device | – | `kudurru query ads.example.net --device ID` |
| Read its queries | **Query log** on its page | `kudurru logs --client device:anna-laptop` |

Commands take the ID or the name. The [CLI reference](../../docs-site/content/reference/cli.md)
lists every flag. Listing needs the permission `devices.read`; the role Operator
holds all of `devices.*`, Auditor only reads, and Viewer sees only devices that belong to
the person.

**Revoke is immediate for the server**: the next query is refused on every node. The laptop
keeps its agent. In an open group it uses the DNS of its network at once; in a closed group
it has no names until it believes the removal, after 5 minutes. Then it gives DNS back to
the network. A disabled laptop behaves the same way, but it keeps its place in the license
and its credential, and comes back when you enable it.

**When a person leaves**, disabling the account ends the sign-in to the dashboard and nothing
else: the devices of this person keep working. So do all of this:

1. Disable the account under **Access** > **Identity**, or at your identity provider.
2. Open **Devices** and search for the user name. The search covers the owner.
   `kudurru devices list --query NAME` does the same.
3. Revoke the devices that you do not get back. Give the others a new owner.
4. Open **Links** and delete the links that this person made or received.

**What the page shows is what the laptop said.** The agent reports a change when it can
reach the server, at most every 30 seconds, and otherwise every 5 minutes while
the laptop is in use. A laptop that was offline reports its gaps afterwards. After 24
hours without a report the label is **Silent**. A laptop that nobody uses sends nothing.
The page reads the list every 30 seconds, so a change can take about a minute to show.

**The name** of a device is the host name of the computer. You can give it another one on
its page.

**When a change arrives:**

| Change | When the laptop has it |
|---|---|
| Group settings, another group, disable, revoke, new addresses | With its next query |
| A policy or a list | With its next query; an answer that the laptop has already can live 60 seconds longer |
| `devices.credentialMaxAge`, a new encryption key | Within 15 minutes of use |

Metrics: `kudurru_devices`, `kudurru_device_auth_total`,
`kudurru_device_rate_limited_total` and `kudurru_devices_listener_up`. Each device may
send 100 queries per second and 1,000 at once (`devices.rateLimit`), instead of the limits by
address. `control.allowedNetworks` does not apply to a device with a valid credential.

## License

`kudurru license status` prints the number of devices that the key covers. It reads the key
of the machine where you run it, so run it on the server; in Docker that is what the alias of
[Before the commands](#before-the-commands) does. The License page and
`kudurru devices setup` ask the server. Active and
disabled devices of both kinds count; waiting devices and links do not. A number that is
used up stops only the next enrollment.

Without a key that covers devices, enrolled laptops keep their DNS, their policy and
their settings. You can still see, change, disable and revoke them, and connect one of
them again. Only adding a device answers `402`. Details:
[License and keys](../guide/admin/13-license.md).

## Back up, move and replace the key

Laptops recognize the server by three things: `devices.instance`, which the first setup
saves, the encryption key, and their own records in the store. **Keep the data volume and
the encryption key together.** With both, a server on new hardware at the old address is
the same server for them.

- `kudurru backup` does not contain devices or links, like users and tokens. Copy the
  volume ([runbooks.md](runbooks.md#backups-and-managed-devices)).
- An old copy of the volume brings back devices that you revoked since, and forgets newer
  ones. After a restore, compare the list and revoke again.
- If the address changes and the laptop was not connected in between, use **Reconnect**.

**Replace the encryption key** as in
[runbooks.md](runbooks.md#rotating-the-encryption-key), with the previous key in place.
Every laptop that uses the server in that time learns the new key. Keep the previous
key until **Last seen** of every device is later than the change; we recommend 90
days for laptops that lie in a drawer. A laptop that missed it says "The server's
identity changed", and a link from **Reconnect** repairs it:

```sh
sudo kudurru-agent enroll - --replace
```

`--replace` says that the new key is meant. Without it the agent refuses a link whose key it
does not know, because another server could have made that link. In a group with a removal
code it also asks for the code.

After a leak, do not use the previous key at all: replace it at once and give every laptop
a new link in the same way.

## Phones and computers without the agent

There is no agent for phones and tablets. For those, and for computers that cannot run
the agent, kudurru can write a profile for the DNS over HTTPS client of the system:
**Devices** > **More ways to add a device** > **Create a profile (weaker)**, or

```sh
kudurru devices profile create --name "Phone of Anna" --platform apple \
  --endpoint away -o anna.mobileconfig
```

It needs an endpoint with a certificate of a public authority (`trust: webpki`), because
these systems accept no pin. `--platform windows` prints the commands for Windows 11 instead.

This is the weaker way: the system decides when it uses the profile, a sign-in page of a
Wi-Fi can fail, the device never reports, and its secret is part of an address that others on the
device and a proxy can read. Such a device counts for the license. The files were
created and read; they have not been installed on an iPhone, a Mac or Windows.

## What managed devices do not do

- They filter names. They are no VPN, no firewall and no malware protection. The
  network that the laptop is in still sees the addresses it connects to.
- A browser or an app with its own encrypted DNS goes past the agent.
- A connection to an address that needs no name is not filtered.
- Any network can force the unfiltered mode of an `open` group by blocking your server.
- An administrator of the laptop can stop, change or remove the agent.
- Containers and virtual machines on the laptop keep the DNS of the network.
- They prove which device asks, not which person.

## Privacy

Your server records the names that a laptop asks for on every network, and the address it asks
from. That tells where a person was. `devices.recordAddress: false` keeps the
addresses out of the device's status and the query log; the modes of `querylog.privacy` apply to
devices like to any client. `kudurru-agent status` tells every user of the laptop what the
server records, and shows your **Notice**. In a company, tell people before you enroll their
laptops, and ask what the law of your country says about it.

The agent sends its reports to nobody but your server. When it cannot reach the server, it
fetches the same address that the operating system uses to look for a sign-in page.

## Something does not work

Start on the laptop with `kudurru-agent doctor`, which ends with one thing to do, and on the
server with `kudurru devices setup --check`.

| What you see | What to do |
|---|---|
| **This server does not answer at …** in the dialog | Publish port 8443 of the container, or open the firewall |
| `the devices listener` failed, on **Diagnosis** | Another program uses the port. Set `listeners.devices.address` or publish another host port |
| The dialog suggests a container address or `localhost` | Open the dashboard at the address of the host |
| "It can only be reached from its own network." | There is no address with the scope `public`, or the laptop has not used the server since you added it |
| "another server answered, with another key" | The port leads elsewhere, or the encryption key was replaced: use **Reconnect**, and `enroll - --replace` on the laptop |
| "its answer was not the one of a kudurru server" | A proxy or a sign-in page answers. Check the proxy's paths and its login |
| "it did not look at the credential of this computer" | An edge or a DNS over HTTPS listener with `devices: off` |
| "it refused this computer" | The device is disabled, revoked or waits for approval |
| `402 license_required` | The key does not cover another device ([License](#license)) |
| Exit code 4 of `kudurru-agent` | The service does not run: `systemctl status kudurru-agent` |
