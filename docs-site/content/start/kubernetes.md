---
title: Kubernetes with Helm
linkTitle: Kubernetes
audience: Kubernetes operator
description: Install with Helm and store zones and policies as Kubernetes objects.
weight: 20
---

On Kubernetes, the zones, block lists, client groups and policies are Kubernetes objects.
You can change them with `kubectl`, with GitOps or in the dashboard. All replicas answer DNS, also when the API server is down.

## Checklist

1. Install the two charts with the [Helm](/deploy/helm/) page. [Kustomize](/deploy/kustomize/) is the alternative.
2. Add a [license key](/deploy/helm/#license-key), or set `replicaCount=1`. Two or more replicas need a key.
3. Give the DNS Service a fixed address, and keep the client addresses visible: see [Helm](/deploy/helm/).
4. Create your first zone and policy. The [Kubernetes objects](/reference/crds/) reference has an example for each kind.
5. Connect your sign-in provider: [Users and sign-in](/guide/dashboard/identity/).
6. Turn on the ServiceMonitor and the alerts: [Metrics and alerts](/deploy/monitoring/).
7. Prepare for a cluster start without the API server: [Runbooks](/deploy/runbooks/).

CAUTION: Do not delete the CustomResourceDefinitions of kudurru. This deletes all kudurru objects.

## More tasks

| Task | Page |
|---|---|
| Run one node without Kubernetes objects | [Standalone mode](/deploy/helm/#modestandalone) |
| Write records from external-dns | [Webhooks](/deploy/integrations-webhook/#receive-records-from-external-dns) |
| Let a workload use the API with its ServiceAccount | [Kubernetes ServiceAccounts](/deploy/kubernetes-service-account-auth/) |
| Keep laptops on this DNS on every network | [Managed devices](/deploy/devices/#kubernetes) |
| Assign addresses with DHCP | [Set up DHCP on Kubernetes](/guide/dhcp/kubernetes/) |
| Upgrade from version 0.1 | [Upgrade](/deploy/upgrade/), then [Kubernetes IAM upgrade](/deploy/iam-upgrade/) |

Some functions work only on one store. [What works where](/deploy/capabilities/) lists them.
