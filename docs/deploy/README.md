# Deploy kudurru

Select the deployment that agrees with your hosts and with the way you change the configuration.
For a first look, use [First steps](../guide/first-steps/README.md).

| Deployment | Use it when | Guide |
|---|---|---|
| One container | One server gives DNS to a home, a lab or a small office. | [Docker and Linux packages](docker.md) |
| Linux package with systemd | You do not want a container runtime. | [Linux packages and systemd](docker.md#linux-packages-and-systemd) |
| Three hosts with a virtual IP | Clients use one address, and it must stay available. You copy the configuration files to each host. | [Compose HA](compose-ha.md) |
| SQLite cluster | You have several hosts without Kubernetes, and you change the configuration in the dashboard of one primary. | [Create a SQLite cluster](sqlite-cluster.md) |
| Kubernetes with Helm | You run Kubernetes 1.30 or later. Each replica accepts changes. | [Helm](helm.md) |
| Kubernetes with kustomize | You keep plain manifests in Git. | [Kustomize](kustomize.md) |

One node with one policy needs no license key.
More nodes, more policies and the dnsdist and keepalived edge need a key.
A free personal key covers up to 3 nodes for eligible use ([license key](../guide/dashboard/license.md)).

DNS answers never depend on the license, the dashboard or a central database.

With each deployment, laptops can use your server on other networks too. See [Turn on managed devices](devices.md).

## Before you go live

1. Compare [what works where](capabilities.md) for your deployment.
2. Open the [ports](ports-and-secrets.md) that you need in the firewall.
3. Keep a safe copy of the [encryption key](ports-and-secrets.md#secrets).
4. Set up [metrics and alerts](monitoring.md).
5. Make a [backup](../guide/maintenance.md) and restore it one time as a test.

<a id="ports"></a>
<a id="secrets"></a>

The list of ports and secrets is on [Ports and secrets](ports-and-secrets.md).
