# Find a client and its rules

A client is a device that sends DNS queries to kudurru. The **Clients** page shows the
clients of the last 24 hours. Use it to find why a device gets its rules.

**Before you start:** You need the `viewer` role or a higher role. To change groups or
domains, you need `operator` or `admin`.

## See the rules of a client

1. Open **Filtering** > **Clients**.
2. Select **All nodes** or one node in **Node scope**.
3. Find the device by its name, address or group.
4. Click its name.
5. Read **Groups** to see the group and the matcher that matched.
6. Read **Policy right now**. The policy with the label **decides** controls the settings.

![A client detail page with activity, matched groups, current policies and recent queries.](../images/client-detail.png)

*Figure 1. The page of a client.*

A policy with the label **active, lists merged** adds only its lists and services.
Its settings apply only where the first policy sets no value.

**Groups** does not evaluate MAC and hostname matchers. For these, the page shows the group of the last query.

A device that did not send a query is not in this list. Click **Inventory** to see all
devices that an integration or a DHCP lease reports. See [Client inventory](../../deploy/client-identity.md#client-inventory).

## Add a client to a group

1. Open the page of the client.
2. Select the group in **Groups**.
3. Click **Add**.

For many clients, select their check boxes on the **Clients** page and click **Add to group**.
Both actions add the address of the client. Use a [DHCP reservation](../dhcp/reservations.md) to keep
the address. To make a group, see [Put clients into groups](groups.md).

A laptop with the kudurru agent appears under the name of its device on each network.
Change its group on its [device page](devices.md), not with **Add to group**.

## Allow or deny a domain

Enter a name in **Allow or deny a domain** and click **Allow** or **Deny**.

NOTE: This adds an entry for all clients, not only for this client.
For one group, use [Allow or deny a domain](domains.md).

## Block a client at the edge

If kudurru runs behind [dnsdist edges](../../deploy/helm.md), you can drop all queries from an address for some time.
You need the `operator` or `admin` role. On a SQLite cluster, use the dashboard of the primary.

1. Click **Block at edge** in the row of the client.
2. Keep the address, or enter a prefix.
3. Select the time in **Block for**, from 1 minute to 7 days.
4. Enter a **Reason** if you want.
5. Click **Block**.

The edges apply the block in some seconds and remove it when the time ends.
**Edge blocks** below the clients shows all active blocks. Click **Revoke** to end a block.

| Limit | Value |
|---|---|
| Largest IPv4 prefix | `/16` |
| Largest IPv6 prefix | `/32` |
| Active blocks | 256 |

- The block does not stop queries that go directly to a kudurru node.
- You cannot block a client that kudurru knows only by its client ID.
- **Revoke** also resets the automatic blocks of the edge. It installs the other blocks again.
- **Outcome unknown** means that the dashboard did not get an answer. Check **Edge blocks** before you try again.

```sh
kudurru edge block 192.0.2.7 10m --reason 'query flood'
kudurru edge blocks
kudurru edge unblock <id>
```

## Check the result

Send a query from the device and load its page again.
To test one name with the rules of the client, use [Tools](tools.md) or this command:

```sh
kudurru query ads.example.net --client 192.168.1.23
```
