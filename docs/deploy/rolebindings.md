# Role bindings

A role binding gives a [role](../guide/concepts.md#roles) to users, groups or service accounts.
Nobody except the first administrator has access without a role binding.

**Before you start:** You need the role Admin and a [license key](../guide/dashboard/license.md) that includes roles.

<a id="give-a-role"></a>

## Give a role in the dashboard

1. Open **System** > **Access** and click the tab **Identity**.
2. Click **New role binding** in **Role bindings**.
3. Enter a name and a namespace, and select the role.
4. Select the scope.
5. Select the kind of subject and enter its name.
6. Click **Create**.

| Subject | Name |
|---|---|
| User | A local user name, or `<provider>:<name>` for single sign-on, for example `corp:alice@example.com` |
| Group | A local group, or `<provider>:<group>`, for example `corp:network-team` |
| Service account | The name and the namespace of the account |

CAUTION: At some providers, users can change their own user name. There, a person could take the name in a binding.
Use groups, or set `claimMappings.username.claim: sub` for the provider.

## Select a scope

| Scope | The role applies to |
|---|---|
| **Everything** | The full cluster |
| **One zone** | One zone and its records |
| **A zone group** | Each zone with the label `kudurru.io/zonegroup: <group>`, and its records |

Use a zone scope with the role Zone admin. Only an administrator of the full cluster can change the label of a zone.
If you remove the label, the subjects immediately lose access to the zone.

NOTE: On Kubernetes, change the label with the tool that owns the zone.
If you change it through kudurru, kudurru takes over the zone and removes the fields that only `kubectl` or the GitOps tool set.

## Use the command line

These commands need a node with SQLite storage. In a cluster, send them to the primary.
Write the binding in a file:

```yaml
apiVersion: kudurru.io/v1alpha1
kind: RoleBinding
metadata:
  name: operators
  namespace: default
spec:
  role: operator
  subjects:
    - kind: Group
      name: "corp:network-team"
```

```sh
kudurru iam rolebindings create -f operators.yaml
kudurru iam rolebindings list
kudurru iam rolebindings get default operators -o yaml
```

To change or delete a binding, use the `uid` and the `resourceVersion` from the output of `get`:

```sh
kudurru iam rolebindings replace default operators -f operators.yaml \
  --uid 'UID' --resource-version 'VERSION'
kudurru iam rolebindings delete default operators \
  --uid 'UID' --resource-version 'VERSION'
```

If somebody changed the binding after you read it, the command stops with a conflict. Read it again.
Remove `uid`, `resourceVersion`, `status` and the other server fields from a file that you made with `get`.

## Use the configuration file

You can also put bindings in `kudurru.yaml`. Restart the node after each change.

```yaml
rbac:
  bindings:
    - role: zone-admin
      scope: {kind: zone, name: home-arpa}
      subjects:
        - {kind: User, name: "corp:alice@example.com"}
```

The dashboard and the command line cannot change these bindings.

## Kubernetes

Use `RoleBinding` objects of `kudurru.io/v1alpha1` with `kubectl` or your GitOps tool.
The commands `create`, `replace` and `delete` answer `503` there. `list` and `get` work.

kudurru keeps a record of removed bindings in the Secret `kudurru-grant-floors` in its namespace.
The record stops old sessions from getting a role back.

CAUTION: Do not edit or delete this Secret. After a restart without it, an old session can get a removed role again.

- Include the Secret in the backup of the namespace. `helm uninstall` does not remove it.
- If a pod cannot read the Secret after a start, it refuses the roles of existing sessions and tokens until it can.
- If you remove a binding while no pod runs, kudurru makes no record. The old sessions then end after `auth.session.lifetime`.

## What happens when you remove a role

The subjects lose the role immediately, also in open sessions and for personal API tokens.
If you give the role again, those sessions and tokens do not get it back. The users must sign in again and make new tokens.

## Check the result

The person signs in and opens **System** > **Access**. **Signed in as** shows the role.
If a binding has no effect, [Troubleshooting](../guide/troubleshooting.md#start-and-sign-in) has the causes.
