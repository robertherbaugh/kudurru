# Before you add a laptop

**Before you start**

- You need the `admin` role in the dashboard.
- You need administrator rights on the laptop.

## 1. Give the node a fixed address

A laptop at home finds your server at its address. That address must stay the same.

1. Open the DHCP settings of your router.
2. Reserve the present address for the host of the node.

If you did this in [Start a node](../first-steps/install.md), continue with the
next step.

## 2. Open port 8443 on the node

Laptops connect to TCP port 8443 of the node. A container must publish the port.

| How you run kudurru | What to do |
|---|---|
| `docker run` | Make the container again with one more port. See below. |
| Docker Compose | Look for the line `# - "8443:8443/tcp"` below `ports:` and remove the `#`. Add the line if it is not there. Then run `docker compose up -d`. |
| Linux package | Nothing, if no firewall blocks the port |
| Kubernetes | Set `dns.devices.enabled`. See [Managed devices on Kubernetes](../../deploy/devices.md#kubernetes). |

To add the port to a container that you started with `docker run`:

1. Stop and remove the container: `docker stop kudurru && docker rm kudurru`.
2. Take the command of [Start a node](../first-steps/install.md#2-start-kudurru).
3. Write `-p 8443:8443` after `-p 8080:8080` and start the container.

The volume `kudurru-data` keeps your settings. Use the same `secrets` directory.
The network has no DNS between the two steps.

NOTE: If Docker says **port is already allocated**, a different program uses port
8443, often the controller of your Wi-Fi. Use `-p 9443:8443`. Then add `:9443` to
the address of the server in the next chapters.

## 3. Get a license key

You need a license key to add a laptop. For personal use at home the key is
free. It covers 100 laptops.

1. Open [kudurru.io/license](https://kudurru.io/license) and ask for a free key.
   The page **Devices** has the same link, **Get a free key**.
2. Click the link in the e-mail that you get. This confirms your address.
3. Wait for the second e-mail, which contains the key. A person reads each
   request, so this can take some time.
4. Open **Filtering** > **Devices**.
5. Click **Enter a license key**.
6. Paste the key in **License key**.
7. Click **Save key**.

![The License page with the License key field and the Save key button.](../images/license-key.png)

*Figure 1. Paste the complete key and save it. The node needs no restart.*

The page shows **The license key is saved**. For other ways to add a key, see
[License and keys](../admin/13-license.md#put-a-key-on-a-node).

## 4. Keep a copy of two things

A laptop knows your server by its data and by its encryption key. If you lose one
of them, each laptop needs a new link.

1. Copy the data volume. See [Back up](../admin/11-maintenance.md#back-up).
2. Copy the file `secrets/encryption_key` to a safe place.

## Check the result

Open **Filtering** > **Devices**. The page shows **No devices yet** and the
button **Add your first device**.

![The Devices page without devices. It shows 0 of 100 devices and two buttons to add one.](../images/devices-empty.png)

*Figure 2. The node is ready for the first laptop.*

Continue with [Add your first laptop](add-laptop.md).
