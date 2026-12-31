#!/usr/bin/env bash
# ci-changes: the path filters of the workflows' `changes` jobs, in one place
# (agent.yml, ci.yml, compose.yml, dev-image.yml, interop.yml, kind.yml,
# license-server.yml, packages.yml, security.yml). Prints <filter>=true|false for each filter named, for
# $GITHUB_OUTPUT:
#
#   code         anything outside docs/, dev-docs/, docs-site/, website/,
#                branding/ and license-server/: the product and its tests
#   go           what can change a Go build, its tests or the images: `code`
#                without the files of dashboard/ that are not Go. The
#                dashboard has its own jobs, which also run its Go package
#                and the browser tests against a real node
#   agent        what can change the Kudurru Agent for laptops and desktops
#                (agent.yml): ee/agent/, the packages it shares with the server
#                (internal/boundary, TestAgentFilterCoversImports), its scripts
#                in hack/, its icon and how it is built and released
#   portal       what can change the license portal (license-server.yml):
#                license-server/, branding/ (the portal embeds the logos,
#                palette and email artwork), internal/license/ and
#                hack/licensegen/ (the golden vectors, trusted keyring and
#                shared/catalog.ts follow them) and its workflow
#   portal-scan  what can change the portal image's scan (security.yml):
#                the portal's paths and the scan policy
#   fuzz, postgres (ci.yml), kind, packages, interop (their workflows)
#                the daily suites: true on a pull request into
#                release-candidate or release, unless they passed on the same
#                tree (TESTED below), and on one into main only when
#                it changes what the suite itself is made of (the regexes below).
#                The daily run on main covers every other change.
#
# The jobs are skipped rather than the workflows filtered with paths, because
# a skipped job satisfies a required status check and a workflow that never
# runs does not. Every filter is true unless git can list the changes: a
# tag, a scheduled or manual run, a new branch or an unreachable
# force-pushed base runs everything. A change to this script runs every
# filter.
#
#   hack/ci-changes.sh <filter>...
#
# TESTED is what hack/ci-tested.sh found: the pull request of this merge passed
# the workflow on the same tree. With true every filter is false; with a list
# of filters (a promotion) those are.
#
# The base and head come from the event (GITHUB_EVENT_NAME,
# GITHUB_EVENT_PATH); BASE, HEAD and BASE_REF override them, e.g. to try a filter
# locally: BASE=origin/main HEAD=HEAD hack/ci-changes.sh agent code portal
set -euo pipefail

[ $# -gt 0 ] || { echo "usage: hack/ci-changes.sh <filter>..." >&2; exit 2; }
for f in "$@"; do
  case "$f" in
    agent | code | go | portal | portal-scan | fuzz | postgres | kind | packages | interop) ;;
    *) echo "hack/ci-changes.sh: unknown filter $f" >&2; exit 2 ;;
  esac
done

docs='^(docs|dev-docs|docs-site|website|license-server|branding)/'
ui='^dashboard/'
agent='^(ee/agent/|internal/(deviceproto|devicecred|version)/|hack/agent-|branding/assets/favicon\.ico$|\.goreleaser\.yaml$|go\.(mod|sum)$|Makefile$|\.github/workflows/agent[^/]*\.yml$)'
portal='^(license-server/|branding/|internal/license/|hack/licensegen/)|^\.github/workflows/license-server\.yml$'
policy='^(Makefile|trivy\.yaml|\.trivyignore\.yaml|\.github/workflows/security\.yml)$'
self='^hack/ci-changes\.sh$'

into=${BASE_REF:-} # the branch a pull request merges into
if [ -z "${BASE+x}" ] && [ -n "${GITHUB_EVENT_PATH:-}" ]; then
  case "${GITHUB_EVENT_NAME:-}" in
    pull_request | pull_request_target)
      BASE=$(jq -r '.pull_request.base.sha // ""' "$GITHUB_EVENT_PATH")
      HEAD=$(jq -r '.pull_request.head.sha // ""' "$GITHUB_EVENT_PATH")
      into=$(jq -r '.pull_request.base.ref // ""' "$GITHUB_EVENT_PATH")
      # A stacked pull request counts everything main does not have yet, not
      # only what it adds to the branch below. It can be retargeted to main
      # without a new run and merged before that branch; ci-tested.sh would
      # then skip main's run for changes this one had filtered out. Without
      # origin/main (a shallow checkout) everything runs.
      [[ "$into" == main || "$into" == release* ]] || BASE=origin/main ;;
    push)
      if [[ "${GITHUB_REF:-}" != refs/tags/* ]]; then
        BASE=$(jq -r '.before // ""' "$GITHUB_EVENT_PATH")
        HEAD=$(jq -r '.after // ""' "$GITHUB_EVENT_PATH")
      fi ;;
  esac
fi
BASE=${BASE:-}
HEAD=${HEAD:-HEAD}

known=false
files=""
if [[ -n "$BASE" && ! "$BASE" =~ ^0+$ ]] && files=$(git diff --name-only "$BASE...$HEAD") && [ -n "$files" ]; then
  known=true
fi

# any <regex>: some changed file matches.
any() { grep -Eq "$1" <<<"$files"; }

# suite <regex>: a daily suite is due, as its own files changed or the pull
# request promotes to release-candidate or release.
suite() { [[ "$into" == release* ]] || any "$1"; }

# fuzz_target: some changed test file defines a fuzz target.
fuzz_target() {
  grep -Fxq -f <(git grep -lE '^func Fuzz' "$HEAD" -- '*_test.go' | sed 's/^[^:]*://') <<<"$files"
}

for f in "$@"; do
  v=true
  if [[ " ${TESTED:-} " == *" true "* || " ${TESTED:-} " == *" $f "* ]]; then
    v=false
  elif [ "$known" = true ] && ! any "$self"; then
    case "$f" in
      agent) any "$agent" || v=false ;;
      code) grep -Eqv "$docs" <<<"$files" || v=false ;;
      go) grep -Eqv "$docs|$ui" <<<"$files" || any '^dashboard/.*\.go$' || v=false ;;
      portal) any "$portal" || v=false ;;
      portal-scan) any "$portal|$policy" || v=false ;;
      fuzz) suite '^(hack/fuzz\.sh$|test/fuzz/)|/testdata/fuzz/|^\.github/workflows/ci\.yml$' || fuzz_target || v=false ;;
      postgres) suite '^internal/central/|^\.github/workflows/ci\.yml$' || v=false ;;
      kind) suite '^(hack/kind-e2e\.sh$|hack/kind/|deploy/helm/|\.github/workflows/kind\.yml$)' || v=false ;;
      packages) suite '^(hack/(package-lifecycle|agent-package-smoke)\.sh$|deploy/systemd/|ee/agent/packaging/linux/|\.goreleaser\.yaml$|\.github/workflows/packages\.yml$)' || v=false ;;
      interop) suite '^(hack/(lab-dockerd|pinned-interop|test-knot-[^/]*|test-dnsdist-live)\.sh$|test/interop/|images/dnsdist/|ee/edge/dnsdist/|\.github/workflows/interop\.yml$)' || v=false ;;
    esac
  fi
  echo "$f=$v"
done
