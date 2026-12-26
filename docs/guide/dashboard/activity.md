# Read dashboard activity

The **Dashboard** page shows the DNS activity of the last 24 hours. You can also
pause blocking from any page to test if a block list causes a problem.

**Before you start:** You need the `viewer` role or a higher role. To open the
queries behind a number, you need `auditor`, `operator` or `admin`.

## Find what changed

1. Open **Overview** > **Dashboard**.
2. Select **All nodes** or one node in **Node scope** at the top of the page.
3. Read the 4 tiles.
4. Click a bar in **Queries over the last 24 hours** to open the query log for that time.

![The Dashboard with activity totals, a time chart and a notice for access requests.](../images/dashboard.png)

*Figure 1. The Dashboard page.*

| Tile | Meaning |
|---|---|
| **Total queries (24h)** | The number of queries and of active clients |
| **Queries blocked** | The number of blocked queries. The text below counts the different names in all queries. |
| **Percent blocked** | The share of blocked queries. The text below counts the answers from the cache. |
| **Domains on lists** | The number of names on all enabled block lists |

Scroll down for the query types, the upstreams and the top domains and clients.
Click a name or a part of a chart to open the matching queries.
**Data table** shows the values of a chart as text.

The label **approximate** marks estimated numbers. If a node does not answer, the page
shows **Partial results**. Check [Nodes](nodes.md) before you read a lower count as less traffic.

## Pause blocking

You need the `operator` or `admin` role.

CAUTION: The pause applies to all clients. It also stops blocked services, safe
search, RPZ feeds and **Allow only** policies.

1. Click **Disable blocking** at the bottom of the navigation.
2. Click **10 seconds**, **30 seconds**, **5 minutes** or **Indefinitely**.
3. For a different time, enter it in **Other duration** and click **Disable**.
4. Open the blocked site again on the client.
5. Click **Enable blocking** to end the pause early.

![The dialog Disable blocking with fixed times and the field Other duration.](../images/disable-blocking.png)

*Figure 2. The pause starts when you click a time.*

After **Indefinitely**, blocking stays off until a person turns it on.
Zones, policy rewrites and the upstream group of each policy stay active during a pause.

In a cluster, the pause applies to all nodes. Servers without a shared cluster
keep their own state.

To do the same on the command line, use:

```sh
kudurru blocking disable 5m
kudurru blocking status
kudurru blocking enable
```

If the site works during the pause, [allow the blocked name](domains.md#fix-a-blocked-site)
and keep blocking on.

## Check the result

The status area at the bottom of the navigation shows **Blocking enabled**.
If it shows **Blocking is turned off in the settings**, turn on `blocking.enabled` in
[Settings](settings.md).
