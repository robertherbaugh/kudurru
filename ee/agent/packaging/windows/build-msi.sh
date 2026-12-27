#!/usr/bin/env bash
# Build the installer of the Kudurru Agent for Windows, on Linux
# (dev-docs/device-agent.md 15.2):
#
#   ee/agent/packaging/windows/build-msi.sh -version 1.2.3 -arch x64|arm64 -dir DIR
#
# The result is DIR/kudurru-agent_<version>_windows_<arch>.msi.
#
# For a release DIR already holds kudurru-agent.exe and kudurru-agent-tray.exe for that
# processor, built after "go run ./hack/agent-winres -version ..." and signed. When
# hack/agent-sign-windows.sh had no credentials their names end in _unsigned.exe; then the
# name of the installer ends in _unsigned.msi. Without both programs the script builds them,
# which is for tests.
#
# The script reads the tables of the finished package back and fails when they are not
# those of tables.txt. There a reviewer sees which action runs when and as whom, and which
# values an installer log must not show. After a change of agent.wxs, "-update" writes
# tables.txt anew.
#
# Exit codes: 0 built; 1 something failed; 2 wrong use.
#
# Needs bash, coreutils and Docker, and to build the programs also Go and make.
#
# What wixl of msitools 0.106 cannot do, and where it is worked around:
#   - it knows no arm64; such a package differs from one for x64 in one property only (below)
#   - the text of a Condition must be escaped; it ends with an error at CDATA (agent.wxs)
#   - Before and After may put an action before InstallInitialize, where a deferred one is
#     not allowed; so the places are numbers (agent.wxs)
#   - it ignores HideTarget, so that the link would be in every log (below)
#   - it has no Schedule for MajorUpgrade and removes the old version outside of the
#     transaction, so that a failed upgrade would leave no agent at all (below)
#   - it does not write the version of a program into the table File. Windows Installer
#     would then keep a file that has a version, and remove it with the old package (below)
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../../../.." && pwd)

# The digest is a multi-platform index. Debian keeps the version of the two packages for
# the life of its release.
image='debian:13@sha256:db311a288aef4e4e0a3c2c1de9a948150774c7a16ac449fc117c899faff8902c'
tools=0.106+repack-1

die() {
	echo "build-msi: $*" >&2
	exit 1
}

usage() {
	echo "usage: $0 -version VERSION -arch x64|arm64 -dir DIR [-update]" >&2
	exit 2
}

version='' arch='' dir='' update=''
while [ $# -gt 0 ]; do
	case $1 in
	-update) update=1 && shift && continue ;;
	-version | -arch | -dir) [ $# -ge 2 ] || usage ;;
	*) usage ;;
	esac
	case $1 in
	-version) version=${2#v} ;;
	-arch) arch=$2 ;;
	-dir) dir=$2 ;;
	esac
	shift 2
