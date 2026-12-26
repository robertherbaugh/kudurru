# Upstreams

An upstream is a DNS server that kudurru asks for names that are not in a zone or in the cache.
Upstreams are in groups. A group can also find the answers itself, from the root servers.

**Before you start**

- You need the `admin` role to change upstreams.
- On Kubernetes, see [Upstreams on Kubernetes](#upstreams-on-kubernetes) if the page is read-only.

![The Upstreams page with a table of two groups and sections for bootstrap resolvers, client subnet and conditional forwarding.](../images/upstreams.png)

*Figure 1. The group `default` gets each query that no other rule sends elsewhere.*

A policy, a forward zone or a conditional rule sends queries to a different group.
A new group does nothing until one of these uses it.

## Create an upstream group

1. Open **DNS** > **Upstreams**.
2. Click **New group**.
3. Select **Forward** on **Mode**, then click **Next**.
4. Select a provider on **Provider**, or select **Custom**. Click **Next**.
5. Select the **Transport** on **Servers**, or enter your own servers. Click **Next**.
6. Enter a **Name** and select a **Strategy** on **Group**. Click **Next**.
7. Click **Create group** on **Review**.

![The Servers step of the New upstream group wizard with the transport and the servers of Quad9.](../images/upstream-wizard-servers.png)

*Figure 2. An encrypted transport protects the queries on the way to the upstream.*

For **Custom**, use one of these forms. You can put a name before a server, for example `quad9=tls://dns.quad9.net`.

| Transport | Example |
|---|---|
| Plain DNS | `192.168.1.1:53` |
| DNS over TLS | `tls://dns.quad9.net` |
| DNS over HTTPS | `https://dns.quad9.net/dns-query` |
| DNS over QUIC | `quic://dns.example.net` |
| DNS over HTTP/3 | `h3://dns.example.net/dns-query` |

| Strategy | Meaning |
|---|---|
| **Parallel best** | kudurru asks two healthy servers at the same time and uses the first good answer. This is the default. |
| **Strict order** | kudurru asks the servers in order. It uses the next server only after a failure. |
| **Random** | kudurru asks one healthy server at random. |
| **Fastest first** | kudurru prefers the servers with a short round-trip time. |

## Set the bootstrap resolvers

kudurru needs the address of an upstream that has a host name, for example `dns.quad9.net`.
It asks the bootstrap resolvers for this address. Without them, it uses the resolver of the system.

1. Click **Add resolver** in **Bootstrap resolvers**.
2. Enter a plain DNS server, for example `1.1.1.1:53`.
3. Click **Save**.

## Send a domain to a group

1. Click **Add rule** in **Conditional forwarding**.
2. Enter the **Domain suffix**, for example `corp.example`.
3. Select the **Group**.
4. Click **Save rules**.

The longest suffix wins. A group other than `default` does not cache its answers.
To change this, turn on **Cache answers** on the page of the group.

### Keep the names of your router

Public servers do not know the local names of your router, for example `nas.lan`.

1. Create a group `router` with the address of the router.
2. Add a rule for the local domain of the router, for example `lan`.
3. Add a rule for the reverse zone of your network, for example `1.168.192.in-addr.arpa`.

## Resolve names from the root servers

In the mode **Recursive**, kudurru asks a root server and then the servers of each zone in the name.
It also checks the DNSSEC signatures.

Know these points first:

- No single provider sees all the names that your network looks up.
- The queries use plain DNS, so your internet provider can see them.
- The node must reach all internet addresses on UDP and TCP port 53. If a firewall blocks this, the group gets no answers.
- The first query for a name takes longer. The cache answers the next queries.

To change the group `default`:

1. Open **DNS** > **Upstreams** and click `default`.
2. Select **Recursive** in **Mode** under **Settings**.
3. Keep the **Timeout** at `4s`. In this mode, it is the limit for the full search.
4. Click **Save**.

To go back, select **Forward** and enter the servers again.

The same configuration in the file of the node, with a group for the names of the router:

```yaml
upstreams:
  groups:
    default: { mode: recursive, timeout: 4s }
    router: { servers: ["192.168.1.1:53"] }
  conditional: { "[/lan/1.168.192.in-addr.arpa/]": router }
```

The panel **Recursion** applies to all recursive groups:

| Setting | Meaning |
|---|---|
| **DNSSEC validation** | kudurru checks the signatures. On by default. |
| **QNAME minimization** | Each server gets only the part of the name that it needs. On by default. |
| **IPv6 to name servers** | **Auto** uses IPv6 when the node has an IPv6 route to the root servers. |

Keep the root trust anchors and root hints empty in **Settings**. Then kudurru uses its built-in values.
kudurru can also [update the root trust anchors](../../deploy/managed-root-anchors.md) itself.

A recursive group never sends some names to the internet. These are the reverse names of private addresses, and names under `home.arpa`, `local`, `internal`, `test`, `invalid`, `onion` and `alt`.
The answer is NXDOMAIN, but `localhost` gets the loopback address. A conditional rule or a zone for one of these names comes first.

## Set EDNS Client Subnet

**EDNS Client Subnet** controls if upstreams learn the network of the client.
The default **Strip (never send a client subnet)** protects your clients. A recursive group never sends the subnet.

## Read DNSSEC failures

A signature that is wrong, expired or missing in a signed zone makes an answer "bogus". Then:

- The client gets SERVFAIL with an extended DNS error, for example `7 Signature Expired`.
- The query log shows the status `dnssec_bogus`.

To see the data without the check, set the CD bit:

```sh
dig @192.168.1.2 example.com A +cd
```

Usually the owner of the zone made the error. Do not turn off **DNSSEC validation** for one zone.
Add a [temporary exception](../../deploy/dnssec-validation.md#temporary-exceptions) instead.
A forwarding group checks signatures only when you [turn on validation](../../deploy/dnssec-validation.md).

## Read the health of a group

Click the name of a group. For each server, the page shows the health, the round-trip time (**RTT**), the queries and the errors.
The health is the view of the node that you are connected to.

![The page of the group default with two healthy servers, their round-trip time, the settings and the users of the group.](../images/upstream-group.png)

*Figure 3. Used by lists the policies, zones and rules that send queries to the group.*

If a server fails, kudurru stops using it for a short time and then tries it again.
If a group shows **0 of 1 healthy**, check the address, the firewall and the bootstrap resolvers.

## Change or delete a group

1. Open the page of the group.
2. Change the fields in **Settings**, then click **Save**.
3. To delete the group, click **Delete**.

CAUTION: Before you delete a group, change each policy and forward zone in **Used by**.
Queries for a group that does not exist fail with SERVFAIL. The dashboard shows a warning but does not stop you.

You cannot delete `default`, or a group that a conditional rule uses.

## Upstreams on Kubernetes

At first, the Helm value `config.settings.upstreams` controls the upstreams, and the page shows **Managed by GitOps**.
Change the Helm value, or move the control to the dashboard:

1. Remove the environment variables that set upstreams from every node.
2. Click **Adopt into UI management**, then **Adopt upstreams**. The upstreams do not change.
3. Set `config.settings.upstreams: null` in your Helm values. Helm changes to the upstreams now have no effect.

To give the control back to Helm:

1. Click **Return to GitOps**, then **Generate preview**.
2. Commit and apply the values.
3. Wait until every replica has the new settings.
4. Click **Refresh YAML preview** and compare the values.
5. Select **I committed and applied these Helm values**, then click **Release to GitOps**.

If the server refuses the release, its files do not have the same values yet. The server checks only its own replica.
**Generate YAML** shows the Helm values and saves nothing.

## Import a dnsmasq routing file

Set `upstreams.importFile` in the configuration file of the node. A relative path starts at the directory of that file.

```yaml
upstreams:
  importFile: upstream-routes.conf
```

The file can contain dnsmasq `server=` rules and dnsproxy rules:

```text
server=/corp.example/10.in-addr.arpa/192.0.2.53#5353
server=/public.corp.example/#
[/svc.example/]tls://192.0.2.55 tcp://192.0.2.56
```

- Each suffix becomes a conditional rule. Its group is `dnsmasq-1`, `dnsmasq-2` and so on, with strict order.
- `#` selects the group `default`.
- A rule without a domain replaces the built-in default servers, if you did not define the group `default`.
- kudurru refuses the full file if one line is not correct or not supported. The error shows the line number.
- `address=`, `local=`, DHCP options and wildcards are not supported. The file can have 4 MiB at most.

kudurru reads the file at the start. Settings that you saved in the dashboard and environment variables have priority.

## Use the command line

| Task | Command |
|---|---|
| Show the upstream settings | `kudurru settings get upstreams.groups -o yaml` |
| Set the bootstrap resolvers | `kudurru settings set upstreams.bootstrap=9.9.9.9,1.1.1.1` |
| Show who controls the settings | `kudurru settings ownership` |

## Check the result

Query a name that uses the group. The [query log](query-log.md) names the upstream.
Use [Tools](tools.md) with **As client** when policies select different groups.
