# Allow or deny a domain

Use the **Allowlist** to let a blocked site through, and the **Denylist** to block a
name that no block list contains. The **Domains** page shows both lists together.

**Before you start:** You need the `operator` or `admin` role. The `viewer` role can read the entries.

## Fix a blocked site

First find the exact name. A site can use several names, and the blocked name can be
different from the name in the address bar.

1. Open **Overview** > **Query log**.
2. Enter the address of the device in **Client**.
3. Select **Blocked** in **Status**.
4. Open the site again on the device.
5. Read the name in the new row. Click the row to see the [reason](query-log.md#read-the-reason).

Then allow the name:

1. Open **Filtering** > **Allowlist**.
2. Click **Add to the Allowlist**.
3. Keep the exact type in **Type**.
4. Enter the blocked name in **Domains**.
5. Select **Everyone** or **Some client groups** in **Applies to**.
6. Enter the reason in **Comment**.
7. Click **Add**.

![The Add domains dialog with the action, type, names, client scope and comment.](../images/domains-add.png)

*Figure 1. The same dialog on the Domains page. There you also select the action.*

### Check the result

Open the site again on the device. The query log shows a permitted answer.

If the site stays blocked, the device or its browser can hold the old answer until the block
TTL ends (10 minutes by default). Clear the DNS cache of the device.
If the page shows **Not applied for**, see [below](#policies-that-the-dashboard-cannot-change).

## Block a name

1. Open **Filtering** > **Denylist**.
2. Click **Add to the Denylist**.
3. Select the **Type**.
4. Enter one or more names in **Domains**, one name on each line.
5. Select **Everyone** or **Some client groups** in **Applies to**.
6. Click **Add**.

## Entry types

| Type | Example | Matches |
|---|---|---|
| Exact | `ads.example.com` | Only this name |
| Wildcard | `*.example.com` | `example.com` and all names below it |
| Regular expression | `^ads?[0-9]*\.` | Each name that the expression matches |

CAUTION: A regular expression can match many names that you did not intend.
Click **Test a domain** on its row to check it.

## How allow and deny apply

- An allow entry is stronger than each block list, blocked service, RPZ feed and deny entry of the client.
- A deny entry blocks a name in the same way as a block list.
- An entry for **Everyone** applies through all policies of its namespace.
- An entry for a client group applies only to clients of that group, also when a policy covers more groups.
- You cannot select a group that no policy covers. Its clients use the policy `default`, which they share with other clients.

## Test a name

1. Open **Filtering** > **Domains**.
2. Enter the name in **Name** below **Is it allowed?**.
3. Enter the address of a device in **For client**.
4. Click **Check**.

The check uses the policies and lists of that client.

<a id="checking-disabled-rules"></a>
The result also names matching rules that you turned off. A disabled rule does not allow the name,
because a different rule can still block it. If the page says that it can omit some rules, the
answer itself is still correct.

## Change or remove entries

- Turn off the switch in **On** to stop an entry and keep it on the page.
- Click the pencil icon to change the type, name, clients or comment.
- Click the bin icon to delete the entry.
- Select check boxes to enable, disable or delete many entries together.

![The Domains page with allow and deny rules, client scopes and filters.](../images/domains.png)

*Figure 2. The filters above the table show entries by action, type, state and scope.*

## List exceptions

When you [turn off one entry of a block list](lists.md#turn-off-one-entry), the Allowlist shows it with the
label **exception**. An exception changes only its own list. The row names other lists that still
match the name.

To add an exception here, select **Only in list …** in **Applies to**. Turn off the switch of an
exception, or delete it, to let the list block the name again.

## Policies that the dashboard cannot change

kudurru stores the entries in the lists `ui-allow` and `ui-deny`. Each group with its own entries
has more lists, for example `ui-allow-kids`. kudurru adds these lists to the policies.

It cannot do this for a policy that a file, Kubernetes or an integration manages.
The page then shows **Not applied for** and the name of the policy.

1. Click **Attach** beside the message.
2. Copy the YAML from the dialog.
3. Put it in the file or the resource that defines the policy.

The dialog adds the list to `allowListRefs` or `blockListRefs` of the policy and keeps the other lists.

## Use the command line or the API

These commands add entries for all clients:

```sh
kudurru lists allow example.com
kudurru lists allow --regex '^cdn[0-9]*\.example\.net$'
kudurru lists deny ads.example.com
```

| Task | Call |
|---|---|
| Read entries | `GET /api/v1/allowlist`, `GET /api/v1/denylist` or `GET /api/v1/domains` |
| Add entries | `POST /api/v1/allowlist` or `POST /api/v1/denylist` |
| Change or delete an entry | `PATCH` or `DELETE` on `/api/v1/allowlist/{id}` or `/api/v1/denylist/{id}` |
| Change many entries | `POST /api/v1/allowlist:batch` or `POST /api/v1/denylist:batch` |

In your own BlockList objects, use `spec.sources[].entries` for single names and
`spec.sources[].exclude` to turn off names of a downloaded source. See the
[BlockList reference](../../../docs-site/content/reference/crds/blocklist.md).

On a SQLite cluster, send these changes to the primary.
