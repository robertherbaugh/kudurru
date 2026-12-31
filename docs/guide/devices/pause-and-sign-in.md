# Pause the agent and use sign-in pages

**Before you start**

- Complete [Add your first laptop](add-laptop.md).

## Sign in to the Wi-Fi of a hotel or café

Many public networks show a page before they let you use the Internet. The agent
finds such a page by itself.

1. Connect the laptop to the Wi-Fi.
2. Open a page in your browser. The sign-in page appears.
3. Complete the sign-in.

If the page does not appear on Windows or macOS, open **Kudurru Agent** and click
**Sign in to this network…**.

The agent shows **This network wants you to sign in. Protection returns
afterwards.** While you sign in, the laptop uses the DNS of that network. After
the sign-in the agent shows **Protected by** again. This takes a few seconds.

NOTE: If the client group of the laptop has **Answer no names**, the time for
the sign-in has a limit. It is 5 minutes by default, 3 times in 24 hours for
each network. After that the agent blocks names. To get a new try, connect to a
different network, for example the hotspot of your phone.

## Pause the agent

A pause turns off your rules on this laptop for a short time. Use it if a site
does not work and you want to know if a rule is the reason. You need no
administrator rights.

On Windows and macOS:

1. Open **Kudurru Agent**.
2. Select a time in **Pause for**.
3. Enter the **Removal code** if the window shows this field. Your administrator has it.
4. Click **Pause**.
5. Do your test.
6. Click **End the pause**.

On each system, in a terminal:

1. Open a terminal on the laptop.
2. Pause for 10 minutes:

   ```sh
   kudurru-agent pause 10
   ```

3. Do your test.
4. End the pause:

   ```sh
   kudurru-agent resume
   ```

Without a number the pause takes 5 minutes. The menu of the icon has the same
functions: **Pause for 5 minutes** and **End the pause**.

A pause ends by itself. Your administrator sees each pause on the page of the
device, under **Times without protection**.

If a rule is the reason, an administrator can [allow the site](../dashboard/domains.md#fix-a-blocked-site).

## Change what a person can do

The client group of the laptop controls the pause and the sign-in pages.

1. Open **Filtering** > **Groups**.
2. Click **Open** for the group.
3. Click **Edit** in **Managed devices**.
4. Select the **Longest pause**. **Not allowed** forbids a pause.
5. Click **Save**.

![The Managed devices section of a client group with its settings in edit mode.](../images/device-group-settings.png)

*Figure 1. These settings apply to each device of the group.*

| Setting | What it does |
|---|---|
| **When this server is out of reach** | **Use the network's DNS** keeps the Internet, without your rules. **Answer no names** blocks each name. |
| **Sign-in pages of a Wi-Fi** | How long a sign-in page can use the DNS of the network. You see it only with **Answer no names**. |
| **Longest pause** | The limit for a pause. |
| **Ask for a code** | The agent asks for a code before a pause or a removal. An administrator of the laptop can still remove it. |

CAUTION: Select **Answer no names** only after the laptop works
[away from home](away-from-home.md). Without a way to your server from outside,
the laptop has no Internet names in each other network.

The laptop gets a change when it asks your server for the next name.
[Settings of a client group](../../deploy/devices-fleet.md#settings-of-a-client-group) lists all settings for laptops.

## Check the result

Run `kudurru-agent pause 1`, then `kudurru-agent status`. The first line shows
**Paused until** and a time. The window on Windows and macOS shows the same.
After 1 minute both show **Protected by** again.
