---
title: Automate with the API and CLI
linkTitle: API and automation
audience: API user
description: Sign in and use tokens in scripts.
weight: 40
---

The dashboard, the `kudurru` command line and your scripts use the same REST API.
Objects have the same YAML format for `kudurru apply` and `kubectl apply`.

## Start with the command line

1. Sign in. The command saves the server and a token:

   ```sh
   kudurru login --server https://dns.example:8080 --username admin
   ```

2. Read your objects:

   ```sh
   kudurru get zones
   kudurru get policies -A -o yaml
   ```

3. Test the answer for one client:

   ```sh
   kudurru query ads.example.net --client 192.168.1.23
   ```

For a self-signed certificate, add `--ca-file`. In a test network only, use `--insecure-skip-tls-verify`.
[Use the command line](/guide/command-line/) has the daily commands and the sign-in with a provider.

## Use a token in a script

1. Create one token for each job, with an expiry: [Your account and tokens](/guide/dashboard/access/).
2. Give the job only the role that it needs, for example `zone-admin` for one zone: [Role bindings](/deploy/rolebindings/).
3. Set the server and the token in the environment:

   ```sh
   export KUDURRU_SERVER=https://dns.example:8080
   export KUDURRU_TOKEN="$(cat token.txt)"
   kudurru apply -f objects/ -R
   ```

Without the command line, send the token as `Authorization: Bearer <token>`.
`kudurru api GET /stats/summary` sends any request with your saved sign-in.

## Reference

- [REST API](/reference/api/): authentication, errors and lists of results
- [API contracts](/deploy/api-contracts/): when a script can send a request again
- [CLI commands](/reference/cli/) and [Kubernetes objects](/reference/crds/)
