#!/usr/bin/env bash
# The life of a managed device against the built binary in a container, with curl
# in place of the agent (dev-docs/device-agent.md 5 to 8):
#
#   1. kudurru starts as uid 65532 with a read-only root file system and no
#      capability, as in deploy/compose/single, and without a license key;
#   2. devices are turned on through the API; the listener starts by itself;
#   3. the license key is pasted through the API; without it there is no token;
#   4. a token is created; its link names the address and the key of the server;
#   5. curl checks the certificate against that key and enrolls;
#   6. the device resolves over DNS over HTTPS with its credential, and a query
#      without one is refused;
#   7. the device is revoked, and the next query is refused as unknown;
#   8. the log holds no secret, and `docker stop` ends the process with 0.
#
# Needs docker, curl, jq and openssl, and go unless IMAGE is set. IMAGE=<reference>
# tests an image built with --build-arg GOTAGS=licensetest instead of a binary
# built here. KEEP=1 keeps the container for debugging.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/../.." && pwd)
WORK=$(mktemp -d)
NAME=kudurru-devices-e2e-$$
BASE=gcr.io/distroless/static:nonroot
KEEP=${KEEP:-0}

log() { printf '\n== %s\n' "$*"; }
ok() { printf 'ok %s\n' "$*"; }
fail() {
  printf 'FAIL %s\n' "$*" >&2
  docker logs --tail 40 "$NAME" >&2 || true
  exit 1
}

cleanup() {
  if [ "$KEEP" = 1 ]; then
    echo "kept: container $NAME, files $WORK"
    return
  fi
  docker rm -f -v "$NAME" >/dev/null 2>&1 || true
  rm -rf "$WORK"
}
trap cleanup EXIT

# --- the container ---

mkdir -p "$WORK/etc/objects.d" "$WORK/secrets"
openssl rand -base64 32 >"$WORK/secrets/encryption_key"
openssl rand -base64 18 >"$WORK/secrets/admin_password"
cat >"$WORK/etc/kudurru.yaml" <<YAML
node: {dataDir: /var/lib/kudurru}
store: {driver: sqlite}
objectsDir: /etc/kudurru/objects.d
listeners:
  dns: [{address: "0.0.0.0:53", protocols: [udp, tcp]}]
  api: {address: "0.0.0.0:8080"}
YAML
cat >"$WORK/etc/objects.d/zone.yaml" <<YAML
apiVersion: kudurru.io/v1alpha1
kind: DNSZone
metadata: {name: devices-example}
spec:
  zoneName: devices.example.
  type: primary
  soa: {mname: ns1.devices.example., rname: hostmaster.devices.example.}
---
apiVersion: kudurru.io/v1alpha1
kind: DNSRecordSet
metadata: {name: www-devices-example, namespace: default}
spec:
  zoneRef: {name: devices-example}
  endpoints:
    - {dnsName: www.devices.example, recordType: A, targets: ["192.0.2.80"], recordTTL: 60}
YAML

binary=()
if [ -n "${IMAGE:-}" ]; then
  image=$IMAGE
  docker run --rm --network none "$image" version
  docker run --rm --network none "$image" token generate >"$WORK/secrets/token"
else
  log "build the binary"
  # -tags licensetest: the binary trusts the throwaway key that signed
  # internal/license/testdata/e2e-devices.key, a license with five devices.
  (cd "$ROOT" && CGO_ENABLED=0 go build -trimpath -tags licensetest -o "$WORK/kudurru" ./cmd/kudurru)
  "$WORK/kudurru" version
  "$WORK/kudurru" token generate >"$WORK/secrets/token"
  image=$BASE
  binary=(-v "$WORK/kudurru:/usr/local/bin/kudurru:ro" --entrypoint /usr/local/bin/kudurru --tmpfs "/var/lib/kudurru:uid=65532,gid=65532,mode=0700")
fi
chmod -R a+rX "$WORK"
TOKEN=$(cat "$WORK/secrets/token")
printf 'Authorization: Bearer %s\n' "$TOKEN" >"$WORK/api-header"

log "start"
# The tmpfs keeps its mode; the published ports are free ones on loopback.
docker run -d --name "$NAME" "${binary[@]}" \
  --read-only --cap-drop ALL --security-opt no-new-privileges:true \
  --sysctl net.ipv4.ip_unprivileged_port_start=0 --user 65532:65532 \
  --tmpfs /tmp --tmpfs /run/kudurru:uid=65532,gid=65532 \
  -v "$WORK/etc:/etc/kudurru:ro" -v "$WORK/secrets:/run/secrets:ro" \
  -e KUDURRU_ADMIN_PASSWORD_FILE=/run/secrets/admin_password \
  -e KUDURRU_ENCRYPTION_KEY_FILE=/run/secrets/encryption_key \
  -e KUDURRU_BOOTSTRAP_TOKEN_FILE=/run/secrets/token \
  -p 127.0.0.1::8080/tcp -p 127.0.0.1::8443/tcp \
  "$image" serve --config=/etc/kudurru/kudurru.yaml >/dev/null
