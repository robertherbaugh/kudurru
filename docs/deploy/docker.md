# Docker and Linux packages

Run one kudurru node in a container, or install it as a systemd service.
For a guided first installation with screenshots, use [First steps](../guide/first-steps/README.md).

<a id="docker-run"></a>

## Run one container

```sh
mkdir -p kudurru/secrets && cd kudurru
openssl rand -base64 32 > secrets/encryption_key
openssl rand -base64 18 > secrets/admin_password
docker run -d --name kudurru --hostname dns1 --restart unless-stopped \
  -p 53:53/udp -p 53:53/tcp -p 8080:8080 \
  -v kudurru-data:/var/lib/kudurru \
  -v "$PWD/secrets:/run/secrets:ro" \
  -e KUDURRU_ENCRYPTION_KEY_FILE=/run/secrets/encryption_key \
  -e KUDURRU_ADMIN_PASSWORD_FILE=/run/secrets/admin_password \
  ghcr.io/robertherbaugh/kudurru:0.2.0 serve
```

- `--hostname` gives the node its name. Without it, the name is the ID of the container and changes with each new container.
- The image has no default command. Without `serve`, the container prints the help and starts again in a loop.

Check the result:

```sh
docker exec kudurru kudurru health --ready
dig @127.0.0.1 example.com
```

Open `https://<host>:8080/` and sign in as `admin` with the text in `secrets/admin_password`.
The browser shows a warning, because the certificate is self-signed.
Then change the password. [Sign in for the first time](../guide/first-steps/sign-in.md) explains the next steps.

## Use Docker Compose

`deploy/compose/single` has a Compose file with a read-only file system and a health check.

```sh
cp -r deploy/compose/single ~/kudurru && cd ~/kudurru
mkdir -p secrets
openssl rand -base64 32 > secrets/encryption_key
openssl rand -base64 18 > secrets/admin_password
docker compose up -d
```

To use a license key, set `KUDURRU_LICENSE_KEY` in the environment of `docker compose`.
To give the node a name, set `KUDURRU_NODE__NAME: dns1` in `environment` of the service `kudurru`.

[Managed devices](devices.md#docker-compose-and-linux-packages) also need TCP port 8443.
Its line in the Compose files starts with `#`, because the container cannot start when a different program uses the port.

## Configuration

| Source | What it holds |
|---|---|
| `/etc/kudurru/kudurru.yaml` | The settings of the node, and the first values of the cluster settings |
| `/etc/kudurru/objects.d/` | Zones, records, block lists, client groups and policies as YAML. The dashboard cannot change these objects. |
| `KUDURRU_<SECTION>__<KEY>` | One setting, for example `KUDURRU_LOG__LEVEL=debug` |

Without `kudurru.yaml`, kudurru sends queries to 1.1.1.1 and 9.9.9.9 and uses a starter block list.

NOTE: The first start copies the cluster settings from `kudurru.yaml` to the database.
After that, the database owns them, and a later edit in the file has no effect.
Change them in the dashboard or with `kudurru settings set`.

The [settings reference](../../docs-site/content/reference/configuration.md) shows which settings need a restart.

## Encrypted transports

There are two ways to serve DNS over TLS, HTTPS and QUIC:

- **In kudurru.** Add `listeners.dot`, `listeners.doh`, `listeners.doq` or `listeners.doh3` with a certificate and key to `kudurru.yaml`.
  Then mount the certificate and publish the [ports](ports-and-secrets.md).
- **In dnsdist.** Use `deploy/compose/single-edge`. Put the certificate in `certs/tls.crt` and `certs/tls.key`.
  dnsdist also adds a packet cache. It needs a license key that includes the edge.

## Host networking

With `--network host`, Docker does not let the normal image bind port 53. Use the `-hostnetwork` image:

```text
ghcr.io/robertherbaugh/kudurru:0.2.0-hostnetwork
```

This image needs the capability `NET_BIND_SERVICE`.
If you use `--cap-drop ALL`, add `--cap-add NET_BIND_SERVICE`. Otherwise the container does not start.

## Persistence and backups

The volume `kudurru-data` holds all data: the objects, users, tokens, managed devices, audit log, query log and block lists.
Compose adds the project name, and the volume is then `kudurru_kudurru-data`.
Keep the encryption key with the backup, but not in the same place. Laptops with the agent need [both](devices-maintenance.md#back-up-and-restore) to recognize a restored server.

- [Back up and restore](../guide/maintenance.md)
- [Put the query log on separate storage](sqlite-storage.md)
- [Upgrade](upgrade.md)

## Linux packages and systemd

The deb, rpm and apk packages are on the [release page](release-artifacts.md).
They install the program, the service `kudurru` and the files in `/etc/kudurru`. They do not start the service.

1. If systemd-resolved uses port 53, set `DNSStubListener=no` in `/etc/systemd/resolved.conf` and restart it.
2. Create the encryption key and start the service:

   ```sh
   sudo sh -c 'umask 027; openssl rand -base64 32 > /etc/kudurru/encryption_key'
   sudo chgrp kudurru /etc/kudurru/encryption_key
   sudo sed -i 's|^#KUDURRU_ENCRYPTION_KEY_FILE=|KUDURRU_ENCRYPTION_KEY_FILE=|' /etc/kudurru/kudurru.env
   sudo systemctl enable --now kudurru
   ```

3. Check the node: `kudurru health --ready`.
4. Read the password of the user `admin` in the log. kudurru shows it one time and asks you to change it:

   ```sh
   sudo journalctl -u kudurru | grep -A 2 'generated password:'
   ```

The data is in `/var/lib/kudurru`. When you remove the package, this data stays. The same applies to the encryption key and the system account.
On Debian, `apt-get purge kudurru` also removes the configuration files of the package.
