---
title: kudurru
heading: kudurru documentation
description: "kudurru is a DNS server for your network. It answers for your own zones, blocks unwanted names and assigns addresses. It runs as one container or on Kubernetes."
actions:
  - {label: First steps, page: /guide/first-steps, primary: true}
  - {label: Choose a deployment, page: /deploy}
paths:
  - title: Do a task
    text: Short guides for the dashboard and the command line.
    links:
      - {label: Add a block list, page: /guide/dashboard/lists}
      - {label: Allow a blocked site, page: /guide/dashboard/domains}
      - {label: Give a device a local name, page: /guide/local-dns/create-name}
      - {label: Set up DHCP, page: /guide/dhcp}
      - {label: All guides, page: /guide}
  - title: Install
    text: Start with one container. Add nodes later.
    links:
      - {label: Docker or a Linux package, page: /deploy/docker}
      - {label: Kubernetes with Helm, page: /deploy/helm}
      - {label: Three hosts with a virtual IP, page: /deploy/compose-ha}
      - {label: SQLite cluster, page: /deploy/sqlite-cluster}
      - {label: All deployments, page: /deploy}
  - title: Move from another server
    text: Bring your lists, clients and zones.
    links:
      - {label: Pi-hole, page: /migrate/pihole}
      - {label: AdGuard Home, page: /migrate/adguard-home}
      - {label: Technitium, page: /migrate/technitium}
      - {label: Cutover and rollback, page: /migrate/cutover}
  - title: Operate
    text: Keep the service safe and find faults.
    links:
      - {label: Back up and restore, page: /guide/maintenance}
      - {label: Upgrade, page: /deploy/upgrade}
      - {label: Metrics and alerts, page: /deploy/monitoring}
      - {label: Troubleshooting, page: /guide/troubleshooting}
  - title: Look up
    text: Generated from the code of this version.
    links:
      - {label: Commands, page: /reference/cli}
      - {label: Settings, page: /reference/configuration}
      - {label: Kubernetes objects, page: /reference/crds}
      - {label: REST API, page: /reference/api}
  - title: Understand
    text: The design, the editions and the license.
    links:
      - {label: How kudurru works, page: /architecture}
      - {label: What works where, page: /deploy/capabilities}
      - {label: Enterprise, page: /enterprise}
      - {label: Licensing, page: /project/licensing}
---

These pages describe **v0.2.1**. The [changelog](/project/changelog/) lists the
changes and the known limitations. Screenshots show demo data.
