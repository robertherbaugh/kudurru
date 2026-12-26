# Find a dashboard page

This table lists each page of the dashboard and the guide that explains it.
If you do not know how groups, policies and lists work together, read
[How kudurru decides](../concepts.md) first.

## Overview

| Dashboard page | Use it to |
|---|---|
| **Dashboard** | [Read the activity of the last 24 hours](activity.md) and [pause blocking](activity.md#pause-blocking) |
| **Query log** | [Find one query and the reason for its answer](query-log.md) |
| **Long-term** | [Compare activity over weeks and months](history.md) |

## Filtering

| Dashboard page | Use it to |
|---|---|
| **Lists** | [Add and check block lists](lists.md) or [add an RPZ feed](../../deploy/rpz.md) |
| **Domains**, **Allowlist**, **Denylist** | [Allow or deny a domain](domains.md) |
| **Groups** | [Put clients into groups](groups.md) |
| **Clients** | [Find a client and its rules](clients.md) |
| **Inventory** | [See known devices and their addresses](../../deploy/client-identity.md#client-inventory) |
| **Devices** | [Add a laptop](../devices/README.md) or [manage laptops with the agent](devices.md) |
| **Policies** | [Give each group its rules](policies.md) and [block services](../../deploy/blocked-services.md) |
| **Requests** | [Answer access requests](requests.md) |

## DNS

| Dashboard page | Use it to |
|---|---|
| **Zones** | [Create a local name](../local-dns/create-name.md) or [manage zones and records](zones.md) |
| **Upstreams** | [Select the DNS servers that kudurru asks](upstreams.md) |

## DHCP

| Dashboard page | Use it to |
|---|---|
| **Scopes** | Set up DHCP [on Linux](../dhcp/README.md) or [on Kubernetes](../dhcp/kubernetes/README.md), or [change scopes and options](../../deploy/dhcp-configuration.md) |
| **Leases** | [Read and manage leases](../../deploy/dhcp-leases.md) |

## System

| Dashboard page | Use it to |
|---|---|
| **Nodes** | [Check the health of nodes and the cluster](nodes.md) |
| **Integrations** | [Connect Cloudflare, UniFi and webhooks](../../deploy/integrations.md) |
| **Settings** | [Change a setting](settings.md) |
| **Tools** | [Test DNS, flush the cache and run checks](tools.md), or [import data from another server](import.md) |
| **Diagnosis** | [Find and repair a reported problem](diagnosis.md) |
| **License** | [Check and install the license key](license.md) |
| **Access** | [Manage your account and tokens](access.md), or [users, roles and sign-in](identity.md) |
| **Audit Log** | [Find who made a change](audit.md) |

The dashboard hides or disables an action when your role does not permit it.
Some actions need a [license key](license.md).
