# Start a node

Start one kudurru node in Docker. It keeps its data when you replace the container.

**Before you start**

- The host has a fixed IPv4 address outside the address pool of your DHCP server.
- UDP and TCP port 53 and TCP port 8080 are free.

<a id="prepare-the-host"></a>

## 1. Make port 53 free

Find out if a program uses port 53:

```sh
sudo ss -lntup 'sport = :53'
```

If the output shows `systemd-resolved`, turn off its listener:

1. Open `/etc/systemd/resolved.conf` in an editor.
2. Set `DNSStubListener=no` in the section `[Resolve]`.
3. Give the host a DNS configuration that does not use the listener:

   ```sh
   sudo ln -sf /run/systemd/resolve/resolv.conf /etc/resolv.conf
   ```

4. Restart the service:

   ```sh
   sudo systemctl restart systemd-resolved
   ```

<a id="start-kudurru"></a>

## 2. Start kudurru

1. Create the encryption key and the first password:

   ```sh
   mkdir -p kudurru/secrets && cd kudurru
   openssl rand -base64 32 > secrets/encryption_key
   openssl rand -base64 18 > secrets/admin_password
   ```

2. Start the container:

   ```sh
   docker run -d --name kudurru --hostname dns1 --restart unless-stopped \
     -p 53:53/udp -p 53:53/tcp -p 8080:8080 \
     -v kudurru-data:/var/lib/kudurru \
     -v "$PWD/secrets:/run/secrets:ro" \
     -e KUDURRU_ENCRYPTION_KEY_FILE=/run/secrets/encryption_key \
     -e KUDURRU_ADMIN_PASSWORD_FILE=/run/secrets/admin_password \
     ghcr.io/robertherbaugh/kudurru:0.2.0 serve
   ```

3. Copy `secrets/encryption_key` to a safe place.

CAUTION: Do not lose or replace the encryption key. Without it, kudurru cannot read its stored secrets.

The volume `kudurru-data` keeps the configuration and the logs when you replace the container.
`dns1` is the name of the node. You can use a different name.

NOTE: To [filter a laptop away from home](../devices/README.md) too, you open one more port later.

## Check the result

```sh
docker exec kudurru kudurru health --ready
```

The command prints `ready`. If it shows an error, read the log with `docker logs kudurru`.

Next, [sign in to the dashboard](sign-in.md).
