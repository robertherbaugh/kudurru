# Install with kustomize

Install kudurru on Kubernetes from plain manifests. They contain the same objects as the [Helm chart](helm.md) with its default values.

## Install

1. Create the namespace and the Secrets. kustomize cannot generate them:

   ```sh
   kubectl apply -f deploy/kustomize/namespace/namespace.yaml
   kubectl -n kudurru-system create secret generic kudurru-encryption-key \
     --from-literal=key="$(openssl rand -base64 32)"
   kubectl -n kudurru-system create secret generic kudurru-admin --type=kubernetes.io/basic-auth \
     --from-literal=username=admin --from-literal=password="$(openssl rand -base64 18)"
   ```

2. Create the Secret for the license key. The default has two replicas, and these need a key:

   ```sh
   kubectl -n kudurru-system create secret generic kudurru-license \
     --from-file=license.key=./license.key
   ```

3. Create the [keys of the audit log](runbooks.md#auditlog-key-provisioning-and-upgrades). Without them, DNS works, but the nodes do not share audit events.
4. Install the manifests from the repository:

   ```sh
   kubectl apply --server-side -k deploy/kustomize/default
   ```

   You can also install them from a release:

   ```sh
   kubectl apply --server-side -f \
     https://github.com/robertherbaugh/kudurru/releases/download/v0.2.1/install.yaml
   ```

5. Check the result: `kubectl -n kudurru-system rollout status deployment/kudurru`.

Without a key, two replicas answer DNS, but the API and the dashboard refuse changes with `402 license_required`.

## Select an overlay

Use `deploy/kustomize/overlays/<name>` in place of `deploy/kustomize/default`:

| Overlay | Result |
|---|---|
| `metallb`, `kube-vip` | A fixed address for the DNS Service. Replace the example address `192.0.2.53`. |
| `cloud-lb-mixed` | Annotations for an AWS Network Load Balancer |
| `hostnetwork-daemonset` | One pod on each node in the host network. The namespace needs the privileged level. |
| `standalone` | One replica with SQLite, without CRDs and RBAC |
| `with-edge` | dnsdist in front of kudurru. It needs a license key and the Secret below. |

For `with-edge`, create this Secret first:

```sh
kubectl -n kudurru-system create secret generic kudurru-proxy-protocol \
  --from-literal=proxy-protocol-secret="$(openssl rand -hex 32)"
```

`deploy/kustomize/samples` has examples of zones, records, block lists, client groups and policies.

## Change the manifests

Write your own overlay on top of one of these, and add your patches:

```yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - github.com/robertherbaugh/kudurru/deploy/kustomize/overlays/metallb?ref=v0.2.1
patches:
  - target: { kind: Deployment, name: kudurru }
    patch: |-
      - op: replace
        path: /spec/replicas
        value: 3
```

The configuration of the node is in the ConfigMap `kudurru-node`. A change to it does not restart the pods. Restart them:

```sh
kubectl -n kudurru-system rollout restart deployment/kudurru
```

The manifests do not grant the permissions for [external zones](helm.md#external-zones-externalzonesenabled) and for [impersonation](helm.md#impersonation-authkubernetesmode).
Add the rules to the ClusterRole before you turn on these functions.

The manifests also do not open the port for [managed devices](devices.md). Add these parts in your overlay:

- The container port 8443 in the Deployment, and port 8443 in the DNS Service
- The settings `devices.enabled` and `devices.endpoints` in the ConfigMap `kudurru-settings`, as in the [example for Helm](devices.md#kubernetes)

NOTE: The project tested only the output of the Helm chart, not such an overlay.
