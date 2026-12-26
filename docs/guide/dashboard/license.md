# Check license features and limits

**Before you start**

- You need a signed-in dashboard account.
- You need the `admin` role to save a key in the dashboard.
- On Kubernetes, or if a variable holds the key, you need access to the host or the deployment.

## Read the current state

1. Open **System** > **License**.
2. Read **State**, **Plan**, **Read from** and **Expires** under **This node**.
3. Compare node usage with the limit under **Limits**.
4. Check the policy limit.
5. Find the feature you need under **Features**.

![The License page with the current key status, limits and included features.](../images/license.png)

*Figure 1. Included and Needs a key explain feature availability.*

**Managed devices** under **Limits** counts the laptops that run the kudurru agent.

## Save a key

A node with its own data directory can store the key itself.

1. Open **System** > **License**.
2. Paste the complete key in **License key**.
3. Click **Save key**.

![The License key field with the Save key button on the License page.](../images/license-key.png)

*Figure 2. The node checks the key before it saves it. It needs no restart.*

The page shows **The license key is saved**. In a cluster, do this on each node.

If the page has no field, it tells you where the node reads its key. Change the key in
that place. For Helm, use `license.existingSecret`.
[Install a key](../admin/13-license.md#put-a-key-on-a-node) has all ways.

## Without a key

Without a key, configuration is limited to 1 node and the `default` policy.
Additional roles, access requests, audit access and long-term views need a key.
DNS answers continue with no key or an expired key.
Use the [licensing terms](../../../LICENSING.md) to check which agreement applies to your use.

## Check the result

Reload **License**. A key from a file or a variable can take 1 minute to appear.
Confirm the intended plan, limits and feature status.
If the key appears on the wrong node only, check the configuration of every replica.
