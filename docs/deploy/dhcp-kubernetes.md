# DHCP on Kubernetes

This page is the reference for DHCP with the Kubernetes store.
For the first setup, follow the [walkthrough](../guide/dhcp/kubernetes/README.md). For the scope fields, see [Scopes and options](dhcp-configuration.md).

## How it works

A router sends the DHCP messages of each client network to a LoadBalancer address. One kudurru replica answers them.
If that replica stops, a different one takes over with the same leases. See [the design of DHCP](../architecture/dhcp.md).

- Each scope needs one trusted relay at least.
- Changes to scopes and reservations apply immediately.
- `hostNetwork.enabled`, `dhcp.scopes` and [three-node failover](dhcp-failover.md) do not work with this store.

## What the chart installs

With `dhcp.enabled`, the `kudurru` chart adds:

| Object | Purpose |
|---|---|
| Service `<release>-dhcp` | Sends UDP port 67 to the serving pod |
| RBAC for `dhcpleases` and pod labels | Lets kudurru store leases and mark the serving pod |
| ValidatingAdmissionPolicy and its binding | Lets kudurru change only its own DHCP label, and only on its own pods |

The person or tool that installs the chart must have permission to create the admission policy.
The `kudurru-crds` chart must have the same version as the `kudurru` chart. Install it first.

| Helm value | Meaning |
|---|---|
| `dhcp.enabled` | Turns on DHCP |
| `dhcp.serverAddress` | The LoadBalancer address to which the relays send |
| `dhcp.interface` | The network interface of the pod. The default is `eth0`. |
| `dhcp.service.externalTrafficPolicy` | Must be `Local`. `Cluster` hides the address of the relay. |
| `dhcp.service.allocateLoadBalancerNodePorts` | `false` opens no DHCP port on the nodes. Use it with a load balancer that sends to the pods directly, such as MetalLB. |
| `dhcp.service.annotations` | The annotations of your LoadBalancer provider |

## Manage scopes in Git

A scope is a `DHCPScope` object. This example is read-only in the dashboard, because the annotation names a different owner:

```yaml
apiVersion: kudurru.io/v1alpha1
kind: DHCPScope
metadata:
  name: iot
  annotations:
    kudurru.io/managed-by: gitops:argocd
spec:
  subnet: 192.168.30.0/24
  rangeStart: 192.168.30.100
  rangeEnd: 192.168.30.199
  router: 192.168.30.1
  dnsServers: [192.168.10.53]
  domainName: iot.home.arpa
  registerDNS: true
  trustedRelays:
    - sourceIP: 192.168.30.1
      gatewayIP: 192.168.30.1
  reservations:
    - {mac: "02:42:ac:11:00:02", ip: 192.168.30.10, hostname: thermostat}
```

Omit the annotation to edit the scope in the dashboard. The [DHCPScope reference](../../docs-site/content/reference/crds/dhcpscope.md) has all fields and limits.

CAUTION: The dashboard refuses a change that does not agree with an active lease, but a change from Git applies.
kudurru does not renew the affected leases. The field `status.conflictingLeases` counts them.

A change to the subnet, the relays or the conflict detection stops DHCP for a moment.

## Read the state

```sh
kubectl get dhcpscopes
kubectl get dhcpleases -n kudurru-system
```

`SERVING` is the replica that answers, and `READY` is `True` for a correct scope. Leases are in the namespace of the release.

## Back up

`kudurru backup` contains the scopes, but not the leases.

CAUTION: If you delete the namespace, you delete the leases. [Export them](dhcp-leases.md#lease-import-and-export) from each scope first.

## Check relay packets

If a client gets no address, check these items first:

1. The Service has the LoadBalancer address and one endpoint.
2. The scope is `READY`.
3. The relay uses the correct interface, and the firewall permits UDP port 67.

Then look at the packets on the router. Replace `eth0` with the interface to the cluster:

```sh
sudo tcpdump -ni eth0 -vvv 'udp dst port 67 and dst host 10.200.200.67'
```

Renew the lease of a test client. Compare the packet with **Trusted relays** in the scope:

| Packet | Scope field |
|---|---|
| IPv4 source, for example `192.0.2.1.67` | `sourceIP` |
| `Gateway-IP` | `gatewayIP` |
| UDP source port | `sourcePort`. `0` means port 67. |
| Link selection or server identifier in option 82 | `linkSelection` or `serverIdentifier` |

| Problem | What to check |
|---|---|
| The packet leaves the router but does not reach the pod | Routes, the LoadBalancer, network policies and firewalls |
| The pod gets the packet but does not answer | The trusted addresses. NAT between the router and the pod changes the source. The debug log shows why kudurru refused a packet. |
| The client gets an address but cannot renew it | Permit UDP port 67 from the clients to the LoadBalancer. |
| The client has an address but no DNS | The DNS address in the scope, and UDP and TCP port 53. The DHCP Service does not supply DNS. |
