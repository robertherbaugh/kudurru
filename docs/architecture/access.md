# Access: sign-in, tokens and roles

This page explains how kudurru finds out who sends a request to the API, and how it permits or refuses the request.
DNS queries do not use this process. A [client policy](policies-and-blocking.md) controls DNS.

The dashboard and the CLI use the same API on port 8080. The same rules apply to both.

## Who can use the API

| Identity | How it proves who it is | Typical use |
|---|---|---|
| User | A password, or an OIDC identity provider | A person in the dashboard |
| Service account | An API token that starts with `kdr_` | A script or a program |
| Kubernetes service account | A projected token for the audience `kudurru` | A job in the cluster. Kubernetes store only |
| Local administrator | The admin socket on the host | `kudurru admin`, when you cannot sign in |
| Node | A token that comes from the shared encryption key | A different kudurru node or the edge |

An OIDC provider and roles other than the built-in administrator need a [license key](licensing.md).

A [managed device](devices.md) is not in this table. Its credential opens DNS and the functions of the agent, but not this API.

## What happens to a request

```mermaid
flowchart LR
    R["Request"] --> A{"Who is it?"}
    A -- "no credential or<br/>wrong credential" --> E1["401"]
    A -- "known identity" --> T{"Does the scope of<br/>the token permit it?"}
    T -- "no" --> E2["403"]
    T -- "yes, or no token" --> B{"Does a role<br/>permit it?"}
    B -- "no" --> E2
    B -- "yes" --> D["Do the action"]
    D --> L["Write a change<br/>to the audit trail"]
```

1. kudurru reads one credential. A wrong token gets `401` immediately. kudurru does not try a different one.
   A session that is over counts as no credential, so the sign-in page continues to work.
2. Each action needs one or more permissions, for example `zones.write`.
3. An API token can have scopes. A scope can only remove permissions from the owner of the token. It cannot add them.
4. A role must grant the permission for all of kudurru, for the zone or for the zone group.
5. A refusal is `403`. The answer names the missing permission, and the audit trail records the refusal.

## Sign-in with a password

The first start creates the user `admin`. If you do not configure a password, kudurru generates one,
prints it once and asks for a new one at the first sign-in.

kudurru locks further attempts after too many failures:

| Failures | Lock |
|---|---|
| 5 in 5 minutes from one address (IPv6: one /64 network) | 5 minutes for this address |
| 10 in 15 minutes for one user name | 15 minutes for this name |

The members of a SQLite cluster and the replicas on Kubernetes share these counters. Static twins do not.
On SQLite, a user can also add a second factor (an authenticator code).

## Sign-in with an identity provider

1. The browser goes to the OIDC provider, for example Keycloak or Google. The password never comes to kudurru.
2. The provider sends the browser back with a code that is valid once.
3. kudurru exchanges the code for a signed token and checks it.
4. kudurru takes the user name and the groups from the token. A prefix keeps the names of different providers apart.
5. The role bindings for the user and the groups decide what the person can do.

The sign-in must finish in 10 minutes. kudurru does not keep the tokens of the provider.

## Sessions

After the sign-in, the browser has an encrypted cookie. JavaScript cannot read it.
A session ends after 12 hours at most, or when the idle time of 30 minutes is over. You can change both values.

| | SQLite | Kubernetes |
|---|---|---|
| Where the session is | In the store and in the cookie | In the cookie, with a record in the store |
| Start of the idle time | The sign-in. Activity does not extend the session | The last activity |
| See and end one session | Yes | Yes |
| Groups of an OIDC user | From the sign-in | From the sign-in |
| Removal of a role binding | Applies to open sessions | Applies to open sessions |

A cookie without its record in the store does not work. Thus you can end a session before its time is over.
kudurru also keeps an account for each person who signs in through a provider. If you disable the account, its sessions and tokens stop.

If you change the groups at the provider, the user must sign in again.
All nodes use the same encryption key. Thus a session works on each node.

## Roles

| Role | Permissions |
|---|---|
| `viewer` | Read zones, lists, policies, clients, statistics and settings. Not the query log. See and remove only their own managed devices |
| `auditor` | `viewer`, and read and export the query log and the audit trail. Read the list of managed devices |
| `operator` | `viewer`, the query log, and change records, lists, groups, policies and managed devices. Turn blocking off and answer access requests |
| `zone-admin` | All actions on one zone or one zone group. See and remove only their own managed devices |
| `admin` | All actions |

A role binding gives one role to a user, a group or a service account.
All identities except the built-in administrator, the admin socket and the nodes start without permissions.

A zone group is the label `kudurru.io/zonegroup` on a zone. A person who can change this label can change who has access.
For this reason, the API permits the change only with `zones.write` for all of kudurru.

[Users and roles](../guide/dashboard/identity.md) and [role bindings](../deploy/rolebindings.md) give the steps.

### Kubernetes RBAC

For a Kubernetes service account, kudurru also asks the Kubernetes API if its RBAC permits the action.
One permission is sufficient: a kudurru role binding or Kubernetes RBAC.
The token must have a lifetime of 10 minutes or less. A deleted account can thus work for 10 minutes at most.
Read [Kubernetes service accounts](../deploy/kubernetes-service-account-auth.md).

By default, kudurru writes to the Kubernetes API with its own account.
With [impersonation](../deploy/helm.md), it writes as the person who sent the request.

CAUTION: Impersonation gives kudurru rights that are equal to a cluster administrator.
If an attacker controls a kudurru pod, the attacker controls the cluster.

## Trust between nodes

Nodes and the edge talk to each other on port 8082. The connection always uses TLS and a token.
By default, each node calculates the certificate authority and the token from `KUDURRU_ENCRYPTION_KEY`.
All nodes must thus have the same key, and you do not need more secrets.

- A node with this token can read, but it cannot change the configuration.
- The members of a SQLite cluster also have their own certificates. An invitation adds a member.
- A person who knows the encryption key can read data from each node. Protect it as you protect the administrator password.

Permit port 8082 only between the nodes and the edge. [Ports and secrets](../deploy/ports-and-secrets.md) lists all connections.

Engineering detail: [Access: sign-in, tokens and RBAC](../../dev-docs/architecture/access.md).
