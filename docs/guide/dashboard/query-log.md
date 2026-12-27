# Find and explain a DNS answer

The query log shows each query that kudurru recorded, and the reason for its answer.
Use it to find which list or rule blocked a name.

**Before you start:** You need the `auditor`, `operator` or `admin` role.

## Find a query

1. Open **Overview** > **Query log**.
2. Enter the address or name of the device in **Client**.
3. Select **Blocked** in **Status** to see only blocked queries.
4. Enter the name in **Domain**. `*.example.com` matches the subdomains.
5. Press **Enter**.
6. Click the row of the query to open its details.

![The query log with filter fields above a table of queries.](../images/query-log.png)

*Figure 1. The filters are above the table.*

A laptop with the [kudurru agent](../devices/README.md) has the name `device:` and its device name on each network, for example `device:danas-laptop`.
You can also filter by type, upstream, list, zone, policy and time.
The address of the page contains the filters, so you can send it to another administrator.
Click **Clear filters** to start again.

## Read the reason

![A query row expanded with its matched list, rule, client and response details.](../images/query-detail.png)

*Figure 2. The details of a blocked query.*

| Detail | Meaning |
|---|---|
| **Status** | The result, for example `forwarded`, `cached` or `blocked list` |
| **Matched list** | The list that contains the name. `service:` marks a blocked service and `safesearch:` marks safe search. |
| **Rule** | The rule that matched the name |
| **Policy** | The policy that decided |
| **CNAME chain** | The blocked name that the answer points to |
| **Upstream** | The server that answered. `none` means that kudurru did not ask a server. |
| **DNSSEC** | The result of the [DNSSEC validation](../../deploy/dnssec-validation.md) |
| **Client** | The client and its client group |

## Allow or deny the name

You need the `operator` or `admin` role.

- Click **Allow** on a blocked row to add the name to the **Allowlist**.
- Click **Deny** on a different row to add the name to the **Denylist**.

Both buttons add an exact entry for all clients.
To allow a name for one group, use [Allow or deny a domain](domains.md).

## Follow new queries

1. Turn on **Live tail**.
2. Open the site again on the client.
3. Read the new row at the top of the table.
4. Turn off **Live tail** to return to the history.

If a node disconnects, the page shows a warning about partial results.
Reload the page when the node answers again. With a central database, **Live tail**
shows only new queries.

## Download queries

You need the `auditor` or `admin` role.

Click **Export up to 1,000 queries** to download the newest matching queries as JSON.
The file uses the current filters and node scope. In the file, `partial: true` means
that a node did not answer. `cursor_next` means that more rows match.
Use the filters to get fewer rows, or use `GET /api/v1/queries/export` for the next page.
One file contains 16 MiB at most.

## Delete old rows

You need the `admin` role.

CAUTION: You cannot undo this action. The filters and the node scope do not limit it.

1. Open the dashboard on the node whose rows you want to delete.
2. Click **Purge…**.
3. Select **Older than** and enter a time in **Delete rows before**, or select **Every row**.
4. Click **Delete older rows** or **Delete every row**.

This deletes the rows of the node that serves the dashboard. If you use a
[central database](../../deploy/postgres.md), it also deletes the rows there.
The statistics on the **Long-term** page stay.

## Record less

These [settings](../../../docs-site/content/reference/configuration.md#querylog.privacy) change what kudurru records.
They have no effect on old rows.

| Setting | Effect |
|---|---|
| `querylog.privacy` | Hides client addresses, names or both |
| `querylog.exclude.clients` | Does not record these clients |
| `querylog.exclude.domains` | Does not record these names |
| `querylog.retention.raw` | Sets how long kudurru keeps each query. The default is 30 days. |

A [policy](policies.md) can also exclude its clients: turn off **Log these clients' queries**.

A privacy mode also limits the reason that the [block page](../../deploy/blocking-page.md#privacy) can show.

## Use the command line

```sh
kudurru logs --client 192.168.1.23 --limit 100
kudurru logs --domain '*.example.com' --status-class blocked
kudurru logs --follow
```
