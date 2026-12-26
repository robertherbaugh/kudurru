# Troubleshooting

Find the cause of a problem and the page with the solution.

## Start here

1. Open **System** > **Diagnosis**. A message frequently names the cause and the object.
2. Open **Overview** > **Query log** and click the query. The details show the reason for the answer.
3. Repeat the query with [**Tools** > **Query (dig)**](dashboard/tools.md#test-a-name). Enter the address of the client in **As client**.
4. On the host, check the node:

   ```sh
   docker exec kudurru kudurru doctor
   docker logs --tail 100 kudurru
   ```

## A name is not blocked

Do these checks in this order:

1. Find the name in the query log. If it is not there, the client does not use kudurru. Look for a VPN or secure DNS in its browser. Then [connect the client](first-steps/connect.md) again.
2. Make sure that the status area shows **Blocking enabled**.
3. [Find out which list contains the name](dashboard/lists.md#find-which-list-contains-a-name). If no list contains it, [deny the name](dashboard/domains.md#block-a-name).
4. Make sure that the list is on, and that a policy of the [client group](dashboard/clients.md#see-the-rules-of-a-client) uses it.
5. Make sure that no allow list contains the name. An allow list has priority.
6. Make sure that the name is not in one of your zones. Block lists do not apply to your zones.
7. Wait until the client removes the old answer, or restart the client.

## A name is blocked by mistake

1. Open the query in the query log. Read **Matched list** and **Rule**.
2. [Allow the name](dashboard/domains.md#fix-a-blocked-site) for all clients or for one group. You can also [turn off one entry](dashboard/lists.md#turn-off-one-entry) of the list.
3. Wait up to 10 minutes. The client keeps the block response for this time.

## Start and sign-in

| Symptom | Cause | Action |
|---|---|---|
| The container does not start. The log shows that the address is in use. | A different program uses port 53. | [Make port 53 free](first-steps/install.md#prepare-the-host). |
| The container starts again and again. The log shows the help text. | The command `serve` is missing. | Add `serve` after the image name. |
| The node stops with an error about the data version. | A newer version wrote the data. | Use the newer version, or [restore the backup](maintenance.md#restore) for the old one. |
| The browser shows a certificate warning. | The node uses its own certificate. | Accept it, or set your own [certificate](../../docs-site/content/reference/configuration.md#listeners.api.tls.certFile). |
| You lost the password or the authenticator. | | [Recover on the host](maintenance.md#recover-a-lost-admin-password). |
| The sign-in shows a rate limit. | There were too many failures. | Wait 5 minutes for one address, or 15 minutes for one user name. |
| The dashboard signs you out. | [The session ended](dashboard/access.md#end-a-browser-session). This is normal after 30 minutes. | Sign in again. |
| The button for single sign-on does not show. | The provider has an error, its origin is not permitted, there is no license key, or the node is a follower. | Read **Diagnosis**. Check the [provider](dashboard/identity.md#sign-in-providers) and the [license](dashboard/license.md). |
| A person signs in but has no access. | No role binding matches, or the license key does not include roles. | [Add a role binding](../deploy/rolebindings.md) or install a [key](dashboard/license.md). |
| A page shows **Not permitted**. | Your role does not have the permission. | Ask an administrator for a different [role](concepts.md#roles). |
| The command line shows `password_change_required`. | Somebody reset the password of the account. | Sign in to the dashboard and set a new password. |

## Filtering

| Symptom | Cause | Action |
|---|---|---|
| A list has no effect. | It is off, or no policy uses it. | Check **Enabled** and **Used by** on the page of the list. |
| A list is **unavailable** or **invalid**. | The download failed, or lines have the wrong format. | [Read the health of the list](dashboard/lists.md#read-the-health-of-a-list). |
| A client gets the wrong rules. | It is in a different group, or a policy with a higher priority applies. | [See the rules of the client](dashboard/clients.md#see-the-rules-of-a-client). |
| All queries come from the router. | The router forwards DNS or replaces the addresses. | Give the clients the address of the node through DHCP. On Kubernetes, read the [runbook](../deploy/runbooks.md#clients-show-only-the-gateway). |
| A policy applies at the wrong time. | The time zone is wrong. | Check **Time zone** in the [time window](dashboard/policies.md#when-time-window). |
| **Domains** shows **Not applied for** a policy. | A file or Kubernetes manages the policy. | [Add the list to the policy](dashboard/domains.md#policies-that-the-dashboard-cannot-change) there. |

## DNS

| Symptom | Cause | Action |
|---|---|---|
| All names get `SERVFAIL`. | The upstreams do not answer, or the node is not ready. | Run `docker exec kudurru kudurru health --ready`. Then check the [upstream group](dashboard/upstreams.md#read-the-health-of-a-group). |
| All names get `SERVFAIL` after a change of the encryption key. | A stored secret still needs the old key. | [Add the previous key again](maintenance.md#rotate-the-encryption-key). |
| An upstream group shows `0 of N healthy`. | The firewall, the port or the transport is wrong, or the node cannot find the server name. | Check the network. For a server name, set the [bootstrap resolvers](dashboard/upstreams.md#set-the-bootstrap-resolvers). |
| A recursive group shows **resolver in backoff**. | A firewall or your provider blocks port 53. | Permit UDP and TCP port 53 to all addresses, or [use a forwarding group](dashboard/upstreams.md#create-an-upstream-group). |
| One name gets `SERVFAIL` with `dnssec_bogus`. | Its DNSSEC signatures are not correct. | [Read the DNSSEC failure](dashboard/upstreams.md#read-dnssec-failures). |
| Local names of the router get `NXDOMAIN`. | The upstream does not know them. | [Send the local domain to the router](dashboard/upstreams.md#keep-the-names-of-your-router). |
| A name in your zone does not resolve. | The record is missing, or the zone is not ready. | Check the [zone](dashboard/zones.md). |
| An answer is old after a change. | A cache keeps it for its TTL. | [Flush the name](dashboard/tools.md#remove-an-answer-from-the-cache) and wait for the client. |

## Block page and requests

| Symptom | Cause | Action |
|---|---|---|
| The browser shows an error, not the block page. | The block page is off, or its port is not open. | Check the [setup](../deploy/blocking-page.md#check-the-result). |
| The answer is `0.0.0.0`. | The block response is not **Block page**. | Set `blocking.defaultResponse` to `blockPage`, or change the [policy](dashboard/policies.md#block-responses). |
| A site shows a certificate warning. | The block page cannot have a certificate for the site. | This is normal. Read [why browsers warn](../deploy/blocking-page.md#https-why-browsers-warn). |
| The page has no form. | Requests are off, or the license key does not include them. | Check `unblockRequests.enabled` and the [license](dashboard/license.md). |
| Requests are paused. | Too many requests wait. | [Answer or delete requests](dashboard/requests.md). |
| An approval has no effect. | A file or Kubernetes manages the policy of the client. | Read the message of the approval. Change the policy there. |

## Laptops with the agent

| Symptom | Cause | Action |
|---|---|---|
| **Devices** shows **Laptops cannot reach this server**. | A different program uses port 8443. | Stop that program, or set [`listeners.devices.address`](../../docs-site/content/reference/configuration.md#listeners.devices.address). |
| **Add a device** shows **This server does not answer at** and an address. | The container does not publish port 8443, or a firewall blocks it. | [Open port 8443 on the node](devices/before-you-start.md#2-open-port-8443-on-the-node). |
| You cannot add a laptop. | There is no license key, or the key covers fewer devices. | [Install a key](dashboard/license.md#install-a-key), or revoke a device that you do not use. |
| A laptop is not protected. | It cannot reach your server, or the server refuses it. | Run `kudurru-agent doctor` on the laptop. [Find out why](devices/status-colors.md#find-out-why) explains the result. |

[Maintain devices](../deploy/devices-maintenance.md#troubleshooting) has more symptoms.

<a id="the-system"></a>

## Nodes, settings and license

| Symptom | Cause | Action |
|---|---|---|
| A button is gray. | A file or Kubernetes owns the object, or your role does not permit the change. | Read the tooltip and the [owner badge](concepts.md#who-can-change-an-object). |
| kudurru refuses a change of a setting. | It is `host only`, the environment sets it, or Kubernetes controls the settings. | Change it at [its source](dashboard/settings.md#where-kudurru-keeps-the-value). |
| A change in `kudurru.yaml` has no effect. | The database keeps the cluster settings after the first start, or the node needs a restart. | Change it in [**Settings**](dashboard/settings.md), or restart the node. |
| The error `license_required` shows. | The feature, a second policy, a managed device or the number of nodes needs a key. | [Install a key](dashboard/license.md#install-a-key). DNS is not affected. |
| The dnsdist or keepalived container does not start. | It has no license key. | Give the key to this container too. |
| The error `primary_required` shows. | The node is a follower. | Use the primary. [What works where](../deploy/capabilities.md) lists these changes. |
| A node shows **readiness unknown**, or statistics are partial. | The nodes cannot reach each other. | Check TCP port 8082 between the nodes. |

[What works where](../deploy/capabilities.md#refusal-keys) explains each other error key of the API.

## Get help

Collect this information:

- the output of `kudurru version` and `kudurru doctor`
- the messages on **Diagnosis**
- the lines of the log from the time of the problem

Remove passwords, tokens and keys. Then report the problem on
[GitHub](https://github.com/robertherbaugh/kudurru/issues).
For a security problem, follow the [security policy](../../SECURITY.md).
