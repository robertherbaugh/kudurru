#!/usr/bin/env bash
# ci-tested: whether a push to main brings code its pull request already
# passed a workflow on. Prints tested=true|false for $GITHUB_OUTPUT; the
# `changes` jobs of agent.yml, ci.yml, compose.yml and security.yml skip their
# jobs when it is true.
#
#   hack/ci-tested.sh <workflow file>      e.g. hack/ci-tested.sh ci.yml
#
# It is true only when all of these hold, and false (run everything) in every
# other case, including a failed API call:
#
#   - the event is a push to a branch and its head is a merge of two parents
#   - the pull request's branch contained the tip of main it was merged into,
#     and the merge changed nothing, so the pull request's run (which tests
#     the merge) tested this exact tree
#   - the workflow's latest pull_request run on the branch's head succeeded:
#     a pull request merged before its run finished is tested on main
#
# A squash or rebase merge has one parent and is always tested on main.
# Needs the full history, GH_TOKEN with actions: read, GITHUB_REPOSITORY and
# GITHUB_EVENT_NAME.
set -euo pipefail

[ $# -eq 1 ] || { echo "usage: hack/ci-tested.sh <workflow file>" >&2; exit 2; }
workflow=$1

result() { # <true|false> <reason>
  echo "hack/ci-tested.sh: $2" >&2
  echo "tested=$1"
  exit 0
}

[ "${GITHUB_EVENT_NAME:-}" = push ] || result false "not a push"
[[ "${GITHUB_REF:-}" == refs/heads/* ]] || result false "not a branch"

read -r -a parents <<<"$(git show -s --format=%P HEAD)"
[ "${#parents[@]}" -eq 2 ] || result false "HEAD is not a merge of two parents"
base=${parents[0]} head=${parents[1]}
git merge-base --is-ancestor "$base" "$head" ||
  result false "the pull request's branch was behind main"
[ "$(git rev-parse 'HEAD^{tree}')" = "$(git rev-parse "$head^{tree}")" ] ||
  result false "the merge differs from the pull request's head"

conclusion=$(gh api --method GET "repos/$GITHUB_REPOSITORY/actions/workflows/$workflow/runs" \
  -f head_sha="$head" -f event=pull_request -f per_page=100 \
  --jq '.workflow_runs | max_by(.run_number) | .conclusion // "none"') ||
  result false "the runs of $workflow on $head could not be read"
[ "$conclusion" = success ] ||
  result false "$workflow on $head: ${conclusion:-none}"
result true "$workflow passed on $head, the same tree"
