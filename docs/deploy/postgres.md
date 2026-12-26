# Central database

Keep the audit log, the query log and the statistics of all nodes in one PostgreSQL database.
Then each dashboard shows the data of all nodes, and the data stays when you replace a node.

The database is optional. It does not hold zones, block lists, policies or users.
DNS never waits for it. Each node writes to its own files first and then sends the data to the database.

## Before you start

- PostgreSQL 16 or later. Use 17 for a new database. It needs no extensions.
- A database, and a role that owns it. kudurru creates its own tables.
- TLS for a database on a different host: use `sslmode=verify-full` in the connection string.

```sql
CREATE ROLE kudurru LOGIN PASSWORD 'change-me';
CREATE DATABASE kudurru OWNER kudurru;
```

## Connect the nodes

Do these steps on each node:

1. Put the connection string into a file that only kudurru can read:

   ```text
   postgres://kudurru:change-me@db.example:5432/kudurru?sslmode=verify-full
   ```

2. Set `KUDURRU_DATABASE__DSN_FILE` to the path of the file.
3. Restart the node.
4. Run `kudurru doctor` on the node. It checks the connection, the PostgreSQL version and the tables.

In the Compose HA files, the lines for `database_dsn` are there as comments.

### Helm

Give the name of a Secret in the namespace of the release. The field `uri` of the Secret holds the connection string:

```yaml
database:
  existingSecret: kudurru-db-app
  clusterDNS: true
```

CloudNativePG creates such a Secret with the name `<cluster>-app`. Use `database.dsnKey` for a different field.

By default, the kudurru pods use the DNS of the host and cannot resolve the name of a Service in the cluster.
`database.clusterDNS=true` changes this.

CAUTION: Do not set `database.clusterDNS` when kudurru resolves the names of the cluster itself. The pods then need themselves to start.
Use the ClusterIP or an external name in the connection string.

## Check the result

1. Open **Overview** > **Query log**, and select **All nodes**. The page shows **(central database)**.
2. Check that the metric `kudurru_central_up` is 1 on each node.

## What each view shows

| Selection | Source |
|---|---|
| **All nodes** | The database. Without a database, kudurru asks each node that runs now. |
| The node that shows the page | Its own query log, in real time |
| One other node | The rows of that node in the database |

The live view always comes from the nodes that run now.
The list has only these nodes. For a node that you removed, use the API with `scope=node&node=<name>`.

CAUTION: When you purge the query log, kudurru deletes the rows of this node and the rows of all nodes in the database.

To read the audit log, you need a [license key](../guide/dashboard/license.md) that includes the audit trail. kudurru records and sends the events also without a key.

## Retention and size

| Setting | Default | Effect |
|---|---|---|
| `database.querylog.ship` | `true` | Sends the query log and the statistics |
| `database.querylog.facts` | `true` | Sends each query. `false` sends only the statistics, and the query log of **All nodes** stays empty. |
| `database.querylog.retention.raw` | `168h` | How long the database keeps each query. kudurru deletes full days. |
| `audit.retention` | `9600h` | How long the audit events stay (400 days) |
| `database.maxConns` | `4` | Connections for each node |

At 1,000 queries per second, plan for 25 GB or more for each day of retention, and measure your own load.
The statistics are small: 35 days for each minute, 400 days for each hour, and each day without a limit.

If the database grows too much, set `database.querylog.facts` to `false` or make the retention shorter.

## When the database is not available

DNS continues, and the nodes stay ready. Each node keeps its data and sends it later.

- **All nodes** and the audit log show an error until the database is back.
- **Diagnosis** shows `CentralUnreachable` after one minute.
- A node keeps queries that it did not send, also after `querylog.retention.raw`. Only `querylog.retention.maxDBBytes` deletes them.
- A node keeps 50,000 audit events. After that, it deletes the oldest.

See [the runbook](runbooks.md#central-database-unavailable) and the [alerts](monitoring.md#alerts-that-need-an-action).

## Upgrades

The first node with a new version changes the tables. This can need locks, time and disk space in a large database.

CAUTION: Back up the database before an upgrade from 0.1. A node with 0.1 cannot use the database after a node with 0.2 changed it.

- An old node shows `CentralIncompatible`, answers DNS and keeps its data. It sends the data after its upgrade. Upgrade all nodes in one maintenance window.
- One attempt to change the tables has a limit of 30 seconds. If it does not finish, the tables stay as they were, and the node tries again later.
- If your database is large, test the upgrade on a copy first. When the attempts do not finish, the central views stay off, and the nodes keep their data.

### Statistics with an incomplete source

The status of the query log can show these keys for data from before an upgrade:

| Key | Meaning |
|---|---|
| `legacy_provenance_required` | kudurru cannot assign old statistics to one file. It keeps the values as they are. |
| `source_input_incomplete` | Some minutes are missing for a day. kudurru keeps the earlier value of that day. |

New data is not affected. While a key is there, the database can keep data for longer than the retention.
Do not delete rows by hand to remove the message.
