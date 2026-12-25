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
# establish whether goreleaser replaced a tag before a failure. A new digest
# tag must uniquely match a new version tag by full local image ID. Docker
# cannot remove a tag conditionally by ID. Do not run another build of the
# same version or retag those images on this daemon during the check.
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
	# release-local-checks passes "unknown" if the build left no metadata.
	# Without a snapshot version even a newly observed tag has no owner.
	if [[ ! $version =~ ^[0-9]+[.][0-9]+[.][0-9]+(-rc[.][0-9]+)?-SNAPSHOT-[0-9a-f]+$ ]]; then
		echo "FAIL missing or invalid snapshot version" >&2
		exit 1
	fi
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

# Inspect all candidates before the first removal. The hexadecimal tag is
# a manifest digest, distinct from the local image ID shared by its aliases.
image_id() {
	local id
	if ! id=$($docker image inspect --format '{{.Id}}' "$1") || [[ ! $id =~ ^sha256:[0-9a-f]{64}$ ]]; then
		echo "FAIL could not identify $1; skipping cleanup" >&2
		return 1
	fi
	printf '%s\n' "$id"
}

remove=()
declare -A digests=()
for ref in "${present[@]}"; do
	grep -qxF "$ref" <<<"$created" || continue
	id=$(image_id "$ref") || exit 1
	remove+=("$ref")
	if [[ -n ${digests[$id]-} ]]; then
		digests[$id]=ambiguous # Both version tags point to one image.
	else
		digests[$id]=pending
	fi
done
if [ ${#remove[@]} -gt 0 ]; then
	while IFS= read -r ref; do
		[[ $ref == "$domain:"* && ${ref#"$domain:"} =~ ^[[:xdigit:]]{64}$ ]] || continue
		id=$(image_id "$ref") || exit 1
		case "${digests[$id]-}" in
		"") continue ;; # No new version tag identifies this image.
		pending) digests[$id]=$ref ;;
		*) digests[$id]=ambiguous ;; # Multiple new digests share this ID.
		esac
	done <<<"$created"
	for ref in "${digests[@]}"; do
		[[ $ref == "$domain:"* ]] && remove+=("$ref")
	done
fi

echo "## removing the images this snapshot created"
for ref in "${remove[@]}"; do
	if $docker rmi "$ref" >/dev/null; then
		echo "removed $ref"
	else
		echo "FAIL could not remove $ref"
		fail=1
	fi
done
exit "$fail"
