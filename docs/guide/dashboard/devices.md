# Manage laptops with the agent

**Before you start**

- You need the `operator` or `admin` role to change a device. The `auditor` role can read.
- You need a license key that covers managed devices.
- To add your first laptop, follow [Keep your filtering on a laptop](../devices/README.md).

**Filtering** > **Devices** lists the laptops and desktops that run the kudurru agent.
A device belongs to one client group on every network.

## Read the list

1. Open **Filtering** > **Devices**.
2. Compare the number of devices with the limit of your license key.
3. Read the column **Protection**. See [What the colors mean](../devices/status-colors.md).
4. Use **Search devices**, **State** and **Group** to find a device.

![The Devices page with the state, group, owner and last contact of each device.](../images/devices.png)

*Figure 1. Protection is the last report of each device.*

NOTE: The agent on the device sends this report. Your server cannot check it. A
person with administrator rights on the laptop can change it.

## Change several devices at the same time

1. Select the devices in the list.
2. Click **Approve**, **Disable**, **Enable**, **Move** or **Revoke** above the list.

| Action | Result |
|---|---|
| **Approve** | A device that waits for approval can use your server. |
| **Disable** | Your server refuses the device until you click **Enable**. |
| **Move** | The device gets the policies and the settings of a different client group. |
| **Revoke** | The device goes away for good. It needs a new link to come back. |

## Approve the devices that wait

A device that waits for approval gets no answers from your server. The menu shows
the number of these devices beside **Devices**.

1. Click **Show them** above the list. The list shows only the devices that wait.
2. Compare the name of each device with the person that you expect.
3. Select the devices and click **Approve**.

## When a person leaves

If you disable the account of a person, the devices of this person keep working.

1. Disable the [local user](identity.md#local-users) or the [external account](identity.md#external-accounts).
2. Open **Filtering** > **Devices**.
3. Enter the user name in **Search devices**. The search includes the owner.
4. Select the devices that you do not get back and click **Revoke**.
5. For a device that a different person uses now, open its page and change **Owner**.
6. Click the tab **Links** and delete the links of this person.

## Inspect one device

1. Click the name of the device.
2. Read **Protection**. **From address** is the address that the device used last.
3. Read **Reports of the device**.

![The page of a device with its protection, details, ways to the server and times without protection.](../images/device-detail.png)

*Figure 2. The page shows how the device reaches your server, and when it did not.*

| Part of the page | Use it to |
|---|---|
| **Query log** and **As a client** | Read the queries of this device and the policies that apply |
| **Details** | Change the name, the owner or the client group |
| **Ways to this server** | See which address of your server worked |
| **Times without protection** | See when and why the device did not use your server |
| **Changes against the agent** | See if a person stopped the service or changed its DNS settings |
| **Removal code** | Read the code for a client group with **Ask for a code** |

A person who signs in with the name in **Owner** sees the device under **My devices**.

## Manage the links

A laptop connects with a link. The link works for a limited time.

1. Click the tab **Links**.
2. Read **Used** and **Ends**.
3. Click **Delete** for a link that you do not need.

![The Links tab with three links. One is used, one works and one is expired.](../images/device-links.png)

*Figure 3. A deleted link does not change the devices that used it.*

To make a link for many laptops, click **New link** and open **Advanced**.
Set **Number of devices**, or select **Wait for approval**. See
[Many laptops with one link](../../deploy/devices-fleet.md#many-laptops-with-one-link).

## Check the result

Do a DNS query on the laptop and reload the page of the device. **Last seen**
shows the new time within 1 minute. If **Protection** is not **Protected**, run
`kudurru-agent doctor` on the laptop.

| Next task | Page |
|---|---|
| Set what a person can do on the laptop | [Pause the agent and use sign-in pages](../devices/pause-and-sign-in.md#change-what-a-person-can-do) |
| Enroll many laptops | [Many laptops](../../deploy/devices-fleet.md) |
| Use the command line, back up the devices, find a problem | [Maintain devices](../../deploy/devices-maintenance.md) |
