# VRRP keys

keepalived signs its VRRP messages with a key, so that only your hosts can take a virtual IP address (VIP).
Use one shared key for all VIPs, or one key for each VIP. Each VIP has a VRID, a number from 1 to 255.

All hosts that share a VIP must have the same key for it.

## Helm: one shared key

By default, the chart generates one key and keeps it in a Secret.
To use your own Secret, put the key in the field `vrrp-hmac` and give the name of the Secret in `vip.keepalived.existingSecret`.

## Helm: one key for each VIP

1. Generate a key for each VIP:

   ```sh
   umask 077
   openssl rand -hex 16 > vrrp-53.key
   openssl rand -hex 16 > vrrp-54.key
   ```

2. Create the Secrets in the namespace of the release:

   ```sh
   kubectl -n kudurru-system create secret generic vrrp-auth-53 --from-file=hmac=vrrp-53.key
   kubectl -n kudurru-system create secret generic vrrp-auth-54 --from-file=hmac=vrrp-54.key
   ```

3. Name them in the values:

   ```yaml
   edge:
     enabled: true
   vip:
     provider: keepalived
     keepalived:
       interface: eth0
       vips:
         - {name: dns-a, address: 10.0.0.53/24, vrid: 53}
         - {name: dns-b, address: 10.0.0.54/24, vrid: 54}
       hmacKeySecrets:
         - {vrid: 53, secretName: vrrp-auth-53, key: hmac}
         - {vrid: 54, secretName: vrrp-auth-54, key: hmac}
   ```

4. Remove `vip.keepalived.existingSecret` and `vip.keepalived.hmacSecret` from the values.
5. Apply the values as described in [Change a key](#change-a-key).

The list must name the VRID of each VIP one time. Otherwise the chart refuses to render.
A key file has 1 to 4096 bytes. If a Secret or its field is missing, the pod does not start.

A custom keepalived image needs a shell with `timeout`, `head`, `wc` and `chmod`, because a small container copies the keys at the start.

## Compose

`--hmac-key-file=/run/secrets/vrrp_hmac` gives all VIPs one key. For one key for each VIP, use the text `{vrid}` in the path:

```text
--hmac-key-file=/run/secrets/vrrp_hmac_{vrid}
```

Then mount `/run/secrets/vrrp_hmac_53` and `/run/secrets/vrrp_hmac_54` on each host.
The files must belong to root and have mode 0600. If a file is missing, the supervisor does not start.

## Change a key

CAUTION: Hosts with different keys do not accept the messages of each other. Two hosts can then use the same VIP at the same time.
Plan a time without DNS on the VIP.

1. Stop keepalived on all hosts of the VIP. On Kubernetes, delete the edge DaemonSet pods in one step, not one after the other.
2. Put the new key on all hosts, or update the Secrets and the values.
3. Start keepalived on all hosts.
4. Check that one host only holds each VIP: open [Nodes](../guide/dashboard/nodes.md) and read the panel **Edge**.
5. Delete the old key.

A change of the content of a Secret has no effect on pods that run. They read the key only at the start.
