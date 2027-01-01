# Identify clients

kudurru puts a client into a [group](../guide/dashboard/groups.md) with a matcher: an address, a range, a MAC address, a name or
a client ID. This page explains what each matcher needs, and how to set up client IDs.

## Where each identity comes from

A [managed device](devices.md) comes first. Its credential identifies it on every network, and it gets only the group in its record.
For all other clients, kudurru tries the matchers in this order and stops at the first match:

| Order | Matcher | Needs |
|---|---|---|
| 1 | `ip` | Nothing more |
| 2 | `mac` | An integration that reports the device, or a lease of the kudurru DHCP server. For an IPv6 client, a [direct connection](#ipv6-clients) is sufficient |
| 3 | `cidr`, the smallest range first | Nothing more |
| 4 | `hostname`, then `nameGlob` | A name from an integration, a DHCP lease or a reverse lookup |
| 5 | `clientID` | An encrypted DNS connection that sends the ID |
| 6 | `cidr` with `0.0.0.0/0` or `::/0` | Nothing more |

A client without a match uses the policy `default`. The dashboard offers IP, range, MAC and client ID.
Use a file or a Kubernetes resource for `hostname` and `nameGlob`.

- kudurru finds MAC addresses and names with the source address of the query. Behind a router that replaces the address, all devices look the same.
- A client ID works behind such a router. But a group that matches the router address in rows 1 to 4 is stronger.
- If an integration and a lease give different MAC addresses, kudurru uses the one from the integration.
- For names from a reverse lookup, set [`clientNames.reversePTR`](../../docs-site/content/reference/configuration.md#clientNames.reversePTR.enabled).

CAUTION: On a SQLite cluster, only the node that holds a DHCP lease knows its MAC address.
The same client can get a different policy from a different node. Use `ip` or `cidr`, or an integration.
On Kubernetes, all nodes know the leases.

## IPv6 clients

A device has one MAC address, but it can use many IPv6 addresses and change them each day.
kudurru uses the MAC address to find the IPv4 address of the device. Thus the device keeps its group, its name and its policies on IPv6.
You do not add IPv6 addresses to a group.

kudurru gets the MAC address from the neighbor table of its host, and the IPv4 address from that table, DHCP leases and integrations.
An IPv6 client gets the first match in this list:

1. Its own IPv6 address in an `ip` matcher
2. The IPv4 address of the device in an `ip` matcher
3. The MAC address of the device
4. The IPv4 address of the device in a `cidr` matcher
5. Its own IPv6 address in a `cidr` matcher, then rows 4 to 6 of the table above

This works when the node and the device are in the same network segment. These cases have limits:

| Case | Result |
|---|---|
| A router is between the node and the device | The node cannot see the MAC address. Use a `cidr` matcher with the IPv6 network, a client ID or a [managed device](devices.md). |
| kudurru runs in a container or a pod without the host network | The same as behind a router. |
| The node is not on Linux | kudurru finds only devices whose IPv6 address an integration reports. |
| The device has no IPv4 address, or does not use it now | Only the `mac` matcher and matchers for IPv6 apply. |
| A repeater shows one MAC address for devices of different groups | kudurru does not use the IPv4 addresses. Use a `cidr` matcher or a client ID. |
| A rule or a limit has an IPv4 address, for example `$client=192.0.2.5` or `control.allowedNetworks` | It does not apply to the IPv6 address. |

For the best result, add the IPv4 address and the MAC address of a device to its group.
To match IPv6 clients only by their own address, set [`clientNames.linkIPv6`](../../docs-site/content/reference/configuration.md#clientNames.linkIPv6) to `false`.

NOTE: A device can change its MAC address. Do not use this as proof of identity.

## Client inventory

The inventory shows all devices that integrations and DHCP leases report, also devices that did not send a query.
You need the `auditor`, `operator` or `admin` role.

1. Open **Filtering** > **Inventory**.
2. Search for a name, a MAC address or an address.
3. Read the state of the address.

| State | Meaning |
|---|---|
| `assigned` | Queries from the address get the identity of this device. |
| `expired` | The information is too old. The device does not get its groups. |
| `ambiguous` | Two devices claim the address. kudurru uses neither. |
| `superseded` | A different device has a newer claim. |
| `withdrawn` | The source removed the address from the device. |

```sh
kudurru inventory
kudurru inventory --kind dhcp --stale false
kudurru inventory --search 02:00:5e -o json
```

The DHCP leases in this list are always those of the node that answers.

## Set up client IDs

A device sends a client ID as a part of the server name (DoT, DoQ) or of the path (DoH, DoH3).
An ID has 63 letters, digits and dashes at most. It cannot start or end with a dash.

CAUTION: A client ID is not a password. A device can send the ID of a different device.

1. Get a certificate for the names of the clients, for example `*.dot.example.com`.
2. Add the options to the listeners in `kudurru.yaml`:

   ```yaml
   listeners:
     dot:
       - address: 0.0.0.0:853
         clientIDDomain: dot.example.com
         tls:
           certFile: /run/secrets/dns-cert.pem
           keyFile: /run/secrets/dns-key.pem
     doh:
       - address: 0.0.0.0:443
         path: /dns-query
         clientIDs: true
         tls:
           certFile: /run/secrets/dns-cert.pem
           keyFile: /run/secrets/dns-key.pem
   ```

3. Restart the node.
4. Add the ID to a group in the dashboard with the kind **Client ID**, or in a file:

   ```yaml
   apiVersion: kudurru.io/v1alpha1
   kind: ClientGroup
   metadata:
     name: phones
     namespace: default
   spec:
     clients:
       - clientID: phone
   ```

5. On the device, enter `phone.dot.example.com` for DoT or `https://dns.example.com/dns-query/phone` for DoH.

DoQ uses `clientIDDomain` and DoH3 uses `clientIDs` in the same way.

### Check the result

Send a query from the device. In the [query log](../guide/dashboard/query-log.md), the details show the group in **Client**.
If the group is different, a matcher with a higher order matches the address.

## Client IDs with a dnsdist edge

If a dnsdist edge ends the encrypted connection, set the IDs on the edge:

```yaml
edge:
  proxyProtocolSecretFile: /run/secrets/proxy_secret
  tlsDir: /run/secrets/edge-tls
  clientIDDomain: dot.example.com
  clientIDs: true
```

- The secret is necessary. kudurru accepts an ID only from a peer in `listeners.proxyProtocolFrom` that sends the secret.
- Restart the edge after a change.
- With `clientIDs`, the edge answers HTTP 404 for incorrect paths below `/dns-query`.
- The edge does not cache answers to queries with an ID.

## Managed devices through the dnsdist edge

A dnsdist edge can carry the DNS of laptops with the agent. [Behind the dnsdist edge](devices.md#behind-the-dnsdist-edge) explains when, and the values of `edge.devices`.
The edge passes the credential to kudurru, and kudurru checks it. On Kubernetes, use the [Helm values](helm.md#laptops-through-the-edge).

1. Set the mode in the configuration of the edge. The certificate must be one that laptops trust:

   ```yaml
   edge:
     devices: allow
     proxyProtocolSecretFile: /run/secrets/proxy_secret
     tlsDir: /run/secrets/edge-tls
   ```

2. Restart the edge. It reads the mode only at its start.
3. Set up a proxy with a second host name for the API of the agent.
   It sends only the path `/kudurru-agent/v1/` to port 8080 of kudurru. List the proxy in `listeners.api.trustedProxies`.
4. Add both names to the settings of kudurru:

   ```yaml
   devices:
     endpoints:
       - id: edge
         dns: https://dns.example.com/dns-query
         api: https://agent.example.com
         scope: public
         trust: webpki
   ```

CAUTION: `edge.acl` permits only private networks by default. If you add public networks for laptops, they apply to all protocols of the edge.
Do not forward port 53, and list your own networks in [`control.allowedNetworks`](dns-controls.md).

- Dynamic blocks count for each address. One laptop can cause a block for all laptops behind the same router.
- With `allow` and `only`, the edge answers HTTP 403 for a credential with an incorrect form. It answers 404 for all paths other than `/dns-query` and one name below it.
- The edge does not cache answers for managed devices.
- The credential goes from the edge to kudurru without encryption. Keep both on one host or in a network that you trust.

NOTE: The project tested this with dnsdist 2.1.4 and the agent in test networks, not with a public name and certificate.

## Limits

- The block page and access requests know only the address of a client, and the IPv4 address of an IPv6 client. They can show a different policy or group than the DNS answer used.
- Some DoQ and DoH3 clients get timeouts through the dnsdist 2.1.4 edge. The edge does not answer when a client sends the end of the stream in a separate, empty frame. Connect these clients directly to a DoQ or DoH3 listener of kudurru.
