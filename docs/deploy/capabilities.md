# What works where

See which functions each deployment has, and what to do when kudurru refuses a request.

| Name on this page | Deployment |
|---|---|
| Standalone | [One node with SQLite](docker.md) |
| Static | [Three hosts with a virtual IP](compose-ha.md), with `cluster.role: static` |
| Primary, follower | [A SQLite cluster](sqlite-cluster.md) |
| Kubernetes | [Helm](helm.md) or [kustomize](kustomize.md). The chart mode `standalone` is a standalone node. |

DNS answers, filtering and statistics work in each deployment.

## Functions of each deployment

"Yes" means that the function works, if you have the permission and the license.
A key such as `read_only` is the answer that you get. See [Refusal keys](#refusal-keys).
"To primary" means that the follower sends the change to its primary.

### Configuration

| Function | Standalone, primary | Static | Follower | Kubernetes |
|---|---|---|---|---|
| Change zones, records, block lists, client groups and policies | Yes | `read_only`: edit the files | To primary | Yes |
| Change allow and deny list entries | Yes | `read_only` | `primary_required` | Yes |
| Block switch | Yes | This node only | To primary | Yes |
| [Dynamic updates](dynamic-updates.md) | Yes | This node only | To primary | Yes |
| Change [TSIG keys](tsig-keys.md) | Yes | `read_only` | `primary_required` | Yes |
| Change cluster settings through the API | Yes | `read_only` | To primary | Only upstreams that you [moved to the dashboard](../guide/dashboard/upstreams.md#upstreams-on-kubernetes). Others: [`managed_by`](../guide/command-line.md), use the Helm values |
| Change node settings through the API | Yes, if the file or environment does not set them | As standalone | `primary_required` | `read_only`: use the Helm values |
| Move upstreams between Helm and the dashboard | `unavailable` | `unavailable` | `unavailable` | Yes |
| Links, approval and changes of [managed devices](devices.md) | Yes | `read_only`: [copy device files](devices.md#static-nodes) | `primary_required` | Yes |
| A laptop enrolls, gets a new credential or leaves | Yes | No | To primary | Yes |
| Store a license key in the dashboard or through the API | Yes, for this node only | `not_implemented`: use the variable or the file | Yes, for this node only | `not_implemented`: use `license.existingSecret` |
| [Integrations](integrations.md) | Yes | View only | Commands: `primary_required` | Cloudflare and UniFi inventory (preview) |
| `kudurru cluster` commands for members | Yes | `unavailable` or `read_only` | Promotion only | `unavailable` |

### Sign-in and accounts

| Function | Standalone, primary | Static | Follower | Kubernetes |
|---|---|---|---|---|
| Password sign-in | Yes | Yes | To primary | Yes |
| `kudurru login --username` | Yes | No. Use a token. | To primary | Yes |
| Your own password and API tokens | Yes | `read_only` | To primary | Yes |
| Provider sign-in (OIDC) in the browser | Yes | Yes | On the primary only | Yes |
| Provider sign-in in the CLI | Yes | Yes | `primary_required` | `cli_login_unavailable` |
| Sign-out at the provider | Yes | Yes | On the primary only | `provider_logout_unavailable` |
| Authenticator codes | Yes | Set up: `read_only` | Set up: `primary_required` | `factor_management_unavailable` |
| List and end sessions | Yes | Yes | Yes | `sessions_unavailable` |
| Manage local users | Yes | `read_only` | `primary_required` | `user_management_unavailable` |
| Manage provider accounts | Yes | `read_only` | `primary_required` | `external_users_unavailable` |
| Manage service accounts and providers through the API | Yes | `read_only` | `primary_required` | `iam_management_unavailable`: use `kubectl` |
| Manage [role bindings](rolebindings.md) through the API | Yes | `read_only` | `primary_required` | `unavailable`: use `kubectl` |

On Kubernetes, the settings for sign-in (`auth.localLogin`, `auth.session.*` and `auth.tokens.maxLifetime`) need a restart of the replicas.

### Use the CLI with a static node

A static node cannot create a token. Give it one at the start:

1. Generate a token with `kudurru token generate`.
2. Set it as `KUDURRU_BOOTSTRAP_TOKEN` before the first start of the node.
3. Save it with `kudurru login --token-stdin`.

### Integrations on Kubernetes

Integrations run only in the namespace of the release.
A command works only on the replica that runs the integration. Other replicas answer 503, and `hint.holder` in the answer names the correct one.

The status of the object shows the functions that do not work on Kubernetes:

| Reason | What to do |
|---|---|
| `NamespaceNotAllowed` | Create the object in the namespace of the release. |
| `UnsupportedOnKubernetes` | Run webhooks on a SQLite node. |
| `RecordPublicationUnsupportedOnKubernetes` | Remove `spec.unifi.inventory`. Client names and groups continue to work. |
| `UniFiPushUnsupportedOnKubernetes` | In `spec.unifi.push`, turn off `dhcpDNSServers`, `mirrorRecords.enabled` and `clientActions`. Client names and groups continue to work. |

## Refusal keys

A refused request has an `error` with a `key`, a `message` and usually a `hint`.
The status is 503, unless the table shows a different one. The same request gives the same answer again, except for `generation_pending`.

### The node cannot make this change

| Key | Meaning | What to do |
|---|---|---|
| <a id="read_only"></a>`read_only` | The node is static, or (status 501) it cannot store node settings. | Edit the files on each node, or change the Helm values. |
| <a id="host_locked"></a>`host_locked` (409) | The file of the node has this setting. | Change it in the file, or remove it there. |
| <a id="env_locked"></a>`env_locked` (409) | An environment variable has this setting. | Change or remove the variable. |
| <a id="license_source_locked"></a>`license_source_locked` (409) | The node reads its license key from an option, a variable or a different file. | Change the key there. The message names the source. |
| <a id="primary_required"></a>`primary_required` | The node is a follower and does not send this change on. Nothing changed. | Send the request to the primary. The message names it. |
| <a id="unavailable"></a>`unavailable` | The function is off, is not in this deployment, or cannot run now. | Read the message and the hint. If it says that nothing was applied, read the current state and send the request again. |
| <a id="not_implemented"></a>`not_implemented` (501) | The integration does not have this command, the node cannot store a license key, or the node runs without this part. | Use a command from the list of actions of the integration. For a license key, use the source in the hint. |

### The result is not known

CAUTION: Do not send these requests again before you read the current state. The change was possibly made.

| Key | Meaning | What to do |
|---|---|---|
| <a id="completion_unknown"></a>`completion_unknown` | The answer of the primary, or of a cluster command, was lost. | Read the object or the enrollment on the primary. |
| <a id="committed_output_unavailable"></a>`committed_output_unavailable` | The change was made, but kudurru cannot show the result, for example the secret of an invitation. | For an invitation, create a new one. For a password change, sign in with the new password. |
| <a id="integration_uncertain"></a>`integration_uncertain` | The provider did not confirm a command. | Read the status and the actions of the integration. |

### The state of the cluster

| Key | Meaning | What to do |
|---|---|---|
| <a id="generation_pending"></a>`generation_pending` | The node prepares its new configuration. | Wait for the time in `Retry-After`, then send the request again. |
| <a id="cluster_fenced"></a>`cluster_fenced` | This old primary knows a newer primary. | Usually nothing. See [an old primary returns](sqlite-join.md#reconnecting-an-old-primary). |
| <a id="cluster_conflict"></a>`cluster_conflict` | Two nodes were promoted. | See [recover from two promotions](sqlite-join.md#recover-from-conflicting-promotions). |

### Functions that Kubernetes does not have

| Key | Function | Use this |
|---|---|---|
| <a id="factor_management_unavailable"></a>`factor_management_unavailable` | Set up or remove an authenticator | The second factor of your identity provider |
| <a id="factor_unavailable"></a>`factor_unavailable` | Sign in with an authenticator code | Sign in without a code |
| <a id="user_management_unavailable"></a>`user_management_unavailable` | Manage local users | Provider sign-in with role bindings. To set a password, run `kudurru admin reset-password` in the pod. |
| <a id="iam_management_unavailable"></a>`iam_management_unavailable` | Manage service accounts and identity providers through the API | `kubectl` with the `ServiceAccount` and `IdentityProvider` objects of kudurru |
| <a id="sessions_unavailable"></a>`sessions_unavailable` | List and end sessions | Sign out in the browser. Sessions end after `auth.session.lifetime`. |
| <a id="external_users_unavailable"></a>`external_users_unavailable` | Manage provider accounts | The identity provider and role bindings |
| <a id="cli_login_unavailable"></a>`cli_login_unavailable` | Provider sign-in in the CLI | `kudurru login --username` or a token |
| <a id="provider_logout_unavailable"></a>`provider_logout_unavailable` | Sign out at the provider | Your kudurru session ended. End the other session at the provider. |

For scripts, see the [API contracts](api-contracts.md).
