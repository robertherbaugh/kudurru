---
title: REST API reference
linkTitle: REST API
description: "Authentication, answers, errors, lists and streams of the REST API at /api/v1."
weight: 40
hideChildren: true
---

The dashboard, the command line and your scripts use the same API below `/api/v1`.

| You need | Open |
|---|---|
| Each route and its permission | [Endpoint index](endpoints.md) |
| The fields of a request or an answer | [API explorer](explorer.md), also at `/api/v1/docs` on your node |
| A document to generate a client | [`openapi.json`](/reference/api/openapi.json) (OpenAPI 3.1) or [`openapi-3.0.json`](https://github.com/robertherbaugh/kudurru/blob/main/api/openapi-3.0.json) |
| Rules for retries and results of many objects | [API contracts](/deploy/api-contracts/) |

## Authentication

| Credential | How to send it | Use |
|---|---|---|
| API token `kdr_<id>_<secret>` | `Authorization: Bearer <token>` | Scripts and CI |
| OIDC ID token | `Authorization: Bearer <token>` | Workloads with an OIDC identity |
| Kubernetes ServiceAccount token | `Authorization: Bearer <token>` | [Workloads in the cluster](/deploy/kubernetes-service-account-auth/) |
| Session cookie | From `POST /api/v1/auth/login`. A change also needs the header `X-Kudurru-CSRF`. | The dashboard |

Create a token in the dashboard, see [Your account and tokens](/guide/dashboard/access/). kudurru stores only its hash.
Each route needs one permission, which comes from a [role](/deploy/rolebindings/). A 403 answer names it in `error.missing`.

CAUTION: Give `settings.write` only to administrators whom you trust.
With it, a person can make the kudurru server send requests to any address in your network, through the migration preview.

## Example

```sh
curl -H "Authorization: Bearer $KUDURRU_TOKEN" https://dns.example:8080/api/v1/stats/summary
kudurru api GET /stats/summary      # the same request with the saved sign-in
```

## Answers

- **Objects:** the routes `/objects/{kind}` and `/apply` use the same YAML and JSON as `kudurru apply` and `kubectl apply`.
- **Lists:** `{items, continue, took_ms}`. To get the next page, send the value of `continue` and the same `limit`.
- **Changes:** send the `resourceVersion` as `If-Match`. If the object changed, the answer is HTTP 412.
- **Owners:** the API does not change an object that a file, an integration or Kubernetes owns. The answer is `managed_by`.
- **Query stream:** `GET /api/v1/queries/stream` sends [live queries](/deploy/api-contracts/#live-queries).

## Errors

An error is `{error: {key, message, hint}, took_ms}`. Use `key` in a script, because the message can change.

| Key | Meaning |
|---|---|
| `invalid`, `unprocessable` | The request or the object is wrong. The message names the field. |
| `unauthenticated`, `forbidden`, `csrf` | The credential is missing or has no permission. |
| `license_required` | You need a license key for this function. |
| `not_found`, `conflict`, `precondition_failed` | The object does not exist or changed. |
| `managed_by` | A different source owns the object. The hint names it. |
| `zone_not_empty`, `default_zone` | You cannot delete a zone with records or the root zone. `DELETE /api/v1/zones/{zone}` also deletes the records. |
| `host_only`, `env_locked` | You must change the value in the configuration of the node. |
| `read_only` | The node uses static files. Edit the files on each node. |
| `rate_limited`, `too_large` | Send fewer or smaller requests. |
| `unavailable`, `generation_pending`, `primary_required` | See [503 answers](/deploy/api-contracts/#503-answers-of-a-sqlite-node). |
| `not_implemented`, `internal` | This node does not have the function, or it has a fault. Read the server log. |
