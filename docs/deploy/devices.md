# Turn on managed devices

A laptop with the [Kudurru Agent](device-agent.md) sends its DNS queries to your kudurru on every network.
This page opens your server for laptops, and gives it an address at home and away.

Each laptop has its own credential, and the credential selects its client group.
Thus the same policies apply in the office, at home and in a hotel.

NOTE: The agent for Linux with systemd is available. The agents for Windows and macOS are previews.
Automatic tests used them on virtual machines with Windows Server 2025 and macOS 15.
Nobody has tried them on a laptop, or on Windows 10 or 11. Do not install a preview on a computer that people need.

| Task | Page |
|---|---|
| Add one laptop at home, with screenshots | [Keep your filtering on a laptop](../guide/devices/README.md) |
| Enroll many laptops, and set what the agent does | [Many laptops](devices-fleet.md) |
| Back up, revoke a lost laptop, find a problem | [Maintain devices](devices-maintenance.md) |
| Install and control the agent | [The agent](device-agent.md) |
| See how the server and the agent work together | [How devices work](../architecture/devices.md) |

## Before you start

- Install this version of kudurru on every node before you add the first device.
- Keep a copy of the [encryption key](ports-and-secrets.md#secrets). The laptops recognize the server by a certificate that kudurru derives from this key.
- Install a [license key](../guide/dashboard/license.md) that covers managed devices. A free personal key covers 100.
- Make TCP port 8443 of the node reachable for the laptops.

### Sign in for the commands

The dashboard can do almost all tasks on these pages. To use the commands, [sign in](../guide/command-line.md#connect-to-a-server) first.
No other computer trusts the certificate that kudurru makes itself. Thus sign in on the host, with the address `localhost`.
To use a different computer, give the server a certificate for its address first.

**Docker:** sign in inside the container. The alias then runs each `kudurru` command there:

```sh
docker exec -it -e KUDURRU_CLI_CONFIG=/tmp/kudurru-cli.yaml kudurru \
  kudurru login --server https://localhost:8080 \
  --ca-file /var/lib/kudurru/keys/api.crt --username admin
alias kudurru='docker exec -i -e KUDURRU_CLI_CONFIG=/tmp/kudurru-cli.yaml kudurru kudurru'
```

- In Docker Compose, use `docker compose exec` in place of `docker exec -it`, and `docker compose exec -T` in place of `docker exec -i`.
- Sign in again after you create the container again.
- The command sees only the files of the container. Use `-f - < file` to read your file. To write one, use `> file` in place of `-o file`.

**Linux package:** the certificate file belongs to the service, so copy it first:

```sh
sudo cat /var/lib/kudurru/keys/api.crt > api.crt
kudurru login --server https://localhost:8080 --ca-file "$PWD/api.crt" --username admin
```

**Kubernetes:** forward the port of the API, and sign in from a second terminal on the same computer:

```sh
kubectl -n kudurru-system port-forward svc/kudurru-api 8080:8080
# In the second terminal:
kudurru login --server https://localhost:8080 --insecure-skip-tls-verify --username admin
```

CAUTION: Use `--insecure-skip-tls-verify` only with this port forward, because `kubectl` then protects the connection.

### Make a client group for the laptops

A device belongs to one client group. Without another choice, that is `default/default`. These pages use the group `default/laptops`.
Create it in **Filtering** > **Groups**, or with a command:

```sh
kudurru apply -f - <<'YAML'
apiVersion: kudurru.io/v1alpha1
kind: ClientGroup
metadata: {name: laptops, namespace: default}
spec: {}
YAML
```

You can change the [settings of the group](devices-fleet.md#settings-of-a-client-group) later.

## Turn on the listener

The listener uses port 8443, or the address in [`listeners.devices.address`](../../docs-site/content/reference/configuration.md#listeners.devices.address).
It is off until you turn on the setting `devices.enabled`. Then it starts without a restart.
If a different program uses the port, DNS continues. **Devices** and **Diagnosis** show the error, and the node tries again every 30 seconds.

### Docker, Compose and Linux packages

A Linux package needs only steps 4 to 6, if no firewall blocks the port.

1. Publish the port. Add `-p 8443:8443` to `docker run`, or remove the `#` before `"8443:8443/tcp"` in the Compose file.
2. Give the node a name with `--hostname dns1`, or in Compose with `KUDURRU_NODE__NAME: dns1` in `environment`.
3. Create the container again. Its data stays in the volume.
4. Open the dashboard at the address of the host, for example `https://192.168.1.10:8080`. Do not use `localhost`.
5. Open **Filtering** > **Devices** and click **Add a device**.
6. Read the address of the server and click **Create link**. The first link turns on the listener.

The agent shows the name of the node, for example "Protected by dns1". Without step 2, the name is the ID of the container.
If host port 8443 is not free, publish `9443:8443` and use `:9443` in the addresses. Network controllers often use port 8443.

You can replace steps 4 to 6 with a command:

```sh
kudurru devices setup --enable --endpoint https://192.168.1.10:8443 --check
```

### SQLite cluster

All nodes need the same encryption key and the same `listeners.devices` settings. Each node needs the license key.

1. Do steps 1 to 3 of [Docker, Compose and Linux packages](#docker-compose-and-linux-packages) on each node.
2. Do steps 4 to 6 on the primary. A follower answers each change with `primary_required`.
3. List every node that laptops can reach. If one node fails, the laptops use a different one:

   ```sh
   kudurru settings set 'devices.endpoints=[
     {"id":"dns1","dns":"https://192.168.1.10:8443/dns-query","scope":"lan"},
     {"id":"dns2","dns":"https://192.168.1.11:8443/dns-query","scope":"lan"},
     {"id":"away","dns":"https://dns.home.example/dns-query","scope":"public"}]'
   ```

A follower answers the queries of laptops and sends their enrollment to the primary.

### Static nodes

A node with `cluster.role: static` stores nothing, so it accepts no enrollment.
You make each device on your own computer with the [`kudurru` program](../guide/command-line.md), and copy its file to every node.
All nodes need the same encryption key, and the file of the client group in `objects.d`.

CAUTION: Step 2 prints a link that contains the credential. The link works as long as the file is there. Keep it secret, as you keep a password.

1. Add these settings to the `kudurru.yaml` of every node. Choose `instance` one time, with 8 to 64 letters, digits and hyphens:

   ```yaml
   devices:
     enabled: true
     instance: 6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914
     endpoints:
       - {id: dns1, dns: "https://192.168.1.10:8443/dns-query", scope: lan}
       - {id: dns2, dns: "https://192.168.1.11:8443/dns-query", scope: lan}
   ```

2. Make the device. The command asks no server, and uses the encryption key only to calculate the pin:

   ```sh
   kudurru devices provision --offline --name anna-laptop --group default/laptops \
     --instance 6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914 \
     --endpoint https://192.168.1.10:8443 --endpoint https://192.168.1.11:8443 \
     --encryption-key-file secrets/encryption_key -o anna-laptop.yaml
   ```

3. Copy `anna-laptop.yaml` into `objects.d` of every node. It contains a digest, not the credential.
4. Give read permission to the user that runs kudurru, uid 65532 in the container. The file has the mode 0600.
5. Run the printed command on the laptop.

To stop a laptop, delete its file on every node. Such a laptop cannot replace its credential, and `kudurru-agent uninstall` cannot remove the file.

### Kubernetes

1. Set the values of the [Helm chart](helm.md):

   ```yaml
   dns:
     devices:
       enabled: true
   config:
     settings:
       devices:
         defaultGroup: default/laptops
         endpoints:
           - {id: office, dns: "https://192.0.2.53:8443/dns-query", scope: lan}
           - {id: away, dns: "https://dns.example.com:8443/dns-query", scope: public}
   ```

2. Apply them with [`helm upgrade`](helm.md#keep-your-values-in-a-file).
3. Run `kudurru devices setup`. Copy the value `instance` to `config.settings.devices.instance` and apply the values again.

The settings are read-only in the pods. Thus `kudurru devices setup --enable` and the address fields of the dashboard answer `managed_by`.
Where these pages use `kudurru settings set devices.…`, set the same key below `config.settings`.
Links, approval and all other tasks work as on the other setups. The [license key](helm.md#license-key) comes from a Secret.
[Helm](helm.md#managed-devices) has the options for the Service, the host network and the edge.

NOTE: The values agree with the Kubernetes schemas, and the server was tested with a real API server. No laptop has used a real cluster yet.

## Check the result

```sh
kudurru devices setup --check
```

The command shows the listener, the license, the identity and the pin of the server, and its addresses.
With `--check`, the server calls each address as a device does.

Then [add a laptop](../guide/devices/add-laptop.md), or make a link with `kudurru devices add --group default/laptops`.

## Addresses

`devices.endpoints` has 8 addresses at most, in the order to try.
The agent tries them side by side on every new network, and keeps the first one that answers.

| Field | Meaning |
|---|---|
| `id` | A short name |
| `dns` | The https address, with the path `/dns-query` |
| `scope` | `lan`: works only in your network. `public`: works everywhere. |
| `trust` | How the agent recognizes the server. `auto` (default) and `pin`: by its key, also with a self-made certificate. `webpki`: by the certificate of a public authority. |
| `api` | The address of the agent API, if it is not the address in `dns`. Only an edge needs it. |
| `addresses` | Fixed IP addresses for a host name, if you want them |

The dialog adds a new address before the old ones, and keeps these. `kudurru devices setup --enable` writes only the entries `home` and `away`.
Change all other fields with `kudurru settings set` or in **System** > **Settings**.

A laptop learns a new address with its next query, if it can still reach an old one.
A laptop that was away during the change needs a new link. Click **Reconnect** on its page.

### From the Internet

1. Forward one TCP port of your router to TCP port 8443 of the node. Use port 443 outside, because many hotels and offices block other ports.
2. Enter the name in **Add a device** > **Name or address of this server from outside**, and click **Create link**. You can also use a command:

   ```sh
   kudurru devices setup --enable --public-endpoint https://dns.home.example --check
   ```

   For a different port, add it to the name, for example `dns.home.example:8443`.

3. Connect a laptop to the hotspot of a phone and open a website. The page of the device shows **Reached from outside**.

CAUTION: Do not forward port 53 or port 8080. Attackers use an open DNS server, and port 8080 is the dashboard.

The listener is made for the Internet:

- It answers only a device credential or an enrollment link. It closes a connection that shows neither in 30 seconds.
- After 30 wrong credentials from one source in 1 minute, it answers only valid credentials from this source.

Many routers cannot reach their own public address from inside. Then the dashboard says that the address **could not be tested from here**.

### No public address

Behind carrier-grade NAT, nobody can connect to your network. The agent then works at home.
Away from home, the client group decides: the DNS of the network, or no names. You have these alternatives:

- **IPv6.** Allow TCP port 8443 of the node in the IPv6 firewall of the router, and give the name an AAAA record. A network without IPv6 cannot reach it.
- **A tunnel or a small cloud host** that forwards TCP to your server, or that runs a second node.
- **A VPN** that the laptop has already. The address at home is then sufficient.

### Behind a reverse proxy

A proxy that forwards TCP needs no change. The agent still sees the certificate of kudurru, and `trust` stays `auto`.

A proxy that ends TLS needs `trust: webpki`, because the agent sees the certificate of the proxy:

1. Forward only the paths `/dns-query` and `/kudurru-agent/v1/` to `https://<server>:8443`.
2. Forward the header `Authorization`. The proxy must not ask for its own sign-in.
3. Let the proxy accept the self-made certificate of port 8443, or use [your own certificate](#your-own-certificate).
4. Keep idle connections open for more than 4 minutes.
5. Set the addresses:

   ```sh
   kudurru settings set 'devices.endpoints=[
     {"id":"home","dns":"https://192.168.1.10:8443/dns-query","scope":"lan"},
     {"id":"away","dns":"https://dns.example.com/dns-query","scope":"public","trust":"webpki"}]'
   ```

kudurru then sees the address of the proxy. The page of the device shows it in **From address**.
All laptops behind the proxy share the limit for wrong credentials.

NOTE: This was tested with a small HTTP/2 proxy that we made, not with a proxy product.

### Behind the dnsdist edge

Laptops do not need the edge. Port 8443 goes directly to kudurru, also when dnsdist is in front.
To send laptops through the DNS over HTTPS of the edge, set `edge.devices`:

| `edge.devices` | A query with a device credential | Other queries |
|---|---|---|
| `off` (default) | The edge ignores the credential. Do not list this edge in `devices.endpoints`. | No change |
| `allow` | The edge sends it to kudurru, which verifies it. | No change |
| `only` | The same as `allow` | The edge refuses them with 403. |

The edge has no agent API. Thus its entry in `devices.endpoints` needs a second name in `api`, which goes to port 8080 of kudurru.
[Managed devices through the dnsdist edge](client-identity.md#managed-devices-through-the-dnsdist-edge) has the steps, the access list and the limits.

### Your own certificate

`listeners.devices.tls.certFile` and `listeners.devices.tls.keyFile` replace the certificate that kudurru derives.
Set both on every node, and start the node again.
The agent then recognizes the addresses of this listener by the certificate (`webpki`).

CAUTION: A change between the two types disconnects all laptops. Each one needs a new link.

kudurru renews the derived certificate itself.
