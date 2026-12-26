# API contracts for scripts

This page explains the answers that a script must handle correctly.
The [REST API reference](/reference/api/) has the authentication, the error format and all routes.

## Two rules

- Send a request again only when this page says so. After any other refusal, read the current state first.
- Set a client timeout of 5 minutes for a large `POST /apply`. `kudurru apply` and `kudurru restore` do this.

## Apply several objects

`POST /api/v1/apply` accepts YAML documents or JSON objects. HTTP 200 does not mean that all documents were successful.
Read each item:

```json
{
  "items": [
    {"kind":"ClientGroup","namespace":"default","name":"new","result":"created","resourceVersion":"42"},
    {"kind":"ClientGroup","namespace":"default","name":"owned","result":"error","error":"object is managed elsewhere","errorKey":"managed_by","hint":"file:objects.d/groups.yaml"}
  ],
  "took_ms": 1.2
}
```

- `result` is `created`, `updated`, `unchanged` or `error`. The items have the order of your documents.
- A failed document does not undo the documents before it.
- With `managed_by`, `hint` names the owner of the object. Change the object there.
- `kudurru apply` prints all results and exits with an error when one document failed.

On SQLite, an item with `errorKey` `unavailable` was not applied:

| Error text | What to do |
|---|---|
| `current writable serving generation unavailable` | Send the request again after some seconds. |
| `another change was committed on this node while the request ran` | Read the current state, then send the file again. Items from the first request show `unchanged`. |
| `the request's lifetime ended before this item was reached` | Send the file again, or divide it. |

Send large requests one after the other, and send them to the primary of a cluster.
`POST /api/v1/{kind}:batchDelete` has the same rules. It reports the names in `processed.success` and `processed.errors`.

<a id="commands-refused-because-the-node-published-meanwhile"></a>

## 503 answers of a SQLite node

| Key | Meaning | What to do |
|---|---|---|
| `generation_pending` | The node still publishes an earlier change. Nothing was applied. | Wait for the time in `Retry-After`, then send the request again. |
| `unavailable` with `Retry-After`, on an `/objects` route | Nothing was applied. | Send the request again. |
| `unavailable` without `Retry-After`, on an `/objects` route | Nothing was applied, but the state changed after you read it. | Read the state again, then decide. |
| `unavailable` on a route for sign-in or the cluster | The message says if a part was applied. | Read the message. Do not repeat the command automatically. |
| `primary_required` | This node is a follower. Nothing was changed. | Send the request to the primary that the message names. |
| `completion_unknown` | The follower does not know if the primary applied the change. | Read the object before you decide. |
| `cluster_fenced` | This node was the primary and found a newer one. | Use the new primary. |
| `cluster_conflict` | The cluster has conflicting promotions or different data. | [Recover the cluster](sqlite-join.md#recover-from-conflicting-promotions). |

Do not repeat the last four in a loop. [What works where](capabilities.md) lists all refusals.

### Ask a follower first

`GET /api/v1/cluster` shows what a follower accepts:

```json
{
  "role": "follower",
  "primary": "node-a",
  "primaryRequired": true,
  "forwardedOperations": ["apply", "createObject", "login", "setBlocking"],
  "localOperations": ["flushCache", "promoteCluster", "purgeQuerylog"]
}
```

The example is shorter than the real answer. The names are the `operationId` values of the OpenAPI document.
If `primaryRequired` is `true`, a change that is in neither list gets `primary_required`.

## Change an object safely

Send the `resourceVersion` that you read as `If-Match`. If the object changed after that, the answer is HTTP 412.
For zone options, the CLI does this for you:

```sh
kudurru zones options get home -o yaml > home-options.yaml
kudurru zones options set home -f home-options.yaml
```

Edit `spec` in the file between the two commands, and keep `resourceVersion`.

CAUTION: `set` replaces all options. A field that is not in the file gets its default value.

## Settings

`GET /api/v1/settings` returns a wrapper with the values in `settings`. `PATCH /api/v1/settings` accepts only the keys that you change:

```sh
kudurru api PATCH /settings --data '{"control":{"blockedQTypes":["A","ANY"]}}'
```

```json
{
  "scope": "cluster",
  "settings": {"control":{"blockedQTypes":["A","ANY"]}},
  "changed": ["control.blockedQTypes"],
  "persisted": true
}
```

- If `persisted` is `false`, the change is lost at the next restart.
- `restartRequired` lists the keys that need a restart.
- You cannot write host-only keys. Secrets do not appear in the answer.
- DNS can use the old value for a short time after the answer. Read the settings again before you test.

## Live queries

`GET /api/v1/queries/stream` is a stream of Server-Sent Events. Each `query` event has one row, with the same fields as `/api/v1/queries`:

```text
id: 11
event: query
data: {"id":11,"ts":"2026-10-31T12:00:00Z","node":"node-a","proto":"udp","client":{"ip":"192.0.2.4"},"domain":"blocked.example","qtype":"A","status":"blocked_list","status_class":"blocked","rcode":"NOERROR","reply":{"type":"none"},"dnssec":"unknown","flags":{}}
```

- To continue after a disconnect, send the last `id` as `Last-Event-ID`. Use the same filters.
- Do not read a meaning in the `id`. In a cluster, it is not a number.
- The node keeps only the newest events. After a long disconnect, some are missing.
- A cluster also sends `scope` events. They show which nodes answer.

`kudurru logs --follow -o json` prints one JSON row on each line.
