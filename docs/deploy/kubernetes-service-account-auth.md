# Kubernetes ServiceAccount tokens for the API

A Job or controller in the cluster can call the kudurru API with its own ServiceAccount token.
You do not need to make or store a kudurru token.

**Before you start**

- kudurru uses the Kubernetes store.
- You can create role bindings or Kubernetes RBAC rules.
- Role bindings and Kubernetes RBAC give access only with a [license key](../guide/dashboard/license.md) that includes roles.

## 1. Mount a token for kudurru

kudurru accepts only tokens with the audience `kudurru` and a lifetime of 10 minutes at most.
The default token of a pod does not work. Add this volume to the pod template:

```yaml
spec:
  serviceAccountName: dns-automation
  automountServiceAccountToken: false
  containers:
    - name: automation
      # Keep the existing image and command.
      volumeMounts:
        - name: kudurru-api-token
          mountPath: /var/run/kudurru-credentials
          readOnly: true
  volumes:
    - name: kudurru-api-token
      projected:
        sources:
          - serviceAccountToken:
              path: token
              audience: kudurru
              expirationSeconds: 600
```

Mount the directory, not a `subPath`. Kubernetes does not renew a token in a `subPath`.
If the program also uses the Kubernetes API, keep its token for that API.

## 2. Give the account a role

```yaml
apiVersion: kudurru.io/v1alpha1
kind: RoleBinding
metadata:
  name: automation
  namespace: dns
spec:
  role: operator
  subjects:
    - kind: ServiceAccount
      name: dns-automation
      namespace: dns
```

Apply it with `kubectl apply -f binding.yaml`. Without a role, a valid token gives no access.

<a id="service-account-binding-names"></a>

CAUTION: The binding matches the name and the namespace only.
A Kubernetes account and a [kudurru service account](../guide/dashboard/identity.md#service-accounts) with the same name and namespace both get the role.
Use different names if they must have different access.

Kubernetes RBAC on `kudurru.io` resources also gives access. To remove access, check both the role bindings and Kubernetes RBAC.

## 3. Call the API

Read the token file again for each request, because Kubernetes replaces the token:

```sh
curl --cacert /path/to/ca.crt \
  -H "Authorization: Bearer $(cat /var/run/kudurru-credentials/token)" \
  https://<kudurru-service>:8080/api/v1/auth/me
```

The answer shows the account and its roles.

## Remove access

Remove the role binding and the RBAC rule. kudurru checks both on each request.

If you delete only the pod or the ServiceAccount, a token that already exists can work until it expires, 10 minutes at most.

## Errors

| What you see | Cause and action |
|---|---|
| `401` with a new token | The audience is wrong, or the lifetime is more than 600 seconds. Some clusters extend the lifetime. Change the volume or the policy of the issuer. |
| `401` after some minutes | The program keeps an old token. Read the file again for each request. |
| `403` | No role binding and no RBAC rule permits the action. |
| Failures while the Kubernetes API is down | kudurru cannot verify the token. Try again when the API is available. |

If a change gets no clear answer, read the object before you send the change again.
