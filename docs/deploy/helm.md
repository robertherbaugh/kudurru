# Install with Helm

Install kudurru on Kubernetes 1.30 or later. The default is several replicas behind a load balancer, with the configuration in Kubernetes objects.

There are two charts. `kudurru-crds` has the object types, and `kudurru` has the server.
They are separate, so that `helm uninstall kudurru` does not delete your zones and policies.

## Install

1. Create the namespace:

   ```sh
   kubectl create namespace kudurru-system
   kubectl label namespace kudurru-system pod-security.kubernetes.io/enforce=restricted
   ```

2. Install the two charts:

   ```sh
   helm install kudurru-crds oci://ghcr.io/robertherbaugh/charts/kudurru-crds --version 0.2.1
   helm install kudurru oci://ghcr.io/robertherbaugh/charts/kudurru --version 0.2.1 \
     --namespace kudurru-system --set replicaCount=1
   ```

3. Wait for the pod: `kubectl -n kudurru-system rollout status deployment/kudurru`.
4. Find the address, and send a query to it:

   ```sh
   kubectl -n kudurru-system get service kudurru-dns
   dig @192.0.2.53 example.com
   ```

This installs one replica, which needs no license key. For more, add a [license key](#license-key) and remove `replicaCount=1`. The default is 2.

NOTE: To share the audit log between replicas, also create the [keys of the audit log](runbooks.md#auditlog-key-provisioning-and-upgrades). The chart does not create them. Without them, DNS works, but each replica keeps its own events.

## First login

The chart generates a password and an encryption key, and keeps their Secrets when you uninstall it.

```sh
kubectl -n kudurru-system get secret kudurru-admin -o jsonpath='{.data.password}' | base64 -d; echo
kubectl -n kudurru-system port-forward svc/kudurru-api 8080:8080
```

Open `https://localhost:8080/`, sign in as `admin` and change the password.
The browser shows a warning, because the certificate is self-signed.
kudurru reads the Secret only while no user exists.

To use your own Secrets, set `auth.bootstrapAdminSecret` and `auth.encryptionKeySecret`.

CAUTION: Back up the Secret `kudurru-encryption-key`. Without it, kudurru cannot read its stored secrets.

## License key

```sh
kubectl -n kudurru-system create secret generic kudurru-license \
  --from-file=license.key=./license.key
```

Set the name of the Secret in your values:

```yaml
license:
  existingSecret: kudurru-license
```

Without a key, more than one replica answers DNS, but the API and the dashboard refuse changes with `402 license_required`.
Changes with `kubectl` continue to work. kudurru reads a changed Secret in about one minute.
See [License](../guide/dashboard/license.md) for the functions that need a key.

## Keep your values in a file

Put your values in `values.yaml` and use the same file for each change:

```sh
helm upgrade kudurru oci://ghcr.io/robertherbaugh/charts/kudurru --version 0.2.1 \
  --namespace kudurru-system -f values.yaml
```

The [values file of the chart](https://github.com/robertherbaugh/kudurru/blob/main/deploy/helm/kudurru/values.yaml) explains each value.
To install a new version, see [Upgrade with Helm](upgrade.md#helm).

<a id="configuration"></a>

## Configure kudurru

| Value | Content |
|---|---|
| `config.node` | Settings of one node: listeners, store, log, TSIG key files |
| `config.settings` | Settings of the cluster: upstreams, cache, blocking, query log |
| `objects` | Zones, policies and other objects that the chart creates one time. After that, you own them. |

The keys are the same as in `kudurru.yaml` ([settings reference](../../docs-site/content/reference/configuration.md)):

```yaml
config:
  node:
    log: { level: info, format: json }
  settings:
    upstreams:
      groups:
        default: { servers: ["tls://1.1.1.1", "tls://9.9.9.9"], strategy: parallel_best, timeout: 2s }
    blocking: { defaultResponse: nxdomain }
```

A change with Helm restarts the pods one after the other.
Helm owns these settings. You can [move the upstreams to the dashboard](../guide/dashboard/upstreams.md#upstreams-on-kubernetes).

<a id="default-object-namespace-and-upgrades"></a>

**Namespace of the objects.** The first start creates the group, the policy and the block list `starter` in the namespace of the release.
The CLI uses `default`, unless you give `-n kudurru-system` or `kudurru login --default-namespace kudurru-system`.
An installation that started with these objects in `default` continues to use them there.

## Shapes

| Goal | Values |
|---|---|
| Fixed address with MetalLB | `vip.provider=metallb`, `vip.address=192.0.2.53` |
| Fixed address with kube-vip | `vip.provider=kube-vip`, `vip.address=192.0.2.53` |
| A load balancer that cannot mix UDP and TCP | `service.dns.splitProtocols=true` |
| One pod on each node in the host network | `hostNetwork.enabled=true` |
| One node without CRDs | `mode=standalone` |
| dnsdist in front of kudurru | `edge.enabled=true` |
| A virtual IP on bare metal | `vip.provider=keepalived` |
| DNS for the cluster itself | `priorityClassName=system-cluster-critical`, `persistence.local.enabled=true` |

If a new pod gets queries before it loaded large block lists, set `probes.readiness.initialDelaySeconds`, for example to `60`.

Keep `service.dns.externalTrafficPolicy: Local`. With `Cluster`, kudurru sees the address of a Kubernetes node and not the address of the client.

To read the current owner of a MetalLB or kube-vip address with `kudurru api /edge`, set [`vip.observation`](../../docs-site/content/reference/configuration.md#vip.observation.provider) in `config.node`. The chart does not create the necessary read permissions.

If the cluster uses kudurru for its own DNS, also prepare the [start without the API server](runbooks.md#cold-start-without-the-apiserver).

### mode=standalone

One replica with SQLite on a volume. It needs no CRDs and no permissions in the cluster. `replicaCount` has no effect.
Objects in `objects` come from the values, and you cannot change them in the dashboard. You create other objects in the dashboard.

### Host network

`hostNetwork.enabled` runs a DaemonSet with the `-hostnetwork` image.

- Label the namespace with `pod-security.kubernetes.io/enforce=privileged`.
- Keep `NET_BIND_SERVICE` in `securityContext.capabilities.add`.
- For your own image, set `hostNetwork.imageTagSuffix` to an empty text.

### Edge (dnsdist)

`edge.enabled` puts dnsdist in front of kudurru, with a packet cache. dnsdist refuses the first start without a license key that includes the edge.

- Set `edge.proxyProtocolFrom` to the network of your pods. The default is all private networks.
- `edge.mode=sidecar` runs dnsdist in the kudurru pod, for a cluster with one node.
- `edge.ebpf.enabled` needs a namespace with the privileged level.
- To keep the packet cache off, add `--managed-cache-bypass` to `edge.extraArgs`. Each query then gets to kudurru, also when its answer is the same for all clients.

### Virtual IP with keepalived

keepalived and dnsdist run in the host network on the nodes with the label `kudurru.io/vip=true`. The namespace needs the privileged level.

```yaml
edge:
  enabled: true
vip:
  provider: keepalived
  keepalived:
    interface: eth1
    vrrpInterface: eth0
    vips:
      - {name: dns-a, address: 192.0.2.53/24, vrid: 53}
      - {name: dns-b, address: 192.0.2.54/24, vrid: 54}
```

- The first VIP prefers the first node, and the second VIP prefers the last node.
- A VIP does not move back by itself. Use `kudurru vip rebalance`, or set `preemptDelay` for the VIP.
- `vrrpInterface` must have the internal address of the Kubernetes node. Allow IP protocol 112 on it.
- Write IPv6 addresses in the short form in lowercase. Helm does not find two different spellings of one address, but keepalived then does not start.
- During an upgrade, Kubernetes replaces the pods one after the other, and the VIPs move. To select the time for each node, set `edge.updateStrategy.type` to `OnDelete` and delete the pods one at a time.
- For the keys, see [VRRP keys](vrrp-keys.md).

CAUTION: Remove the address from MetalLB or kube-vip before you give it to keepalived. Only one program can own an address.

## Options

### Encrypted transports

Set `service.dot.enabled`, `service.doh.enabled`, `service.doq.enabled` or `service.doh3.enabled`.
Put the certificate in a TLS Secret, and name it in `tls.secretName`. With the edge, use `edge.tlsSecretName`.

### Managed devices

Laptops with the [agent](device-agent.md) use TCP port 8443 of the kudurru pods, from every network.
Set `dns.devices.enabled`, and the addresses in `config.settings.devices` ([example](devices.md#kubernetes)).

- The DNS Service gets the port. With a separate edge, the chart creates the Service `<release>-devices`, because these queries do not go through dnsdist. `dns.devices.service` sets its type and annotations.
- Keep `dns.devices.service.externalTrafficPolicy: Local`. kudurru counts wrong credentials for each address.
- With `hostNetwork.enabled`, the port must be free on each node. Network controllers often use 8443. `dns.devices.port` changes it.
- To build the cluster again with the same laptops, first set `config.settings.devices.instance` and [back up the Secrets of the devices](devices-maintenance.md#back-up-and-restore).

<a id="laptops-through-the-edge"></a>

**Through the edge.** dnsdist can carry the DNS of the laptops on port 443. Read [how this works](client-identity.md#managed-devices-through-the-dnsdist-edge) first.
The agent then needs a second host name for its API, which `agentIngress` creates:

```yaml
edge:
  enabled: true
  devices: allow
  tlsSecretName: dns-tls
service:
  doh:
    enabled: true
agentIngress:
  enabled: true
  className: nginx
  host: agent.example.com
  tls: [{secretName: agent-tls, hosts: [agent.example.com]}]
config:
  node:
    listeners:
      api:
        trustedProxies: [10.244.0.0/16]
  settings:
    devices:
      enabled: true
      endpoints:
        - id: away
          dns: https://dns.example.com/dns-query
          api: https://agent.example.com
          scope: public
          trust: webpki
```

- `agentIngress` sends only `/kudurru-agent/v1/` to kudurru. It can be public when the dashboard is not. Use a different host than in `ingress.host`.
- `trustedProxies` has the address of the Ingress controller ([rules](#trusted-proxies)). Without it, all laptops share one limit for wrong credentials.
- With `networkPolicy.apiFrom`, also add the Ingress controller there.
- For laptops on the Internet, set the permitted networks of the edge with `edge.extraArgs: ["--acl=<networks>"]`.
- `edge.devices` does not work with `edge.mode=sidecar`.

NOTE: The project did not yet test these values with a laptop on a real cluster. Test them before you depend on them.

### Dashboard address

`ingress.enabled` and `ingress.host` create an Ingress. For Traefik, `ingress.kind: IngressRoute` creates a route:

```yaml
ingress:
  enabled: true
  kind: IngressRoute
  host: kudurru.example.com
  traefik:
    entryPoints: [websecure]
    tls: { secretName: dns-tls }
```

With Traefik, a cookie keeps a browser on one replica, so that views of one node do not change between requests.
For clients that use the Service directly, set `service.api.sessionAffinity: ClientIP`.

<a id="trusted-proxies"></a>

**Client address behind a proxy.** The login limits and the audit log use the address of the client. Behind a proxy, kudurru reads it from `X-Forwarded-For`:

- In `config.node.listeners.api.trustedProxies`, list only the proxy. Each address in the list can choose its client address, so a range that contains clients makes the login limits weaker.
- Let the proxy replace the `X-Forwarded-For` header that clients send.
- Set `externalTrafficPolicy: Local` on the Service of the Ingress controller. If not, the proxy can get the address of a Kubernetes node.

To check this, send one login with a wrong password from a client network:

```sh
curl -H 'X-Forwarded-For: 203.0.113.1' -H 'Content-Type: application/json' \
  -d '{"username":"test","password":"wrong"}' https://kudurru.example.com/api/v1/auth/login
kubectl -n kudurru-system logs -l app.kubernetes.io/name=kudurru --prefix --tail=200 | grep 'local login failed'
```

`client` must be your address. If it is `203.0.113.1`, the configuration is wrong.
With `mode=standalone` or without Kubernetes, set `log.level` to `debug` and read `client` in the line `api request`.

`kudurru doctor` warns about a range that is too wide. In a pod, give it the configuration file:

```sh
kubectl -n kudurru-system exec deployment/kudurru -- kudurru doctor --config /etc/kudurru/node/kudurru.yaml
```

### Storage

By default, a pod loses its query log when Kubernetes moves it. `persistence.querylog.enabled` and `persistence.local.enabled` give each replica a volume.
See [Separate storage](sqlite-storage.md) before you change this on an existing installation.

### Other functions

| Function | Value | Guide |
|---|---|---|
| Central database | `database.existingSecret` | [Central database](postgres.md#helm) |
| Block page | `blockPage.enabled`, `blockPage.ipv4` | [Block page](blocking-page.md) |
| DHCP | `dhcp.enabled`, `dhcp.serverAddress` | [DHCP on Kubernetes](../guide/dhcp/kubernetes/README.md) |
| Provider sign-in | `auth.oidc.providers` | [Users and sign-in](../guide/dashboard/identity.md) |
| Webhook for external-dns | `externalDNS.webhook.enabled` | [Webhooks](integrations-webhook.md) |
| <a id="monitoring"></a>Metrics and alerts | `serviceMonitor.enabled`, `prometheusRule.enabled` | [Metrics and alerts](monitoring.md#helm) |

`externalDNS.crd.enabled: true` in `config.node` needs a license key that includes integrations. Without a valid key, the pods answer DNS, but they do not read `DNSEndpoint` objects.
The chart gives the key to the pods in an environment variable. Restart the pods after you change the key.

CAUTION: Some providers let users change their `preferred_username`, which kudurru uses as the name by default.
A user can then take the name and the roles of a different person. Give roles to groups, or set `claimMappings.username.claim: sub`.

### Network policy

`networkPolicy.enabled` limits the incoming traffic. Set `networkPolicy.apiFrom` and `networkPolicy.metricsFrom`, because an empty list lets everyone in.
The ports for managed devices and for the block page are open to everyone.
The chart does not limit outgoing traffic. If your cluster does, open the [outgoing ports](ports-and-secrets.md#ports).

### External zones (`externalZones.enabled`)

A zone of type `external` gets its records from Ingresses, Gateway API routes and Services of type LoadBalancer.
Set `externalZones.enabled: true` here, and not in `config`, because the value also gives the permission to read these objects.
If a zone stays empty, see [the runbook](runbooks.md#external-zone-stays-empty-or-stale).

## RBAC

The chart creates a ServiceAccount with the permissions that kudurru needs.
`rbac.aggregateToDefaultRoles` also adds the kudurru objects to the Kubernetes roles `view`, `edit` and `admin`.

### Impersonation (`auth.kubernetes.mode`)

By default (`sar`), kudurru writes all objects with its own ServiceAccount.
With `impersonate`, it writes them as the person who signed in. Kubernetes RBAC then also decides, and the Kubernetes audit log shows the person.

CAUTION: `impersonate` lets the kudurru pod act as any user of the cluster. A person who controls the pod then controls the cluster.

Before you turn it on, give each person permissions in Kubernetes:

| Person or program | Name in Kubernetes |
|---|---|
| Local user | `kudurru:user:<name>`, group `kudurru:group:<group>` |
| Provider user | `kudurru:user:<provider>:<name>`. Groups work only for requests with a provider token, not in the dashboard. |
| kudurru service account | `kudurru:serviceaccount:<namespace>:<name>` |
| Kubernetes ServiceAccount | Its own name |

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: kudurru-admin-user}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: kudurru-admin}
subjects:
  - {apiGroup: rbac.authorization.k8s.io, kind: User, name: "kudurru:user:admin"}
```

If Kubernetes refuses a change, kudurru answers `403 forbidden` with the reason, and writes nothing.
A change needs the verbs `create` and `patch`, and a deletion needs `delete`.
