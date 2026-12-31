# Create a local DNS name

Give a device on your network a name that clients can use.
To make names from DHCP leases automatically, use [lease names](../../deploy/dhcp-configuration.md#automatic-lease-dns) instead.

**Before you start**

- You need the `admin` role or permission to create and edit the zone.
- You need a fixed address for the device, such as a DHCP reservation.
- You need a client that uses kudurru for DNS.

This example gives a device the name `nas.home.arpa`.
Use a different domain from the domain of your DHCP leases.

## 1. Create the zone

1. Open **DNS** > **Zones**.
2. Click **New zone**.
3. Select **Primary** on **Type**.
4. Click **Next**.
5. Enter `home.arpa` in **Zone name** on **Apex**.
6. Click **Next**.
7. Keep the defaults on **Records and access** for this example.
8. Click **Next**.
9. Click **Create zone** on **Review**. The page of the zone opens.

![The New zone wizard with Primary selected on the Type step.](../images/zone-wizard-type.png)

*Figure 1. A primary zone holds the records you manage.*

If a zone for this domain exists, open that zone instead.

CAUTION: Do not create a zone that contains your DHCP domain. The zone hides the names of the leases.
For example, the zone `home.arpa` hides `laptop.lan.home.arpa`.

## 2. Add the device record

1. Click **Add record**.
2. Enter `nas` in **Name**.
3. Select **A (IPv4 address)** in **Type**.
4. Keep **TTL** at **Zone default**.
5. Enter the IPv4 address of the device under **Target 1**.
6. Click **Add record**.

![The Add a record dialog with Name, Type, TTL and the IPv4 target fields.](../images/record-editor.png)

*Figure 2. Enter a name relative to the zone and the device address.*

The screenshot shows demo values. Use `nas` and your own device address for this example.

## Check the result

Run `nslookup nas.home.arpa` on the client. The answer contains the address that you entered.
The details in the [query log](../dashboard/query-log.md) show your zone as the source.

## Next steps

| Task | Page |
|---|---|
| Change records, import a zone, limit who can query it | [Zones and records](../dashboard/zones.md) |
| Give local addresses to some names of a public domain | [Override local names](../dashboard/zones.md#override-local-names-and-resolve-the-rest-publicly) |
| Send the names of your router or company to their own server | [Send a domain to a group](../dashboard/upstreams.md#send-a-domain-to-a-group) |
| Let a program change records | [Dynamic updates](../../deploy/dynamic-updates.md) |
