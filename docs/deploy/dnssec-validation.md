# DNSSEC validation

DNSSEC signatures show that nobody changed a DNS answer on the way. kudurru can check them.
This page explains how to turn on the check, and how to handle a zone with wrong signatures.

| Group mode | Default | Setting |
|---|---|---|
| **Recursive** | On | `upstreams.recursion.dnssec` |
| **Forward** | Off | `dnssec.enabled` |

The two modes have separate trust anchors and exceptions. You need the `admin` role to change them, but no license key.

## Turn on validation for forwarded answers

The upstream must send DNSSEC data over UDP and TCP. Then turn on **System** > **Settings** > **Expert** > **DNSSEC** > **Validate DNSSEC**, or use the command:

```sh
kudurru settings set dnssec.enabled=true
```

A forward zone can have its own value in **DNSSEC validation**. See [Create a forward zone](../guide/dashboard/zones.md#create-a-forward-zone).

**Check the result**

```sh
dig @192.168.1.2 example.com A +dnssec
```

The flags of the answer contain `ad`. The [query log](../guide/dashboard/query-log.md) also shows the DNSSEC state.

## What clients get

| Upstream answer | Answer to the client |
|---|---|
| Correct signature | The data. A client that asks for DNSSEC gets the AD bit. |
| Zone without signatures | The data, without the AD bit |
| Wrong, expired or missing signature | SERVFAIL with an extended DNS error |
| Client sets the CD bit | The data without a check, without the AD bit |

kudurru never trusts the AD bit of an upstream. If kudurru changes an answer, for example with a [rewrite](response-processing.md), it removes the AD bit.

## Trust anchors

A trust anchor is the key at which a check starts. By default, kudurru uses the root anchors of IANA with the key tags 20326 and 38696.
A software upgrade brings new root anchors. Recursive groups on SQLite can also [update the root anchors themselves](managed-root-anchors.md).

For a private signed zone, add a DS or DNSKEY record to `dnssec.trustAnchors`. The limit is 64 records.
If you set `dnssec.useBuiltinAnchors` to `false`, only your records apply, and you must have one at least.

CAUTION: Keep the built-in anchors if the node also resolves public names. Without them, validation of public names fails.

To change the key of a private zone:

1. Get the new record on a trusted path, not from the resolver that you configure. Check the zone, algorithm and digest.
2. Add the new anchor. Keep the old one.
3. Change the key on the server that signs the zone.
4. Query some names through every node, and check the DNSSEC state in the query log.
5. Wait until the old key is out of all caches, then remove the old anchor.

If the check fails, put back the last correct anchors. Do not put back a key that is not secret any more.

## Temporary exceptions

Use an exception, a negative trust anchor, when the owner of a domain made an error and repairs it.
The exception applies to the domain and all names below it. An alias to a different domain still needs a correct signature.

```yaml
dnssec:
  enabled: true
  negativeTrustAnchors:
    - domain: broken.example.
      reason: "Expired signatures; the owner repairs the zone"
      expiresAt: "2026-10-15T12:00:00Z"
```

- Each exception needs a reason and an end time in UTC, 7 days away at most.
- You can have 128 exceptions, with one for each domain.
- After the end time, kudurru checks the domain again. A restart or restore does not extend the time.
- Answers under an exception never have the AD bit.

Remove the exception after the repair, then query the domain again.

### Recursive exceptions

The settings in `dnssec` do not apply to recursive groups. Use the separate list with the same rules:

```yaml
upstreams:
  recursion:
    negativeTrustAnchors:
      - domain: broken.example.
        reason: "Expired signatures; the owner repairs the zone"
        expiresAt: "2026-10-31T12:00:00Z"
```

## If validation fails

1. Read the extended DNS error in the answer or in the query log. [Read DNSSEC failures](../guide/dashboard/upstreams.md#read-dnssec-failures) explains it.
2. Check the clock of the node. Signatures have a start time and an end time.
3. Check that the upstream sends DNSSEC data over UDP and TCP.
4. For a recursive group, check that the firewall permits UDP and TCP port 53 to the internet.

A longer cache time does not repair a wrong signature. The cache never extends a signature.
