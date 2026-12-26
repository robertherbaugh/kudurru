# The Kudurru Agent

The Kudurru Agent (`kudurru-agent`) is a small service that keeps a laptop or a
server on your own kudurru, on every network. This page describes the program: how to
install and remove it, what it changes on the computer, and what happens when something
breaks. How to set up the server, enroll laptops and run a fleet is in
[devices.md](devices.md); a walkthrough for one laptop is in
[the guide](../guide/devices/README.md).

| System | State |
|---|---|
| Linux with systemd, amd64 and arm64 | Available today. Tested on virtual machines with Debian 13 and Fedora 44, amd64. Not tried yet: arm64, and SELinux in enforcing mode, which Fedora has by default |
| Windows 10 (22H2) and Windows 11, x64 and ARM | **Preview.** Tested on a virtual machine with Windows Server 2025, x64. Not tried yet: Windows 10 and 11, a laptop, ARM, and a restart of Windows |
| macOS 15 and later | **Preview**, command line only. Tested on a virtual machine with macOS 15. Not tried yet: a Mac that people use, and a restart |

A preview can leave the computer without DNS until you run `kudurru-agent restore`
or `uninstall`. Use a computer that you can do without.

## Install

The agent is on the [release page](https://github.com/robertherbaugh/kudurru/releases)
of the server, with the same version. The server itself never hands it out.

| File | For |
|---|---|
| `kudurru-agent_<version>_amd64.deb`, `_arm64.deb` | Debian, Ubuntu and relatives |
| `kudurru-agent-<version>-1.x86_64.rpm`, `.aarch64.rpm` | Fedora, RHEL and relatives |
| `kudurru-agent_<version>_linux_amd64.tar.gz`, `_arm64` | Other Linux with systemd |
| `kudurru-agent_<version>_windows_x64_unsigned.msi`, `_arm64` | Windows, preview |
| `kudurru-agent_<version>_windows_amd64.zip`, `_arm64` | Windows without the installer, preview |
| `kudurru-agent_<version>_darwin_arm64.tar.gz`, `_amd64` | macOS, preview |

An installation changes no DNS setting. That begins after the enrollment, and only
after the server has answered once, so a wrong link never costs a computer its DNS.

Archives and Linux packages are in the signed `checksums.txt` of the release. The Windows
installers appear a few minutes after the release, with a `checksums-installers.txt` of
their own. Check a file with:

```sh
sha256sum --ignore-missing -c checksums.txt
```

The [deployment index](README.md#release-artifacts) shows how to check the signature.

### Linux packages

```sh
sudo apt-get install ./kudurru-agent_*_amd64.deb        # Debian, Ubuntu
sudo dnf install ./kudurru-agent-*.x86_64.rpm           # Fedora
sudo kudurru-agent enroll -                             # asks for the link
```

The package starts `kudurru-agent.service`, which does nothing before the enrollment.
It recommends `nftables`, which only [strict mode](devices.md#strict-mode) needs. An
update is an installation of the next package; the enrollment stays. There is no
update by itself and no package repository yet.

### Linux archive

```sh
tar xzf kudurru-agent_*_linux_amd64.tar.gz
sudo ./kudurru-agent install
sudo /opt/kudurru-agent/bin/kudurru-agent enroll -
```

`install` copies the program to `/opt/kudurru-agent/bin` and registers the service. That
folder is not on the `PATH`: use the full path, or make a link with
`sudo ln -s /opt/kudurru-agent/bin/kudurru-agent /usr/local/bin/`. Linux without systemd is
not supported.

### Windows installer (preview)

*The installer is built on Linux. Tests install, repair, upgrade and remove it on a
virtual machine with Windows Server 2025, x64. Not tried yet: Windows 10 and 11, and ARM.*

Open the `.msi` file, or as administrator:

```bat
msiexec /i kudurru-agent_<version>_windows_x64_unsigned.msi /qn ENROLL_LINK="kdl1_REPLACE_ME"
```

The installers are not signed yet, which the file name says; Windows warns about them.

| Property | Meaning |
|---|---|
| `ENROLL_LINK` | The link, or the text that starts with `kdl1_`. The installer stores it encrypted, and the service enrolls when it reaches a server |
| `REENROLL=1` | In an upgrade: replace the enrollment. Without it an upgrade keeps the enrollment and ignores `ENROLL_LINK` |
| `HIDE_TRAY=1` | No status icon. An upgrade remembers it; `HIDE_TRAY=0` brings it back |
| `ALLOW_SERVER=1` | Needed on a Windows Server, where the agent changes DNS for all services and users |
| `REMOVAL_CODE` | In a [protected](devices.md#removal-code) group: for a removal by a person, and for `REENROLL=1` with the link of another server |

- Run it as the system account, as management tools do, or from a prompt with administrator
  rights. In any other prompt Windows asks for those rights and drops the properties.
- A repair ignores the properties. A new link needs `kudurru-agent enroll`, or an upgrade with
  `REENROLL=1`.
- Exit code 3010 is a success: a program that was open is replaced at the next restart.
- The program is in `%ProgramFiles%\Kudurru Agent`.

The settings for Intune and Group Policy are in
[devices.md](devices.md#windows-with-intune).

### macOS (preview)

*Tested on a virtual machine only.*

```sh
tar xzf kudurru-agent_*_darwin_arm64.tar.gz
sudo ./kudurru-agent install --preview
sudo "/Library/Kudurru Agent/kudurru-agent" enroll -
```

The program is not notarized, so macOS can refuse it at first. The preview has no icon
and no strict mode, and the DNS of a VPN wins over it.

## Commands

Every user of the computer can use `status`, `pause`, `resume` and `doctor`. The others
need administrator rights. All options are in the [agent CLI
reference](../../docs-site/content/reference/agent-cli.md).

| Command | What it does |
|---|---|
| `kudurru-agent enroll -` | Connects the computer to a server; asks for the link |
| `kudurru-agent status` | Says whether the computer is protected, and by what |
| `kudurru-agent pause 10`, `resume` | Uses the DNS of the network for 10 minutes; ends that |
| `kudurru-agent doctor` | Finds out why the computer is not protected |
| `kudurru-agent restore` | Stops the service and puts the DNS settings back, without a network |
| `kudurru-agent uninstall` | Leaves the server and removes the service (not for packages) |

```text
$ kudurru-agent status
Protected by dns1.
  Computer:  danas-laptop
  Address:   https://192.168.1.10:8443/dns-query
  Since:     2026-12-26 12:32
The server records the names that this computer looks up, and the network address it asks from.
```

| Exit code | Meaning |
|---|---|
| 0 | Success. `status`: protected by the server or by a trusted network |
| 1 | It failed, or the server refused the enrollment |
| 2 | Wrong use of the command |
| 3 | `status`: not protected. `enroll`: not finished in time; it goes on by itself |
| 4 | The service does not run |

Scripts and monitoring read `kudurru-agent status --json`.

Do not write a link on a command line that other users of the computer can read in the
process list. `enroll -` asks for it, and `enroll @link.txt --yes` reads a file.

## What it says

| State | Color | Sentence | Where names go |
|---|---|---|---|
| Protected | green | "Protected by dns1." | Your server |
| Trusted network | green | "This network (Office) protects you." | The DNS of that network |
| Starting | gray | "Connecting…" | They wait, at most 1.5 seconds |
| Not protected | yellow | "Not protected: your server cannot be reached. This network's DNS is in use." | The DNS of the network, unfiltered |
| Sign-in page | yellow | "This network wants you to sign in. Protection returns afterwards." | The DNS of the network |
| Bypassed | yellow | "Another program (name) handles DNS." | Wherever that program sends them |
| Blocked | red | "Internet names are blocked until your server can be reached." or "No network." | Nowhere; answers of the last 24 hours are used again |
| Paused | gray | "Paused until 14:30." | The DNS of the network |
| Waiting | gray | "Sign in: …" until somebody has entered the code, then "Waiting for approval by an administrator." | The DNS of the network |
| Not connected | gray | "This computer is not connected to a server." | The DNS of the network |

"Protected" is a proof and not a hope: the server has accepted the credential of this
computer, and a test name that the agent asked the system for has arrived at the agent. It
repeats that test every minute.

The status icon (`kudurru-agent-tray`) for Linux and Windows shows the same, and tells you with a
notification when protection ends or returns. It starts with the desktop session, so after the
installation it appears at the next sign-in to the desktop. It holds no secret. It has run only in tests without a desktop. GNOME
needs the extension AppIndicator to show it.

## What it changes on Linux

The agent listens on `127.0.0.55`, port 53, and nowhere else. It never listens on an
address that other computers can reach.

| System | Change |
|---|---|
| With systemd-resolved | A network link `kudurru0`, with the agent as its DNS server and the domain `~.` ("all names"). Such domains of other links are taken away and put back later |
| Without it | `/etc/resolv.conf` names the agent. The original is in the state folder, and as a comment in the file itself |
| With strict mode | One nftables table, `inet kudurru_agent` |

Each change is written to a journal before it is made. When the service stops, the settings
are as before; `systemctl stop kudurru-agent` is enough for that. In a group with **Answer no
names** the settings stay after a stop, and [names stay blocked](#when-something-breaks). To look at them:
`resolvectl status kudurru0`, `cat /etc/resolv.conf`,
`sudo nft list table inet kudurru_agent`.

Some names do not go to your server even when the laptop is protected:

- the [internal domains](devices.md#settings-of-a-client-group) of its group, and the
  domains that a VPN announces, go to the VPN or the network;
- names such as `printer`, `nas.home.arpa` or `box.lan` go to the DNS of the network when the
  laptop is away from your own, unless its group answers no names without your server.

Containers and virtual machines on the laptop keep the DNS of the network.

## Files

| | Linux | Windows (preview) | macOS (preview) |
|---|---|---|---|
| State, administrators only | `/var/lib/kudurru-agent` | `%ProgramData%\Kudurru Agent` | `/Library/Application Support/Kudurru Agent` |
| Managed settings | `/etc/kudurru-agent/managed.json` | `HKLM\SOFTWARE\Policies\Kudurru\Agent` | none for now |
| Log | `journalctl -u kudurru-agent` | `logs\agent.log` in the state folder | the same |

`secret.bin` holds the credential of the computer. Do not copy the state folder to another
computer: the agent sees that the machine is another one and does not use the credential.
Before you make a disk image, remove the folder and give the image a
[managed link](devices.md#linux-without-a-person). The log and all other files never
contain a name that somebody looked up.

## When something breaks

| Event | Group with **Use the network's DNS** | Group with **Answer no names** |
|---|---|---|
| The server cannot be reached | The network's DNS, within about 1.5 seconds; back by itself | No names; back by itself |
| The agent crashes | It starts again after 1 second | The same; no names meanwhile |
| 5 crashes in 3 minutes | DNS is put back; the next try is after 5 minutes, or when you restart the service | It goes on trying |
| The service is stopped | DNS as before the installation | No names, until it starts again or `sudo kudurru-agent restore` |
| The package is removed, or `kudurru-agent uninstall` | DNS as before the installation | The same |
| A restart with an agent that does not start | The network's DNS | No names until `sudo kudurru-agent restore`; the network's DNS with systemd-resolved |

If a computer has no DNS, this puts it back without the service, the server or a network:

```sh
sudo kudurru-agent restore
```

In a group with **Ask for a code** it asks for the [removal code](devices.md#removal-code). The
enrollment stays. `sudo systemctl start kudurru-agent` protects the computer again.

On Windows, run `kudurru-agent restore` as administrator. If your company sets name resolution
rules with Group Policy, restart Windows afterwards: only then does it use those rules again.

## Find a problem

```sh
kudurru-agent doctor
```

It checks the service, the DNS settings, the network, each address of the server, the clock and
the DNS settings of browsers. It ends with one result and one thing to do, and changes nothing:

```text
  ok       Protected by dns1.
  ok       The server's address (away, dns.home.example) works.
  note     The server's address (home, 192.168.1.20:8443) cannot be used from here: it did not answer in time.
           This is normal away from home.
```

| Command | For |
|---|---|
| `sudo kudurru-agent doctor --trace 2m` | Show each name as it comes, and where it goes |
| `sudo kudurru-agent doctor --bundle agent.zip` | A file for the administrator of the server: addresses, settings, the end of the log. No looked-up names, no link, no credential. It is sent nowhere |

## Remove

| Installed as | Command |
|---|---|
| deb | `sudo apt-get purge kudurru-agent` |
| rpm | `sudo dnf remove kudurru-agent` |
| Archive on Linux | `sudo /opt/kudurru-agent/bin/kudurru-agent uninstall` |
| Windows installer (preview) | **Installed apps**, or `msiexec /x kudurru-agent_<version>_windows_x64_unsigned.msi /qn` as administrator. A person needs `REMOVAL_CODE` in a protected group, or the removal ends with error 1722 and changes nothing |
| macOS (preview) | `sudo "/Library/Kudurru Agent/kudurru-agent" uninstall` |

Each puts the DNS settings back, deletes the credential and tells the server, which takes the
device out of its list and frees its place in the license. The server is told once: if it
cannot be reached, [revoke](devices.md#everyday-work) the device there. The page **Devices** then
shows it as **Silent** after 24 hours.

**In a group with Ask for a code the device stays in the list**, and keeps its place in the
license, until an administrator revokes it. This way nobody can remove the agent unseen. Its
page says that the agent was stopped or removed.

A file `/etc/kudurru-agent/managed.json` belongs to you and stays. If it holds a link, a new
installation enrolls again: delete it too.

To move a computer to another server, do not remove the agent:
`sudo kudurru-agent enroll - --replace` keeps the old server until the new one works. The
same command connects it again to a server whose encryption key was replaced at once.
