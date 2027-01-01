# Ports and secrets

Look up the ports that kudurru uses and the secrets that it reads.

## Ports

| Port | Protocol | Use |
|---|---|---|
| 53 | UDP, TCP | DNS |
| 67 | UDP | [DHCPv4](dhcp.md), when you turn it on |
| 80, 443 | TCP | [Block page](blocking-page.md), when you turn it on. The Helm chart and the Compose files use 8090 and 8493 in the container. |
| 443 | TCP, UDP | DNS over HTTPS and HTTP/3 |
| 853 | TCP, UDP | DNS over TLS and QUIC |
| 5353 | UDP, TCP | DNS from dnsdist only, when dnsdist is in front |
| 8080 | TCP | Dashboard and API |
| 8081 | TCP | Health checks: `/healthz/live`, `/healthz/ready`, `/healthz/startup`. They need no sign-in. |
| 8082 | TCP | Between the nodes of one deployment, always with TLS |
| 8084, 8085 | TCP | Health and metrics of the dnsdist and keepalived supervisors |
| 8443 | TCP | [Managed devices](devices.md), when you turn them on. Also UDP with `listeners.devices.http3`. |
| 8888 | TCP | [external-dns webhook](integrations-webhook.md), when you turn it on |
| 9153 | TCP | [Metrics](monitoring.md) for Prometheus |

Let clients reach only the DNS ports, the block page, port 8443 for managed devices and, if they need it, the dashboard.
Keep 8081, 8082, 8084, 8085, 8888 and 9153 on your management network.

For outgoing traffic, an upstream group that forwards needs its servers and the bootstrap resolvers.
A recursive group needs UDP and TCP port 53 to any address, and also over IPv6 when the host has an IPv6 route.
The [check for new versions](upgrade.md#find-out-about-a-new-version) needs TCP port 443 to `api.github.com`. It is optional.

## Secrets

kudurru reads its secrets from files. An environment variable gives the path of each file:

| Variable | Content |
|---|---|
| `KUDURRU_ENCRYPTION_KEY_FILE` | The encryption key: 32 random bytes as base64 or as 64 hexadecimal digits |
| `KUDURRU_ENCRYPTION_KEY_PREVIOUS_FILE` | The old key during a [key rotation](runbooks.md#rotating-the-encryption-key) |
| `KUDURRU_ADMIN_PASSWORD_FILE` | The password of the first `admin` user. kudurru reads it only while no user exists. |
| `KUDURRU_BOOTSTRAP_TOKEN_FILE` | Optional API token for automation, created at the first start. Generate it with `kudurru token generate`. |
| `KUDURRU_LICENSE_KEY_FILE` | The [license key](../guide/dashboard/license.md). `KUDURRU_LICENSE_KEY` holds the key itself. |
| `KUDURRU_DATABASE__DSN_FILE` | The connection string of the [central database](postgres.md) |

Generate an encryption key:

```sh
openssl rand -base64 32
```

The encryption key protects sessions and stored secrets, and the connection between the nodes. All nodes of one deployment use the same key.
Laptops with the agent also [recognize the server by this key](devices-maintenance.md#change-the-encryption-key).

CAUTION: Keep a copy of the encryption key in a safe place. Without it, kudurru cannot read the stored secrets in a backup.

If you do not set a key, a SQLite node generates one in `keys/encryption.key` in its data directory. On Kubernetes, the key is mandatory.

## Settings from the environment

You can set most [settings](../../docs-site/content/reference/configuration.md) as `KUDURRU_<SECTION>__<KEY>`, or from a file with `KUDURRU_<SECTION>__<KEY>_FILE`.
Lists and maps, such as listeners and upstream groups, work only in `kudurru.yaml`.

If the name of a variable is not a setting, the server does not start. The error message shows the name.
