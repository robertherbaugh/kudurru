#!/usr/bin/env bash
# The image half of the full goreleaser snapshot (hack/release-local-checks.sh
# --full-snapshot). `goreleaser release --snapshot` does not push the ko
# images: it loads the linux/amd64 image of each into the Docker daemon under
# ko's local domain, goreleaser.ko.local (goreleaser v2.18.3
# internal/pipe/ko getLocalDomain; with `bare: true` the repository is the
# domain itself), tagged with the snapshot version and with the image digest:
#
#   goreleaser.ko.local:<version>          (the kudurru ko entry)
#   goreleaser.ko.local:<version>-debug    (kudurru-debug)
#   goreleaser.ko.local:<digest hex>       (one per image)
#
#   hack/snapshot-images.sh list                    the refs under the domain now
#   hack/snapshot-images.sh check BEFORE VERSION    after the snapshot
#
# check fails unless both version-tagged images exist and `kudurru version` in
# each prints VERSION; it runs hack/volume-check.sh on them (reported, not
# fatal: a local snapshot uses the plain distroless bases, which lack the
# image directories). Cleanup considers only the snapshot version tags and
# digest tags absent from BEFORE (the output of `list` taken before the run).
# Keep pre-existing names even on a repeat build. A list of names cannot
# establish whether goreleaser replaced a tag before a failure.
#
# DOCKER (default docker), VOLUME_CHECK (default hack/volume-check.sh) and
# KO_LOCAL_DOMAIN (default goreleaser.ko.local) are for tests.
set -uo pipefail
export LC_ALL=C  # Use the same byte order for both inventories and comm.

docker=${DOCKER:-docker}
volume_check=${VOLUME_CHECK:-$(dirname "$0")/volume-check.sh}
domain=${KO_LOCAL_DOMAIN:-goreleaser.ko.local}

# A successful empty list is valid. Propagate daemon and pipeline failures
# so the caller cannot mistake a partial inventory for a complete one.
list() {
	local out
	out=$($docker images --format '{{.Repository}}:{{.Tag}}' "$domain") || return
	sed -e '/:<none>$/d' -e '/^$/d' <<<"$out" | sort -u
}

case "${1:-}" in
list)
	list
	exit
	;;
check)
	[ $# -eq 3 ] && [ -n "$3" ] || { echo "usage: $0 check BEFORE VERSION" >&2; exit 2; }
	before=$2 version=$3
	;;
*)
	echo "usage: $0 list | check BEFORE VERSION" >&2
	exit 2
	;;
esac

fail=0
after=$(list) || { echo "FAIL could not list the images under $domain"; exit 1; }
# Read BEFORE directly in comm. A sort in a process substitution would
# hide read errors and make every image appear new. Discard partial output
# on any comparison failure, before running or removing images.
if [[ ! -f "$before" || ! -r "$before" || "$before" == - ]] ||
	! created=$(comm -13 -- "$before" - <<<"$after"); then
	echo "FAIL could not compare the snapshot inventory with $before" >&2
	exit 1
fi
echo "## images under $domain after the snapshot"
echo "$after"
wanted=("$domain:$version" "$domain:$version-debug")
present=()
for ref in "${wanted[@]}"; do
	if grep -qxF "$ref" <<<"$after"; then
		present+=("$ref")
	else
		echo "FAIL $ref: not in the daemon (goreleaser loads snapshot ko images there)"
		fail=1
	fi
done

echo "## kudurru version in each image (want $version)"
for ref in "${present[@]}"; do
	got=$($docker run --rm --network none "$ref" version 2>&1 | head -1)
	if [[ "$got" == "kudurru $version "* ]]; then
		echo "ok   $ref: $got"
	else
		echo "FAIL $ref: $got"
		fail=1
	fi
done

echo "## hack/volume-check.sh on the snapshot images"
echo "(a snapshot uses the plain distroless bases unless KUDURRU_BASE_IMAGE is set;"
echo " publish.yml builds images/base first, so a FAIL here on the plain bases is expected)"
if [ ${#present[@]} -gt 0 ]; then
	"$volume_check" "${present[@]}" || echo "(volume-check exit $?, not counted)"
fi

echo "## removing the images this snapshot created"
while IFS= read -r ref; do
	# Ignore other projects' version tags added during our snapshot.
	case "$ref" in
	"${wanted[0]}"|"${wanted[1]}") ;;
	"$domain:"*) [[ ${ref#"$domain:"} =~ ^[[:xdigit:]]{64}$ ]] || continue ;;
	*) continue ;;
	esac
	if $docker rmi "$ref" >/dev/null; then
		echo "removed $ref"
	else
		echo "FAIL could not remove $ref"
		fail=1
	fi
done <<<"$created"
exit "$fail"
