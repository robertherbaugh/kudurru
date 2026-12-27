# Upgrade accounts on Kubernetes to version 0.2

Version 0.2 keeps service accounts, role bindings and identity providers in `kudurru.io/v1alpha1` objects.
Version 0.1 kept them in Secrets. This procedure moves them one time, while kudurru is stopped.

You need it only for an upgrade from 0.1 on Kubernetes. With SQLite storage, kudurru does this at its first start.
Read the [upgrade procedure](upgrade.md) first. This page is one part of it.

CAUTION: Clients get no answers from this installation during the migration. Give them a different DNS server for this time.

<a id="prepare-an-offline-upgrade"></a>

## 1. Prepare

1. Restore a backup in a test cluster and do the full procedure there one time.
2. Stop all kudurru pods, the old and the new version.
3. Stop all other programs that change these objects, for example your GitOps tool.
4. Back up the Secrets and the `kudurru.io` objects of the release namespace. Protect this backup as a password.
5. Keep the old image, the configuration and the encryption key.
6. Install the CRDs of version 0.2.
7. If an identity provider reads its secret from a file, add the path to `credentials.allowedFiles`.

CAUTION: Keep everything stopped until the migration is complete. The command cannot find programs that still run.

`kudurru backup` does not contain the Secrets. Use a backup tool for Kubernetes.
If a restore gives the objects new UIDs, the old tokens do not work, and you must make new ones.

## 2. Migrate

The commands connect to Kubernetes directly. They need a `kudurru.yaml` with `store.driver: kube`.
Replace `dns` with the release namespace. Use `--kubeconfig` and `--kube-context` to select a cluster.

1. Read the state:

   ```sh
   kudurru --config /etc/kudurru/kudurru.yaml iam migrate \
     --release-namespace dns status
   ```

   If the state is `native`, you do not need the migration. If it is `required`, continue.

2. Check the migration. This command changes nothing:

   ```sh
   kudurru --config /etc/kudurru/kudurru.yaml iam migrate \
     --release-namespace dns plan
   ```

3. Do the migration:

   ```sh
   kudurru --config /etc/kudurru/kudurru.yaml iam migrate \
     --release-namespace dns begin --offline
   ```

4. Read the state again. Continue only if it is `complete` and `RemoteAllowed` is `true`.
5. Start version 0.2.

The old Secrets stay in the namespace.

## 3. Replace tokens that did not move

`plan` shows the number of tokens that cannot move in `UnboundTokens`. After the upgrade, these tokens get the error `401`.
The first token from `kudurru admin create-token` in version 0.1 is almost always one of them.

Make a new token for each of them:

```sh
kubectl exec -n dns deploy/kudurru -- kudurru admin create-token --expires-in 1h
```

## If the migration stops

Keep everything stopped and run `status`. The default time limit is 5 minutes. `--timeout` can set 30 minutes at most.

| State | What to do |
|---|---|
| `running` | Continue with `resume` (below). |
| `recovery-required` with `uncertain-create` | Kubernetes possibly created an object, but the command did not get the answer. Read the text below. |
| `blocked` | Correct the cause that the output names. Or go back to version 0.1. |

To continue, give the exact `JournalResourceVersion` from `status`:

```sh
kudurru --config /etc/kudurru/kudurru.yaml iam migrate \
  --release-namespace dns resume --offline --resource-version 'VERSION_FROM_STATUS'
```

For `uncertain-create`, look at the object that the output names.
If you are sure that it comes from this migration, delete it through the Kubernetes API with `preconditions.uid` set to its UID.
Do not delete it by name only. Then run `status` and `resume`.

Do not edit the migration journal. If you are not sure, restore the full backup.

## Go back to version 0.1

1. Stop all kudurru pods.
2. Restore the full backup from before the migration, with its configuration and encryption key.
3. Start the old image.
4. Check DNS, the sign-in, the tokens and the query log.

Changes after the backup are lost. Do not start version 0.1 with objects from a migration that is not complete.

## Check the result

1. Sign in to the dashboard and open **System** > **Access** > **Identity**.
2. Compare the service accounts, role bindings and providers with the old version.
3. Send one API request with a token that existed before.
