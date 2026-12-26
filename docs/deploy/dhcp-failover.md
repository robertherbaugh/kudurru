# DHCP failover on three nodes

Three Linux nodes with SQLite can share the DHCP leases. If one node stops, the other two continue.
On Kubernetes you do not need this, because [a different replica takes over](dhcp-kubernetes.md).

| Nodes that work | DHCP |
|---|---|
| 3 or 2 | One node, the leader, answers the clients. |
| 1 | No answers. Clients keep their addresses until the leases expire. DNS continues. |

Failover does not copy other kudurru data, such as zones and lists. For that, use a [SQLite cluster](sqlite-cluster.md).

**Before you start**

- You need exactly three nodes, each with its own data directory and the [host permissions](dhcp.md#network-and-privileges).
- Each node needs its own fixed address on each client network.
- A relay must send to all three nodes.
- The nodes need a free TCP port between them, for example 7447.
- The clocks must agree. If a clock jumps forward, leases can expire too early.

CAUTION: Do not copy the data directory of one node to a different node.

## Set up failover

1. Create the same scopes on all three dashboards. Only the interface and the server address are different. Keep DHCP off.
2. Open **DHCP** > **Scopes** and click **Configure failover** on each node.
3. Turn on **Automatic failover**.
4. Enter the same **Failover cluster ID**, the same three voters and their addresses on all nodes.
5. Enter the ID of the node in **This node ID**, and its listener in **Peer listen address**.
6. Enter the three server addresses of each scope, the same on all nodes. kudurru does not assign them to clients.
7. Select the **Peer credentials** (see below).
8. Turn on **Bootstrap this new cluster** only on the voter with the first ID in alphabetical order.
9. Click **Save failover for restart**, then turn on **Enable DHCP after restart**.
10. Restart all three nodes.

CAUTION: Only the first voter can have leases before the start. The other two must be empty.
Never turn on the bootstrap to repair a cluster. This can make a second cluster that gives out the same addresses.

| Peer credentials | What you need |
|---|---|
| **Existing cluster encryption key** | The same `KUDURRU_ENCRYPTION_KEY` on all nodes |
| **Certificate files on this node** | The paths of a CA, a certificate and a key on each node. The common name is the voter ID, and the alternative name is the peer host. The certificate must permit client and server use. |

### Check the result

1. Open **DHCP** > **Scopes**. One node shows **Leader has quorum**, and the others show **Replica follows the leader**.
2. Renew the lease of a test client.
3. Stop one node, then renew the lease again.

If the server of a client stops, the client can wait until its lease is almost over before it asks a different node.

## Use a configuration file

The same settings in the file of the first node:

```yaml
dhcp:
  failover:
    enabled: true
    clusterID: home-dhcp
    nodeID: stone-1
    listenAddress: 0.0.0.0:7447
    peers:
      - {id: stone-1, address: '192.0.2.2:7447'}
      - {id: stone-2, address: '192.0.2.3:7447'}
      - {id: stone-3, address: '192.0.2.4:7447'}
    bootstrap: true
```

On the other nodes, change `nodeID`, `listenAddress` if necessary, and set `bootstrap: false`. Add this list to each scope, the same on all nodes:

```yaml
failoverServers:
  - {nodeID: stone-1, address: 192.0.2.2}
  - {nodeID: stone-2, address: 192.0.2.3}
  - {nodeID: stone-3, address: 192.0.2.4}
```

Use `management: api` in the scopes to change options and reservations in the dashboard. You cannot change this value after the first start.

## Change settings later

| Change | How |
|---|---|
| Options, reservations and lease imports | On the dashboard of any node. They need two nodes that work. |
| Interface, listener and certificates | On the node, then restart it |
| Scopes, subnets, voters, addresses and the cluster ID | You cannot change these. Make a new cluster (see below). |

If a change ends with a timeout, it can be complete. Load the page again before you repeat it.
To stop one node, turn off **Enable DHCP after restart** and restart it. Keep its failover settings.

## Repair a node

Keep the full data directory, with `dhcp-raft`. To repair a node, correct the cause, for example a full disk, and restart it with the same ID and address.
It copies the missing data from the leader. This can take some seconds or longer.

Compare **Applied / committed index** with the leader. The node is ready when the values agree.

If a node lost `dhcp-raft`, it refuses to start as a new cluster. Do not remove this protection.

## Make a new cluster

To change scopes, subnets or voters:

1. Export the leases, and save the options and reservations.
2. Stop all three nodes. Keep a copy of each data directory. It also contains zones, lists and settings.
3. Set up failover again with new data directories and a new cluster ID. Keep DHCP clients away from the nodes.
4. Restore your other objects from a [backup](../guide/maintenance.md). Wait until the leader has quorum, then import the leases.
5. Check the leases and reservations on all three nodes, then let the clients connect.

If the new subnets do not agree with the old leases, wait until the leases expire or use a different pool.

CAUTION: Never run the old and the new cluster for the same clients.
