# Enroll and manage many laptops

Enroll laptops with a link, with a sign-in, or with the tool that manages your computers.
Then set for each client group what the agent does when your server is out of reach.

**Before you start**

- [Turn on managed devices](devices.md) and set at least one address.
- You need the `operator` or `admin` role.
- For the commands, [sign in](devices.md#sign-in-for-the-commands) first.
- For one laptop at home, use the [walkthrough](../guide/devices/README.md) instead.

## Make a link

A laptop enrolls with a **link**. The link contains the addresses of the server, its pin and a secret token.
The laptop replaces the token with its own credential, which never leaves the laptop. The server keeps only a digest.

```sh
kudurru devices add --group default/laptops
```

The command shows the link, and the commands for Linux, macOS and Windows. The dashboard shows the same after **Devices** > **Add a device**.
Open **Advanced** to change these fields:

| Field | Flag | Default |
|---|---|---|
| **Description** | `--description` | None |
| **Group** | `--group` | `devices.defaultGroup` |
| **Owner** | `--owner` | None. A person who signs in with this user name sees the device in **My devices**. |
| **Number of devices** | `--uses` | 1. The value 0 is no limit. |
| **The link works for** | `--expires` | 1 hour. The value `never` needs a number of devices. |
| **Wait for approval** | `--approval` | Off |
| **Replace the same machine** | `--replace-same-machine` | On for a link of 1 use. If a computer enrolls again, kudurru removes its old record. |

![The Add a device dialog with the advanced options open.](../guide/images/device-link-advanced.png)

*Figure 1. The advanced options of a link.*

To see the links and how often laptops used them, or to delete one:

```sh
kudurru devices tokens list
kudurru devices tokens delete ID
```

If you delete a link, the laptops that used it stay enrolled.

### Many laptops with one link

CAUTION: Many people can read such a link, for example in the policy of a management tool, in its logs or in a disk image.
Limit its number and its time, or use `--approval`. Then a stranger with the link gets only into the list of waiting devices.

1. Make one link for each client group:

   ```sh
   kudurru devices add --group default/laptops --uses 50 --expires 168h --approval \
     --description "Company laptops"
   ```

2. Enroll the laptops.
3. Remove the link from the tool, and delete it in **Devices** > **Links**.

## Approval

A device in the state **Waiting for approval** gets no answers from your server, and uses no place in the license.
It uses the DNS of its network. At most 1,000 devices can wait.

Select the devices on the page **Devices** and click **Approve**, or use the commands:

```sh
kudurru devices list --state pending
kudurru devices approve di2zdhb5hgm5
```

The laptop gets the approval in 1 minute, or in 10 minutes if it waited for more than 1 hour.

## Enroll with a sign-in

People can enroll their own laptop with a link that contains no secret. The agent shows a code.
The person signs in to the dashboard, for example with your [sign-in provider](../guide/dashboard/identity.md#sign-in-providers), and enters the code.

1. Turn it on. Use the dashboard address that the laptops can reach:

   ```sh
   kudurru settings set devices.enrollment.browser=true \
     devices.enrollment.dashboardURL=https://dns.example.com:8080 \
     devices.enrollment.group=default/laptops
   ```

2. Copy the link for everybody from **Devices** > **Links**. It is also in the line `link:` of `kudurru devices setup`.
3. Give the link to the people, or put it into the [managed settings](#linux-without-a-person).
4. On each laptop, run `sudo kudurru-agent enroll 'kdl1_…'`. The agent shows an address and a code.
5. The person opens the address, signs in and enters the code. The code works for 10 minutes.
6. The person compares the name of the computer and clicks **Yes, add this computer**.

![The page Add this computer, which shows the name, system and address of the computer that waits.](../guide/images/device-activate.png)

*Figure 2. The person confirms the computer that shows the code.*

The person becomes the owner of the device. The roles Viewer, Zone admin, Auditor and Operator all have the necessary permission `devices.own`.
Then the device waits for an administrator, unless the person can approve devices. To change this, set `devices.enrollment.requireApproval` to `false`.

- On Kubernetes, set the keys of step 1 below [`config.settings`](devices.md#kubernetes).
- At most 5 codes from one network address can wait at the same time. In an office behind one address, enroll the laptops in small groups.
- At most 100 devices from this link can wait for approval.

NOTE: This was tested with local accounts with the roles Viewer and Admin, not with a sign-in provider.

## Linux without a person

Write the managed settings before you install the package. The first start then enrolls the computer.

1. Create `managed.json`:

   ```json
   {
     "EnrollmentLink": "kdl1_REPLACE_ME",
     "MaxPauseMinutes": 5
   }
   ```

2. Install the file and the package:

   ```sh
   sudo install -d -m 0755 /etc/kudurru-agent
   sudo install -m 0600 -o root -g root managed.json /etc/kudurru-agent/managed.json
   sudo apt-get install -y ./kudurru-agent_*_amd64.deb
   ```

| Key | Meaning |
|---|---|
| `EnrollmentLink` | The link, or the text that starts with `kdl1_` |
| `AllowPause` | `false` does not permit a pause. |
| `MaxPauseMinutes` | The longest pause. The value 0 does not permit one. |
| `HideTray` | `true` hides the status icon. A user can still open the window on Windows. |
| `LogLevel` | `info` or `debug` |

- If the client group has a different limit, the stricter one applies.
- The file must belong to root, and no other user can have write permission.
- If the owner, the permissions, a key or a value is wrong, the agent ignores the full file. `kudurru-agent doctor` then tells you.
- The agent sees a change without a restart.
- A link in this file enrolls only a computer that is not enrolled. It never moves a computer to a different server.
- The agent does not use the same link again. A laptop that you revoked needs a new link.

[`ee/agent/packaging/mdm/linux/ansible.yml`](../../ee/agent/packaging/mdm/linux/ansible.yml) is an example for Ansible.
Nobody has used it on many real computers yet.

## Windows with Intune

NOTE: This procedure was not tested. No Intune tenant and no computer with Windows 10 or 11 has used this preview.

1. Add the `.msi` file as a "Windows app (Win32)" or a "Line-of-business app", with the install behavior System.
2. Set these fields:

   | Field | Value |
   |---|---|
   | Install command | `msiexec /i "kudurru-agent_<version>_windows_x64_unsigned.msi" /qn` |
   | Uninstall command | The command that Intune proposes: `msiexec /x "{PRODUCT CODE}" /qn` |
   | Detection rule | File. Path `%ProgramFiles%\Kudurru Agent`, file `kudurru-agent.exe`, version greater than or equal to `<version>.0` |

3. Open **Devices** > **Configuration** > **Import ADMX** in Intune.
4. Upload `KudurruAgent.admx` and `en-US/KudurruAgent.adml` from [`ee/agent/packaging/mdm/windows`](../../ee/agent/packaging/mdm/windows).
5. Create a profile of the type "Imported Administrative templates".
6. Set **Enrollment link** and assign the profile to the group of computers.

Do not write the link in the install command, because the logs of Intune contain this command.
The product code is different in each version. Thus the detection rule uses the file.

## Windows with Group Policy

NOTE: This procedure was not tested. No Windows domain has used this preview.

1. Copy `KudurruAgent.admx` from [`ee/agent/packaging/mdm/windows`](../../ee/agent/packaging/mdm/windows) to `\\DOMAIN\SYSVOL\DOMAIN\Policies\PolicyDefinitions`.
2. Copy `en-US/KudurruAgent.adml` to the folder `en-US` below it.
3. Create a policy object for the computers.
4. Open **Computer Configuration** > **Policies** > **Software Settings** > **Software installation**.
5. Add the `.msi` file from a share that the computers can read, and select **Assigned**.
6. Open **Administrative Templates** > **Kudurru Agent** in the same object and set **Enrollment link**.

Each computer installs the agent and enrolls at its next start.

Without the templates, set the keys of `managed.json` in `HKLM\SOFTWARE\Policies\Kudurru\Agent`.
`EnrollmentLink` and `LogLevel` have the type `REG_SZ`. `AllowPause`, `MaxPauseMinutes` and `HideTray` have the type `REG_DWORD`.
Every user of the computer can read this key.

The [properties of the installer](device-agent.md#windows-installer-preview) are on the page of the agent.
There is no procedure for many computers with macOS yet.

## Settings of a client group

The client group of a device selects its policies, and also controls the agent.
A device belongs only to the group in its record. Matchers do not apply to it.
To put a device into a different group, click **Move**, or use `kudurru devices move ID --group default/laptops`.

Open **Filtering** > **Groups**, open the group and click **Edit** in **Managed devices**. You can also use the object:

```yaml
apiVersion: kudurru.io/v1alpha1
kind: ClientGroup
metadata: {name: laptops, namespace: default}
spec:
  devices:
    failMode: closed
    portalBypass: 5m
    maxPause: 15m
    strict: true
    protected: true
    notice: "Questions? Ask the help desk."
    internalDomains: [corp.example]
```

| Dashboard | Field | Default | Meaning |
|---|---|---|---|
| **When this server is out of reach** | `failMode` | `open` | `open`: the laptop uses the DNS of its network, without your rules, and tells the user. `closed`: no names. |
| **Sign-in pages of a Wi-Fi** | `portalBypass` | `5m` | Only with `closed`: how long a sign-in page can use the DNS of the network. 30 minutes at most. |
| **Longest pause** | `maxPause` | `1h` | 0 to 24 hours. The value 0 does not permit a pause. |
| **Strict mode** | `strict` | Off | [Stops other DNS servers](#strict-mode) |
| **Ask for a code** | `protected` | Off | [Needs a code for a pause or a removal](#removal-code) |
| **Internal domains** | `internalDomains` | None | The laptop asks the VPN, or its network, for names below these domains. |
| **Trusted networks** | `trustedNetworks` | None | [Uses the DNS of your office](#trusted-networks) |
| **Private zones** | `privateZones` | `follow` | `allow` lets a device outside read zones with `queryAccess: allowOnlyPrivate`. |
| **Notice** | `notice` | None | A text that `kudurru-agent status` shows to the user |
| **Updates** | `updateChannel` | `stable` | No effect in this version |

CAUTION: Before you set `closed`, make sure that a laptop is protected on the hotspot of a phone.
Without a public address, the laptop has no names in other networks.

- A sign-in page can use the time in `portalBypass` 3 times for each network in 24 hours. A network can imitate such a page to get this time. The agent reports each use.
- Add only internal domains that are useless without the VPN or the office network. In a hotel, the DNS server of the hotel sees these names.

### Strict mode

The agent blocks DNS and DNS over TLS (ports 53 and 853) to all other servers.
A program with its own DNS server then gets no answer.

- Strict mode does not stop DNS over HTTPS in a browser. Block the names of public resolvers with a [block list](../guide/dashboard/lists.md), and turn off the DNS of the browser by policy.
- Linux needs `nft` from the package `nftables`. The page of the device shows if strict mode is active.
- macOS has no strict mode.

### Removal code

With **Ask for a code**, the agent asks for a code before a pause, `uninstall`, `restore` and a move to a different server.

1. Open the page of the device and click **Show code**, or run `kudurru devices removal-code ID`. The audit log records this.
2. Use the code on the laptop, for example `kudurru-agent pause 5 --code 7GUGX-TWQQM`.

CAUTION: The code does not stop an administrator of the laptop. A person with root rights can stop the service or remove the package without the code.
Do not give administrator rights to people who must not remove the agent.

`apt-get remove` also tells the server. A device in such a group stays in the list after the removal, and keeps its place in the license until you revoke it.

### Trusted networks

In an office that already filters DNS, the laptops can use the DNS of that network.
The agent recognizes the network by a host that shows a known key over TLS:

```yaml
spec:
  devices:
    trustedNetworks:
      - name: Office
        url: https://intranet.corp.example
        spki: sha256/VSOUIfvWJ1VSAM7sCqliM82bF/xxvqwVQhi/eU3xYSI=
```

CAUTION: The host must answer only inside that network. If the Internet can reach it, any network can pretend to be the trusted one.
The laptops there are then not filtered.

Calculate `spki` in the office:

```sh
openssl s_client -connect intranet.corp.example:443 -servername intranet.corp.example </dev/null 2>/dev/null \
  | openssl x509 -pubkey -noout | openssl pkey -pubin -outform der \
  | openssl dgst -sha256 -binary | base64
```

- kudurru refuses a host that is also in `devices.endpoints`.
- Renew the certificate of the host with the same key, or change `spki` at the same time.
- A laptop checks the network after each change of the network, and every 15 minutes.

## Check the result

```sh
kudurru devices list --group default/laptops
```

Each laptop is in the list, with the state `active`. On a laptop, `kudurru-agent status` starts with **Protected by**.
For the tasks after this, see [Maintain devices](devices-maintenance.md).
