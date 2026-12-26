# DHCP scopes and options

A scope is one subnet with its address pool and the options that clients get.
This page explains the choices for scopes. For the steps, follow [Set up DHCP](../guide/dhcp/README.md).

<a id="start-in-the-dashboard-sqlite"></a>

## When changes apply

| Change | Linux with SQLite | Kubernetes |
|---|---|---|
| A new or removed scope, the interface, the subnet, relays | After a restart | Immediately |
| **Enable DHCP after restart** | After a restart | Set in the Helm values |
| **Network options** and **Reservations** of a running scope | Immediately | Immediately |

On SQLite, **Setup for next restart** saves a complete scope and does not change the running one.
If you then change the running options, save the setup for the restart again before you restart. The old copy is not valid any more.

You can have 256 scopes. Every scope must be complete, also while DHCP is off.

<a id="optional-file-configuration"></a>

## Configure a scope in a file

On Linux with SQLite, you can use the configuration file instead of the dashboard:

```yaml
dhcp:
  enabled: true
  management: api
  interface: eth0
  serverIP: 192.0.2.2
  subnet: 192.0.2.0/24
  rangeStart: 192.0.2.100
  rangeEnd: 192.0.2.199
  router: 192.0.2.1
  dnsServers: [192.0.2.2]
  domainName: lan.home.arpa
  leaseDuration: 12h
  registerDNS: true
  reservations:
    - mac: "02:00:00:00:00:10"
      ip: 192.0.2.10
      hostname: printer
```

| `management` | Behavior |
|---|---|
| `file` (default) | The file has the options and reservations. The dashboard shows them but cannot change them. |
| `api` | The file gives the first values. After the first start, you change options and reservations in the dashboard. |

This form makes a scope with the name `default`. The [settings reference](../../docs-site/content/reference/configuration.md#dhcp.enabled) has all fields.

Rules for the addresses:

- The interface must have `serverIP` already.
- The pool, the router and the reservations must be in the subnet. A reservation can be outside the pool.
- kudurru never assigns the addresses of the server, the router and the relays.
- Keep other fixed addresses outside the pool.
- The lease time is 1 minute to 30 days.

## Multiple subnets and relays

Use `dhcp.scopes` for more than one subnet. Do not mix it with the fields of the form above.
This example adds a guest network behind a relay:

```yaml
dhcp:
  enabled: true
  scopes:
    - name: lan
      management: api
      interface: eth0
      serverIP: 192.0.2.2
      subnet: 192.0.2.0/24
      rangeStart: 192.0.2.100
      rangeEnd: 192.0.2.199
      router: 192.0.2.1
      dnsServers: [192.0.2.2]
    - name: guest
      management: api
      interface: eth0
      serverIP: 192.0.2.2
      subnet: 198.51.100.0/24
      relayOnly: true
      trustedRelays:
        - sourceIP: 192.0.2.1
          gatewayIP: 198.51.100.1
      rangeStart: 198.51.100.100
      rangeEnd: 198.51.100.199
      router: 198.51.100.1
      dnsServers: [192.0.2.2]
```

- Subnets cannot overlap.
- One interface can have one direct scope and one server address. Other direct subnets need their own interface, for example a VLAN interface.
- Do not rename a scope while it has leases. See [Remove or rename a scope](dhcp-leases.md#remove-or-rename-a-scope).

A relay must send to the server address. kudurru ignores a relay if its two addresses do not agree with **Trusted relays**:

| Field | Value in the packet |
|---|---|
| `sourceIP` | The IPv4 source address |
| `gatewayIP` | The gateway address (`giaddr`). kudurru sends its answer to it and needs a route to it. |
| `sourcePort` | The UDP source port, if it is not 67. The relay must support RFC 8357. |
| `linkSelection` | The link address in option 82 (RFC 3527), if the relay sends it |
| `serverIdentifier` | The server address in option 82 (RFC 5107), if the relay sends it |

Set the last three fields only if the relay uses them. The values must be the same as in the packet.

## Conflict detection

Before kudurru offers a new address, it checks if a device already uses it. If a device answers, kudurru does not use the address for 10 minutes.

| `conflictDetection` | Behavior |
|---|---|
| `auto` (default) | ARP for a direct scope, ICMP (ping) for a scope with relays |
| `arp` | Only for a direct scope |
| `icmp` | For all scopes |
| `disabled` | No check |

`probeTimeout` is the time to wait, from 50 to 500 milliseconds. The default is 200 milliseconds.

The check cannot find a device that sleeps or that has a firewall against ping. Keep fixed addresses outside the pool.

<a id="ntp-search-domains-routes-and-boot-settings"></a>

## NTP, search domains, routes and boot settings

Add these fields to a scope if your clients need them:

```yaml
dhcp:
  ntpServers: [192.0.2.1]
  domainSearch: [lan.home.arpa, lab.home.arpa]
  classlessRoutes:
    - destination: 0.0.0.0/0
      router: 192.0.2.1
    - destination: 10.20.0.0/16
      router: 192.0.2.1
  bootServer: 192.0.2.3
  bootServerName: boot.lan.home.arpa
  bootFile: netboot.efi
  bootProfiles:
    - architecture: 7
      bootServer: 192.0.2.3
      bootFile: http://boot.lan.home.arpa/boot.efi
```

- Clients that get `classlessRoutes` ignore `router`. Add the route `0.0.0.0/0` for the default gateway.
- `bootProfiles` replaces all three boot fields for a client architecture. An empty field in a profile stays empty.
- Use your own TFTP or HTTP server for the boot files.
- Clients get only the options that they ask for. kudurru omits an option that does not fit in the answer.

<a id="automatic-lease-dns"></a>

## Lease names in DNS

With **Register lease names in DNS**, a device `laptop` in the domain `lan.home.arpa` gets an A record and a PTR record for its lease.
The name is `laptop.lan.home.arpa`.

CAUTION: Do not create a zone that contains the lease domain. A zone such as `home.arpa` hides all names below `lan.home.arpa`.
A zone for the reverse addresses hides the PTR records. Only the root forward zone does not.

- Use the domain only for leases. A missing name in it gets NXDOMAIN.
- A device without an active lease has no record. A reservation alone makes no record.
- The host name of a reservation has priority over the name that the device sends.
- If two devices send the same name, the first active lease keeps it.
- The records are not in the zone pages, exports or zone transfers.

The DHCP server also gives the MAC address and host name of a lease to the client groups. On SQLite, this applies only on the node with the scope.
Devices can send a false name or MAC address, so do not use them for security. See [Client identity](client-identity.md).
