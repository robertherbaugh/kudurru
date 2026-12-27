---
title: Get started
description: What kudurru is, where to begin and how to choose a setup.
weight: 10
---

kudurru is a DNS server for your own network. It blocks unwanted names, answers for your local zones and shows every query.
You control it from a dashboard, a command line or an API.

**New here?** Follow [First steps](/guide/first-steps/). You install one node, sign in and send the first queries.

## Choose a setup

| You have | Use | Configuration |
|---|---|---|
| One Docker host or Linux server | [One container or package](/deploy/docker/) | A database on the node |
| Three Linux hosts, and you want a virtual IP | [Three hosts with a virtual IP](/deploy/compose-ha/) | The same files on each host |
| Two or more nodes that copy one primary | [SQLite cluster](/deploy/sqlite-cluster/) | The database of the primary |
| Kubernetes | [Helm](/deploy/helm/) or [Kustomize](/deploy/kustomize/) | Kubernetes objects |

Setups with two or more nodes need a [license key](/guide/dashboard/license/). A free key is available for personal use.
DNS answers never depend on a key.
