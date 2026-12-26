# Check and install a license key

A license key permits more nodes, more policies and more features. kudurru runs without a key.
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
| The dnsdist and keepalived edge, integrations | No | Yes | As agreed |
| Custom branding | No | No | Enterprise only |

NOTE: A key is not a license. Production use by a business or government needs a commercial agreement, also without a key.
[Licensing](../../../LICENSING.md) has the rules and the ways to get a key.

## Read the state

Open **System** > **License**.

![The License page with the current key status, limits and included features.](../images/license.png)

*Figure 1. The state of the key, the limits and the features.*

| State | Meaning |
|---|---|
| No key | The free limits apply. |
| Active | The key is valid. |
| Expired, in grace period | The key expired less than 30 days ago. It still works. |
| Expired | The free limits apply again. |
| Invalid key | kudurru cannot verify the key. The page shows the reason. |

If the cluster has more nodes than the key permits, kudurru refuses changes to the configuration.
DNS, sign-in, the blocking switch and the cache flush continue to work.

After a key ends, your policies stay and keep working. You cannot create new policies.
Role bindings stay too, but they give no access until you install a valid key.

<a id="put-a-key-on-a-node"></a>

## Install a key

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

Every node needs the key. A dnsdist or keepalived container also needs it for its first start.
kudurru reads a key file again each minute. A new environment variable needs a restart.

## Check the result

Open **System** > **License** after 1 minute. **State** is **Active**.

You can also check a key on the host:

```sh
kudurru license verify - < license.key
docker exec kudurru kudurru license status
```

`verify` checks the key itself. `status` shows the key that the node in this container finds.
