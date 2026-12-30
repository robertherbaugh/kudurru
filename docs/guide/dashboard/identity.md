# Manage users, programs and sign-in

Give people and programs an account and connect a single sign-on provider.
An account has no access before a [role binding](../../deploy/rolebindings.md) gives it a role.

**Before you start**

- You need the role Admin.
- Roles for other people and single sign-on need a [license key](license.md).
- In an SQLite cluster, use the dashboard of the primary.

Open **System** > **Access** and click the tab **Identity**.

![The Identity tab with the Identity management message, local users, external accounts, service accounts and role bindings.](../images/access-identity.png)

*Figure 1. The tab Identity.*

On Kubernetes, the dashboard changes only the [external accounts](#external-accounts). [Manage identity on Kubernetes](#manage-identity-on-kubernetes) shows what to use for the others.

## Local users

A local user signs in with a password that kudurru keeps.

1. Click **New user**.
2. Enter a **Username** and a **First password**.
3. Click **Create user**.
4. [Give the user a role](../../deploy/rolebindings.md#give-a-role).
5. Send the password to the user through a private channel. The user must change it at the first sign-in.

| Action | Effect on sessions and API tokens |
|---|---|
| **Edit…** the display name | None |
| **Edit…** the local groups | kudurru ends the sessions and deletes the tokens. |
| **Disable…** | kudurru ends the sessions and deletes the tokens. **Enable…** does not bring them back. |
| **Reset password…** | kudurru ends the sessions and revokes the tokens. The authenticator stays. |
| **Delete…** | kudurru deletes the account, its sessions and its tokens. A later account with the same name gets none of them. |

The first administrator, `admin`, is different. Change its password with [`kudurru admin`](../maintenance.md#recover-a-lost-admin-password) on the host.

<a id="remove-an-authenticator"></a>
<a id="remove-the-authenticator-of-a-different-person"></a>

### Remove an authenticator

Use this procedure when a person lost their authenticator.

1. Find the person in **Local users**.
2. Click **Recover authenticator…** in the column **Actions**. In a narrow window, scroll the table to the right.
3. Make sure that the dialog shows the correct account.
4. Click **Recover authenticator**.

kudurru ends the browser sessions. The person signs in with the password only and can set up a new authenticator.

## Service accounts

A service account is for a program. It has no password and uses API tokens.

1. Click **New service account** and enter a name, a namespace and a description.
2. [Give the account a role](../../deploy/rolebindings.md#give-a-role).
3. Click **New token…** in its row.
4. Enter a description and select the time and, if necessary, a role limit.
5. Copy the token into the secret store of the program before you click **Done**.

CAUTION: The dialog shows the token one time. kudurru cannot show it again.

If you signed in with an API token, the new token does not live longer than yours.
Click **Tokens…** to list and revoke the tokens. If you disable the account, kudurru deletes all of them.

<a id="single-sign-on"></a>

## Sign-in providers

kudurru accepts OpenID Connect providers, for example Google, Microsoft Entra ID, Keycloak, Authentik and Dex.

1. Register kudurru at the provider as a confidential client. Use this redirect URL and replace `corp` with your provider ID:

   ```text
   https://dns.example.net:8080/api/v1/auth/oidc/corp/callback
   ```

2. Put the client secret in a file that each node can read.
3. Add the provider and its origins to `kudurru.yaml`:

   ```yaml
   auth:
     providerResources:
       allowedOrigins: ["https://login.example.com"]
     identityProviders:
       - id: corp
         displayName: Company account
         issuer: https://login.example.com
         clientID: kudurru
         clientSecretFile: /run/secrets/oidc_client_secret
         redirectURL: https://dns.example.net:8080/api/v1/auth/oidc/corp/callback
   ```

4. Restart the node.
5. [Give a group of the provider a role](../../deploy/rolebindings.md#give-a-role).

The list `allowedOrigins` must contain each origin that the provider uses for its issuer, its keys and its tokens.
If one is missing, kudurru cannot connect to the provider and the button does not show.
A provider with a private certificate also needs `auth.providerResources.caFiles`.

People can also use this sign-in to [add their own laptop](../../deploy/devices-fleet.md#enroll-with-a-sign-in).

You can also click **New identity provider**. For that, permit the secret file in `credentials.allowedFiles`, or the variable in `credentials.allowedEnvironment`.
If you change or delete a provider, kudurru ends all sessions and tokens that came from it.

To permit single sign-on only, set `auth.localLogin` to `disabled`. The value `admins-only` permits the first administrator.
You cannot lock yourself out, because `kudurru admin` on the host always works.

## External accounts

**External accounts** lists the people who signed in through a provider. An account appears after the first sign-in.

| Action | Effect |
|---|---|
| **Disable account** | The person cannot sign in. kudurru ends the sessions and revokes the personal tokens. |
| **Enable account** | The person can sign in again. Old sessions and tokens stay invalid. |
| **Log out everywhere** | kudurru ends the sessions and revokes the personal tokens. The account stays active. |

The session at the provider itself continues.

## When a person leaves

1. Stop the account:
   - Single sign-on: disable the account at your provider. Then click **Disable account** in **External accounts**.
   - Local account: click **Disable…** in **Local users**.
2. [Revoke the laptops of this person](devices.md#when-a-person-leaves).

CAUTION: Step 1 does not stop the laptops of this person. Each [laptop with the agent](../devices/README.md) has its own key, and it uses your server until you revoke it.

## Use the command line

Each change needs the identifiers from a `list` or `get` command. Thus you change exactly the object that you read.

```sh
kudurru iam users create alice --display-name "Alice"
kudurru iam users list
kudurru iam users update alice --uid UID --resource-version VERSION --group operators
kudurru iam users reset-password alice --uid UID --resource-version VERSION
kudurru iam serviceaccounts get apps backup-robot -o yaml
kudurru iam serviceaccounts create-token apps backup-robot --uid UID --expires-in 720h
kudurru iam external-users list
kudurru iam external-users logout ACCOUNT --uid UID --revision REVISION
```

`--group` replaces the full list of groups.
The [command reference](../../../docs-site/content/reference/cli.md#kudurru-iam) has all commands for users, service accounts, providers and external accounts.

<a id="manage-identity-on-kubernetes"></a>

## Manage identity on Kubernetes

| Object | What to use |
|---|---|
| People | Your sign-in provider and role bindings. Set the provider in the Helm value `auth.oidc.providers`. To stop one person, use [**External accounts**](#external-accounts). |
| Service accounts, providers and role bindings | Objects of `kudurru.io/v1alpha1`, with `kubectl` or your GitOps tool |
| The first administrator | `kudurru admin` in a pod |
| Programs in the cluster | [Kubernetes ServiceAccount tokens](../../deploy/kubernetes-service-account-auth.md) |

## Limits and refusals

| What you see | Meaning |
|---|---|
| The dialog says that the object changed | Somebody changed it after you read it. Close the dialog and look at the new state. |
| **Outcome unknown** | The answer did not arrive. Read the list before you do the change again. |
| An action is gray | A file or another manager owns the object, your role does not permit the change, or the node is a follower. The tooltip gives the reason. |
| `503` on each delete, disable and sign-in | The cluster has reached its limit of approximately 4,000 sessions and revocation records. |

kudurru never removes a revocation record. Each delete, disable, group change, password reset and provider change can add one.
Do not create and delete one account for each job. Use one account again.

kudurru refuses sign-in for 5 minutes after 5 failures from one address, and for 15 minutes after 10 failures for one user name.

## Check the result

Sign in with the account in a private browser window. **You & tokens** shows its roles.
