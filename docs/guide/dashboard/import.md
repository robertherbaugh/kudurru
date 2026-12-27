# Import from another DNS server

Copy the configuration of Pi-hole v6 or Technitium into kudurru.
For AdGuard Home, Blocky, CoreDNS and other sources, [convert the files offline](../../../docs-site/content/migrate/offline-config.md).

**Before you start**

- You need the role Admin. In a cluster, use the dashboard of the primary.
- [Back up kudurru](../maintenance.md#back-up).
- The kudurru node can reach the old server. It does not connect to an address that is local to itself, such as `localhost` or `127.0.0.1`.
- You have an API token of Technitium or an application password of Pi-hole.

## 1. Connect to the old server

1. Open **System** > **Tools**.
2. Click **Import from DNS server**.
3. Select the **Source server** and enter its **Server URL**.
4. Enter the **API token** or the **Application password**.
5. Leave **Destination namespace** at the namespace of your policy `default`.
6. Click **Next**.

![The import wizard on Connect with source server, URL, credential and destination namespace.](../images/import-connect.png)

*Figure 1. The step Connect.*

| Option | Use it when |
|---|---|
| **Local DNS suffixes** (Pi-hole) | kudurru must answer for these suffixes itself. A name that is not in the import then gets no answer from an upstream. |
| **Update nameservers during import** | kudurru must replace the old name servers in the imported zones now. You can also do this later. |
| **Trust a self-signed source certificate** | The old server has its own certificate and you know that it is correct. |

If the old server is on the same computer as kudurru, enter the LAN address of the computer.
Or run `kudurru import pihole` or `kudurru import technitium` on that computer: see the guides for [Pi-hole](../../../docs-site/content/migrate/pihole.md) and [Technitium](../../../docs-site/content/migrate/technitium.md).

## 2. Review and import

1. Clear the check boxes of the objects and settings that you do not want.
2. Read all warnings. They show what kudurru cannot import.
3. Select **I reviewed the configuration and migration warnings**.
4. Click **Import configuration**.
5. Read the result.

An import can be incomplete: if one object fails, the other objects stay.
Correct the errors before you move the clients.

**Migration history** on the page **Tools** keeps each run. Click **Review run** to see its result again or to replace the old name servers.

## Check the result

1. Open the pages of the imported lists, groups, policies, zones and upstreams.
2. [Test](tools.md) a blocked, a permitted and a local name.
3. Move one client and use it for some time.

Do not stop the old server before the test is complete.
Then follow [Cutover and rollback](../../../docs-site/content/migrate/cutover.md) to move the other clients.
