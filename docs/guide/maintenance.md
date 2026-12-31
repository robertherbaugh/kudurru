# Back up, restore and recover

Keep a copy of your data, and get access again after you lose a password, an authenticator or a node.
The Docker commands use the container and the volume from [First steps](first-steps/install.md).

| Other task | Page |
|---|---|
| Install a new version | [Upgrade](../deploy/upgrade.md) |
| Watch the node | [Metrics and alerts](../deploy/monitoring.md) |
| Kubernetes procedures | [Runbooks](../deploy/runbooks.md) |

## What to back up

| Data | Where it is |
|---|---|
| Objects, users, tokens, managed devices, audit log and query log | The data directory `/var/lib/kudurru`, which is the volume `kudurru-data` |
| Encryption key | `secrets/encryption_key` |
| Configuration files | `kudurru.yaml` and `objects.d` |

CAUTION: A copy of the data without its encryption key is not complete. Keep both, but not in the same place.

## Back up

### Copy all data

The node must not run during the copy. The network has no DNS from this node for that time.

1. Stop the container:

   ```sh
   docker stop kudurru
   ```

2. Copy the volume to a file:

   ```sh
   docker run --rm -v kudurru-data:/data:ro -v "$PWD:/backup" busybox \
     tar -czf /backup/kudurru-data.tgz -C /data .
   ```

3. Start the container:

   ```sh
   docker start kudurru
   ```

4. Move the file to a different computer.

With Docker Compose, use `docker compose stop kudurru` and `docker compose start kudurru`. Compose names the volume `kudurru_kudurru-data`.
If the query log is on [separate storage](../deploy/sqlite-storage.md), copy all volumes during the same stop.

### Save the objects while kudurru runs

```sh
kudurru backup --out objects.yaml
```

The file contains the zones, records, lists, client groups and policies.
It does not contain users, tokens, managed devices, settings, the audit log or the query log.

| Option | Use it to |
|---|---|
| `--safe` | Remove passwords from the URLs in the file. Put them back before you restore. |
| `--exclude-managed` | Skip the objects that a file or an integration owns. |

## Restore

### Restore all data

Put the backup into a new volume. Do not write it over the old files.

1. Stop and remove the container:

   ```sh
   docker stop kudurru && docker rm kudurru
   ```

2. Copy the backup into a new volume:

   ```sh
   docker run --rm -v kudurru-restored:/data -v "$PWD:/backup" busybox \
     tar -xzf /backup/kudurru-data.tgz -C /data
   ```

3. Start the container with the command from [Start a node](first-steps/install.md#start-kudurru). Use `kudurru-restored:/var/lib/kudurru` for the volume. For laptops with the agent, also add `-p 8443:8443`.
4. Use the encryption key and the kudurru version from the time of the backup.

CAUTION: Do not start a copy of a cluster member while the original runs. Follow the [cluster procedures](../deploy/sqlite-join.md).

### Restore only the objects

```sh
kudurru restore -f objects.yaml
```

The command shows the result for each object. Install your [license key](dashboard/license.md) first.
Without a key, kudurru refuses each policy other than `default`.

### Check the result

1. Check that the node is ready: `docker exec kudurru kudurru health --ready`.
2. Sign in and open **System** > **Diagnosis**.
3. Test a blocked name and a local name with [Tools](dashboard/tools.md).
4. If you have laptops with the agent, open **Filtering** > **Devices**. [Revoke or add laptops again](../deploy/devices-maintenance.md#back-up-and-restore) if necessary.

NOTE: An old backup also brings back the devices that you revoked after you made it.

<a id="recover-a-lost-admin-password"></a>

## Recover a lost admin password

Use this procedure when you forgot the password. You need access to the host. `kudurru admin` uses a local socket and does not ask for a password.

1. Make a new password:

   ```sh
   docker exec kudurru kudurru admin reset-password admin
   ```

2. Copy the password from the output. It shows one time.
3. Sign in. The dashboard asks you to set your own password.

Until you set your own password, the API tokens of this account do not work.

NOTE: Only `root`, the user of the server and the group in `auth.adminSocket.group` can use `kudurru admin`.

<a id="recover-a-lost-authenticator"></a>

## Recover a lost authenticator

If a different administrator can sign in, use [the tab Identity](dashboard/identity.md#remove-an-authenticator).
If not, remove the authenticator from the host. A new password does not remove it.

1. Make a token for 1 hour and copy it from the output:

   ```sh
   docker exec kudurru kudurru admin create-token --expires-in 1h
   ```

2. Connect the command line. Paste the token and press Enter, then Ctrl+D:

   ```sh
   kudurru login --server https://dns.example.net:8080 --token-stdin
   ```

3. Find the `uid` of the account:

   ```sh
   kudurru api /iam/users
   ```

4. Remove the authenticator of `admin`. Replace `<uid>`:

   ```sh
   kudurru api POST /iam/users/admin/totp/recover --data '{"uid":"<uid>"}'
   ```

5. Sign in with the password only. Then set up a new authenticator.

<a id="rotate-the-encryption-key"></a>

## Change the encryption key

Change the key if somebody else could read it. For Kubernetes, use the [runbook](../deploy/runbooks.md#rotating-the-encryption-key).

CAUTION: Do not replace the key without the old key, and do not remove the old key too early.
If a stored authenticator or TSIG key still needs the old key, the node answers all DNS queries with `SERVFAIL`.

1. [Back up all data](#copy-all-data). If you have [laptops with the agent](devices/README.md), read [what they need](../deploy/devices-maintenance.md#change-the-encryption-key) first.
2. Keep the old key and make a new one:

   ```sh
   mv secrets/encryption_key secrets/encryption_key.previous
   openssl rand -base64 32 > secrets/encryption_key
   ```

3. Remove the container and create it again with one more option:

   ```sh
   -e KUDURRU_ENCRYPTION_KEY_PREVIOUS_FILE=/run/secrets/encryption_key.previous
   ```

4. Ask each person with an authenticator to click [**Replace authenticator**](dashboard/access.md#use-an-authenticator). An administrator can also remove an authenticator.
5. List the TSIG keys. For each key with the source `store`, run `reseal`:

   ```sh
   kudurru tsigkeys list
   kudurru tsigkeys reseal transfer-key. --uid UID --resource-version VERSION
   ```

6. Wait 12 hours, or the time in `auth.session.lifetime`. The old sessions then have ended.
7. If you have laptops with the agent, wait until each laptop used the server with the new key.
8. Create the container again without the option from step 3.
9. Check that the node is ready:

   ```sh
   docker exec kudurru kudurru health --ready
   ```

If the node is not ready, add the option again and find the authenticator or TSIG key that you missed.

In Docker Compose, add the old key as a second secret. In a cluster, do each step on all nodes before you start the next step.
The dnsdist and keepalived containers need the same keys.

Keep the old key as long as you keep a backup from before the change.

## Change the log level

To find a problem, show more detail in the log of the node:

```sh
kudurru settings set log.level=debug
docker logs --since 10m kudurru
kudurru settings set log.level-
```

The last command sets the default again. A restart does not.

## Remove data

| Task | What to do |
|---|---|
| Delete old rows of the query log | Use [**Purge…**](dashboard/query-log.md#delete-old-rows) |
| Delete one object | Open its page and click **Delete**, or use `kudurru delete` |
| Delete everything | Remove the container. Then run `docker volume rm kudurru-data`. |

CAUTION: You cannot get a deleted volume back. Make a backup first.
