# DHCP server

kudurru can assign IPv4 addresses and make DNS names for your devices.
This page has the requirements, the host permissions, and the help for a server that does not start.

To set up DHCP for the first time, follow a walkthrough:
[Set up DHCP on Linux](../guide/dhcp/README.md#linux-with-sqlite) or <a id="kubernetes"></a>[on Kubernetes](../guide/dhcp/kubernetes/README.md).

## Requirements and limits

| Item | Linux with SQLite | Kubernetes |
|---|---|---|
| Clients | On the local network, or through a relay | Only through a relay |
| Changes to scopes | After a restart of the node | Immediately |
| High availability | [Three nodes](dhcp-failover.md) | [One serving replica, with automatic change](dhcp-kubernetes.md) |
| Where the leases are | In the data directory of the node | In `DHCPLease` objects |

- DHCP is off by default and runs only on Linux.
- DHCPv6 is not supported. Keep the IPv6 router and DNS advertisements on your router.
- kudurru does not supply boot files.
- The setup belongs to one node. Other nodes, also in a SQLite cluster, do not get it.

CAUTION: Two independent DHCP servers must never use the same address pool. They can give one address to two devices.

## Network and privileges

This section is for Linux with SQLite. The server uses UDP port 67 on the interface that you select, and sends to UDP port 68.
Clients without an address need broadcast on that network. A published Docker port does not supply it.

The host must have the network interface and its fixed IPv4 address. The dashboard cannot make them.

### Docker

The published images do not have the permissions for DHCP. Build an image from a source checkout:

```sh
make docker-dhcp
```

This makes the local image `kudurru:dhcp-development`. Create the secret files as in [one container](docker.md), then start it from the directory that contains `secrets/`:

```sh
docker run -d --name kudurru --restart unless-stopped \
  --network host --user 65532:65532 --read-only \
  --security-opt no-new-privileges \
  --cap-drop ALL --cap-add NET_BIND_SERVICE --cap-add NET_RAW \
  --tmpfs /run/kudurru:uid=65532,gid=65532 --tmpfs /tmp \
  -v kudurru-data:/var/lib/kudurru \
  -v "$PWD/secrets:/run/secrets:ro" \
  -e KUDURRU_ENCRYPTION_KEY_FILE=/run/secrets/encryption_key \
  -e KUDURRU_ADMIN_PASSWORD_FILE=/run/secrets/admin_password \
  kudurru:dhcp-development serve
```

To use a configuration file, also mount it and add `--config /etc/kudurru/kudurru.yaml`. The user 65532 must be able to read it.
With host networking, all listeners use the addresses of the host. Check that no other program uses their ports.

### Linux package

1. Run `sudo systemctl edit kudurru`.
2. Add this text:

   ```ini
   [Service]
   AmbientCapabilities=CAP_NET_BIND_SERVICE CAP_NET_RAW
   CapabilityBoundingSet=CAP_NET_BIND_SERVICE CAP_NET_RAW
   RestrictAddressFamilies=
   RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK AF_PACKET
   ```

3. Run `sudo systemctl restart kudurru`.

<a id="dashboard-and-api-ownership"></a>

## Who controls the setup

A new SQLite node starts with an empty setup that you change in the dashboard.
If the configuration file has DHCP scopes, the file controls the setup and the dashboard shows **Managed by the configuration file**.

To move the control to the dashboard:

1. Remove all `KUDURRU_DHCP__*` environment variables, then restart the node.
2. Open **DHCP** > **Scopes** and click **Manage in dashboard**.
3. Click **Adopt setup**, then restart the node.

If the setup in the file is not complete, the button is **Complete and adopt setup**. The wizard then asks for the missing values.
After that, the saved setup has priority over the file. The node does not start if it has a saved setup and DHCP environment variables.

| Role | Permissions |
|---|---|
| `viewer` | Read scopes and reservations |
| `auditor`, `operator` | Also read and export leases |
| `admin` | Change scopes and reservations, import leases |

The [API reference](../../docs-site/content/reference/api/endpoints.md) lists the routes below `/api/v1/node/dhcp/v4`.
To change data, send the `etag` of your last read as `If-Match`. The status 412 means that the data changed. Read it again first.

## Troubleshooting

<a id="repair-a-setup-that-could-not-start"></a>

### DHCP does not start

If the dashboard controls the setup, DNS continues and the page shows **DHCP could not start** with the cause.

1. Correct the cause from the list below.
2. Save the scope again if you changed it, or if the message tells you that the revision is old.
3. Restart the node. kudurru does not try again without a restart.

Usual causes:

- The interface does not exist, or it does not have the server address.
- The process does not have the [permissions](#network-and-privileges).
- A different program uses UDP port 67.
- An active lease does not agree with the new setup. Wait until it expires, or correct the setup.

If the configuration file controls the setup, an error stops the full node, DNS included. Correct the file on the host.

<a id="diagnose-packet-failures-after-startup"></a>

### A client gets no address

- Check the log. If kudurru cannot store a lease, it writes an error and does not answer the client. DNS continues.
- Check the free disk space and the write permission of the data directory. Clients try again when the storage works.
- Check that the firewall permits UDP ports 67 and 68, and that the old server is off.
- For a relay, check the [trusted addresses](dhcp-configuration.md#multiple-subnets-and-relays).

## More about DHCP

| Topic | Page |
|---|---|
| <a id="start-in-the-dashboard-sqlite"></a><a id="optional-file-configuration"></a>Scopes in the dashboard or in a file | [Scopes and options](dhcp-configuration.md) |
| <a id="multiple-subnets-and-relays"></a>VLANs and relays | [Multiple subnets and relays](dhcp-configuration.md#multiple-subnets-and-relays) |
| <a id="conflict-detection"></a>Addresses that are in use | [Conflict detection](dhcp-configuration.md#conflict-detection) |
| <a id="ntp-search-domains-routes-and-boot-settings"></a>NTP, routes and network boot | [More network options](dhcp-configuration.md#ntp-search-domains-routes-and-boot-settings) |
| <a id="automatic-lease-dns"></a>Names of devices | [Lease names in DNS](dhcp-configuration.md#automatic-lease-dns) |
| <a id="lease-durability-and-backups"></a>Backup | [Lease storage and backup](dhcp-leases.md#lease-durability-and-backups) |
| <a id="lease-import-and-export"></a>Migration | [Import and export](dhcp-leases.md#lease-import-and-export) |
| <a id="first-cutover-and-acceptance"></a>Change from an old server | [Cutover](dhcp-leases.md#first-cutover-and-acceptance) |
| <a id="three-node-automatic-failover"></a>Three nodes | [Failover](dhcp-failover.md) |
