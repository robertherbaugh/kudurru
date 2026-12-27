# Use the laptop away from home

**Before you start**

- Complete [Add your first laptop](add-laptop.md).
- You need access to the settings of your router.
- You need a phone that can share its mobile connection.

Without these steps the laptop uses the DNS of each other network, without your
filtering. The agent says so on the laptop.

## 1. Find a name for your home

Your router has a public address. Most providers change it from time to time.

1. Open the settings of your router.
2. Look for a dynamic DNS name. Many routers offer one for free.
3. Turn it on and write the name down.

This page uses the name `dns.home.example`. You can also use the public address
itself. Then the laptop loses your server when the provider changes the address.

NOTE: Some providers share one public address between many homes. Your router
then shows an outside address that starts with `100.64` to `100.127` or with
`10`. Nobody can reach your home from outside in that case. See
[No public address](../../deploy/devices.md#no-public-address).

## 2. Forward one port

1. Open the page for port forwards on your router.
2. Forward TCP port 443 to TCP port 8443 of the node.
3. Save the change.

If a different service already uses port 443, forward port 8443 to port 8443. Add
`:8443` to the name in the next step. Some hotels and offices block port 8443,
so port 443 is the better choice.

CAUTION: Forward only port 8443 of the node. Do not forward port 53 or port 8080.
An open port 53 lets strangers use your server for attacks. Port 8080 is the dashboard.

Port 8443 is made for the Internet. It answers only devices with a valid key.

## 3. Tell kudurru the name

1. Open **Filtering** > **Devices**.
2. Click **Add a device**.
3. Enter the name in **Name or address of this server from outside**.
4. Click **Create link**.
5. Click **Done**.

![The Add a device dialog with a name in the field for the address from outside.](../images/device-add-outside.png)

*Figure 1. Enter the name without a port if you forwarded port 443.*

The name is now saved. You do not need the new link for a laptop that is already
connected. Open the tab **Links** and delete it. If you keep it, it ends after 1 hour.

The dialog can say that the name **could not be tested from here**. This is
normal. Many routers cannot reach their own outside address from inside.

## 4. Give the laptop the name

The laptop learns the name from your server while it is at home.

1. Connect the laptop to your home network.
2. Open a website on the laptop.
3. Wait 1 minute.

## Check the result

1. Turn off Wi-Fi on your phone and turn on its hotspot.
2. Connect the laptop to the hotspot.
3. Open a website on the laptop.
4. Run `kudurru-agent status` in a terminal.

The first line shows **Protected by** and the name of your node. The line
**Address** shows the outside name. In the dashboard, the page of the laptop
shows a time in **Reached from outside**.

If the laptop is not protected, run `kudurru-agent doctor`. It names each address
that it tried and the reason.

| Part of the message | What to check |
|---|---|
| **It can only be reached from its own network.** | The laptop does not know the outside name. Do step 4 again. |
| **its name has no address here** | The dynamic DNS name on your router |
| **it did not answer in time** | The port forward, the firewall of the node and the outside name |
| **nothing listens there** | The port number of the forward and the port of the container |
| **another server answered, with another key** | The port forward leads to a different device or service |
