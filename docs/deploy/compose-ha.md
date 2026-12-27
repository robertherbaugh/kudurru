# Three hosts with a virtual IP

Run kudurru, dnsdist and keepalived on three hosts. Clients use one virtual IP address (VIP), and it stays available when a host fails.

```
            clients --> VIP 10.0.0.53
                          |
   node-a 10.0.0.11   node-b 10.0.0.12   node-c 10.0.0.13
```

keepalived puts the VIP on one host. The dnsdist on that host sends each query to one of the three kudurru nodes.
The query log shows the real address of the client.

Each node reads the same files, and you copy the files to each host.
The API and the dashboard refuse changes to objects, settings and accounts.
To make changes in the dashboard, use a [SQLite cluster](sqlite-cluster.md) instead. These Compose files do not set one up.

## Before you start

- A [license key](../guide/dashboard/license.md) for 3 nodes that includes the edge. Without a key, dnsdist and keepalived refuse the first start.
- Three Linux hosts in one network, with one free address for the VIP.
- A TLS certificate for the encrypted transports.
- The directories `deploy/compose/ha/node-a`, `node-b` and `node-c`.

NOTE: The project did not yet test the failover of the VIP on separate virtual machines. Test it on your hosts before you depend on it.

## Set up the hosts

1. In each `docker-compose.yml`, replace the example addresses in `--backends`, `--peers`, `--vip` and `KUDURRU_LISTENERS__PROXYPROTOCOLFROM`.
   Use the exact addresses of the hosts with `/32`, not the network.
2. In each `kudurru.yaml`, replace the addresses in `cluster.peers`. The list is the same on each host.
   Each name must agree with `KUDURRU_NODE__NAME` of that host.
3. Put the cluster settings that you want into `kudurru.yaml`.

   CAUTION: The first start copies the cluster settings from this file to the database. You cannot change them later on these nodes.

4. Create the secrets one time, and copy the same files to each host:

   ```sh
   mkdir -p secrets
   openssl rand -base64 32 > secrets/encryption_key
   openssl rand -base64 18 > secrets/admin_password
   openssl rand -hex 32 > secrets/proxy_secret
   openssl rand -hex 16 > secrets/vrrp_hmac
   chmod 0600 secrets/vrrp_hmac
   ```

   Do not set mode 0600 on the other files. The kudurru container does not run as root and must read them.

5. Put the certificate in `certs/tls.crt` and `certs/tls.key` on each host.
6. Set `KUDURRU_LICENSE_KEY` in the environment of each host.
7. Start each host with `docker compose up -d` in its directory.

## Check the result

```sh
dig @10.0.0.53 example.com
docker compose exec kudurru kudurru health --ready
docker compose exec keepalived kudurru health --vrrp
```

Then test a failure:

| Stop this | Result |
|---|---|
| kudurru on the host with the VIP | The VIP stays. dnsdist uses the other two nodes. |
| dnsdist, or the full host | The VIP moves to a different host in some seconds. |

The VIP does not move back when the host returns.

## Do maintenance on a host

- `docker compose exec kudurru kudurru lameduck 5s` tells each dnsdist to stop the use of this node. `kudurru lameduck --cancel` ends this state.
- `docker compose exec keepalived kudurru vip drain dns` moves the VIP away. Add `--undo` after the work. `dns` is the name in `--vip`.

<a id="changing-configuration"></a>

## Change the configuration

1. Edit `objects.d/` or `kudurru.yaml` in your source, for example in Git.
2. Copy the files to all three hosts.
3. If you changed a node setting, run `docker compose restart kudurru` on one host at a time.

kudurru applies a change in `objects.d/` without a restart. Three things are different on these nodes:

- A block switch or a cache flush applies only to the node that gets the command.
- The serial numbers of a zone can be different on each node. Point external secondary servers to one node only.
- Always set `secrets/admin_password` before the first start. A generated password needs a change at the first sign-in, and these nodes refuse that change.

A refused change answers [`read_only`](capabilities.md#read_only).

## Laptops with the agent

[Managed devices](devices.md) use port 8443 of each host, not the VIP and not dnsdist.
The containers use the network of the host, so you do not publish the port.
Give the settings and the device files to all three hosts, as [Static nodes](devices.md#static-nodes) shows.

## See the data of all nodes

Each node keeps its own audit log and query log.
To see all nodes in each dashboard, add a [central database](postgres.md) and turn on `KUDURRU_DATABASE__DSN_FILE` in the three Compose files.

To install a new version, see [Upgrade Compose HA](upgrade.md#compose-ha).
