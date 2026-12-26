#!/usr/bin/env bash
# The real kudurru server and the real Kudurru Agent together (ee/agent/e2e,
# dev-docs/device-agent.md 16.1). Each test runs in a container of its own, which is the
# laptop; network namespaces in it are the server, the router at home and a café. It needs
# Docker and changes nothing on this machine.
#
#   hack/agent-server-e2e.sh                 all tests
#   hack/agent-server-e2e.sh TestHome ...    these tests
#
# JOBS is the number of containers at the same time (default 4). VERBOSE=1 shows the whole
# log of the tests that passed as well.
# shellcheck disable=SC2317,SC2329,SC2016 # the trap calls cleanup; the container expands
set -euo pipefail
cd "$(dirname "$0")/.."

# The DNS server for the edge, as in images/dnsdist/Dockerfile.
edge_image=$(sed -n 's/^FROM \(powerdns\/dnsdist[^ ]*\).*/\1/p' images/dnsdist/Dockerfile | head -n 1)
[ -n "$edge_image" ] || { echo "images/dnsdist/Dockerfile names no dnsdist image" >&2; exit 1; }

work=$(mktemp -d)
mark="kudurru-agent-server-e2e-$$"
cleanup() {
	docker ps -aq --filter "name=$mark" | xargs -r docker rm -f -v >/dev/null 2>&1 || true
	rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

export CGO_ENABLED=0
mkdir "$work/test"

# A license key pair for this run. The server trusts it through the file that only the tag
# licensetest compiles, so a released program can never trust it.
go run ./hack/licensegen keygen -kid agent-e2e -dir "$work" 2>/dev/null
mv "$work/agent-e2e.key" "$work/test/license.key"
cat >"$work/testkey.go" <<END
//go:build licensetest

package license

func init() {
	pub, err := ParsePublicKey("$(cat "$work/agent-e2e.pub")")
	if err != nil {
		panic(err)
	}
	testKeys = Keyring{"agent-e2e": pub}
}
END
# A credential may be a minute old here, not a day, before the server asks for a new one.
sed 's/^const minCredentialMaxAge = Duration(24 \* time.Hour)$/const minCredentialMaxAge = Duration(time.Minute)/' internal/config/devices.go >"$work/config.go"
# The next version of the protocol, as far as an old partner sees it: it knows one format
# more, or does not know the first one any more.
proto=internal/deviceproto/deviceproto.go
sed 's/^\tFormatMax = 1$/\tFormatMax = 2/' "$proto" >"$work/next.go"
sed 's/^\tFormatMin = 1$/\tFormatMin = 2/; s/^\tFormatMax = 1$/\tFormatMax = 2/' "$proto" >"$work/later.go"
changed() { ! cmp -s "$1" "$2" || { echo "$1 is not as hack/agent-server-e2e.sh expects it" >&2; exit 1; }; }
changed internal/config/devices.go "$work/config.go"
changed "$proto" "$work/next.go"
changed "$proto" "$work/later.go"
overlay() { # overlay <name> [protocol file]
	printf '{"Replace":{"%s":"%s","%s":"%s"%s}}' "$PWD/internal/license/testkey.go" "$work/testkey.go" \
		"$PWD/internal/config/devices.go" "$work/config.go" "${2:+,\"$PWD/$proto\":\"$2\"}" >"$work/$1.json"
	echo "$work/$1.json"
}
server() { go build -trimpath -tags licensetest -overlay "$(overlay "$1" "${2:-}")" -o "$work/test/$1" ./cmd/kudurru; }
agent() { go build -trimpath -overlay "$(overlay "$1" "${2:-}")" -o "$work/test/$1" ./ee/agent/cmd/kudurru-agent; }
server kudurru
server kudurru-next "$work/next.go"
server kudurru-later "$work/later.go"
agent kudurru-agent
agent kudurru-agent-next "$work/next.go"
go test -c -o "$work/test/e2e.test" ./ee/agent/e2e

all=$("$work/test/e2e.test" -test.list .)
tests=("$@")
[ $# -gt 0 ] || mapfile -t tests <<<"$all"
for name in "${tests[@]}"; do
	grep -qx "$name" <<<"$all" || { echo "ee/agent/e2e has no test $name; it has ${all//$'\n'/ }" >&2; exit 2; }
done

if [[ " ${tests[*]} " == *" TestEdge "* ]]; then
	mkdir "$work/test/dnsdist"
	docker create --name "$mark-dnsdist" "$edge_image" >/dev/null
	docker export "$mark-dnsdist" | tar -C "$work/test/dnsdist" --no-same-owner --exclude='dev/*' -xf -
	docker rm -v "$mark-dnsdist" >/dev/null
fi
image=$(hack/agent-machine.sh image debian)

container() {
	local name=$1 mode=file start='umount /etc/resolv.conf && printf "" >/etc/resolv.conf'
	if [ "$name" = TestHome ]; then
		mode=resolved
		start='umount /etc/resolv.conf && ln -sf /run/systemd/resolve/stub-resolv.conf /etc/resolv.conf
			rm -rf /run/systemd/resolve
			mkdir -p /run/dbus && dbus-daemon --system --fork && (/usr/lib/systemd/systemd-resolved 2>/dev/null &)
			for i in $(seq 100); do ! resolvectl status >/dev/null 2>&1 || break; sleep 0.1; done
			resolvectl status >/dev/null'
	fi
	docker run --rm --name "$mark-$name" --privileged --network none -v "$work/test:/test:ro" \
		-e KUDURRU_AGENT_SYSTEM_TESTS=1 -e KUDURRU_AGENT_E2E=/test -e "KUDURRU_AGENT_MODE=$mode" "$image" \
		sh -ec "$start
			exec /test/e2e.test -test.run '^$name\$' -test.v -test.timeout 25m"
}

declare -A jobs=()
running=0
for name in "${tests[@]}"; do
	if [ "$running" -ge "${JOBS:-4}" ]; then
		wait -n || true
		running=$((running - 1))
	fi
	container "$name" >"$work/$name.log" 2>&1 &
	jobs["$name"]=$!
	running=$((running + 1))
done
failed=0
for name in "${tests[@]}"; do
	if wait "${jobs[$name]}"; then result=ok; else result=FAILED failed=1; fi
	echo "== $name: $result"
	if [ "$result" = ok ] && [ -z "${VERBOSE:-}" ]; then
		grep -E '^--- |^ +--- |_test\.go:[0-9]+: ' "$work/$name.log" || true
	else
		cat "$work/$name.log"
	fi
done
exit "$failed"
