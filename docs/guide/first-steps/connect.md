# Connect a client

Test one device first. Then change the DNS server for the network.

**Before you start:** The test client has `nslookup` or `dig`.

## 1. Ask the node directly

Replace `<host>` with the address of your node:

```sh
nslookup example.com <host>
```

The output shows an address for `example.com`.
If it shows a timeout, open UDP and TCP port 53 in the firewall of the host.

## 2. Change the DNS server of the client

1. Open the network settings of the client.
2. Set the DNS server to the address of your node.
3. Remove all other DNS servers.
4. Ask again, without an address:

   ```sh
   nslookup example.com
   ```

The line **Server** shows the address of your node.

NOTE: A second, public DNS server is not a backup. Clients can use it at any time, and then your rules do not apply.

## 3. Connect the network

| Method | What to do |
|---|---|
| Keep the DHCP server of your router | Set its DNS server to the address of your node. |
| Let kudurru assign the addresses | Follow [DHCP setup](../dhcp/README.md). |

Clients use the new DNS server after they renew their lease.
To renew it immediately, disconnect the client from the network and connect it again.

If your network has IPv6, make sure that the router does not announce a different DNS server.

## Check the result

Open **Overview** > **Query log** in the dashboard. The queries of the client are in the table.

Next, [read your first queries](queries.md).
