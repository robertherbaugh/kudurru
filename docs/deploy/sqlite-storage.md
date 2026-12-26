# Separate storage

Put the query log or the local cache on a different disk or volume from the rest of the data.

By default, all files are in `node.dataDir` (`/var/lib/kudurru`). Two settings move one file each:

| Setting | File | Content |
|---|---|---|
| `node.querylogDir` | `querylog.db` | The query log and the statistics |
| `node.localDir` | `local.db` | Saved copies of Kubernetes objects and secondary zones, and the DNS cache |

The other files, such as `state.db` and the keys, stay in `node.dataDir`. Both settings need a restart.

## Before you start

- Use local or block storage. SQLite does not work correctly on NFS or on a volume that more than one node writes.
- Use an absolute path of a directory that kudurru can write. In the containers, kudurru runs as uid 65532.
- Do not use symbolic links or hard links for the database files.

CAUTION: kudurru does not move the files. If you select an empty directory, the query log starts empty.
To keep the data, follow [Move the data](#move-the-data).

## Compose

Add one or both override files. Use the same files in each later `docker compose` command:

```sh
cd deploy/compose/single
docker compose -f docker-compose.yml -f ../storage-querylog.yml \
  -f ../storage-local.yml config --quiet
docker compose -f docker-compose.yml -f ../storage-querylog.yml \
  -f ../storage-local.yml up -d
```

## Helm

```yaml
persistence:
  querylog:
    separate: true
    enabled: true
    size: 10Gi
  local:
    separate: true
    enabled: true
    size: 1Gi
```

| Values | Result |
|---|---|
| `enabled: true` only | One claim with the name `data` for both files |
| `separate: true` and `enabled: true` | A claim for this file, in addition to the claim `data` |
| `separate: true` only | Temporary storage for this file. The data is lost with the pod. |

Each replica gets its own claims. With `hostNetwork.enabled`, claims are not possible: use `extraVolumes` with a `hostPath`.

## Move the data

1. Stop all kudurru processes that use the files.
2. Back up all directories of the node at the same time. `kudurru backup` is not sufficient, because it saves only the objects.
3. Copy `querylog.db` or `local.db` to the new directory, together with its `-wal`, `-shm` and `-journal` files. Keep the owner and the mode.
4. Change the settings and the mounts, then start kudurru.
5. Check that the node is ready and that the query log shows old and new queries.
6. Delete the old files after this check.

Do not combine files from different copies. To go back, stop kudurru and restore the backup of all directories.

On Kubernetes, a StatefulSet does not accept a change of its claims. Plan a stop:

1. Scale the StatefulSet to 0, and stop GitOps tools that scale it again.
2. Delete the StatefulSet, but keep the claims.
3. Create the new claims, and copy the files of each pod.
4. Install the new values.
