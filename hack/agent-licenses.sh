#!/usr/bin/env bash
# Write the license texts of everything in the programs of the Kudurru Agent into one
# file, which its archives and packages carry: Go itself, and each module that is linked on
# any system. NOTICE names the modules; their licenses ask for the texts as well.
#
#   hack/agent-licenses.sh FILE
#
# It reads the module cache only, so hack/go-modules.sh download comes first.
set -euo pipefail
cd "$(dirname "$0")/.."

[ $# -eq 1 ] || { echo "usage: hack/agent-licenses.sh FILE" >&2; exit 2; }
modules=$(
	for os in linux windows darwin; do
		GOOS=$os CGO_ENABLED=0 go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./ee/agent/cmd/...
	done | sort -u
)
[ -n "$modules" ] || { echo "hack/agent-licenses.sh: no modules" >&2; exit 1; }

mkdir -p "$(dirname "$1")"
{
	echo "The programs of the Kudurru Agent contain the software below, under its own licenses."
	printf '\n==== Go %s, https://go.dev\n\n' "$(go env GOVERSION)"
	cat "$(go env GOROOT)/LICENSE"
	while read -r path version dir; do
		texts=$(find "$dir" -maxdepth 1 -type f \( -iname 'LICEN[CS]E*' -o -iname 'COPYING*' -o -iname 'NOTICE*' -o -iname 'PATENTS*' \) | LC_ALL=C sort)
		[ -n "$texts" ] || { echo "hack/agent-licenses.sh: $path has no license file" >&2; exit 1; }
		while read -r text; do
			printf '\n==== %s %s, %s\n\n' "$path" "$version" "${text##*/}"
			cat "$text"
		done <<<"$texts"
	done <<<"$modules"
} >"$1"
