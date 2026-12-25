#!/usr/bin/env bash
# The release checks that no pull request workflow runs (dev-docs/release-checklist.md
# sections 1 to 3), run on the current commit with one log per step:
#
#   hack/release-local-checks.sh [--out DIR] [--rc N] [--full-snapshot] [--live] [--skip-generated]
#
#   --out DIR         where the logs go (default .context/release-checks-<date>-<commit>)
#   --rc N            the candidate number for release-manifests (default: the
#                     next one, from hack/release-tag.sh rc)
#   --full-snapshot   also `goreleaser release --snapshot --clean --skip=publish,sign`
#                     (needs Docker, syft on PATH and an estimated 14 GB free;
#                     the ko images go to $DOCKER_HOST's daemon as
#                     goreleaser.ko.local:<version>[-debug], must print the
#                     snapshot version. Cleanup preserves pre-existing tags:
#                     hack/snapshot-images.sh)
#   --live            also the live-internet checks (port 53 and HTTPS egress):
#                     TestLiveInternet, TestLiveIANATrustAnchors, TestLiveRootManagedBootstrap
#                     and hack/live-recursive-node.sh on the bin/kudurru that make size built
#   --skip-generated  skip `make check-generated` (minutes; CI runs both halves)
#
# Steps: version-check, the version-sync unit tests, hack/release-tag.sh rc,
# make check-generated, make release-manifests at <VERSION>-rc.<N> with an
# image-reference inspection of bin/release, the real dashboard bundle with
# go test ./dashboard/... and make size, the single-target goreleaser
# snapshot with `kudurru version`, then the optional steps. Nothing is
# published, signed, tagged or pushed.
#
# The tree must be clean when it starts (a built dashboard/dist/index.html
# counts: `git checkout -- dashboard/dist/index.html`). Afterwards it
# restores the placeholder index, removes dist/, bin/release, the dashboard
# build output and the goreleaser binary it built, and fails if
# `git status --short` is not empty. summary.txt has one line per step:
# name, exit status and seconds. The exit status is non-zero if any step failed.
set -uo pipefail

cd "$(dirname "$0")/.." || exit 2

GORELEASER_VERSION=${GORELEASER_VERSION:-v2.18.3}
SNAPSHOT_MIN_FREE_GB=${SNAPSHOT_MIN_FREE_GB:-14}
out="" rc="" full=0 live=0 generated=1
while [ $# -gt 0 ]; do
	case "$1" in
	--out) out=$2; shift 2 ;;
	--rc) rc=$2; shift 2 ;;
	--full-snapshot) full=1; shift ;;
	--live) live=1; shift ;;
	--skip-generated) generated=0; shift ;;
	*) echo "usage: $0 [--out DIR] [--rc N] [--full-snapshot] [--live] [--skip-generated]" >&2; exit 2 ;;
	esac
done

changes=$(git status --short) || exit 2
if [ -n "$changes" ]; then
	printf '%s\n' "$changes" >&2
	echo "release-local-checks: the tree is not clean; commit or restore first (a built index: git checkout -- dashboard/dist/index.html)" >&2
	exit 2
fi
commit=$(git rev-parse HEAD) || exit 2
short=$(git rev-parse --short=8 HEAD) || exit 2
version=$(tr -d '[:space:]' <VERSION) || exit 2
out=${out:-.context/release-checks-$(date -u +%Y%m%d)-$short}
mkdir -p "$out" || exit 2
out=$(cd "$out" && pwd) || exit 2
summary=$out/summary.txt
: >"$summary" || exit 2
n=0 failed=0
scratch=$(mktemp -d) || exit 2

cleanup() {
	git checkout -- dashboard/dist/index.html 2>/dev/null
	git clean -fdXq -- dashboard/dist 2>/dev/null
	rm -rf dist bin/release "$scratch"
}
trap cleanup EXIT

# step NAME CMD...: run CMD with its output in NN-NAME.log, headed by the
# commit, and record the exit status and duration.
step() {
	local name=$1 log start status
	shift
	n=$((n + 1))
	log=$(printf '%s/%02d-%s.log' "$out" "$n" "$name")
	start=$(date +%s)
	{
		echo "# commit $commit"
		echo "# $(date -u +%Y-%m-%dT%H:%M:%SZ): $*"
		"$@"
	} >"$log" 2>&1
	status=$?
	echo "# exit $status" >>"$log"
	printf '%-28s exit %-3s %5ss  %s\n' "$name" "$status" "$(($(date +%s) - start))" "$(basename "$log")" | tee -a "$summary"
	[ "$status" -eq 0 ] || failed=1
	return "$status"
}

# shellcheck disable=SC2329 # Called by step through "$@".
environment() {
	go version
	helm version --short || true
	bun --version || true
	python3 --version
	docker version --format 'docker server {{.Server.Version}}' 2>/dev/null || echo "docker: no daemon at ${DOCKER_HOST:-the default socket}"
	command -v syft >/dev/null && syft version 2>/dev/null | head -3 || echo "syft: not on PATH"
	df -h /
}

