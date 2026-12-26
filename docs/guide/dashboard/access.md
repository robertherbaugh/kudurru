# Manage your account and tokens

Change your password, add an authenticator, end a session and make API tokens for programs.
To manage other people, read [Users and sign-in](identity.md).

**Before you start:** Every signed-in person can do these tasks for their own account.

## See your roles

1. Open **System** > **Access**.
2. Read **Signed in as**. It shows your account and your [roles](../concepts.md#roles).
3. Click **Permissions** to see each permission.

![Access on You and tokens with the account roles, the Authenticator and Browser sessions sections, and the token creation form.](../images/access.png)

*Figure 1. The tab You & tokens.*

## Change your password

1. Click the key icon at the top right.
2. Enter the **Current password**.
3. Enter a **New password** with 8 characters or more, and enter it again in **Confirm password**.
4. Click **Change password**.

kudurru signs out all other sessions of your account. Your API tokens continue to work.
If you use single sign-on, change the password at your sign-in provider.

<a id="use-an-authenticator"></a>

## Use an authenticator

An authenticator app shows a new code of 6 digits every 30 seconds.
kudurru then asks for the password and the code when you sign in.

This function is for local accounts on a node with SQLite storage. In a cluster, use the dashboard of the primary.
On Kubernetes, use the second factor of your sign-in provider.

1. Open **System** > **Access** and click **Set up authenticator**.
2. Enter the **Current password** and click **Next**.
3. Add an account in your app and enter the **Authenticator key** there.
4. Click **Next**.
5. Enter the **Current password again** and the code from the app in **New authenticator code**.
6. Click **Confirm authenticator**.

You have 5 minutes to complete these steps. If the app asks for values, use SHA1, 6 digits and 30 seconds.

kudurru signs out all your browser sessions. Sign in again with the password and the next code.
Your API tokens continue to work without a code.

| Task | What to do |
|---|---|
| Change to a new telephone or app | Click **Replace authenticator**. You need codes from the old app and the new app. |
| Stop using a code | Click **Disable authenticator**. Enter the password and a code. |
| You lost the authenticator | Ask an administrator to [remove it](identity.md#remove-an-authenticator). If you are the only administrator, [recover on the host](../maintenance.md#recover-a-lost-authenticator). |

<a id="see-and-end-your-browser-sessions"></a>

## End a browser session

**Browser sessions** lists the places where your account is signed in. A node with Kubernetes storage does not have this list.

1. Find the session. **Current session** is the browser that you use now.
2. Click the button in the column **Actions**. In a narrow window, scroll the table to the right.
3. Make sure that the dialog shows the correct session.
4. Click **Revoke selected session**.

A session also ends by itself:

| Installation | End of the session |
|---|---|
| Docker and Linux | 30 minutes after the sign-in, also while you use the dashboard |
| Kubernetes | After 30 minutes without activity, and always after 12 hours |

The settings [`auth.session.idleTimeout`](../../../docs-site/content/reference/configuration.md#auth.session.idleTimeout) (30 minutes) and `auth.session.lifetime` (12 hours) change these times.

<a id="api-tokens"></a>

## Make an API token

A token lets a program use the API without a password. It has your roles, or fewer.

1. Open **System** > **Access**.
2. Enter the purpose in **Description**, for example `home-assistant`.
3. Select the shortest practical time in **Expires in**.
4. If the program needs fewer permissions, select **Limit to role**. In **For**, you can select one zone or a zone group.
5. Click **Create token**.
6. Copy the token into the configuration of the program.

![The tab You and tokens after a token was made. A green message says that the token was created and gives the token text. The table shows the new token.](../images/access-token-created.png)

*Figure 2. The page shows the token one time.*

CAUTION: A token is a password. kudurru does not show it again. If you lose it, revoke it and make a new token.

Programs send the token in the header `Authorization: Bearer <token>`.
Use one token for each program. To stop a program, click **Revoke** in the row of its token.
For a program that must not depend on your account, use a [service account](identity.md#service-accounts).

## Check the result

Sign in again in a private browser window, or start the program with its new token.
After you revoke a token, the program gets the error `401`.

<a id="command-line-sign-in"></a>
<a id="external-accounts"></a>

## Related tasks

- [Sign in with the command line](../command-line.md#connect-to-a-server), also in a browser or with a device code
- [Manage accounts from single sign-on](identity.md#external-accounts)
