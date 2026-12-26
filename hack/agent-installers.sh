#!/usr/bin/env bash
# The installers of the Kudurru Agent for Windows, from the programs of a published release
# (dev-docs/device-agent.md 15.2 and 15.3). agent-installers.yml runs it:
#
#   hack/agent-installers.sh fetch TAG DIR       takes the Windows archives from the release
#                                                and checks them: the signature of the list
#                                                of checksums, then the checksums
#   hack/agent-installers.sh build TAG DIR OUT   signs the programs, builds the installers,
#                                                signs those, and puts them into OUT
#   hack/agent-installers.sh names               refuses a release whose server names other
#                                                installers than this workflow makes
#   hack/agent-installers.sh check OUT           refuses files that do not belong into a
#                                                release and writes checksums-installers.txt
#
# Without credentials (hack/agent-sign-windows.sh) the names of the installers end in
# _unsigned: a preview. With AGENT_SIGNING_ENABLED=true that is an error.
#
# fetch needs gh and cosign, build needs unzip, Docker and what the signing script needs.
set -euo pipefail
cd "$(dirname "$0")/.."

die() { echo "agent-installers: $*" >&2; exit 1; }
usage() { echo "usage: hack/agent-installers.sh names | fetch TAG DIR | build TAG DIR OUT | check OUT" >&2; exit 2; }

declare -A processors=([x64]=amd64 [arm64]=arm64) # of an installer, and of its archive

version_of() {
	[[ $1 =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || die "$1 is no release tag"
	echo "${1#v}"
}

fetch() {
	local tag=$1 dir=$2 version goarch
	version=$(version_of "$tag")
	mkdir -p "$dir"
	gh release download "$tag" --dir "$dir" --pattern 'checksums.txt*' --pattern "kudurru-agent_${version}_windows_*.zip"
	cosign verify-blob --certificate "$dir/checksums.txt.pem" --signature "$dir/checksums.txt.sig" \
		--certificate-identity-regexp '^https://github\.com/robertherbaugh/kudurru/\.github/workflows/publish\.yml@refs/heads/release(-candidate)?$' \
		--certificate-oidc-issuer https://token.actions.githubusercontent.com "$dir/checksums.txt"
	for goarch in "${processors[@]}"; do
		listed "$dir" "kudurru-agent_${version}_windows_$goarch.zip"
	done
}

# listed checks one file against the list. A file that is not in it is an error.
listed() {
	local dir=$1 name=$2 entry
	entry=$(awk -v name="$name" '$2 == name' "$dir/checksums.txt")
	[[ $entry =~ ^[0-9a-f]{64}\ \ [^[:space:]]+$ ]] || die "checksums.txt does not list $name once"
	(cd "$dir" && sha256sum --check --strict <<<"$entry")
}

build() {
	local tag=$1 dir=$2 out=$3 version arch goarch work files
	version=$(version_of "$tag")
	work=$(mktemp -d)
	# shellcheck disable=SC2064 # the folder of now
	trap "rm -rf '$work'" EXIT
	mkdir -p "$out"
	for arch in "${!processors[@]}"; do
		goarch=${processors[$arch]}
		listed "$dir" "kudurru-agent_${version}_windows_$goarch.zip"
		mkdir "$work/$arch"
		unzip -q "$dir/kudurru-agent_${version}_windows_$goarch.zip" kudurru-agent.exe kudurru-agent-tray.exe -d "$work/$arch"
		hack/agent-sign-windows.sh "$work/$arch/kudurru-agent.exe" "$work/$arch/kudurru-agent-tray.exe"
		signed "$work/$arch"
		ee/agent/packaging/windows/build-msi.sh -version "$version" -arch "$arch" -dir "$work/$arch"
		files=("$work/$arch"/*.msi)
		[ ${#files[@]} -eq 1 ] || die "expected one installer, got ${files[*]}"
		# An installer of a preview has its mark already, from the programs.
		hack/agent-sign-windows.sh "${files[0]}"
		signed "$work/$arch"
		mv "$work/$arch"/*.msi "$out/"
	done
}

# signed refuses files with the mark once signing is enabled.
signed() {
	local left
	left=$(find "$1" -name '*_unsigned*')
	[ -z "$left" ] || [ "${AGENT_SIGNING_ENABLED:-}" != true ] || die "signing is enabled, but this is not signed: $left"
}

# names compares the constant that the server takes the name of the installer from with the
# variable that decides about signing.
names() {
	local signed=false says
	[ "${AGENT_SIGNING_ENABLED:-}" != true ] || signed=true
	says=$(sed -n 's/^const InstallersSigned = //p' ee/devices/installers.go)
	[ "$says" = "$signed" ] || die "AGENT_SIGNING_ENABLED means $signed, but InstallersSigned in ee/devices/installers.go is ${says:-missing}: the server would name installers that do not exist"
}

check() {
	local out=$1 mark='' arch files
	signed "$out"
	[ "${AGENT_SIGNING_ENABLED:-}" = true ] || mark=_unsigned
	for arch in "${!processors[@]}"; do
		files=("$out"/kudurru-agent_*_windows_"$arch$mark".msi)
		if [ ${#files[@]} -ne 1 ] || [ ! -f "${files[0]}" ]; then die "expected one installer for $arch, got ${files[*]}"; fi
	done
	files=("$out"/*)
	[ ${#files[@]} -eq ${#processors[@]} ] || die "unexpected files: ${files[*]}"
	(cd "$out" && sha256sum -- *.msi | tee checksums-installers.txt)
}

case "${1-}/$#" in
	names/1) names ;;
	fetch/3) fetch "$2" "$3" ;;
	build/4) build "$2" "$3" "$4" ;;
	check/2) check "$2" ;;
	*) usage ;;
esac
