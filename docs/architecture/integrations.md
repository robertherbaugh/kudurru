# Integrations

An integration connects kudurru to a different system. This page explains how it runs, which data goes where,
and why kudurru changes only its own records.

All integrations need a [license key](licensing.md).

## The types

| Type | Direction | What it does |
|---|---|---|
| [Cloudflare](../deploy/integrations-cloudflare.md) | Out | Publishes selected records in a Cloudflare zone |
| [UniFi](../deploy/integrations-unifi.md) | In, and out on request | Reads clients, and makes DNS names and client groups from them |
| [Webhook](../deploy/integrations-webhook.md) | In and out | Exchanges clients, records, actions and events with your own service |
| external-dns webhook | In | Receives records from external-dns. This is a listener of the node, not an integration object |
| `DNSEndpoint` source | In | Reads `DNSEndpoint` objects on Kubernetes and makes records from them |

[What works where](../deploy/integrations.md) shows the differences between SQLite and Kubernetes.

## An integration never delays DNS

```mermaid
flowchart LR
    X["Provider"] <--> I["Integration<br/>(one node)"]
    I --> S[("Store")]
    S --> N["All nodes:<br/>copy in memory"]
    N --> Q["DNS answers"]
```

An integration runs in the background, on one node at a time. In a SQLite cluster, this node is the primary.
On Kubernetes, each integration has its own elected replica.
It saves its result in the store. All nodes then answer from their copy in memory.
If the provider is away, DNS continues with the last correct data.

## How kudurru publishes records

1. kudurru reads all selected records from the store.
2. It reads all records from the provider.
3. It makes a plan with the differences. A preview shows this plan before you publish it.
4. It saves in the store what it intends to change.
5. It sends the changes. Then it reads the provider again and saves the result.

Cloudflare and webhook integrations repeat this process every 10 minutes and after a change of a record.
UniFi gets a change only when you run a command.

### Which records kudurru can change

kudurru puts a mark on each record that it makes, and it keeps a list of these records in the store.
It changes or deletes a record only if the mark and the list agree. All other records stay as they are:

- If a different owner has a record with the same name, kudurru reports a conflict and changes nothing at this name.
- A new integration with an old name does not own the old records.
- For Cloudflare, you can permit kudurru to take over records without an owner, or records from external-dns.

The publication policy of a zone decides what kudurru can do with its own records:

| Policy | Create | Update | Delete |
|---|---|---|---|
| `sync` (default) | Yes | Yes | Yes |
| `upsert-only` | Yes | Yes | No |
| `create-only` | Yes | No | No |

### When the result is not clear

A connection can fail after kudurru sent a change. kudurru then does not know if the provider applied it.
It does not send the change again. It reads the provider and compares the records first.
This rule prevents double changes. Until the result is clear, the status shows it as pending.

## How kudurru reads clients

UniFi and webhook integrations give kudurru a list of clients with names and addresses. kudurru uses the list for these functions:

- names in the query log and in the dashboard
- members of client groups, by MAC address
- DNS names for the clients (on SQLite)

Each entry has an expiry time, usually 3 polls after kudurru read it. The default poll is 60 seconds.
If the controller stops, the names and the group members thus go away after about 3 minutes.
If two clients have the same address, kudurru gives the name to neither of them. A wrong name could apply the wrong policy.

## Credentials

An integration object never contains a secret. It names a file or an environment variable.
The node must also permit this name in `credentials.allowedFiles` or `credentials.allowedEnvironment`.
Thus a person who can create an object cannot read other files of the host.

All integrations of a node can use all permitted credentials. Give the permission to create integrations only to persons whom you trust.

## What happens when you delete an integration

| `deletionPolicy` | Result |
|---|---|
| `Retain` (default) | The object goes away immediately. Its records stay at the provider |
| `Delete` | kudurru first deletes its own records at the provider, then the object |

With `Delete`, the object stays in the state `Terminating` until the cleanup is complete.
It needs the provider, the credential and a valid license. [Delete an integration](../deploy/integrations.md#delete-an-integration) explains what to do if it stops.

## Limits

- One provider account gets 1,000 requests in 5 minutes at most. When this budget is empty, kudurru waits.
- One destination can have 10,000 records.
- After the 30-day period of an expired license, integrations stop. The records at the provider stay as they are.

Engineering detail: [Background integrations](../../dev-docs/architecture/integrations.md).
