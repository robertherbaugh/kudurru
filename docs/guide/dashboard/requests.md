# Answer an access request

A user who opens a blocked site can ask for access on the block page. The
**Requests** page shows these requests. You approve or deny them there.

**Before you start:**

- You need the `operator` or `admin` role. The `auditor` role can only read requests.
- You need a [license key](license.md).
- Set up the [block page](../../deploy/blocking-page.md). Its request form is on by default.

The block page itself does not need a key. Tell your users to read
[Ask for access](../user-guide.md#ask-for-access).

## Review a request

1. Open **Filtering** > **Requests**. The badge in the navigation shows the number of pending requests.
2. Click the name to open the request.
3. Read the requester, the reason and **Why blocked**.
4. Read the recent queries of the client.

![The Requests page with pending requests, client details and decision actions.](../images/requests.png)

*Figure 1. The Requests page.*

The user typed the name, the contact and the reason. kudurru does not check them.
**asked N times** means that the user sent the form again.
The privacy setting of the query log can hide the client.

## Approve a request

1. Click **Approve**.
2. Select **Everyone** or **The requester's group** in **Scope**.
3. Select **This name only** or **This name and its subdomains** in **Match**.
4. Select a **Duration**. The default is **Permanently**.
5. Enter a **Note** if you want. The user sees it on the block page.
6. Click **Approve**.

![The dialog for an approval with the fields Scope, Match, Duration and Note.](../images/request-approve.png)

*Figure 2. Select the smallest scope that solves the problem.*

kudurru adds an entry to the [Allowlist](domains.md). When a time limit ends,
kudurru removes the entry that this approval added.

CAUTION: **Everyone** allows the name for all clients of the policies in the namespace.
This includes clients with an **Allow only** policy.

You cannot approve a request for a group that no policy covers. kudurru does not change a
policy that a file or Kubernetes manages. The dashboard names these policies.
[Add the allow list to them](domains.md#policies-that-the-dashboard-cannot-change).

## Deny or revoke

1. Click **Deny** on a pending or approved request.
2. Enter a **Note** if you want. The user sees it.
3. Click **Deny**.

When you deny an approved request, kudurru removes the entry that the approval added.
The site is blocked again.

## Delete a request

1. Open the request.
2. Click **Delete**.
3. Click **Delete request**.

CAUTION: When you delete a request with a permanent approval, the allow entry stays.
To stop the access, deny the request first.

You must deny a time-limited approval before you can delete its request.

## Limits

| Limit | Default | Setting |
|---|---|---|
| Requests of one client in 1 hour | 5 | `unblockRequests.rateLimit` |
| Pending requests in the cluster | 1,000 | `unblockRequests.maxPending` |
| Time until a pending request expires | 14 days | `unblockRequests.pendingExpiry` |
| Time until kudurru deletes a decided request | 30 days | `unblockRequests.retention` |

To turn off the form, set `unblockRequests.enabled` to `false`.
On a SQLite cluster, decide requests on the primary.

## Use the API

| Task | Call |
|---|---|
| List requests | `GET /api/v1/unblockrequests` |
| Approve | `POST /api/v1/unblockrequests/{namespace}/{name}/approve` |
| Deny or revoke | `POST /api/v1/unblockrequests/{namespace}/{name}/deny` |
| Delete | `DELETE /api/v1/unblockrequests/{namespace}/{name}` |

On Kubernetes, an identity needs the custom verb `decide` on `unblockrequests.kudurru.io` to approve or deny.
This verb is sufficient to change the Allowlist through an approval. Give it only to people who
are permitted to change the Allowlist.

## Check the result

Ask the user to open the site again. The browser can keep the blocked answer until the
block TTL ends (10 minutes by default). Then find the new answer in the [query log](query-log.md).
