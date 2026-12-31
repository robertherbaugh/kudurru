# Check nodes and the cluster

See if each node is ready and which node accepts changes.

**Before you start:** You need the role Admin.

## Check the nodes

1. Open **System** > **Nodes**.
2. Make sure that each node shows ready in the column **Ready**.
3. Compare the column **Version**. All nodes must have the same version after an upgrade.
4. Click **Health** in the row of a node to see each check of that node.

![The Nodes page with readiness, versions, leader information and cluster status.](../images/nodes.png)

*Figure 1. The Nodes page.*

The node that serves your dashboard asks the other nodes for their checks. If a node does not answer, **Health** shows the reason.

| Column | Meaning |
|---|---|
| **Zones** | The state of the objects on the node |
| **Role** | **primary** or **follower** in an SQLite cluster, **leader** or **follower** on Kubernetes |
| **Snapshot age** | The age of the stored copy of the objects |

The leader or primary does the jobs that must run one time only, such as the download of block lists.

## Read the cluster and the edge

**Cluster** shows the store (`sqlite` or `kube`), the number of nodes and **Object writes**:

| Object writes | Meaning |
|---|---|
| accepted | You can change objects on this node. |
| forwarded | A follower sends the change to the primary. |
| refused | The cluster is static. Change the files on each node. |

**Edge** shows the state of dnsdist, the virtual IP address and the backends, if you use them.

## Manage an SQLite cluster

**Cluster membership** shows if this node is `standalone`, `primary` or `follower`. The button depends on this mode.

| Button | Use it to |
|---|---|
| **Activate cluster** | [Change a standalone node into the first primary](../../deploy/sqlite-cluster.md#1-activate-the-first-primary) |
| **Invite a member** | [Add a follower](../../deploy/sqlite-cluster.md). The invitation shows only one time. |
| **Review promotion** | Change a follower into the primary when the primary is lost |

CAUTION: Promote one follower only. Two primaries have different data, and you must repair this by hand.

Read the page of the procedure before you click one of these buttons.
If the wizard does not know the outcome, close it and read the state again. Do not send the command again.
If a join fails, [recover the incomplete join](../../deploy/sqlite-join.md#recover-an-incomplete-join).

**Root trust anchors** shows the DNSSEC trust anchors of this node.
Each state that needs an action has a link to the procedure. Each node shows only its own state.

## Check the query-log sinks

**Query-log sinks** shows each destination that this node sends its query log to.
It shows waiting, accepted and dropped queries, failed attempts and **Last success**.
To see the reason of a failure, read the log of the node. [Query-log sinks](../../deploy/query-log-sinks.md) has the setup.

## Check the result

All nodes are ready and have the same version.
While a node is not available, the statistics are not complete.
If a node stays not ready, use [Troubleshooting](../troubleshooting.md#the-system) or the [runbooks](../../deploy/runbooks.md).
