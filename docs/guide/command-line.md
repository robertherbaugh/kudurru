# Use the command line

The program `kudurru` is the server and also a client for the API.
This page shows how to connect to a server and which commands do the usual tasks.
The [command reference](../../docs-site/content/reference/cli.md) has all commands and options.

**Before you start**

- You have the `kudurru` program from a [release](../deploy/release-artifacts.md), a Linux package or the container image.
- You have an account or an [API token](dashboard/access.md#make-an-api-token).

## Where a command runs

| Kind | Where you run it | Examples |
|---|---|---|
| Client commands | On each computer that can reach the API | `get`, `apply`, `logs`, `query`, `settings` |
| Host commands | On the host of the node | `serve`, `health`, `doctor`, `admin`, `license status` |

In Docker, run a host command in the container:

```sh
docker exec kudurru kudurru health --ready
```

The container can also run the client commands. [Sign in there](../deploy/devices.md#sign-in-for-the-commands) first.

## Connect to a server

1. Sign in with a local account:

   ```sh
   kudurru login --server https://dns.example.net:8080 --username admin
   ```

2. Enter the password.
3. Test the connection:

   ```sh
   kudurru nodes
   ```

The command makes an API token and keeps it for the next commands. It uses the keyring of your system, or a file that only you can read.
The token has no end date, unless you add `--token-expires-in 720h` or the server has a maximum.

| Situation | What to use |
|---|---|
| Your account has an authenticator | Add `--totp`. The command asks for the code. |
| You have a token | `kudurru login --server <url> --token-stdin < token.txt` |
| The server has a self-signed certificate | Add `--ca-file api.crt`. On the host, the file is `keys/api.crt` in the data directory. |
| A script or CI job | Set `KUDURRU_SERVER` and `KUDURRU_TOKEN`. Do not use `login`. |

CAUTION: `--insecure-skip-tls-verify` does not check the certificate. Another computer can then read your password. Use it only for a test.

`login` does one attempt only. If you get no answer, look for a new token in the dashboard before you try again.

<a id="sign-in-with-single-sign-on"></a>

### Use single sign-on

You can sign in through a browser if the node has SQLite storage and a [sign-in provider](dashboard/identity.md#sign-in-providers).

An administrator prepares the provider one time:

1. Register a public client with PKCE (S256) at the provider.
2. Add the redirect URLs `http://127.0.0.1:8000/callback` and `http://127.0.0.1:18000/callback` to it.
3. Set its client ID in `cliClientID` of the provider in kudurru.

Then sign in:

```sh
kudurru login --server https://dns.example.net:8080 --provider corp
```

On a computer without a browser, add `--device`. Open the address from the output on a different device and enter the code there.

CAUTION: Approve only a code that you requested yourself. Compare the code with the text in the terminal.

The command keeps the ID token of the provider. When this token expires, sign in again.
The server and the provider must have certificates that your computer trusts. For a private authority, use `--ca-file` and `--oidc-ca-file`.

### Use more than one server

Each `login` makes a context with the name of the server. Use `--name` to give it a different name.

```sh
kudurru config get-contexts
kudurru config use-context home
kudurru --context office nodes
kudurru logout office --remove
```

`logout` removes the token from your computer. To make the token invalid, revoke it in the dashboard.

## Do usual tasks

| Task | Command |
|---|---|
| Stop blocking for 5 minutes | `kudurru blocking disable 5m` |
| Start blocking again | `kudurru blocking enable` |
| Test a name for one client | `kudurru query ads.example.net --client 192.168.1.23` |
| Show the queries of a client | `kudurru logs --client 192.168.1.23 --limit 100` |
| Follow the blocked queries | `kudurru logs --status-class blocked --follow` |
| Show the most frequent blocked names | `kudurru stats top --dim domains --blocked` |
| Clear the cache | `kudurru cache flush` |
| Make a link for a [laptop](devices/README.md) | `kudurru devices add` |
| Show the laptops with the agent | `kudurru devices list` |
| Change a setting | `kudurru settings set cache.maxEntries=200000` |
| Set the default value again | `kudurru settings set cache.maxEntries-` |
| Send a request to any API path | `kudurru api GET /stats/summary` |

Add `-o json` or `-o yaml` for output that a program can read.

## Change objects with files

Zones, records, block lists, client groups and policies use the same YAML as in Kubernetes.

1. Write the object in a file, for example `kids.yaml`:

   ```yaml
   apiVersion: kudurru.io/v1alpha1
   kind: ClientGroup
   metadata:
     name: kids
     namespace: default
   spec:
     clients:
       - cidr: 10.0.20.0/24
         name: Kids VLAN
   ```

2. Send it to the server:

   ```sh
   kudurru apply -f kids.yaml
   ```

3. Check the result:

   ```sh
   kudurru describe clientgroup kids
   ```

| Task | Command |
|---|---|
| List objects | `kudurru get policies` |
| Show one object as YAML | `kudurru get policy kids -o yaml` |
| Apply all files in a directory | `kudurru apply -f objects/ -R` |
| Delete an object | `kudurru delete clientgroup kids` |
| Print all objects | `kudurru export` |

The folder `deploy/kustomize/samples` in the repository has an example for each kind.

| Error | Meaning |
|---|---|
| `managed_by` | A file, Kubernetes or an integration owns the object. [Change it there](concepts.md#who-can-change-an-object). |
| `license_required` | The change needs a [license key](dashboard/license.md), for example a second policy. |

## Use Kubernetes directly

`get`, `apply`, `delete` and `describe` can use the Kubernetes API instead of the kudurru API:

```sh
kudurru --transport kubernetes --context lab -n dns get zones
```

Here, `--context` is a context from your kubeconfig, and Kubernetes RBAC decides what you can do.
Other commands need the kudurru API. Do not combine this mode with `--server`, `--token` or `--ca-file`.
A command stops with an error after 30 seconds. `--request-timeout` permits 5 minutes at most.

## Find other commands

| Task | Page |
|---|---|
| Back up and restore | [Back up and restore](maintenance.md) |
| Manage users and programs | [Users and sign-in](dashboard/identity.md#use-the-command-line) |
| Add, approve and revoke laptops | [Managed devices](../deploy/devices.md) |
| Manage an SQLite cluster | [SQLite cluster](../deploy/sqlite-cluster.md) |
| Manage TSIG keys | [TSIG keys](../deploy/tsig-keys.md) |
| Run integrations | [Integrations](../deploy/integrations.md) |

`kudurru <command> --help` shows the options. `kudurru completion bash` prints a script for shell completion.
