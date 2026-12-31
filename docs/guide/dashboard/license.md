# Check and install a license key

A license key permits more nodes, more policies, managed devices and more features. kudurru runs without a key.
DNS never depends on a key: a node answers queries in the same way with an expired key or no key.

<a id="what-a-key-changes"></a>

## What a key changes

| | No key | Personal or nonprofit key (free) | Commercial key |
|---|---|---|---|
| Nodes in one cluster | 1 | 3 | As agreed |
| Policies | 1, the policy `default` | No limit | No limit |
| Roles other than the first administrator | No | Yes | As agreed |
| Single sign-on, audit log, access requests | No | Yes | As agreed |
| Statistics older than 24 hours | No | Yes | As agreed |
| [Managed devices](../devices/README.md): laptops and desktops with the kudurru agent | No | 100 | The number in the key |
| The dnsdist and keepalived edge, integrations | No | Yes | As agreed |
| Custom branding | No | No | Enterprise only |

NOTE: A key is not a license. Production use by a business or government needs a commercial agreement, also without a key.
[Licensing](../../../LICENSING.md) has the rules. [What counts as a managed device](../../enterprise.md#what-counts-as-a-managed-device) shows how to count them.

## Read the state

Open **System** > **License**.

![The License page with the current key status, limits and included features.](../images/license.png)

*Figure 1. The state of the key, the nodes and managed devices in use, and the features.*

| State | Meaning |
|---|---|
| No key | The free limits apply. |
| Active | The key is valid. |
| Expired, in grace period | The key expired less than 30 days ago. It still works. |
| Expired | The free limits apply again. |
| Invalid key | kudurru cannot verify the key. The page shows the reason. |

If the cluster has more nodes than the key permits, kudurru refuses changes to the configuration.
DNS, sign-in, the blocking switch and the cache flush continue to work.
You can also install a new key, and disable or revoke a managed device.

## When a key ends

| Item | What happens |
|---|---|
| DNS | Nothing changes. |
| Policies | They stay and keep working. You cannot create new policies. |
| Role bindings | They stay, but they give no access until you install a valid key. |
| Managed devices | They keep their DNS and their policies. You can change, reconnect, disable and revoke them. You cannot add a device. |

The same applies to managed devices if the new key covers fewer devices than you have.

## Get a key

1. Open [kudurru.io/license](https://kudurru.io/license) and complete the form.
2. Open the link in the email that you get. It confirms your address.
3. Copy the key from the second email.

A personal key is free and usually arrives immediately. A small number of requests wait for an approval, and an email tells you about it.
For a commercial key, give the number of nodes, laptops and desktops. You can also write to <hello@kudurru.io>.

<a id="put-a-key-on-a-node"></a>

## Install a key

### In the dashboard

Use this on a node that has its own data directory, for example with Docker or a Linux package. You need the role Admin.

1. Open **System** > **License**.
2. Paste the complete key in **License key**.
3. Click **Save key**.

![The License page of a node without a key. It shows the License key field and the button Save key above the state and the limits.](../images/license-key.png)

*Figure 2. The node checks the key before it saves it.*

The page shows **The license key is saved**. The node uses the key immediately, without a restart.
In a cluster, each node keeps its own key. Do these steps in the dashboard of each node.

The node stores the key in the file `license.key` in its data directory. The audit log and the log of the node do not contain the key.

| What you see | What to do |
|---|---|
| **The key was not accepted** | Copy the complete key again. The node also refuses a key that is not valid yet, or that expired more than 30 days ago. |
| The message names a different source of the key | That source has priority. Change the key [there](#in-the-configuration). |
| You cannot use the field | On Kubernetes and on static nodes, [use the configuration](#in-the-configuration). |

### In the configuration

kudurru uses the first of these sources that has a key:

1. The option `--license-key` of `kudurru serve`
2. The environment variable `KUDURRU_LICENSE_KEY`
3. The file that `KUDURRU_LICENSE_KEY_FILE` names
4. The file `license.key` in the data directory

| Installation | What to do |
|---|---|
| Docker | Put the key in `secrets/license_key`. Create the container again with `-e KUDURRU_LICENSE_KEY_FILE=/run/secrets/license_key`. |
| Docker Compose | Set `KUDURRU_LICENSE_KEY` in the environment of `docker compose`. Then run `docker compose up -d`. |
| Linux package | Put the key in `/var/lib/kudurru/license.key`. The user `kudurru` must be able to read it. |
| Helm | Set [`license.existingSecret`](../../deploy/helm.md#license-key). |

Every node needs the key. A dnsdist or keepalived container also needs it for its first start, and only from the configuration.
kudurru reads a key file again each minute. A new environment variable needs a restart.

## Check the result

Open **System** > **License**. **State** is **Active**. A key from the configuration can take 1 minute to show.

You can also check a key on the host:

```sh
kudurru license verify - < license.key
docker exec kudurru kudurru license status
```

`verify` checks the key itself. `status` shows the key that the node in this container finds.
