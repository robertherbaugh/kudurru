# Identify clients

kudurru puts a client into a [group](../guide/dashboard/groups.md) with a matcher: an address, a range, a MAC address, a name or
a client ID. This page explains what each matcher needs, and how to set up client IDs.

## Where each identity comes from

kudurru tries the matchers in this order and stops at the first match:

| Order | Matcher | Needs |
|---|---|---|
| 1 | `ip` | Nothing more |
| 2 | `mac` | An integration that reports the device, or a lease of the kudurru DHCP server |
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

## Limits

- The block page and access requests know only the address of a client. They can show a different policy or group than the DNS answer used.
- Some DoQ and DoH3 clients get timeouts through the dnsdist 2.1.4 edge. The edge does not answer when a client sends the end of the stream in a separate, empty frame. Connect these clients directly to a DoQ or DoH3 listener of kudurru.
