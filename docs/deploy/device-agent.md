# The Kudurru Agent

The Kudurru Agent (`kudurru-agent`) is a small service that keeps a laptop or a server on your own kudurru, on every network.
Use this page to install, control and remove the agent, and to see what it changes on the computer.

To set up the server, read [Turn on managed devices](devices.md). For one laptop, follow the [walkthrough](../guide/devices/README.md).

| System | State |
|---|---|
| Linux with systemd, amd64 and arm64 | Available. Tested on virtual machines with Debian 13 and Fedora 44, amd64. Not tested: arm64, and SELinux in enforcing mode, which is the default of Fedora. |
| Windows 10 (22H2) and Windows 11, x64 and ARM | **Preview.** Tested on a virtual machine with Windows Server 2025, x64. Not tested: Windows 10 and 11, a laptop, ARM, the window, and a restart of Windows. |
| macOS 15 and later | **Preview**, without an installer. Tested on a virtual machine with macOS 15. Not tested: a Mac that people use, the window, and a restart. |

CAUTION: Use a preview only on a computer that you do not need. It can leave the computer without DNS until you run `kudurru-agent restore` or `uninstall`.

## Install

Download the agent from the [release page](https://github.com/robertherbaugh/kudurru/releases), with the same version as the server.
The server does not supply the agent.

| File | For |
|---|---|
| `kudurru-agent_<version>_amd64.deb`, `_arm64.deb` | Debian, Ubuntu and similar |
| `kudurru-agent-<version>-1.x86_64.rpm`, `.aarch64.rpm` | Fedora, RHEL and similar |
| `kudurru-agent_<version>_linux_amd64.tar.gz`, `_arm64` | Other Linux with systemd |
| `kudurru-agent_<version>_windows_x64_unsigned.msi`, `_arm64` | Windows, preview |
| `kudurru-agent_<version>_windows_amd64.zip`, `_arm64` | Windows without the installer, preview |
| `kudurru-agent_<version>_darwin_arm64.tar.gz`, `_amd64` | macOS, preview |

[Verify the file](release-artifacts.md#verify-a-downloaded-file) with the signed `checksums.txt`.
The Windows installers have their own list, `checksums-installers.txt`. They are on the release page some minutes after the release.

An installation changes no DNS setting. The agent changes DNS only after the enrollment, when the server has answered one time.
Thus a wrong link does not leave a computer without DNS.

### Linux packages

1. Install the package. On Debian and Ubuntu:

   ```sh
   sudo apt-get install ./kudurru-agent_*_amd64.deb
   ```

   On Fedora, use `sudo dnf install ./kudurru-agent-*.x86_64.rpm`.

2. Connect the computer. The command asks for the link:

   ```sh
   sudo kudurru-agent enroll -
   ```

The package starts `kudurru-agent.service`, which does nothing before the enrollment.
It recommends `nftables`. Only [strict mode](devices-fleet.md#strict-mode) needs it.

To update the agent, install the next package. The enrollment stays. There is no automatic update and no package repository yet.

### Linux archive

```sh
tar xzf kudurru-agent_*_linux_amd64.tar.gz
sudo ./kudurru-agent install
sudo /opt/kudurru-agent/bin/kudurru-agent enroll -
```

`install` copies the program to `/opt/kudurru-agent/bin` and registers the service. This directory is not in the `PATH`.
Use the full path, or make a link with `sudo ln -s /opt/kudurru-agent/bin/kudurru-agent /usr/local/bin/`.
The agent does not support Linux without systemd.

### Windows installer (preview)

Open the `.msi` file, or run this command as administrator:

```bat
msiexec /i kudurru-agent_<version>_windows_x64_unsigned.msi /qn ENROLL_LINK="kdl1_REPLACE_ME"
```

The installers have no signature yet, as the file name shows. Windows shows a warning.

| Property | Meaning |
|---|---|
| `ENROLL_LINK` | The link, or the text that starts with `kdl1_`. The installer encrypts it, and the service enrolls when it reaches a server. |
| `REENROLL=1` | In an upgrade, replaces the enrollment. Without it, an upgrade keeps the enrollment and ignores `ENROLL_LINK`. |
| `HIDE_TRAY=1` | No status icon, and no **Kudurru Agent** in the Start menu. An upgrade keeps this. `HIDE_TRAY=0` shows the icon again. |
| `ALLOW_SERVER=1` | Necessary on a Windows Server. There, the agent changes DNS for all services and users. |
| `REMOVAL_CODE` | The [removal code](devices-fleet.md#removal-code), if a person removes the agent. Also for `REENROLL=1` with the link of a different server. |

- Use the system account, as management tools do, or a prompt with administrator rights. In other prompts, Windows asks for the rights and loses the properties.
- A repair ignores the properties. For a new link, use `kudurru-agent enroll`, or an upgrade with `REENROLL=1`.
- Exit code 3010 is a success. Windows replaces an open program at the next restart.
- The program is in `%ProgramFiles%\Kudurru Agent`.

For many computers, use [Intune](devices-fleet.md#windows-with-intune) or [Group Policy](devices-fleet.md#windows-with-group-policy).

### macOS (preview)

1. [Verify the file](release-artifacts.md#verify-a-downloaded-file). Apple has not notarized the programs.
2. Open a terminal in the download directory and extract the file:

   ```sh
   tar xzf kudurru-agent_*_darwin_arm64.tar.gz
   ```

3. If you downloaded the file with a browser, remove the mark that makes macOS refuse the programs:

   ```sh
   xattr -d com.apple.quarantine kudurru-agent kudurru-agent-tray
   ```

4. Install the agent:

   ```sh
   sudo ./kudurru-agent install --preview
   ```

5. Copy the link in the dashboard.
6. Open **Kudurru Agent** in the Applications folder and click **Connect to a server…**.

To connect the computer in a terminal, use `sudo "/Library/Kudurru Agent/kudurru-agent" enroll -`.

The icon is in the menu bar, and it starts again at each login. Newer versions of macOS can hide it in **System Settings** > **Menu Bar**.
The preview has no strict mode and shows no notifications. The DNS of a VPN is stronger than the agent.

## The window

On Windows and macOS, **Kudurru Agent** opens a window. It is in the Start menu, or in the Applications folder.
The window shows the state, the server, what it records and the notice of the administrator.

| Button | What it does |
|---|---|
| **Connect to a server…** | Reads the link from the clipboard, shows the server and asks. It needs administrator rights. |
| **Pause** | Uses the DNS of the network for the selected time |
| **End the pause** | Protects the computer again |
| **Check the connection** | Shows the same results as `kudurru-agent doctor` |
| **Sign in to this network…** | Opens the sign-in page of a Wi-Fi |
| **Open the sign-in page…** | Opens the page where you enter the code, to connect the computer |

You see only the buttons that apply at that time. The client group on the server controls the settings.

## Commands

Every user of the computer can use `status`, `pause`, `resume` and `doctor`. The other commands need administrator rights.
The [agent CLI reference](../../docs-site/content/reference/agent-cli.md) has all options.

| Command | What it does |
|---|---|
| `kudurru-agent enroll -` | Asks for the link and connects the computer to a server |
| `kudurru-agent status` | Shows if the computer is protected, and by what |
| `kudurru-agent pause 10` | Uses the DNS of the network for 10 minutes |
| `kudurru-agent resume` | Ends the pause |
| `kudurru-agent doctor` | Finds out why the computer is not protected |
| `kudurru-agent restore` | Stops the service and restores the DNS settings, without a network |
| `kudurru-agent uninstall` | Leaves the server and removes the service. Not for packages. |

CAUTION: Do not write a link in a command if other users of the computer can read the list of processes.
`enroll -` asks for the link, and `enroll @link.txt --yes` reads it from a file.

```text
$ kudurru-agent status
Protected by dns1.
  Computer:  danas-laptop
  Address:   https://192.168.1.10:8443/dns-query
  Since:     2026-12-26 12:32
The server records the names that this computer looks up, and the network address it asks from.
```

For scripts and monitoring, use `kudurru-agent status --json` and the exit code:

| Exit code | Meaning |
|---|---|
| 0 | Success. `status`: the server or a trusted network protects the computer. |
| 1 | The command failed, or the server refused the enrollment. |
| 2 | The command is not correct. |
| 3 | `status`: not protected. `enroll`: not complete in time. It continues without the command. |
| 4 | The service does not run. |

## What it says

[What the colors mean](../guide/devices/status-colors.md) lists each state and its sentence.

"Protected" needs 2 proofs. The server accepted the credential of this computer, and a test name from the system arrived at the agent.
The agent repeats this test every minute.

The status icon and the window (`kudurru-agent-tray`) show the same state. They contain no secret.

## What it changes on Linux

The agent listens only on `127.0.0.55`, port 53. Other computers cannot reach this address.

| System | Change |
|---|---|
| With systemd-resolved | A network link `kudurru0` with the agent as DNS server, and the domain `~.` ("all names"). The agent removes such domains from other links and restores them later. |
| Without it | `/etc/resolv.conf` names the agent. The original is in the state directory, and as a comment in the file. |
| With strict mode | One nftables table, `inet kudurru_agent` |

The agent writes each change to a journal first. When the service stops, it restores the settings.
In a group with **Answer no names**, the settings stay after a stop, and [names stay blocked](#when-something-breaks).

To see the changes, use `resolvectl status kudurru0`, `cat /etc/resolv.conf` and `sudo nft list table inet kudurru_agent`.

Some names do not go to your server, also when the laptop is protected:

- The [internal domains](devices-fleet.md#settings-of-a-client-group) of the group, and the domains of a VPN, go to the VPN or the network.
- Away from home, local names such as `printer`, `nas.home.arpa` or `box.lan` go to the DNS of the network. This does not apply in a group with **Answer no names**.

Containers and virtual machines on the laptop use the DNS of the network.

## Files

| | Linux | Windows (preview) | macOS (preview) |
|---|---|---|---|
| State, only for administrators | `/var/lib/kudurru-agent` | `%ProgramData%\Kudurru Agent` | `/Library/Application Support/Kudurru Agent` |
| [Managed settings](devices-fleet.md#linux-without-a-person) | `/etc/kudurru-agent/managed.json` | `HKLM\SOFTWARE\Policies\Kudurru\Agent` | None yet |
| Log | `journalctl -u kudurru-agent` | `logs\agent.log` in the state directory | `logs/agent.log` in the state directory |

- `secret.bin` contains the credential of the computer. On a different computer, the agent does not use it.
- Before you make a disk image, remove the state directory. Put a link in the managed settings of the image.
- The log and the other files never contain the names that somebody looked up.

## When something breaks

| Event | Group with **Use the network's DNS** | Group with **Answer no names** |
|---|---|---|
| The agent cannot reach the server | The DNS of the network after 1.5 seconds. It goes back without help. | No new names. The agent uses answers of the last 24 hours again. |
| The agent crashes | It starts again after 1 second. | The same. No names in that time. |
| 5 crashes in 3 minutes | The DNS of the network. The agent tries again after 5 minutes, or when you restart the service. | It tries again without a limit. |
| Somebody stops the service | DNS as before the installation | No names until it starts again, or until `sudo kudurru-agent restore` |
| Somebody removes the agent | DNS as before the installation | The same |
| The computer restarts and the agent does not start | The DNS of the network | With systemd-resolved, the DNS of the network. Without it, no names until `sudo kudurru-agent restore`. |

To get DNS back without the service, the server or a network:

```sh
sudo kudurru-agent restore
```

In a group with **Ask for a code**, it asks for the [removal code](devices-fleet.md#removal-code).
The enrollment stays. `sudo systemctl start kudurru-agent` protects the computer again.

On Windows, run `kudurru-agent restore` as administrator.
If your company sets rules for name resolution with Group Policy, restart Windows after that. Then Windows uses these rules again.

## Find a problem

```sh
kudurru-agent doctor
```

The command checks the service, the DNS settings, the network, each address of the server, the clock and the browsers.
It changes nothing. The last lines show the result, and what to do if something is wrong:

```text
  ok       Protected by dns1.
  ok       The server's address (away, dns.home.example) works.
  note     The server's address (home, 192.168.1.20:8443) cannot be used from here: it did not answer in time.
           This is normal away from home.

Result: Everything works.
```

| Command | Use |
|---|---|
| `sudo kudurru-agent doctor --trace 2m` | Shows each name and where it goes |
| `sudo kudurru-agent doctor --bundle agent.zip` | Makes a file for the administrator: addresses, settings and the end of the log. It contains no names, link or credential, and the agent does not send it. |

## Remove

| Installation | Command |
|---|---|
| deb | `sudo apt-get purge kudurru-agent` |
| rpm | `sudo dnf remove kudurru-agent` |
| Linux archive | `sudo /opt/kudurru-agent/bin/kudurru-agent uninstall` |
| Windows installer (preview) | **Installed apps**, or `msiexec /x kudurru-agent_<version>_windows_x64_unsigned.msi /qn` as administrator |
| macOS (preview) | `sudo "/Library/Kudurru Agent/kudurru-agent" uninstall` |

The command restores the DNS settings, deletes the credential and tells the server. The server removes the device and frees its place in the license.

- The agent tells the server only one time. If it cannot reach the server, [revoke the device](devices-maintenance.md#usual-tasks). It shows **Silent** after 24 hours.
- In a group with **Ask for a code**, the device stays in the list until an administrator revokes it. Its page shows that somebody stopped or removed the agent.
- In such a group, Windows needs `REMOVAL_CODE` from a person. Without it, the removal stops with error 1722 and changes nothing.
- `/etc/kudurru-agent/managed.json` stays. If it contains a link, delete it, or a new installation enrolls again.

To move a computer to a different server, do not remove the agent. Run `sudo kudurru-agent enroll - --replace`.
The old server stays in use until the new one works.
