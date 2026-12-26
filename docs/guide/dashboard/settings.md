# Change a setting

Change how a node or the full cluster operates.

**Before you start:** You need the role Admin. Write down the old value before you change it.

## Change a value

1. Open **System** > **Settings**.
2. Click **Expert** to see all settings.
3. Enter a part of the name in **Search all settings**.
4. Read the description and the labels.
5. Change the value.
6. Click **Save**.

![Expert settings with keys, scope labels, descriptions and editable fields.](../images/settings-expert.png)

*Figure 1. The view Expert.*

The view **Basic** shows only the settings that most administrators need.
Click **Reset to default** and then **Save** to go back to the default value.

| Label | Meaning |
|---|---|
| `cluster` | The setting applies to all nodes. |
| `node` | The setting applies to this node only. |
| `changed` | The value is not the default. |
| `host only` | Change it in `kudurru.yaml` or in the environment of the node. |
| `environment` | An environment variable sets the value. Change it there. |
| `restart` | Restart the node to apply the value. |

The [settings reference](../../../docs-site/content/reference/configuration.md) has each setting with its default and limits.

## Where kudurru keeps the value

| Installation | What happens when you save |
|---|---|
| Docker and Linux | The database keeps the value. A restart does not remove it. |
| Follower in an SQLite cluster | The follower sends a cluster setting to the primary. It refuses a node setting. Set that value in the file or environment of the follower. |
| Static cluster | kudurru refuses a cluster setting. Change `kudurru.yaml` on each node. |
| Kubernetes | kudurru refuses the change. Set `config.settings` in the [Helm values](../../deploy/helm.md). Only the [upstreams](upstreams.md#upstreams-on-kubernetes) can move to the dashboard. |

If a banner says **Kept in memory only**, a restart removes the value. Put it in `kudurru.yaml` to keep it.

## Change the appearance

Click the palette icon in the top bar. Select **Auto**, **Light** or **Dark**, a **Theme** and **High contrast**.
Only your browser keeps these choices.

## Use the command line

```sh
kudurru settings get
kudurru settings set cache.maxEntries=200000
kudurru settings set cache.maxEntries-
```

The last command sets the default value again.

## Check the result

Reload the page and read the value again.
If the page shows **Restart required**, restart the node, for example with `docker restart kudurru`.