published() { docker port "$NAME" "$1/tcp" | head -n 1 | sed 's/.*://'; }
API=https://127.0.0.1:$(published 8080)/api/v1
DEVICES=127.0.0.1:$(published 8443)

# api <method> <path> <status> [json]: prints the body, or fails.
api() {
  local method=$1 path=$2 want=$3 code
  shift 3
  local data=()
  if [ $# -gt 0 ]; then data=(-H 'Content-Type: application/json' --data-binary "$1"); fi
  # 503 is "not ready for this yet": a change is being published. The API has a
  # certificate that the container made for itself.
  for _ in $(seq 1 60); do
    code=$(curl -sSk -o "$WORK/body" -w '%{http_code}' -X "$method" -H @"$WORK/api-header" "${data[@]}" "$API$path" 2>"$WORK/curl") || code=000
    if [ "$code" = "$want" ]; then
      cat "$WORK/body"
      return 0
    fi
    if [ "$code" != 503 ] && [ "$code" != 000 ]; then break; fi
    sleep 0.5
  done
  echo "$method $path: status $code, want $want: $(cat "$WORK/curl" "$WORK/body" 2>/dev/null)" >&2
  return 1
}

api GET /devices/setup 200 >"$WORK/setup" || fail "the API does not answer"
[ "$(jq -r .listener.state "$WORK/setup")" = off ] || fail "devices are not off after the start: $(cat "$WORK/setup")"
ok "kudurru answers, devices are off"

log "devices and the license key through the API"
api PATCH /settings 200 "$(jq -nc --arg dns "https://$DEVICES/dns-query" \
  '{devices: {enabled: true, endpoints: [{id: "home", dns: $dns, scope: "lan"}]}}')" >/dev/null || fail "devices were not turned on"
for _ in $(seq 1 60); do
  api GET /devices/setup 200 >"$WORK/setup" || fail "no setup"
  if [ "$(jq -r .listener.state "$WORK/setup")" = listening ]; then break; fi
  sleep 0.5
done
[ "$(jq -r .listener.state "$WORK/setup")" = listening ] || fail "the devices listener did not start: $(cat "$WORK/setup")"
ok "the devices listener runs without a restart"
api POST /devices/tokens 402 '{}' >/dev/null || fail "a token without a license key"
ok "without a license key there is no token (402)"
jq -Rs '{key: gsub("\\s"; "")}' <"$ROOT/internal/license/testdata/e2e-devices.key" >"$WORK/license.json"
api PUT /license 200 "@$WORK/license.json" >/dev/null || fail "the license key was refused"
ok "the license key is in place without a restart"

