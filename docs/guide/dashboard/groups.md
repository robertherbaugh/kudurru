# Put clients into groups

A client group is a set of devices. You make a group so that a [policy](policies.md)
can give these devices their own rules.

**Before you start:**

- You need the `operator` or `admin` role.
- Give each device a fixed address, for example with a [DHCP reservation](../dhcp/reservations.md).
- To give a group its own policy, you need a [license key](license.md).

CAUTION: If all queries come from the address of your router, kudurru sees only one client.
Tell the router to give the kudurru address to the devices as their DNS server.
See [Troubleshooting](../troubleshooting.md).

## Create a group

1. Open **Filtering** > **Groups**.
2. Click **New group**.
3. Enter a **Name**, for example `kids`, and click **Next**.
4. Click **Add matcher**.
5. Select the kind and enter the value.
6. Click **Next**.
7. Select the policies that apply to the group and click **Next**.
8. Read the summary and click **Create group**.

![The Members step with Add matcher and recently seen clients.](../images/group-wizard-members.png)

*Figure 1. Click Add beside a client of the last 24 hours to use its address.*

Click **Paste many** to add a list of addresses.

## Kinds of matcher

A client is in the group when one of the matchers matches it.

| Kind | Example | Needs |
|---|---|---|
| **IP address** | `192.168.1.30` | Nothing more |
| **CIDR range** | `192.168.1.0/24` | Nothing more |
| **MAC address** | `aa:bb:cc:dd:ee:ff` | An integration that knows the device, or a lease from the DHCP server of kudurru |
| **Client ID** | `kids-tablet` | A device that sends the ID on an encrypted DNS connection |

DNS queries do not contain a MAC address. Without a source for it, a MAC matcher matches nothing.
Read [Client identity](../../deploy/client-identity.md) before you use the last 2 kinds.

## When more than one group matches

kudurru uses the most exact match. An IP address is stronger than a MAC address, and a MAC
address is stronger than a range. A small range is stronger than a large range.

If 2 groups contain the same address, the client is in both groups, and the policies of both apply.
A client that no other group matches is in the group `default`.

## Check the result

1. Send a query from the device.
2. Open **Filtering** > **Clients** and click the device.
3. Check that **Groups** shows your group.
4. Read [Policy right now](clients.md#see-the-rules-of-a-client) to see which policy decides.

## Change a group

Open **Filtering** > **Groups** and click **Open** for the group.

![The page of a group with its members, the clients of the last 24 hours and the policies that apply.](../images/group-detail.png)

*Figure 2. The page of a group.*

- Click **Edit** in **Members** to change the matchers.
- Click **New policy** in **Policies that apply** to make a policy for this group.
- Click **Disable** to stop the group. Its clients then use the next group that matches, or `default`.
- Click **Delete** to remove the group. You cannot undo this. You cannot delete `default`.

You can also [add a client to a group](clients.md#add-a-client-to-a-group) from the **Clients** page.
A group that a file or Kubernetes manages is read-only in the dashboard.

## Exempt a group from the UDP rate limit

Use this for a busy device that reaches the [UDP rate limit](../../deploy/dns-controls.md).

1. Open the group.
2. Click **Edit** in **UDP rate limit**.
3. Select **Exempt members from the UDP rate limit**.
4. Save the change.

In a file or a Kubernetes resource, set `spec.rateLimitExempt: true`.
The exemption changes only this limit. Policies and access rules still apply.
If a client is in several groups, one exempt group is sufficient.

## Laptops with the agent

A laptop with the kudurru agent belongs to the group in its device record. Matchers do
not apply to it, and it is in no other group. To put it in a different group:

1. Open **Filtering** > **Devices**.
2. Select the device.
3. Click **Move** and select the group.

The section **Managed devices** of a group controls the agent. For example, it sets the longest pause, and
what happens when your server is out of reach. See [all settings](../../deploy/devices-fleet.md#settings-of-a-client-group).

![The Managed devices section of a client group in edit mode.](../images/device-group-settings.png)

*Figure 3. The settings apply to each managed device of this group.*

## Use the command line

```sh
kudurru get clientgroups
kudurru describe clientgroup kids
```
