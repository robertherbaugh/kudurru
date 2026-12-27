# Add your first laptop

**Before you start**

- Complete [Before you add a laptop](before-you-start.md).
- Put the laptop in the same network as the node.
- You need administrator rights on the laptop.

The easiest way is to do all steps on the laptop itself.

## 1. Create a link

1. Open the dashboard on the laptop. Use the address of the host, for example
   `https://192.168.1.10:8080`. Do not use `localhost`.
2. Open **Filtering** > **Devices**.
3. Click **Add your first device**.
4. Read **Address of this server in your network**. Change it only if it is wrong.
5. Leave **Name or address of this server from outside** empty for now.
6. Click **Create link**.

![The Add a device dialog with the address of the server in the home network.](../images/device-add.png)

*Figure 1. The dashboard fills in the address that you used to open it.*

The first time, this also turns on managed devices. The link works once, for 1 hour.

CAUTION: Keep the link to yourself. Each person who has it can add a laptop to
your server.

## 2. Install the agent

1. Select the system of the laptop in **1. Install the agent on the laptop**.
2. Click **Download the agent**. The page of the release opens.
3. Download the file for the laptop. The table shows the names.

| System | File |
|---|---|
| Debian, Ubuntu and similar | `kudurru-agent_<version>_amd64.deb` or `_arm64.deb` |
| Fedora and similar | `kudurru-agent-<version>-1.x86_64.rpm` or `.aarch64.rpm` |
| Windows (preview) | `kudurru-agent_<version>_windows_x64_unsigned.msi` or `_arm64_unsigned.msi` |
| macOS (preview) | `kudurru-agent_<version>_darwin_arm64.tar.gz` or `_amd64.tar.gz` |

4. Install the file.

On macOS, use [these steps](../../deploy/device-agent.md#macos-preview). On Windows, open the file.

On Debian and Ubuntu, open a terminal in the download directory:

```sh
sudo apt-get install ./kudurru-agent_<version>_amd64.deb
```

On Fedora, use `sudo dnf install ./kudurru-agent-<version>-1.x86_64.rpm`.

CAUTION: Do not use the preview for Windows or macOS on a computer that you need
every day. It has not been tried on a laptop yet. Read [the notes on the
previews](../../deploy/device-agent.md#install) first.

The installation does not change the DNS of the laptop. That starts with the next step.

## 3. Connect the laptop

1. Go back to the dialog in the dashboard, to **2. Connect it**.
2. Click **Copy command**.
3. Paste the command in a terminal on the laptop and press Enter.
4. Enter the password of the laptop if the terminal asks for it.
5. Compare the address with the address of your node.
6. Type `y` and press Enter.

On Windows and macOS the dialog has the button **Copy link**:

1. Click **Copy link**.
2. Open **Kudurru Agent** on the laptop. It is in the Start menu, or in the
   Applications folder of macOS.
3. Click **Connect to a server…** and enter the password of an administrator if
   the laptop asks for it.
4. Compare the address with the address of your node.
5. Click **Yes**.

![The second page of the dialog. It shows the download link, the command to copy and the laptop as Protected.](../images/device-added.png)

*Figure 2. The laptop appears in step 3 of the dialog.*

## Check the result

The terminal or the window shows **Protected by**, the name of your node and the
name of the laptop. The dialog shows the laptop as **Protected**.

1. Click **Done** in the dialog.
2. Open a website on the laptop.
3. Open **Overview** > **Query log**. The query has the name of the laptop.

If the laptop does not appear, run `kudurru-agent doctor` in the terminal. The
last line tells you what to do. On Windows and macOS, the window shows the reason. If the link expired, click **Create a new link**
in the dialog.

At this point the laptop uses your server only at home. Continue with
[Use the laptop away from home](away-from-home.md).
