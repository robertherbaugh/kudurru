# Add and check block lists

A block list is a set of names that kudurru blocks. An allow list is a set of names
that kudurru never blocks. A list has an effect only when a [policy](policies.md) uses it.

**Before you start:** You need the `operator` or `admin` role. The `viewer` role can read lists.

A new node uses the small list `starter` (about 2,800 names). Add a second
list if you need more protection.

To allow or deny only a few names, use [Allow or deny a domain](domains.md).

## Add a list

1. Open **Filtering** > **Lists**.
2. Click **New list**.
3. Select **Block list** and click **Next**.
4. Select one of the **Well-known lists**, or click **Add a URL**, or enter names in **Paste entries**.
5. Click **Next**.
6. Enter a **Name**, for example `home-ads`.
7. Select `default` in **Use in policies**.
8. Click **Next** and read the summary.
9. Click **Create list**.

![The New list wizard on Sources, with well-known block lists and their licenses.](../images/list-wizard-sources.png)

*Figure 1. Select one or more sources for the list.*

![The Options step with Name, Use in policies and the Start enabled switch.](../images/list-wizard-options.png)

*Figure 2. Select the policies that use the list.*

CAUTION: A large list can block a site that you need, and it uses more memory on each node.
Start with one list.

On the **Options** step, you can also change these items:

| Item | Meaning |
|---|---|
| **Refresh interval** | How often kudurru downloads the URLs again. The default is every day. |
| **Block response** | The answer for a blocked name. The default is the response of the policy. See [Block responses](policies.md#block-responses). |

Click **Add an RPZ feed** on the **Sources** step to use a [response policy zone](../../deploy/rpz.md).

## Check the result

1. Open the list. **Entries** is more than 0 and the status is **OK**.
2. Look at **Used by**. It names the policies that use the list.
3. Send a query for a name on the list from a client.
4. Find the query in the [query log](query-log.md). **Matched list** shows your list.

If the list blocks a site that you need, [allow the blocked name](domains.md#fix-a-blocked-site).

## Find which list contains a name

1. Open **Filtering** > **Lists**.
2. Enter the name in **Domain** below **Which lists contain a domain?**.
3. Click **Search**.

The page shows each list that contains the name and the rule that matches it.

## Read the health of a list

| Health | Meaning | What to do |
|---|---|---|
| **OK** | The node uses the list. | Nothing |
| **OK, N invalid** | kudurru could not read N lines and ignored them. | Check the format of the source. |
| **pending** | The node did not load the list yet. | Wait for the first download. |
| **unavailable, cached** | The last download failed. The node uses the older copy. | Read the **Error** column of the source. |
| **unavailable** | The download failed and there is no copy. | Correct the URL or the network, then click **Refresh now**. |
| **invalid** | kudurru cannot use the list. | Read **Status** on the page of the list. |

**Unsupported rules** counts valid rules that kudurru does not apply.
[Diagnosis](diagnosis.md) also reports lists with a problem.

## Change a list

Open the list from **Filtering** > **Lists**. On its page you can:

- turn the whole list on or off with **Enabled**
- turn one source on or off with its switch
- click **Add source** to add a URL, pasted entries, a file, a ConfigMap or an RPZ feed
- click **Refresh now** to download all URLs immediately
- change the mode, the block response, the refresh interval and the comment in **Settings**
- click **Delete list** to remove the list. The policies then stop using it.

CAUTION: You cannot undo **Delete list**. Turn off **Enabled** if you want to stop the list for some time.

A list that a file or Kubernetes manages is read-only in the dashboard. Change the file or the resource.
On a SQLite cluster, change single entries on the primary.

## Turn off one entry

Use this when a list blocks one name that you need, but you want to keep the other names.

1. Open the list.
2. Click **Entries** in the row of the source.
3. Enter a part of the name in **Search entries**.
4. Turn off **Enabled** for the entry.

![The entries of a list source with a search field and a switch for each entry.](../images/list-source-entries.png)

*Figure 3. The entries of one source.*

The entry stays off after each refresh. A different list can still block the name.
The entry also shows on the **Allowlist** as a [list exception](domains.md#list-exceptions).

## Formats

| Format | Example |
|---|---|
| hosts file | `0.0.0.0 ads.example.com` |
| One domain per line | `ads.example.com` |
| Adblock syntax | `\|\|ads.example.com^` |
| Regular expressions | `^ads?[0-9]*\.` |

**Detect automatically** reads the first lines and selects the format.
With **Include subdomains** on, plain names also match the names below them.

## Limits

- kudurru downloads only `http` and `https` URLs. To refuse `http`, use [HTTPS-only downloads](../../deploy/download-policy.md).
- kudurru refuses URLs with loopback, link-local and cloud metadata addresses. Set `blocking.allowLocalListURLs` to permit them.
- An allow list is stronger than each block list of the same client. See [How kudurru decides](../concepts.md).

## Use the command line

```sh
kudurru lists list
kudurru lists search ads.example.com
kudurru lists refresh home-ads
```
