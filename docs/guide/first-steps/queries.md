# Read your first queries

See what a client asks and why kudurru gives an answer.

## 1. Find your client

1. Open **Overview** > **Query log**.
2. Enter the address of the client in **Client**.
3. Open a website on the client.

![The Query log page with domain, client and status filters above the rows of DNS queries.](../images/query-log.png)

*Figure 1. The query log with its filters.*

If all queries come from the address of your router, the router forwards DNS.
Set the DNS server on the clients through DHCP, as in [Connect a client](connect.md#3-connect-the-network).

## 2. Read the reason

Click a row to open its details.

![An expanded query row with the matched list, rule and details of a blocked answer.](../images/query-detail.png)

*Figure 2. The details of a blocked query.*

| Status | Meaning |
|---|---|
| Forwarded | An upstream gave the answer. |
| Cached | kudurru had the answer in its cache. |
| Authoritative | One of your zones gave the answer. |
| Blocked | A block list or a policy blocked the name. |

## Check the result

You can find a query of your client and tell why kudurru gave the answer.
Your node is ready for use. Continue with one of these tasks:

- [Add a block list](../dashboard/lists.md)
- [Allow a blocked site](../dashboard/domains.md)
- [Give a device a local name](../local-dns/create-name.md)
- [Give a group of clients its own rules](../dashboard/policies.md)
- [Back up the node](../maintenance.md)
