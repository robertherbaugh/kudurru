#!/usr/bin/env bash
# publish-release: the last step of publish.yml. GoReleaser leaves the GitHub
# release as a draft and agent-installers.yml adds the Windows installers to
# it; this checks that the draft is complete and publishes it. The order is
# not a matter of taste: releases of this repository are immutable, so GitHub
# takes no more files once a release is published. A second run on a complete,
# published release does nothing. Needs a token with contents: write, because
# GitHub shows drafts to nobody else.
#
#   GH_TOKEN=... hack/publish-release.sh v<VERSION>[-rc.<N>]
set -euo pipefail

tag=${1:?usage: hack/publish-release.sh v<VERSION>[-rc.<N>]}
if ! info=$(gh release view "$tag" --json isDraft,assets --jq '.isDraft, .assets[].name' 2>&1); then
	echo "::error::${tag} has no GitHub release, not even a draft: ${info}"
	exit 1
fi
draft=$(head -n1 <<<"$info")
assets=$(tail -n+2 <<<"$info")

missing=()
for name in crds.yaml install.yaml checksums{,-installers}.txt{,.sig,.pem}; do
	grep -Fxq -- "$name" <<<"$assets" || missing+=("$name")
done
# The names end in _unsigned until signing is on (hack/agent-installers.sh).
for arch in x64 arm64; do
	grep -Eq "^kudurru-agent_.+_windows_${arch}(_unsigned)?\.msi$" <<<"$assets" || missing+=("kudurru-agent_${tag#v}_windows_${arch}.msi")
done
if [ ${#missing[@]} -gt 0 ]; then
	if [ "$draft" = true ]; then
		echo "::error::the draft of ${tag} is not complete, so it stays a draft; missing: ${missing[*]}"
	else
		echo "::error::${tag} is published without ${missing[*]}, and an immutable release takes no more files: cut a new candidate"
	fi
	exit 1
fi
if [ "$draft" != true ]; then
	echo "${tag} is published already"
	exit 0
fi
# GoReleaser has set the pre-release flag. A candidate never becomes "latest".
case "$tag" in
*-rc.*) gh release edit "$tag" --draft=false --prerelease --latest=false ;;
*) gh release edit "$tag" --draft=false --latest ;;
esac
