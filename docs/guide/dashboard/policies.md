# Give each group its rules

A policy says which lists and services apply to which client groups, and when. Use
policies to give, for example, the tablets of children more rules than your own laptop.

**Before you start:**

- You need the `operator` or `admin` role.
- You need a [client group](groups.md) and the [lists](lists.md) that the policy uses.
- You need a [license key](license.md) for a second policy. Without a key, [change the policy](#change-a-policy) `default`.

## Create a policy

1. Open **Filtering** > **Policies** and click **New policy**.
2. On **Who**, enter a **Name**, select the **Client groups** and enter a **Priority**. Click **Next**.
3. On **What**, select the **Block lists** and **Allow lists**. Click **Next**.
4. On **Safe search**, turn on **Enforce safe search** if you want it. Click **Next**.
5. On **How**, keep the defaults or change the [answer for blocked names](#block-responses). Click **Next**.
6. On **When**, keep **Always** or select **Only during a time window**. Click **Next**.
7. On **Review**, read the summary and click **Create policy**.

![The Who step with a policy name, client groups and priority.](../images/policy-wizard-who.png)

*Figure 1. The highest priority number wins.*

### What: lists and services

The **What** step also blocks full services, for example TikTok, and content categories, for example gambling.
See [Services and safe search](../../deploy/blocked-services.md).

CAUTION: **Allow only** blocks each name that is not on an allow list. Most sites and apps stop.
Use it only for a closed set of sites, for example for young children.

### How: answers and upstreams

| Field | Meaning |
|---|---|
| **Block response** | The answer for a blocked name |
| **Block TTL** | How long a client can keep the blocked answer. The default is 10 minutes. |
| **Upstream group** | The [upstream group](upstreams.md) for the permitted queries of these clients |
| **Log these clients' queries** | Off keeps the queries of these clients out of the query log, the statistics and all additional destinations |

A change of **Log these clients' queries** has no effect on old rows. To exclude clients without a policy,
use the setting [`querylog.exclude.clients`](query-log.md#record-less).

The step also has rewrites, DNS64 and IPv6 filters. See [Response processing](../../deploy/response-processing.md).

### When: time window

1. Select **Only during a time window**.
2. Select the days.
3. Enter **Start** and **End**.
4. Select the **Time zone**.

A window can cross midnight. It then belongs to the day on which it starts.
A window from 21:00 to 07:00 on Sunday to Thursday covers school nights.

![The step When of the wizard New policy with the choices Always and Only during a time window.](../images/policy-wizard-when.png)

*Figure 2. The policy applies only in the time window.*

## Block responses

| Response | What the client gets |
|---|---|
| **NXDOMAIN** | The name does not exist. |
| **0.0.0.0 / ::** | An address that does not work. Apps stop immediately. This is the default. |
| **REFUSED** | The server refuses to answer. Some clients then ask a different DNS server. |
| **Custom IP** | An address that you select, for example your own web server |
| **Block page** | The address of the [block page](../../deploy/blocking-page.md), which explains the block |

The response of a list is stronger than the response of the policy. The policy is stronger than the
setting `blocking.defaultResponse`.

## When more than one policy applies

- The policy with the highest priority decides **Allow only**.
- For each other setting, the first policy that sets a value decides. The order is the priority.
- kudurru adds the lists and services of all active policies together.
- An allow list of one policy is stronger than the block lists of all the policies.
- If no policy of the client is active, the policy `default` applies.

## Check a policy

Open **Filtering** > **Policies** and click the policy. **Right now** shows its state.

![A policy detail page with its current state, schedule, priority and editable sections.](../images/policy-detail.png)

*Figure 3. The page of a policy.*

| State | Meaning |
|---|---|
| **Active** | The policy applies now. |
| **Shadowed** | The policy applies, but a policy with a higher priority decides settings for the same groups. |
| **Scheduled off** | The time is not in the time window. |
| **Disabled** | A person turned off the policy. |

To test one name with the rules of one client, open **System** > **Tools** and enter the address of the
client in **As client**. The [page of a client](clients.md#see-the-rules-of-a-client) shows which policy decides.

A device that uses a VPN or a different DNS server does not send its queries to kudurru.
A policy cannot control these queries.

## Change a policy

1. Open the policy.
2. Click **Edit** in the section that you want to change.
3. Save the change.

- Click **Disable** to stop the policy and keep it.
- Click **Delete** to remove it. You cannot undo this.

A policy that a file or Kubernetes manages is read-only in the dashboard. Change its source.

## Use the command line

```sh
kudurru get policies
kudurru describe policy kids
kudurru apply -f policy.yaml
```

The [Policy reference](../../../docs-site/content/reference/crds/policy.md) lists all fields.
