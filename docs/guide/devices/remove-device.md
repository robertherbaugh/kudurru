# Remove a device

**Before you start**

- You need the `admin` or `operator` role in the dashboard.
- To remove the agent, you need administrator rights on the laptop.

| What you want | What to do |
|---|---|
| Stop using the agent on a laptop that you have | [Remove the agent](#remove-the-agent) |
| Cut off a laptop that is lost, stolen or given away | [Revoke the device](#revoke-a-lost-laptop) |
| Stop a laptop for some time | Click **Disable** on its page, and **Enable** later. In a group with **Answer no names**, the laptop has no names in that time. |
| Connect a laptop again after a new installation | [Reconnect it](#connect-the-same-laptop-again) |

## Remove the agent

1. Open a terminal on the laptop.
2. Remove the package. On Debian and Ubuntu:

   ```sh
   sudo apt-get purge kudurru-agent
   ```

   On Fedora, use `sudo dnf remove kudurru-agent`.

The DNS settings of the laptop are now as they were before the installation.
The agent tells your server, and the device goes away from the list. If the
laptop could not reach your server, revoke the device in the dashboard.

In a client group with **Ask for a code** the device stays in the list and keeps its
place in the license. Its page says that the agent was removed. Revoke the device to
free the place.

For Windows, macOS and an installation from an archive, see
[Remove the agent](../../deploy/device-agent.md#remove).

NOTE: If the client group has **Ask for a code**, some commands ask for the
removal code. Open the page of the device and click **Show code**.

## Revoke a lost laptop

1. Open **Filtering** > **Devices**.
2. Click the name of the device.
3. Click **Revoke**.
4. If the dialog names a link that still works, keep the check box selected. This
   deletes the link too.
5. Click **Revoke** in the dialog.

![The Revoke dialog with the check box that also deletes the link.](../images/device-revoke.png)

*Figure 1. A link that still works lets the same laptop in again.*

Your server refuses the laptop from its next query on. Its place in the license
is free again. The agent stays on the laptop. Without your server, the laptop
uses the DNS of the network it is in. In a group with **Answer no names** it has
no names for 5 minutes.

NOTE: This stops only the use of your DNS server. It does not erase or lock the laptop.

## Connect the same laptop again

Use this after a new installation of the laptop, or if the laptop no longer
finds your server.

1. Open the page of the device.
2. Click **Reconnect**.
3. Follow the steps of the dialog on the laptop.

The laptop keeps its name, its client group and its history. The old key stops
working when the laptop uses the new link. A revoked device has no page. Add it as a
new one.

## Check the result

Open **Filtering** > **Devices**. The device is not in the list.
On the laptop, run `kudurru-agent status`. The terminal does not find the command.
Then open a website. It opens with the DNS of the network.
