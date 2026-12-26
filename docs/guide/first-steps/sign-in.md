# Sign in

Open the dashboard with the password from the previous step. Then set your own password.

<a id="open-the-dashboard"></a>

## 1. Open the dashboard

1. Open `https://<host>:8080/` in a browser. Replace `<host>` with the address of your node.
2. Accept the certificate warning. A new node makes its own certificate, and browsers do not know it.
3. Enter `admin` in **Username**.
4. Enter the text from `secrets/admin_password` in **Password**.
5. Leave **Authenticator code** empty.
6. Click **Sign in**.

![The sign-in page with Username, Password and Authenticator code fields and the Sign in button.](../images/signin.png)

*Figure 1. The sign-in page.*

A new node has no single sign-on buttons.

## 2. Set your own password

1. Click the key icon at the top right.
2. Enter the **Current password**.
3. Enter a **New password** with 8 characters or more.
4. Enter it again in **Confirm password**.
5. Click **Change password**.

![The Change password dialog with the current password and the two new password fields.](../images/change-password.png)

*Figure 2. Set a new password.*

kudurru uses `secrets/admin_password` only for the first start. A later change of the file has no effect.

## Check the result

The dashboard opens. It shows zero queries until a client uses the node.

- To remove the certificate warning, set your own [certificate](../../../docs-site/content/reference/configuration.md#listeners.api.tls.certFile) and key.
- If you started kudurru without a password file, read the password in the log: `docker logs kudurru`.
- If you lost the password, [set a new one on the host](../maintenance.md#recover-a-lost-admin-password).

Next, [connect a client](connect.md).
