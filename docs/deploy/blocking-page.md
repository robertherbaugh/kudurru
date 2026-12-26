# Set up the block page

The block page tells a user that a name is blocked, why, and who can help. kudurru answers a blocked name
with the address of a small web server on the node, and the browser opens the page there.

![The block page with the blocked name, the reason, the policy and the form to request access.](../guide/images/block-page.png)

*Figure 1. The page with details and the request form.*

NOTE: Most sites use HTTPS. For these sites the browser shows an error or a certificate warning, not this page.
Read [HTTPS: why browsers warn](#https-why-browsers-warn) before you start.

**Before you start:**

- You need the `admin` role and access to the configuration of the nodes.
- TCP port 80 must be free on the address of the page.
- The page is free. The form to request access needs a [license key](../guide/dashboard/license.md).

## Select the address

`blockPage.ipv4` and `blockPage.ipv6` are the addresses that clients get for a blocked name. Clients must reach them.

| Deployment | Address |
|---|---|
| Linux host | The LAN address of the host |
| Docker | The LAN address of the Docker host, not of the container |
| Kubernetes | The address of the block page Service |
| Behind a dnsdist edge | An address of a kudurru node. The page does not run on dnsdist. |
| Three hosts with a virtual IP | The virtual IP, because each host also runs kudurru |

If you do not set an address, kudurru uses the first fixed address of its listeners.
If there is none, the node does not start and names the setting that you must add.

## Set up a Linux host

1. Add these settings to `kudurru.yaml`:

   ```yaml
   blockPage:
     enabled: true
     ipv4: 192.168.1.10
     contact: it@example.net
   blocking:
     defaultResponse: blockPage
   ```

2. Restart the node.

The page listens on port 80. To use a different address or port, set `listeners.blockPage.http`.

## Set up Docker

The files in `deploy/compose/single` contain these lines as comments.

1. In `docker-compose.yml`, publish the port:

   ```yaml
   services:
     kudurru:
       ports:
         - "80:8090"
   ```

2. In `kudurru.yaml`, set the listener and the address of the Docker host:

   ```yaml
   listeners:
     blockPage:
       http: "0.0.0.0:8090"
   blockPage:
     enabled: true
     ipv4: 192.168.1.10
   blocking:
     defaultResponse: blockPage
   ```

3. Apply the change with `docker compose up -d --force-recreate`.

## Set up Kubernetes

1. Add these values. Use an address that your load balancer can assign.

   ```yaml
   blockPage:
     enabled: true
     ipv4: 192.0.2.80
     service:
       type: LoadBalancer
       annotations:
         metallb.io/loadBalancerIPs: 192.0.2.80
   config:
     settings:
       blocking:
         defaultResponse: blockPage
   ```

2. Upgrade the [Helm release](helm.md).

The chart makes a Service with a name that ends in `-blockpage`. It stops with an error if you set no address.

## Check the result

Use a name that is on one of your lists. Replace the address with your own:

```sh
dig @192.168.1.10 www.ads.example A +short
curl -sI -H 'Host: www.ads.example' http://192.168.1.10/
```

The first command prints the address of the page. The second command prints the header `X-Kudurru-Block: 1`.

To see the page with your text, open **System** > **Settings** and click **Preview** in the block page section.

## Use it only for some clients or lists

Do not change `blocking.defaultResponse`. Set **Block response** to **Block page** in the
[policy](../guide/dashboard/policies.md#block-responses) or in the settings of the [list](../guide/dashboard/lists.md#change-a-list).

If `blockPage.enabled` is `false`, the response **Block page** gives `0.0.0.0` and `::`.

## What the client sees

- The blocked name, your title and your message
- The address of the client, the name of the node and the time
- The reason: the list, the rule, the service and the policy
- A link to your contact, and a link to the query log for administrators

You can change these parts:

| Setting | Meaning |
|---|---|
| `blockPage.title`, `blockPage.message` | Plain text on the page |
| `blockPage.contact` | An email address or a web address |
| `blockPage.showDetails` | `false` hides the reason |
| `blockPage.dashboardURL` | The address of the dashboard for the administrator link |

See the [settings reference](../../docs-site/content/reference/configuration.md#blockPage.enabled) for all values. To add
your logo, see [Custom branding](custom-branding.md).

The page finds the reason in the query log of its node, for the last 10 minutes. If there is no match, it checks the
policy of the client address. It then does not know a group that a MAC address, a name or a client ID selects.
The policy on the page can thus be different from the policy that blocked the name.

<a id="unblock-requests"></a>
## Request form

With a license key, the page shows a form to ask for access. Users read [Ask for access](../guide/user-guide.md#ask-for-access).
You [answer the requests](../guide/dashboard/requests.md) in the dashboard. To hide the form, set `unblockRequests.enabled` to `false`.

A follower of a SQLite cluster cannot accept a request. Its page tells the user to ask the administrator.

## HTTPS: why browsers warn

A browser that opens `https://www.ads.example/` needs a certificate for that name. Only the owner of the site can get one.

| Case | What the browser shows |
|---|---|
| `http` address | The block page |
| `https` address, no HTTPS listener (default) | A connection error |
| `https` address, with `listeners.blockPage.https` | A certificate warning, then the page if the user continues |
| `https` address of a site with HSTS, for example most large sites | An error that the user cannot skip |

CAUTION: Do not install the certificate of the block page as a trusted certificate on clients.
A person who gets its key can then imitate any site for these clients.

Apps show their own error. A browser that uses a different secure DNS service does not ask kudurru, and does not show the page.

## Privacy

`querylog.privacy` controls what the page and the requests can show:

| Mode | Reason on the page | Client in a request |
|---|---|---|
| `full` | Yes | The address |
| `anonymize_client` with `prefix` | Yes, for the network of the client | The network, `/24` or `/48` |
| `anonymize_client` with `pseudonym` | Yes | Hidden |
| `hide_domains` | Only from the policy | The address |
| `hide_domains_clients`, `nothing` | Only from the policy | Hidden |

With `prefix`, a device can see the reason of a block that a different device of its network got for the same name.
Devices that share a network or are hidden also share one request for each name. They all see its state and your note.

## Limits

- After you allow a name, or change the page address, clients keep the old answer until the block TTL ends. The default is 10 minutes. Before you change the address, decrease `blocking.blockTTL`.
- The page answers only A and AAAA queries. Other query types get an empty answer.
- One client can open the page 120 times in 1 minute. `blockPage.rateLimit` changes this.
- In a cluster, each node shows its own page. It cannot see the query log of a different node.