# The image references in the staged manifests and Compose bundle: every
# kudurru image must carry the candidate tag (<tag> or <supervisor>-k<tag>).
# shellcheck disable=SC2329 # Called by step through "$@".
inspect_release() {
	local tag=$1
	ls -la bin/release bin/release/compose
	python3 -I - "$tag" bin/release <<'EOF'
import pathlib, re, sys
tag, base = sys.argv[1], pathlib.Path(sys.argv[2])
for want in ("crds.yaml", "install.yaml", "compose"):
    if not (base / want).exists():
        sys.exit(f"missing {base / want}")
ref = re.compile(r"ghcr\.io/robertherbaugh/(kudurru[a-z0-9-]*):([A-Za-z0-9._-]+)")
bad, seen = [], {}
for path in sorted(p for p in base.rglob("*") if p.is_file()):
    for m in ref.finditer(path.read_text(errors="replace")):
        seen.setdefault(m.group(0), set()).add(str(path.relative_to(base)))
        t = m.group(2)
        if t != tag and not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+-k" + re.escape(tag), t):
            bad.append(f"{path}: {m.group(0)}")
for r, files in sorted(seen.items()):
    print(f"{r}  ({len(files)} files)")
if not seen:
    sys.exit("no kudurru image references found")
if bad:
    sys.exit("references without the candidate tag:\n" + "\n".join(bad))
print(f"all {len(seen)} distinct kudurru image references carry {tag}")
EOF
}

# shellcheck disable=SC2329 # Called by step through "$@".
snapshot_single() {
	"$scratch/goreleaser" build --snapshot --single-target --clean || return
	./dist/kudurru_linux_amd64_v1/kudurru version || return
	sha256sum dist/kudurru_linux_amd64_v1/kudurru
	wc -c <dist/kudurru_linux_amd64_v1/kudurru
}

# shellcheck disable=SC2329 # Called by step through "$@".
snapshot_full() {
	command -v syft >/dev/null || { echo "syft is not on PATH (the sboms step needs it)"; return 1; }
	docker info >/dev/null 2>&1 || { echo "no Docker daemon at ${DOCKER_HOST:-the default socket}"; return 1; }
	# Four cross-compiled builds, archives, packages and images: a first run
	# filled a disk that had 8.5 GB free. Refuse instead of filling it. The
	# estimate only covers the checkout filesystem. A Go build cache or
	# Docker data root on a different filesystem needs its own space.
	local free
	free=$(df -Pk . | awk 'NR == 2 {print int($4 / 1048576)}')
	if [ "$free" -lt "$SNAPSHOT_MIN_FREE_GB" ]; then
		echo "only $free GB free here; the full snapshot needs an estimated $SNAPSHOT_MIN_FREE_GB GB (unverified; SNAPSHOT_MIN_FREE_GB)"
		return 1
	fi
	# goreleaser loads the snapshot ko images into the daemon as
	# goreleaser.ko.local:<version>[-debug] (hack/snapshot-images.sh); what
	# is there before the run is kept.
	hack/snapshot-images.sh list >"$scratch/images-before" || { echo "could not list the daemon's images"; return 1; }
	"$scratch/goreleaser" release --snapshot --clean --skip=publish,sign
	local status=$?
	echo "## dist/ (artifacts, without the build directories)"
	find dist -maxdepth 1 -type f -printf '%s %p\n' | sort -k2
	echo "## dist/checksums.txt"
	cat dist/checksums.txt 2>/dev/null
	local snapshot
	snapshot=$(python3 -I -c 'import json, sys; print(json.load(open(sys.argv[1]))["version"])' dist/metadata.json 2>/dev/null)
	echo "## snapshot version (dist/metadata.json): ${snapshot:-none}"
	# Check even after a partial failure. The helper verifies both inventories
	# and matches new digest tags to new version tags by image ID.
	hack/snapshot-images.sh check "$scratch/images-before" "${snapshot:-unknown}" || { [ "$status" -ne 0 ] || status=1; }
	return "$status"
}

step environment environment
step version-check make version-check
step sync-version-tests python3 -B -m unittest discover -s hack -p test_sync_version.py -v
step release-tag-rc hack/release-tag.sh rc
if [ -z "$rc" ]; then
	rc=$(hack/release-tag.sh rc 2>/dev/null | sed -n 's/^tag=v.*-rc\.//p')
fi
tag=$version-rc.${rc:-1}
if [ "$generated" = 1 ]; then
	step check-generated make check-generated
fi
step release-manifests make release-manifests RELEASE_ARTIFACT_VERSION="$tag"
step release-manifests-inspect inspect_release "$tag"
step tree-after-manifests bash -c 'git status --short; [ -z "$(git status --short)" ]'
step dashboard-build make dashboard-build
step dashboard-go-test go test -count=1 ./dashboard/...
step size make size
step goreleaser-install env GOBIN="$scratch" go install "github.com/goreleaser/goreleaser/v2@$GORELEASER_VERSION"
step goreleaser-check "$scratch/goreleaser" check
step snapshot-single-target snapshot_single
if [ "$full" = 1 ]; then
	step snapshot-full snapshot_full
fi
if [ "$live" = 1 ]; then
	step live-recursor env KUDURRU_LIVE_DNS=1 go test -count=1 -v -run '^(TestLiveInternet|TestLiveIANATrustAnchors)$' ./internal/recursor
	step live-managed-root env KUDURRU_LIVE_DNS=1 go test -count=1 -v -run '^TestLiveRootManagedBootstrap$' ./cmd/kudurru
	step live-recursive-node hack/live-recursive-node.sh bin/kudurru
fi
cleanup
trap - EXIT
step tree-clean bash -c 'git status --short; [ -z "$(git status --short)" ] && grep -c kudurru:placeholder dashboard/dist/index.html'
step disk df -h /
echo "logs in $out"
exit "$failed"
