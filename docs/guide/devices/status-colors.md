# What the colors mean

**Before you start**

- Complete [Add your first laptop](add-laptop.md).

The agent always says if your server answers the names of the laptop. You can
read it on the laptop and in the dashboard.

## On the laptop

On Windows and macOS, open **Kudurru Agent**. On Windows it is in the Start
menu. On macOS it is in the Applications folder. The window shows one sentence
with its color, the address of your server and what the server records.

The agent also has an icon near the clock. On macOS the icon is in the menu bar.
It has the same colors. Click it to read the sentence. On Linux and Windows the
icon appears the next time that you sign in to the desktop. There it also shows
a message when the protection ends or returns.

Each user of the laptop can also run this command. It needs no administrator rights:

```sh
kudurru-agent status
```

| Color | The sentence starts with | Meaning |
|---|---|---|
| Green | **Protected by** | Your server answers. The rules of your client group apply. |
| Green | **This network (…) protects you** | You are in a network that your administrator trusts. |
| Yellow | **Not protected** | The laptop cannot reach your server. It uses the DNS of the network, without your rules. |
| Yellow | **This network wants you to sign in** | Open a page in the browser and sign in. |
| Yellow | **Another program** | A different program on the laptop handles DNS, for example a VPN. |
| Red | **Internet names are blocked** | The laptop cannot reach your server, and your administrator does not allow a different DNS. |
| Red | **No network** | The laptop has no connection. |
| Gray | **Connecting…** | The agent looks for your server. Names wait for 1.5 seconds at most. |
| Gray | **Paused until** | A person paused the agent. |
| Gray | **Sign in** | Open the address and enter the code, to connect the laptop. |
| Gray | **Waiting for approval by an administrator** | You did your part. An administrator must approve the laptop. |
| Gray | **This computer is not connected to a server** | The laptop has no link to a server, or an administrator revoked it. |

NOTE: The icon and the window have run only in tests, not on a real desktop. On
GNOME, the icon needs an extension for AppIndicator. The command works on each
system. On macOS, use `"/Library/Kudurru Agent/kudurru-agent" status`.

## In the dashboard

1. Open **Filtering** > **Devices**.
2. Read the column **Protection**.

![The Devices page with eight devices in different states.](../images/devices.png)

*Figure 1. Each device says how it is doing. The server shows the last report.*

| Label | Meaning |
|---|---|
| **Protected** | The device uses this server. |
| **Not protected** | It uses the DNS of the network it is in. |
| **No DNS** | It answers no names, because its client group does not allow a different DNS. |
| **Signing in** | It uses the DNS of the network for a sign-in page. |
| **Paused** | A person at the device paused it. |
| **Trusted network** | It uses the DNS of a trusted network. |
| **Silent** | It was protected, but it sent no report for 24 hours. It is possibly closed. |
| **Waiting for approval** | An administrator must approve it. |
| **Disabled** | This server refuses it until you enable it again. |
| **Not seen yet** | It has not used this server. |
| **No report** | It has used this server, but its agent has not sent a report. This is normal in the first minute. |
| **Seen** | It uses a profile, not the agent. A profile sends no reports. |

A laptop that is closed or offline cannot report. A laptop that cannot reach
your server reports later, when it can. Then its page shows the time under
**Times without protection**.

## Find out why

On Windows and macOS, click **Check the connection** in the window. Read the
result beside the button. The list below it shows each check and what to do.

On each system you can do the same in a terminal:

1. Open a terminal on the laptop.
2. Run the check:

   ```sh
   kudurru-agent doctor
   ```

3. Read the last two lines. They give the result and one thing to do.

The command changes nothing on the laptop.

## Check the result

Run `kudurru-agent status` at home. The first line starts with **Protected by**.
Open the page of the laptop in the dashboard. It shows the same state 1 or 2
minutes later.
