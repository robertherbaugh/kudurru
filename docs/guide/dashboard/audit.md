# Find who made a change

The audit log records each change through the dashboard, the command line and the API.

**Before you start:** You need the role Auditor or Admin, and a [license key](license.md).

## Find a change

1. Open **System** > **Audit Log**.
2. Enter a person or program in **Actor**, or select a **Kind** of object.
3. Click a row to see the change. It shows the object before and after the change.
4. Click **Load older events** to go further back.

![Audit Log with actor and kind filters, integrity verification and expandable events.](../images/access-audit.png)

*Figure 1. The audit log.*

| Column | Meaning |
|---|---|
| **Actor** | The person or program |
| **Action** | What happened, for example `policy.update` |
| **Object** | The kind and name of the object |
| **Result** | `success`, `denied` or an error. `denied` shows the permission that the actor did not have. |
| **From** | The address of the request, or **Local admin socket** for `kudurru admin` |

`apitoken.create` and `apitoken.delete` show that somebody created or revoked a token.
A sign-in to the dashboard does not create a token.

On Kubernetes, all replicas show the same events. A new event can need 30 seconds to appear on the other replicas.
kudurru keeps events for 400 days. The setting [`audit.retention`](../../../docs-site/content/reference/configuration.md#audit.retention) changes this.

## Verify and download

- Click **Verify integrity** to find out if somebody changed the stored events. The check ignores the filters.
- Click **Export** to download the events as JSON lines.

If the check fails, somebody changed or removed an event, or a signature is not valid.
**Verification unavailable** is different: the check did not complete. Try again.

A person with full control of the database can write a new, valid history.
For independent proof, keep the exported files or the logs of the node in a different system.

## Use the command line

```sh
kudurru audit --since 24h --actor admin
kudurru audit verify
```

`kudurru audit verify` ends with an error if the check fails or does not complete. Use `-o json` in scripts.
