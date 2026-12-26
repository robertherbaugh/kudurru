# Kudurru Agent: examples for device management

Installing the agent on many computers without a visit to each. These files hold
placeholders and no secrets, and the Windows part has not been tried with a real
Intune tenant or domain yet. The specification is
[dev-docs/device-agent.md](../../../../dev-docs/device-agent.md) 11.8, 15.2 and
15.4.

| File | For |
|---|---|
| [windows/KudurruAgent.admx](windows/KudurruAgent.admx), [en-US/KudurruAgent.adml](windows/en-US/KudurruAgent.adml) | Group Policy, and Intune through its import of administrative templates |
| [linux/managed.json](linux/managed.json) | Every configuration tool for Linux |
| [linux/ansible.yml](linux/ansible.yml) | Ansible, Debian and Ubuntu |

## The link is a secret that many can read

An enrollment link enrolls a computer, and the ways below leave it in places
that people can read: every user of a Windows computer can read its policies,
the log of a management tool often holds the command lines it ran, and whoever
administers the tool sees the link.

- Make one token for each device group, on the page Devices, with the number of
  computers as its limit.
- Give it an expiry date, or require approval. With approval a stranger who has
  the link only gets into the list of waiting devices.
- Take the link away when the computers are enrolled, and delete the token. The
  enrolled computers keep working: a link is used once.

A link in a policy enrolls a computer that is not enrolled. It never moves an
enrolled one to another server, and the agent does not use the same link twice,
so a revoked computer stays out until it gets a new link.

## Windows: the installer

`kudurru-agent_VERSION_windows_x64_unsigned.msi` installs for the whole computer, without
questions. `kudurru-agent_VERSION_windows_arm64_unsigned.msi` is for ARM processors.
The names end in `_unsigned` for as long as the installers carry no signature.

```bat
msiexec /i kudurru-agent_VERSION_windows_x64_unsigned.msi /qn ENROLL_LINK="kdl1_REPLACE_ME"
```

| Property | Meaning |
|---|---|
| `ENROLL_LINK` | The link or the text that starts with `kdl1_`. The installer only stores it, encrypted; the service enrolls when a server can be reached |
| `REENROLL=1` | In an upgrade: replace an existing enrollment. Without it an upgrade keeps the enrollment and ignores `ENROLL_LINK` |
| `HIDE_TRAY=1` | No status icon. An upgrade remembers it; `HIDE_TRAY=0` brings the icon back |
| `ALLOW_SERVER=1` | Needed on a Windows Server, where the agent changes DNS for all services and users. An upgrade remembers it |
| `REMOVAL_CODE` | In a protected group: for `/x` by an administrator, and for `REENROLL=1` with the link of another server |

- Run it as the system account, as management tools do, or from a command prompt
  with administrator rights. In any other prompt Windows Installer asks for
  those rights and drops the properties.
- A repair ignores the properties. To give an installed agent a new link, use an
  upgrade with `REENROLL=1`, or `kudurru-agent enroll`.
- Installer logs show `**********` in place of the link and the code.
- Remove it with `msiexec /x kudurru-agent_VERSION_windows_x64_unsigned.msi /qn`. The
  system account needs no removal code. A person needs it in a protected group;
  without it the removal ends with the error 1722 and changes nothing.
- The removal runs the installed program. If that is missing, because a virus
  scanner took it away for example, repair the package first (`msiexec /fa`).
- In a group that blocks when the server cannot be reached, a computer whose
  agent does not start has no DNS until an administrator runs `kudurru-agent
  restore`. In every other group a restart of Windows is enough. "Shut down" is
  not a restart while fast startup is on.
- Exit code 3010 is a success; Windows replaces a program that was still open at
  the next restart.

## Windows: Intune

Use the type "Windows app (Win32)" with the `.msi` file, or "Line-of-business
app". Install behavior: System.

| Field | Value |
|---|---|
| Install command | `msiexec /i "kudurru-agent_VERSION_windows_x64_unsigned.msi" /qn` |
| Uninstall command | The one that Intune proposes, `msiexec /x "{PRODUCT CODE}" /qn` |
| Detection rule | File, path `%ProgramFiles%\Kudurru Agent`, file `kudurru-agent.exe`, version greater than or equal to `VERSION.0` |

The product code is another one in each version, so detect the file and not the
code. Give the link by policy rather than in the install command, because the
logs of Intune hold that command:

1. Devices, Configuration, Import ADMX: upload `KudurruAgent.admx` and
   `KudurruAgent.adml`.
2. Create a profile "Imported Administrative templates", set **Enrollment link**
   and assign it to the group of computers.

## Windows: Group Policy

1. Copy `KudurruAgent.admx` to `\\DOMAIN\SYSVOL\DOMAIN\Policies\PolicyDefinitions`
   and `KudurruAgent.adml` to the folder `en-US` below it.
2. In a new group policy object for the computers: Computer Configuration,
   Policies, Software Settings, Software installation: add the `.msi` file from a
   share that computers can read, and choose "Assigned".
3. In the same object: Administrative Templates, Kudurru Agent, **Enrollment
   link**.
4. On each computer the next start installs the agent and enrolls it.

Without templates the same settings are values below
`HKLM\SOFTWARE\Policies\Kudurru\Agent`:

| Value | Type | Meaning |
|---|---|---|
| `EnrollmentLink` | `REG_SZ` | As above |
| `AllowPause` | `REG_DWORD` | 0 forbids a pause |
| `MaxPauseMinutes` | `REG_DWORD` | The longest pause; 0 forbids it |
| `HideTray` | `REG_DWORD` | 1 hides the status icon |
| `LogLevel` | `REG_SZ` | `info` or `debug` |

The stricter of these settings and those of the device group counts.

## Linux

The same keys are in `/etc/kudurru-agent/managed.json`. The file must belong to
root and be writable by nobody else, or the agent ignores all of it; so does one
with a key that it does not know. It holds a token, so its mode should be 0600.

```sh
sudo install -d -m 0755 /etc/kudurru-agent
sudo install -m 0600 -o root -g root managed.json /etc/kudurru-agent/managed.json
sudo apt-get install ./kudurru-agent_VERSION_amd64.deb
```

The agent notices a change of the file; no restart is needed.

## macOS

The agent for macOS is a preview for single computers, installed on the command
line. Profiles for fleets come with the signed application.