done
case $arch in
x64) goarch=amd64 template='x64;1033' ;;
arm64) goarch=arm64 template='Arm64;1033' ;;
*) usage ;;
esac
[[ $version =~ ^([0-9]+)\.([0-9]+)\.([0-9]+)([-+][0-9A-Za-z.+-]+)?$ ]] || usage
major=$((10#${BASH_REMATCH[1]})) minor=$((10#${BASH_REMATCH[2]})) patch=$((10#${BASH_REMATCH[3]}))
if [ "$major" -gt 255 ] || [ "$minor" -gt 255 ] || [ "$patch" -gt 65535 ]; then die "Windows Installer has no version $version"; fi
[ -d "$dir" ] || die "the folder ${dir:-(none)} does not exist"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# The programs, by either name.
mark='' have=()
for name in kudurru-agent kudurru-agent-tray; do
	for end in '' _unsigned; do
		if [ -f "$dir/$name$end.exe" ]; then
			have+=("$name$end")
			cp "$dir/$name$end.exe" "$work/$name.exe"
			[ -z "$end" ] || mark=_unsigned
		fi
	done
done
case ${#have[@]} in
0)
	echo "building the programs, because $dir has none" >&2
	(
		cd "$root"
		trap 'CGO_ENABLED=0 go run ./hack/agent-winres -arch "$goarch" -clean' EXIT
		CGO_ENABLED=0 go run ./hack/agent-winres -arch "$goarch" -version "$version"
		make --no-print-directory agent-build VERSION="$version" AGENT_PLATFORMS="windows/$goarch" AGENT_BIN_DIR="$work/bin"
	) >&2
	mv "$work/bin/windows_$goarch"/*.exe "$work"
	;;
2) if [ ! -f "$work/kudurru-agent.exe" ] || [ ! -f "$work/kudurru-agent-tray.exe" ]; then die "$dir has one program twice: ${have[*]}"; fi ;;
*) die "$dir must have both programs once, or none: ${have[*]}" ;;
esac

# The installer decides by this version whether to replace a file, so it has to be true.
bytes() { printf '\\x%02x\\x%02x\\x%02x\\x%02x' $(($2 & 255)) $(($2 >> 8)) $(($1 & 255)) $(($1 >> 8)); }
fixed="\\xbd\\x04\\xef\\xfe\\x00\\x00\\x01\\x00$(bytes "$major" "$minor")$(bytes "$patch" 0)"
case $goarch in amd64) machine='\x64\x86' ;; arm64) machine='\x64\xaa' ;; esac
for name in kudurru-agent kudurru-agent-tray; do
	LC_ALL=C grep --quiet --text --perl-regexp "$fixed" "$work/$name.exe" ||
		die "$name.exe does not have the version $version in its resources; before it is built, run: go run ./hack/agent-winres -version $version"
	LC_ALL=C grep --quiet --text --perl-regexp "PE\\x00\\x00$machine" "$work/$name.exe" || die "$name.exe is not for $arch"
done

command -v docker >/dev/null || die "docker is missing"
cp "$here/agent.wxs" "$work"
cp "$root/branding/assets/favicon.ico" "$work/agent.ico"
printf 'FROM %s\nRUN apt-get update && apt-get install -y --no-install-recommends msitools=%s wixl=%s && rm -rf /var/lib/apt/lists/*\n' "$image" "$tools" "$tools" |
	docker build --quiet --tag kudurru-agent-msi - >/dev/null || die "the image with msitools cannot be built"

# Runs in the container. The number 11282 is a program that the package installed (18), in
# the transaction (1024), as SYSTEM (2048), with its command line kept out of logs (8192).
# shellcheck disable=SC2016 # expanded by the shell in the container
docker run --rm --network none --user "$(id -u):$(id -g)" --volume "$work:/work" --workdir /work \
	--env VERSION="$major.$minor.$patch" --env TEMPLATE="$template" --env PACKAGE="$(tr a-f A-F </proc/sys/kernel/random/uuid)" kudurru-agent-msi sh -euc '
	wixl --arch x64 --define Version="$VERSION" --define Files=/work --output agent.msi agent.wxs
	msibuild agent.msi -q \
		"UPDATE CustomAction SET Type = 11282 WHERE Type = 3090" \
		"UPDATE InstallExecuteSequence SET Sequence = 1501 WHERE Action = '\''RemoveExistingProducts'\''" \
		"UPDATE File SET Version = '\''$VERSION.0'\'', Language = '\''1033'\''" \
		"DELETE FROM MsiFileHash WHERE File_ = '\''FAgent'\''" \
		"DELETE FROM MsiFileHash WHERE File_ = '\''FTray'\''"
	# Windows runs the actions of the second list as the user before the installation, and
	# would not run those again that decide about it.
	for action in AppSearch FindRelatedProducts LaunchConditions MigrateFeatureStates ValidateProductID; do
		msibuild agent.msi -q "DELETE FROM InstallUISequence WHERE Action = '\''$action'\''"
	done
	# This also gives the package a code of its own, which tells two packages apart.
	msibuild agent.msi -s "Kudurru Agent" "Kudurru Security, LLC" "$TEMPLATE" "{$PACKAGE}"
	mkdir tables
	msiinfo tables agent.msi | grep -v ^_ >tables.list
	while read -r table; do msiinfo export agent.msi "$table" >"tables/$table"; done <tables.list
	msiinfo suminfo agent.msi >summary
' || die "the package was not built"

grep --quiet --fixed-strings --line-regexp "Template: $template" "$work/summary" || die "the package is not for $arch"

# Each table that is not empty, in a fixed order and without what differs in each build.
(
	export LC_ALL=C
	cd "$work/tables"
	for table in *; do
		tail -n +4 "$table" | tr -d '\r' >../rows
		[ -s ../rows ] || continue
		echo "[$table]"
		case $table in
		*Sequence) sort -t "$(printf '\t')" -k 3n ../rows ;;
		File) awk -F '\t' -v OFS='\t' '{ $4 = "SIZE"; print }' ../rows | sort ;;
		*) sort ../rows ;;
		esac
		echo
	done | sed -E "s/$major\\.$minor\\.$patch/VERSION/g; s/^(ProductCode\\t).*/\\1CODE/"
) >"$work/tables.txt"
if [ -n "$update" ]; then
	cp "$work/tables.txt" "$here/tables.txt"
elif ! diff --unified --label tables.txt --label "the package" "$here/tables.txt" "$work/tables.txt" >&2; then
	die "the tables of the package are not those of tables.txt"
fi

out="$dir/kudurru-agent_${version}_windows_$arch$mark.msi"
cp "$work/agent.msi" "$out"
echo "$out"
