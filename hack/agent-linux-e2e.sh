#!/usr/bin/env bash
# The system test of the Kudurru Agent on Linux (dev-docs/device-agent.md 16.1 and 16.2):
# TestLinux in ee/agent/platform/oslinux with the real program, against a server of the test,
# and TestLinuxFullDisk, which needs a disk of its own.
# It needs Docker and changes nothing on this machine.
#
#   hack/agent-linux-e2e.sh              all of it
#   hack/agent-linux-e2e.sh containers   /etc/resolv.conf as a file, as a mount, and
#                                        systemd-resolved, each without systemd as process 1
#   hack/agent-linux-e2e.sh systemd      with systemd as process 1, with and without
#                                        systemd-resolved: the unit, its sandbox, the watchdog
# shellcheck disable=SC2317,SC2329,SC2016 # functions are called by name in start; the container expands
set -euo pipefail
cd "$(dirname "$0")/.."

what=${1:-all}
case "$what" in all | containers | systemd) ;; *) echo "usage: hack/agent-linux-e2e.sh [containers|systemd]" >&2; exit 2 ;; esac

work=$(mktemp -d)
mark="kudurru-agent-e2e-$$"
cleanup() {
	docker ps -aq --filter "name=$mark" | xargs -r docker rm -f >/dev/null 2>&1 || true
	rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

CGO_ENABLED=0 go build -trimpath -o "$work/kudurru-agent" ./ee/agent/cmd/kudurru-agent
CGO_ENABLED=0 go test -c -o "$work/system.test" ./ee/agent/platform/oslinux
test_as() { echo "env KUDURRU_AGENT_SYSTEM_TESTS=1 KUDURRU_AGENT_PROGRAM=/test/kudurru-agent KUDURRU_AGENT_MODE=$1 /test/system.test -test.run ^TestLinux -test.v -test.timeout 15m"; }

container() {
	local mode=$1 start=true image
	image=$(hack/agent-machine.sh image debian)
	case "$mode" in
		resolved)
			start='umount /etc/resolv.conf && ln -sf /run/systemd/resolve/stub-resolv.conf /etc/resolv.conf
				rm -rf /run/systemd/resolve
				mkdir -p /run/dbus && dbus-daemon --system --fork && (/usr/lib/systemd/systemd-resolved 2>/dev/null &)
				for i in $(seq 100); do ! resolvectl status >/dev/null 2>&1 || break; sleep 0.1; done
				resolvectl status >/dev/null'
			;;
		file) start='umount /etc/resolv.conf && printf "" >/etc/resolv.conf' ;;
	esac
	docker run --rm --name "$mark-$mode" --privileged --network none -v "$work:/test:ro" "$image" \
		sh -ec "$start
			exec $(test_as "$mode")"
}

machine() {
	local mode=$1 name="$mark-systemd-$1"
	echo "a machine with systemd: $(hack/agent-machine.sh up "$name" debian)"
	hack/agent-machine.sh copy "$name" /test "$work/kudurru-agent" "$work/system.test"
	# shellcheck disable=SC2046 # these are words
	hack/agent-machine.sh exec "$name" $(test_as "$mode")
	hack/agent-machine.sh down "$name"
}

hack/agent-machine.sh image debian >/dev/null
declare -A jobs=()
start() {
	"$1" "$2" >"$work/$1-$2.log" 2>&1 &
	jobs["$1-$2"]=$!
}
if [ "$what" != systemd ]; then
	for mode in resolved file mount; do start container "$mode"; done
fi
if [ "$what" != containers ]; then
	for mode in resolved file; do start machine "$mode"; done
fi
failed=0
for job in "${!jobs[@]}"; do
	if wait "${jobs[$job]}"; then result=ok; else result=FAILED failed=1; fi
	echo "== $job: $result"
	if [ "$result" = ok ] && [ -z "${VERBOSE:-}" ]; then
		grep -E '^--- |^    --- |not tested here|after the kill|exposure|a machine with' "$work/$job.log" || true
	else
		cat "$work/$job.log"
	fi
done
exit "$failed"
