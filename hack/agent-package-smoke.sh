#!/usr/bin/env bash
# The packages of the Kudurru Agent on systems with systemd (dev-docs/device-agent.md 15.1
# and 16.2): installation without a change of DNS, upgrade, removal of an enrolled computer.
# It runs TestPackage of ee/agent/platform/oslinux with the deb on Debian and the rpm on
# Fedora, each on a machine of its own (hack/agent-machine.sh). It needs Docker and changes
# nothing on this machine.
#
#   hack/agent-package-smoke.sh DIST [NEWER]
#
# DIST has the packages of a GoReleaser snapshot. NEWER has those of a higher version for the
# upgrade; without it the same packages are installed again, which runs the same scripts.
# KUDURRU_AGENT_FORMATS="deb" leaves the rpm out.
set -euo pipefail

if [ $# -lt 1 ] || [ $# -gt 2 ]; then
	echo "usage: hack/agent-package-smoke.sh DIST [NEWER]" >&2
	exit 2
fi
dist=$(realpath "$1")
newer=$(realpath "${2:-$1}")
cd "$(dirname "$0")/.."

work=$(mktemp -d)
mark="kudurru-agent-smoke-$$"
# shellcheck disable=SC2317,SC2329 # the trap calls it
cleanup() {
	docker ps -aq --filter "name=$mark" | xargs -r docker rm -f >/dev/null 2>&1 || true
	rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

# one prints the only file that matches.
one() {
	if [ $# -ne 1 ] || [ ! -f "$1" ]; then
		echo "agent-package-smoke: expected exactly one package, got: $*" >&2
		exit 1
	fi
	echo "$1"
}
one "$dist"/kudurru-agent_*_arm64.deb >/dev/null
one "$dist"/kudurru-agent-[0-9]*.aarch64.rpm >/dev/null

CGO_ENABLED=0 go build -trimpath -o "$work/kudurru-agent" ./ee/agent/cmd/kudurru-agent
CGO_ENABLED=0 go test -c -o "$work/system.test" ./ee/agent/platform/oslinux

smoke() {
	local format=$1 name="$mark-$1" system first second
	case "$format" in
		deb) system=debian first=$(one "$dist"/kudurru-agent_*_amd64.deb) second=$(one "$newer"/kudurru-agent_*_amd64.deb) ;;
		rpm) system=fedora first=$(one "$dist"/kudurru-agent-[0-9]*.x86_64.rpm) second=$(one "$newer"/kudurru-agent-[0-9]*.x86_64.rpm) ;;
		*) echo "agent-package-smoke: no format $format" >&2; return 1 ;;
	esac
	mkdir -p "$work/$format"
	cp "$first" "$work/$format/first.$format"
	cp "$second" "$work/$format/second.$format"
	echo "$system, a machine with systemd: $(hack/agent-machine.sh up "$name" "$system")"
	hack/agent-machine.sh copy "$name" /test "$work/kudurru-agent" "$work/system.test" "$work/$format/first.$format" "$work/$format/second.$format"
	hack/agent-machine.sh exec "$name" env KUDURRU_AGENT_SYSTEM_TESTS=1 KUDURRU_AGENT_MODE=resolved \
		KUDURRU_AGENT_PROGRAM=/test/kudurru-agent KUDURRU_AGENT_PACKAGE="/test/first.$format" \
		KUDURRU_AGENT_PACKAGE_NEWER="/test/second.$format" /test/system.test -test.run '^TestPackage$' -test.v -test.timeout 15m
	hack/agent-machine.sh down "$name"
}

declare -A jobs=()
for format in ${KUDURRU_AGENT_FORMATS:-deb rpm}; do
	smoke "$format" >"$work/$format.log" 2>&1 &
	jobs[$format]=$!
done
failed=0
for format in "${!jobs[@]}"; do
	if wait "${jobs[$format]}"; then result=ok; else result=FAILED failed=1; fi
	echo "== $format: $result"
	cat "$work/$format.log"
done
exit "$failed"