log "token"
api POST /devices/tokens 201 '{}' >"$WORK/token.json" || fail "no token"
link=$(jq -r .link "$WORK/token.json")
bundle=${link##*kdl1_}
case $((${#bundle} % 4)) in 2) bundle="$bundle==" ;; 3) bundle="$bundle=" ;; esac
printf %s "$bundle" | tr -- '-_' '+/' | openssl base64 -d -A >"$WORK/bundle.json"
secret=$(jq -r .t "$WORK/bundle.json")
instance=$(jq -r .i "$WORK/bundle.json")
ok "the link names $(jq -c '.e' "$WORK/bundle.json")"

log "certificate"
# The link pins the key of the authority that the server derives from its
# encryption key. curl gets that certificate as its only root.
openssl s_client -connect "$DEVICES" -showcerts </dev/null >"$WORK/chain" 2>/dev/null || true
awk -v dir="$WORK" '/BEGIN CERTIFICATE/ {file = dir "/cert" ++n ".pem"} file {print > file} /END CERTIFICATE/ {close(file); file = ""}' "$WORK/chain"
ca=
for cert in "$WORK"/cert*.pem; do
  pin=sha256/$(openssl x509 -in "$cert" -noout -pubkey | openssl pkey -pubin -outform DER | openssl dgst -sha256 -binary | openssl base64 -A)
  if jq -e --arg pin "$pin" '.p | index($pin)' "$WORK/bundle.json" >/dev/null; then ca=$cert; fi
done
[ -n "$ca" ] || fail "no certificate of the server has a pin of the link: $(jq -c .p "$WORK/bundle.json")"
openssl x509 -in "$ca" -outform PEM -out "$WORK/ca.pem"
ok "the server has the key that the link pins"

log "enroll with curl"
id=$(openssl rand 60 | openssl base64 -A | tr -dc 'a-z2-7' | cut -c1-12)
[ ${#id} = 12 ] || id=$(printf %s "${id}aaaaaaaaaaaa" | cut -c1-12)
credential=kdd_${id}_$(openssl rand 32 | openssl base64 -A | tr '+/' '-_' | tr -d =)
sha() { openssl dgst -sha256 -r | cut -d' ' -f1; }
jq -nc --arg id "$id" --arg sha "$(printf %s "$credential" | sha)" --arg machine "$(printf %s "kudurru-device:$instance:$NAME" | sha)" '{
  credential: {id: $id, sha256: $sha}, activation: "token",
  device: {hostname: "container-test", platform: "linux", osVersion: "1", arch: "amd64", agentVersion: "0.0.0", machine: $machine}}' >"$WORK/enroll.json"
printf 'Authorization: Bearer %s\n' "$secret" >"$WORK/token-header"
printf 'Authorization: Bearer %s\n' "$credential" >"$WORK/device-header"
# agent <curl arguments...>: a request to the devices listener.
agent() { curl -sS --http2 --cacert "$WORK/ca.pem" "$@"; }
code=$(agent -o "$WORK/enrolled" -w '%{http_code}' -H @"$WORK/token-header" -H 'Kudurru-Agent-Format: 1' -H 'Content-Type: application/json' \
  --data-binary "@$WORK/enroll.json" "https://$DEVICES/kudurru-agent/v1/enroll")
[ "$code" = 201 ] || fail "enroll: $code $(cat "$WORK/enrolled")"
device=$(jq -r .device.id "$WORK/enrolled")
ok "device $device is enrolled as $(jq -r .device.name "$WORK/enrolled")"

log "resolve"
printf '\0\0\1\0\0\1\0\0\0\0\0\1\3www\7devices\7example\0\0\1\0\1\0\0\51\4\320\0\0\0\0\0\0' >"$WORK/query"
# ask [curl arguments...]: prints the status; the answer is in $WORK/answer.
ask() {
  agent -o "$WORK/answer" -w '%{http_code}' "$@" -H 'Content-Type: application/dns-message' \
    --data-binary "@$WORK/query" "https://$DEVICES/dns-query"
}
rcode() { echo $((0x$(od -An -tx1 -j3 -N1 "$WORK/answer" | tr -d ' ') & 15)); }
code=$(ask -H @"$WORK/device-header")
answer=$(od -An -v -tx1 "$WORK/answer" | tr -d ' \n')
if [ "$code" != 200 ] || [ "$(rcode)" != 0 ] || [[ $answer != *c0000250* ]]; then fail "the device got $code, rcode $(rcode)"; fi
ok "www.devices.example is 192.0.2.80 over DNS over HTTPS with the credential"
code=$(ask)
if [ "$code" = 200 ] && [ "$(rcode)" = 0 ]; then fail "a query without a credential was answered"; fi
ok "without a credential the listener answers $code"
api GET "/devices/$device" 200 >"$WORK/device.json" || fail "no device"
ok "the administrator sees $(jq -c '{name, state}' "$WORK/device.json")"

log "revoke"
api DELETE "/devices/$device" 204 >/dev/null || fail "revoke"
code=$(ask -H @"$WORK/device-header")
if [ "$code" != 200 ] || [ "$(rcode)" != 5 ] || ! grep -aq 'kudurru:device-unknown' "$WORK/answer"; then
  fail "after the revoke: $code, rcode $(rcode)"
fi
ok "the next query is refused (REFUSED, kudurru:device-unknown)"

log "log and stop"
docker logs "$NAME" >"$WORK/log" 2>&1
for value in "$secret" "$credential" "$TOKEN" "$(cat "$WORK/secrets/encryption_key")" "$(cat "$WORK/secrets/admin_password")" "$(jq -r .key "$WORK/license.json")"; do
  if grep -qF -- "$value" "$WORK/log"; then fail "the log holds a secret"; fi
done
ok "no secret is in the log"
docker stop -t 30 "$NAME" >/dev/null
code=$(docker inspect -f '{{.State.ExitCode}}' "$NAME")
[ "$code" = 0 ] || fail "exit code $code after docker stop"
ok "exit code 0 after docker stop"
printf '\nPASS\n'
