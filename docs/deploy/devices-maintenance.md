# Maintain managed devices

Revoke a lost laptop, back up the devices, change the encryption key and find problems.

**Before you start**

- [Managed devices](devices.md) are on, and the laptops are enrolled.
- You need the `operator` or `admin` role to change a device. The `auditor` role can read the devices. A `viewer` sees only their own devices.
- For the commands, [sign in](devices.md#sign-in-for-the-commands) first.

## Usual tasks

The commands accept the ID or the name of a device. The [CLI reference](../../docs-site/content/reference/cli.md#kudurru-devices) has all options.

| Task | Dashboard | Command |
|---|---|---|
| See all devices | **Filtering** > **Devices** | `kudurru devices list`, `kudurru devices get ID` |
| Refuse a device for some time | **Disable**, later **Enable** | `kudurru devices disable ID`, `kudurru devices enable ID` |
| Remove a device for good | **Revoke** | `kudurru devices revoke ID` |
| Connect the same laptop again | **Reconnect** | `kudurru devices add --device ID` |
| Test a name with the rules of a device | None | `kudurru query ads.example.net --device ID` |
| Read the queries of a device | **Query log** on its page | `kudurru logs --client device:anna-laptop` |

The name of a device is the host name of the computer. You can change it on the page of the device.
Enable a disabled device before you use **Reconnect**.
For screenshots, see [Manage laptops with the agent](../guide/dashboard/devices.md).

### A laptop is lost

1. Open the page of the device and click **Revoke**.
2. If the dialog names a link that still works, keep the check box selected. Then the link goes away too.

Every node refuses the next query of the laptop. The agent stays on the laptop:

- In a group with **Use the network's DNS**, the laptop uses the DNS of its network immediately.
- In a group with **Answer no names**, it has no names for 5 minutes. Then it uses the DNS of its network.

A disabled laptop keeps its credential and its place in the license.
In a group with **Answer no names**, it has no names until you enable it again.

NOTE: This stops only the use of your DNS server. It does not lock or erase the laptop.

### A person leaves

The devices of a person continue to work after you disable the account.
Follow [When a person leaves](../guide/dashboard/devices.md#when-a-person-leaves). To find the devices with a command, use `kudurru devices list --query NAME`.

## What the status means

The page shows what the agent reported. [What the colors mean](../guide/devices/status-colors.md) lists the labels.

- The agent reports a change when it can reach the server, at most every 30 seconds. Without a change, it reports every 5 minutes while somebody uses the laptop.
- A laptop that was offline reports the times without protection later.
- If the last report was good and is older than 24 hours, the label is **Silent**. A laptop that nobody uses sends nothing.
- The page **Devices** reads the list every 30 seconds.

| Change on the server | When the laptop has it |
|---|---|
| Group settings, a different group, disable, revoke, new addresses | With its next query |
| A policy or a list | With its next query. The laptop can keep an old answer for 60 seconds more. |
| `devices.credentialMaxAge`, a new encryption key | After 15 minutes of use at most |

For Prometheus, use `kudurru_devices`, `kudurru_device_auth_total`, `kudurru_device_rate_limited_total` and `kudurru_devices_listener_up` ([details](monitoring.md#metrics-of-managed-devices)).

Each device can send 100 queries per second, and 1,000 at the same time ([`devices.rateLimit`](../../docs-site/content/reference/configuration.md#devices.rateLimit.qps)).
This replaces the limits by address. `control.allowedNetworks` does not apply to a device with a valid credential.

## License

`kudurru license status` shows how many devices the key covers. Run it on the host, or with the [alias for Docker](devices.md#sign-in-for-the-commands).
On Kubernetes, open **System** > **License** in the dashboard.

- Active and disabled devices count, with the agent or with a profile. Devices that wait and links do not count.
- When all places are used, only the next enrollment stops, with `402 license_required`.
- Without a valid key, enrolled laptops keep their DNS, policies and settings. You can still change, disable, revoke and reconnect them. [Check and install a license key](../guide/dashboard/license.md) has more about keys.

## Back up and restore

The laptops recognize your server by its encryption key and by `devices.instance`. The server recognizes the laptops by their records.

CAUTION: Keep the data and the encryption key together. If you restore one without the other, each laptop needs a new link.

| Setup | Where the devices and links are | Where the identity is |
|---|---|---|
| Docker, Compose, Linux package, SQLite cluster, Helm with `mode=standalone` | `state.db` in the data directory | `state.db` |
| Static nodes | The files in `objects.d` | `devices.instance` in `kudurru.yaml` |
| Kubernetes | The Secrets `kudurru-device.<id>` and `kudurru-devicetoken.<id>` in the namespace of the release | `config.settings.devices.instance`. [Set this value](devices.md#kubernetes). Without it, the identity is the ID of the cluster, and a new cluster has a different ID. |

- [Copy all data](../guide/maintenance.md#copy-all-data), or the Secrets on Kubernetes. `kudurru backup` contains no devices and no links.
- An old backup brings back devices that you revoked later. After a restore, compare `kudurru devices list` with the laptops that you have, and revoke again.
- The restored server does not know devices that you added after the backup. They need a new link.

**Move to a different host:** restore the data and the key there, [publish port 8443](devices.md#docker-compose-and-linux-packages) again, and keep the address.
If the address changes, add the new one to [`devices.endpoints`](devices.md#addresses) while the old server still runs. A laptop learns it with its next query.
A laptop that did not use the server in that time needs **Reconnect**.

## Change the encryption key

CAUTION: In a group with **Ask for a code**, write down the [removal code](devices-fleet.md#removal-code) of each laptop before the change.
The dashboard then shows new codes, but a laptop that missed the change accepts only its old code.

Follow [Change the encryption key](../guide/maintenance.md#change-the-encryption-key), or the [runbook](runbooks.md#rotating-the-encryption-key) for Helm. Keep the previous key in place.
Each laptop learns the new key when it uses the server, after 15 minutes at most.

CAUTION: Remove the previous key only when **Last seen** of each device is later than the change.
We recommend 90 days if some laptops are not in use.

A laptop that missed the change shows "The server's identity changed". To connect it again:

1. Click **Reconnect** on the page of the device.
2. Copy the new link.
3. Run this command on the laptop and enter the link:

   ```sh
   sudo kudurru-agent enroll - --replace
   ```

`--replace` confirms the new key. Without it, the agent refuses the link, because a different server could have made it.
In a group with **Ask for a code**, the command also asks for the removal code from before the change.
If you do not have it, [remove the Linux package](device-agent.md#remove) and install it again. This needs no code.

If somebody else could read the old key, do not keep it as the previous key. Replace it, and give each laptop a new link with the same steps.
This applies to the derived certificate. [Your own certificate](devices.md#your-own-certificate) and `trust: webpki` do not depend on the key.

## Devices without the agent

There is no agent for phones and tablets. For these, and for computers that cannot run the agent, kudurru can write a profile.
The profile sets up the DNS over HTTPS client of the system.

1. Add an [address](devices.md#addresses) with `trust: webpki`. These systems accept only a certificate from a public authority.
2. Open **Devices** and click **More ways to add a device** > **Create a profile (weaker)**, or run this command:

   ```sh
   kudurru devices profile create --name "Phone of Anna" --platform apple \
     --endpoint away -o anna.mobileconfig
   ```

   With the alias for Docker, use `> anna.mobileconfig` in place of `-o anna.mobileconfig`.

3. Install the file on the device.

With `--platform windows`, the command shows the commands for Windows 11 instead.

A profile is weaker than the agent:

- The system decides when it uses the profile, and a sign-in page of a Wi-Fi can fail.
- The device sends no reports. It counts for the license.
- Its secret is a part of the address. Others on the device, and a proxy, can read it.

NOTE: Nobody has installed these files on an iPhone, a Mac or Windows yet.

## Limits

- Managed devices filter names. They are not a VPN, a firewall or a virus scanner. The network still sees the addresses that a laptop connects to.
- A browser or an app with its own encrypted DNS goes past the agent. A connection to an IP address needs no name, so there is no filter for it.
- In a group with **Use the network's DNS**, a network can force the unfiltered mode when it blocks your server.
- An administrator of the laptop can stop, change or remove the agent.
- Containers and virtual machines on the laptop use the DNS of the network.
- A credential identifies a device, not a person.

## Privacy

Your server records the names that a laptop asks for on every network, and the address that it uses. This shows where a person was.

- To keep the address out of the status and the query log, set `devices.recordAddress` to `false`.
- The modes of `querylog.privacy` apply to devices as to all clients.
- To keep the queries of laptops out of the log, turn off **Log these clients' queries** in the [policy](../guide/dashboard/policies.md) of their client group.
- `kudurru-agent status` tells each user of the laptop what the server records, and shows your **Notice**.
- The agent sends its reports only to your server. When it cannot reach the server, it opens the test address of the operating system to find a sign-in page.

In a company, tell people before you enroll their laptops. Find out what the law of your country says about it.

## Troubleshooting

1. On the laptop, run `kudurru-agent doctor`. The last lines show the result and what to do.
2. On the server, run `kudurru devices setup --check`.

| What you see | What to do |
|---|---|
| **This server does not answer at …** in the dialog | Publish port 8443 of the container, or open the firewall. |
| `the devices listener` failed in **Diagnosis** | A different program uses the port. Set `listeners.devices.address`, or publish a different host port. |
| The dialog proposes a container address or `localhost` | Open the dashboard at the address of the host. |
| "It can only be reached from its own network." | Add an address with the scope `public`. Then connect the laptop to your network one time. |
| "another server answered, with another key" | The port goes to a different server, or the encryption key changed. For a new key, [connect the laptop again](#change-the-encryption-key). |
| "its answer was not the one of a kudurru server" | A proxy or a sign-in page answers. Check the paths of the proxy and its sign-in. |
| "it did not look at the credential of this computer" | The address goes to an edge or a DNS over HTTPS listener that ignores device credentials. See [Behind the dnsdist edge](devices.md#behind-the-dnsdist-edge). |
| "it refused this computer" | The device is disabled, revoked or waits for approval. |
| `402 license_required` | The key does not cover one more device. See [License](#license). |
| Exit code 4 of `kudurru-agent` | The service does not run. Read `systemctl status kudurru-agent`. |
