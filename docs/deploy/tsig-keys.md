# TSIG keys

A TSIG key is a shared secret that signs zone transfers, NOTIFY messages and [dynamic updates](dynamic-updates.md).
kudurru can store the keys, or read them from its configuration file.

| Key | Where it is | Change it |
|---|---|---|
| Stored key | Encrypted in the store. All nodes use it. | With the command line, without a restart |
| File key | `tsigKeys` in the configuration file of each node | In the file, with a restart |

A stored key cannot have the name of a file key. The list of keys shows file keys, but you cannot change them there.

**Before you start**

- You need the `admin` role.
- On a SQLite cluster, send the commands to the primary, for example with `--server`. A follower answers `primary_required` and changes nothing.

## Create a stored key

```sh
umask 077
openssl rand -base64 32 > transfer-key.secret
kudurru tsigkeys create transfer-key --algorithm hmac-sha256 --secret-file transfer-key.secret
```

The algorithm is `hmac-sha256` or `hmac-sha512`. The secret has 512 bytes at most.

CAUTION: Keep your own copy of the secret for the other DNS server. No command and no API route shows it again.

**Check the result**

```sh
kudurru tsigkeys list
```

The list shows the key with a final dot, `transfer-key.`, and its `UID` and `RESOURCEVERSION`.

## Use a file key

Put only the base64 secret in the file. Do this on every node, then restart the node.

```yaml
tsigKeys:
  - name: transfer-key
    algorithm: hmac-sha256
    secretFile: /etc/kudurru/transfer-key.secret
```

## Give the key to a zone

Enter the name of the key in one or more of these fields of the zone, under `spec.policy`:

| Field | Use |
|---|---|
| `transferTSIGKeyRefs` | Other servers copy the zone |
| `notifyTSIGKeyRef` | kudurru sends NOTIFY |
| `updatePolicies` | A program changes records |

A secondary zone has the name in `spec.secondary.tsigKeyRef`. See [Zones and records](../guide/dashboard/zones.md).

## Replace or revoke a key

Each command needs the `UID` and `RESOURCEVERSION` from `kudurru tsigkeys list`. If the key changed in the meantime, kudurru refuses the command.

```sh
kudurru tsigkeys replace transfer-key. --uid <uid> --resource-version <rv> --secret-file new.secret
kudurru tsigkeys revoke transfer-key. --uid <uid> --resource-version <rv>
```

CAUTION: After you replace or revoke a key, messages with the old secret fail. Change the other DNS server at the same time.

The result has these columns:

| Result | Meaning |
|---|---|
| `COMMITTED` and `PUBLISHED` are `true` | The node that ran the command uses the change. |
| `PUBLISHED` is `false` | The change is stored, but the node did not confirm its use in time. |
| An error, or no answer | The change can be complete or not. |

The last two results do not mean that the change was undone. Run `kudurru tsigkeys list` before you try again.

## Change the encryption key

The [encryption key](runbooks.md#rotating-the-encryption-key) of the installation encrypts the stored keys. When you change it, encrypt each stored key again:

1. Start kudurru with the new encryption key and the previous one.
2. List the keys.
3. Run this command for each stored key:

   ```sh
   kudurru tsigkeys reseal transfer-key. --uid <uid> --resource-version <rv>
   ```

4. Check that signed transfers, NOTIFY and updates work.
5. Restart with only the new encryption key.

## Backups

`kudurru backup` does not contain stored keys. A full copy of the store contains them in encrypted form.
To use that copy, you also need the encryption key. Keep it in a different place.

## Kubernetes

Each node reads the stored keys again every 10 seconds.

CAUTION: If kudurru cannot read or decrypt one key, it stops all TSIG signatures, also those of file keys.
Transfers and updates with a signature then fail. DNS answers without a signature continue.

- If this occurs at the start, correct the cause and restart the node.
- If this occurs later, the node recovers when all keys are correct. A read that fails does not stop the current keys.
- If a failed `create` leaves a key that kudurru cannot open, remove it with `revoke`.
