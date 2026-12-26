---
title: Cutover and rollback
linkTitle: Cutover and rollback
description: Prepare, test, change the DNS address of the network and go back.
weight: 40
---

These steps are the same for each product. Your network uses the old server until kudurru passes all tests.

The examples use `192.0.2.53` for the old server, `192.0.2.54` for kudurru and `192.0.2.10` for a test client.

## Prepare

1. Make a backup of the old server and of the router configuration.
2. Write down the DNS addresses in DHCP, in the IPv6 settings and in VPN profiles.
3. List each other function of the old server, for example DHCP, DNSSEC signing or secondary zones. Choose a replacement for each one.
4. Install kudurru on a separate host with a fixed address: [Docker or package](/deploy/docker/) or [Helm](/deploy/helm/).
5. Allow UDP and TCP port 53 from the clients.
6. [Sign in](/guide/first-steps/sign-in/) and change the password.
7. Add a [license key](/guide/dashboard/license/) if you need more than one policy.

### Connect the CLI

Install the `kudurru` binary of the same version on your computer:

```sh
kudurru login --server https://192.0.2.54:8080 --username admin \
  --name migration --default-namespace default --ca-file kudurru-ca.pem
kudurru get policies -A
```

For the certificate that kudurru makes itself, use `--insecure-skip-tls-verify` instead of `--ca-file` during the test.

<a id="use-the-right-namespace-and-owner"></a>

The second command shows the namespace of the policy `default`. Use it with `-n` in all import commands.
On Docker it is `default`. With Helm, it is usually the namespace of the release.
An import cannot change an object that a file or Kubernetes owns. Change it at its source.

<a id="apply-results"></a>

If `kudurru apply` or a read answers `generation_pending` or `unavailable`, wait some seconds and run the command again.
[API contracts](/deploy/api-contracts/#apply-several-objects) explains the other answers.

<a id="recreate-the-configuration"></a>

## Import and complete the configuration

Follow the page of your product: [Pi-hole](/migrate/pihole/), [AdGuard Home](/migrate/adguard-home/), [Technitium](/migrate/technitium/), [Blocky](/migrate/blocky/) or [CoreDNS](/migrate/coredns/).
Then check these points:

- A list has an effect only when a policy names it.
- The policy `default` of a new node uses the list `starter`. Remove it if you do not want it.
- kudurru must see the address of each client. A router that forwards DNS hides the clients behind its own address.
- kudurru must not send queries to the old server, unless you want this. The old server must not send them back.

## Validate

1. Ask kudurru for its decision:

   ```sh
   kudurru query example.com AAAA --client 192.0.2.10
   kudurru query ads.example.net A --client 192.0.2.10
   kudurru query nas.home.arpa A --client 192.0.2.10
   ```

   The line `;; kudurru status:` shows the decision. This command does not test port 53.

2. Send real queries from the test client. Compare them with the old server:

   ```sh
   dig @192.0.2.53 example.com A
   dig @192.0.2.54 example.com A
   dig @192.0.2.54 example.com A +tcp
   dig @192.0.2.54 ads.example.net A
   dig @192.0.2.54 -x 192.0.2.10
   ```

3. Set the DNS address of one device in each client group to kudurru. Use it for some hours.
4. Open **Query log** in the dashboard.

| Check | Correct result |
|---|---|
| Public names, A and AAAA, UDP and TCP | An answer, not a timeout, `REFUSED` or `SERVFAIL`. The addresses can be different. |
| Blocked name | Blocked for A and AAAA, by the list that you expect |
| Allowed name | An answer, although a block list contains the name |
| Local names and reverse lookups | The same data as on the old server |
| Each client group | The query log shows the real address, the group and the policy |
| Encrypted DNS, safe search, schedules, if you use them | The effect on a real device |

A browser with its own secure DNS does not use your server. Turn that off for the test.

<a id="switch-over"></a>

## Change the network

1. Save the kudurru objects:

   ```sh
   kudurru backup --out before-cutover.yaml
   ```

   This file does not contain settings, secrets or certificates: see [Back up and restore](/guide/maintenance/).

2. If the old server gives out addresses, [move DHCP](#move-dhcp) first.
3. Change the DNS address in DHCP to kudurru.
4. Change it also in DHCPv6, in the IPv6 router advertisements and on devices with a fixed address.
5. Connect the test client again. Remove its manual DNS address.
6. Check that its queries are in the query log.
7. Let the other clients renew their leases.
8. Keep the old server on its address for longer than the longest DHCP lease.

CAUTION: Do not give the old server or a public resolver as a second DNS address. Clients use any address that they have, and thus go around your policies.

After the observation period, look at the query log of the old server. When it stays empty, make a new backup and stop the old server.

## Move DHCP

CAUTION: Two active DHCP servers in one network can give one address to two devices. Stop the old one before you start the new one.

You can keep DHCP on your router. Then you change only its DNS option.
To use the DHCPv4 server of kudurru:

1. Set up the scope and the reservations, but do not activate the scope: [Set up DHCP on Linux](/guide/dhcp/).
2. Import the active leases, or exclude their addresses: [Leases and cutover](/deploy/dhcp-leases/).
3. Stop DHCP on the old server. Keep its DNS on.
4. Activate the scope in kudurru.
5. Renew the lease of one client. Check its address, gateway, search domain and DNS address.

kudurru has no DHCPv6. Keep the IPv6 settings on your router.

## Roll back

Go back if clients lose DNS or an application that you need.

1. Set the old DNS addresses again in DHCP, in the IPv6 settings, on fixed devices and in VPN profiles.
2. If you moved DHCP, stop it in kudurru. Then start it on the old server.
3. Renew the leases or connect the devices again.
4. Check that queries arrive at the old server.

A client keeps the kudurru address until it renews its lease. Thus, keep kudurru on until all clients changed.

<a id="replace-imported-authoritative-nameservers"></a>

## Name servers of imported zones

Imported zones from Pi-hole and Technitium keep the NS names of the old server. Change them before you stop it.

- During the import: select **Update nameservers during import**, or use `--nameserver dns1.example.com`.
- After the import, in the dashboard: open **System** > **Tools**, click **Review run** in **Migration history**, then **Decommission source nameservers**.
- After the import, with the command line: save a plan, read it and apply it.

```sh
kudurru import runs
kudurru import decommission <run-id> \
  --nameserver dns1.example.com --nameserver dns2.example.com \
  -o json > cutover.json
kudurru import decommission <run-id> --apply --plan-file cutover.json
```

- The first name becomes the SOA primary. The names must resolve to kudurru.
- `--nameserver-address` makes the names from the addresses of your nodes, with A and AAAA records. `--use-vips` finds the virtual IPs.
- If a zone changes after the preview, kudurru refuses the plan. Make a new preview.
- If you imported a zone again, use the newest run. An older run cannot change the zone.
- Change the delegation at the parent zone and the glue records by hand.

If the import is not in the history, click **Track previous imports**, or use `kudurru import track-existing`.
