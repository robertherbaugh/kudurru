# Upgrade

Install a new version of kudurru on each type of deployment, and go back if it is necessary.

## Find out about a new version

Each node asks GitHub once a day for the latest release. If it is newer than the node, **Diagnosis** shows the message `UpdateAvailable` with a link to the release notes.
Release candidates do not cause a message. kudurru does not download or install the new version.

The request goes to `api.github.com` on port 443. It does not contain the version or a name, but GitHub sees your public IP address.
A node without internet access shows no message, and no error.

To stop the requests, turn off **System** > **Settings** > **Expert** > **Updates** > **Check for new versions**, or set `updateCheck.enabled: false`.

## Before you start

1. Read the [changelog](../../CHANGELOG.md) of the new version.
2. [Back up](../guide/maintenance.md) the full data directory, the configuration and the encryption key. `kudurru backup` is not sufficient, because it saves only the objects.
3. Keep the old image or package.
4. If you use version 0.1, read [From 0.1.x to 0.2](#upgrading-from-01x) first.

CAUTION: A new version can change the database at its first start. The old version then refuses to open it.
The only way back is to restore the backup.

## One container

With Compose, change the version in `docker-compose.yml`, then run:

```sh
docker compose stop kudurru
docker compose pull
docker compose up -d
docker compose exec kudurru kudurru health --ready
```

With `docker run`, run `docker pull`, then `docker stop kudurru` and `docker rm kudurru`.
Start the container again with the [same command](docker.md#run-one-container) and the new version. The data stays in the volume.

## Linux package

1. Download the new package from the [release page](release-artifacts.md).
2. Install it, for example with `sudo apt install ./kudurru_<version>_amd64.deb` or `sudo dnf install <file>`.
3. Check the node: `kudurru health --ready`.

The package keeps your files in `/etc/kudurru`. If the service was active, it starts again.

<a id="compose-ha"></a>

## Three hosts with a virtual IP

Upgrade one host at a time, and the host with the VIP last:

1. Change the versions of the three images in `docker-compose.yml`.
2. Run `docker compose pull`, then `docker compose up -d`.
3. Wait until `docker compose exec kudurru kudurru health --ready` shows `ready`.
4. Wait until `docker compose exec keepalived kudurru health --vrrp` has no error.
5. Continue with the next host.

## SQLite cluster

All members must run the same version. While the versions are different, the followers can stop to copy data. They continue to answer DNS.

CAUTION: Do not change the configuration and do not promote a member until all members have the new version.

1. Back up the data directory of each member.
2. Upgrade the followers, one at a time. Wait until each one answers DNS.
3. Upgrade the primary.
4. On each follower, check that `kudurru cluster promotion` shows `missedPulls: 0`.
5. Make a small change on the primary, and check that each follower shows it.

A new member must also join with the version of the primary.

## Helm

Helm does not upgrade CRDs with the server, so upgrade the chart with the CRDs first:

```sh
helm upgrade kudurru-crds oci://ghcr.io/robertherbaugh/charts/kudurru-crds --version 0.2.1
helm upgrade kudurru oci://ghcr.io/robertherbaugh/charts/kudurru --version 0.2.1 \
  --namespace kudurru-system -f values.yaml
kubectl -n kudurru-system rollout status deployment/kudurru
```

Kubernetes replaces the pods one after the other, and DNS continues.

NOTE: Do not use `--reuse-values` for a new version. Helm then does not add the new default values of the chart, and the upgrade can fail.
If you do not have your values, get them with `helm get values kudurru -n kudurru-system`.
With Helm 3.14 or later, `--reset-then-reuse-values` also keeps your values and adds the new default values.

## Kustomize

1. Change the version in your overlay, or get the new version of the repository.
2. Apply it: `kubectl apply --server-side -k <your overlay>`. This includes the CRDs.
3. Check the pods: `kubectl -n kudurru-system rollout status deployment/kudurru`.

<a id="upgrading-from-01x"></a>

## From 0.1.x to 0.2

Do these additional steps before the first start of 0.2.

### Docker and packages

1. Use the new Compose files. They start the container with `command: [serve]`.
2. Complete the general steps above.
3. If the node does not start and shows a list of objects, see [Upgrade refused](runbooks.md#upgrade-refused-stored-objects-are-not-valid-in-this-release).
4. If a block list must follow the setting `blocking.refreshInterval`, remove `refreshInterval: 24h` from the list. Version 0.1 wrote this value into each list.

The first start changes `state.db` to schema 10. Version 0.1 then refuses the file with `state.db was written by a newer kudurru`.

If you have a zone and a child zone, such as `example.test` and `sub.example.test`, the first start can answer `SERVFAIL` for about one minute.

### Compose HA

The new files set `cluster.role: static`. The nodes then refuse changes through the API.

CAUTION: The first start of 0.2 copies the cluster settings from `kudurru.yaml` to the database. You cannot change them later on these nodes.
Write all settings that you want into `kudurru.yaml` before you start each host.

1. Move objects that you made in the dashboard to `objects.d/`, and copy the files to all hosts.
2. Add the list `cluster.peers` with your addresses.
3. Upgrade one host at a time. Until all hosts have 0.2, **Nodes** shows `peer health: unsupported` for a host with 0.1.

### Kubernetes

CAUTION: This upgrade is not a rolling upgrade. You stop all kudurru pods, and they do not answer DNS until the last step.
Give your clients a different DNS server for this time.

1. Read the [IAM upgrade](iam-upgrade.md), and back up the Secrets and the kudurru objects in Kubernetes.
2. Give programs with a Kubernetes ServiceAccount a [short token](kubernetes-service-account-auth.md) for the audience `kudurru`. Version 0.2 refuses other tokens.
3. Set `store.kube.expectedClusterID` in your values ([why](runbooks.md#cold-start-without-the-apiserver)).
4. If you store audit events in Kubernetes, set `audit.store: local` and prepare the [audit keys](runbooks.md#auditlog-key-provisioning-and-upgrades).
5. Stop GitOps tools that change kudurru, and scale the workload to 0.
6. Upgrade the chart `kudurru-crds`.
7. Run the [IAM migration](iam-upgrade.md), and wait for the state `complete`.
8. Upgrade the chart `kudurru`.
9. Create a new token for automation: `kubectl -n kudurru-system exec deploy/kudurru -- kudurru admin create-token`. The first token of 0.1 usually does not work now.

### Central database

The first node with 0.2 changes the tables, and nodes with 0.1 then cannot use the database. They keep their data until you upgrade them.
A large database can need many minutes for this. DNS continues, but the central views are off until the change is complete.
Some old statistics can then have [names that start with `unknown-`](postgres.md#names-that-start-with-unknown-).
Back up the database first, and upgrade all nodes in one maintenance window ([Central database](postgres.md#upgrades)).

### Functions that stay off

[Managed root trust anchors](managed-root-anchors.md), [SQLite clusters](sqlite-cluster.md) and [separate storage](sqlite-storage.md) are optional. Turn them on after the upgrade.

[Managed devices](devices.md) are optional too. Add the first device after all nodes have the new version, because an older node does not recognize it.

## Check the result

1. Send some queries, for local and for public names.
2. Sign in, and open **Diagnosis**.
3. Check that the query log shows old and new queries.

<a id="roll-back"></a>

## Go back to the old version

CAUTION: You lose all changes since the backup. Never copy old files over the upgraded files, and do not combine files of the two versions.

**Docker, packages and Compose HA:**

1. Stop kudurru, and keep a copy of the upgraded data.
2. Restore the full backup into an empty directory or volume.
3. Restore the old configuration and the encryption key.
4. Start the old version, and check DNS and the sign-in.

If you use a central database, also restore its backup. Version 0.1 cannot use the new tables.

**Kubernetes:**

1. Scale the workload to 0.
2. To go back to 0.1, restore the Secrets and the kudurru objects from the backup ([IAM upgrade](iam-upgrade.md)).
3. If a volume has the file `local.db`, delete this file. The old version refuses it.
4. Run `helm rollback kudurru -n kudurru-system`.
