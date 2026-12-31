#!/usr/bin/env bash
# ci-tested: whether a run brings code that a pull request already passed the
# workflow on. Prints tested=<value> for $GITHUB_OUTPUT, which the `changes`
# jobs of agent.yml, ci.yml, compose.yml, interop.yml, kind.yml, packages.yml
# and security.yml hand to hack/ci-changes.sh as TESTED.
#
#   hack/ci-tested.sh <workflow file> [<filter>...]
#                                e.g. hack/ci-tested.sh ci.yml code go fuzz
#
# A push to a branch: true when all of these hold.
#
#   - its head is a merge of two parents
#   - the pull request's branch contained the tip of main it was merged into,
#     and the merge changed nothing, so the pull request's run (which tests
#     the merge) tested this exact tree
#   - the workflow's latest pull_request run on the branch's head succeeded:
#     a pull request merged before its run finished is tested on main
#
# A squash or rebase merge has one parent and is always tested on main.
#
# A promotion, the pull request from main into release-candidate or from
# release-candidate into release: the filters (hack/ci-changes.sh) that need
# not run again. The merge must give the tree of the promoted branch, whose
# tip must be a merge that holds the conditions above. A run that succeeded
# may still have skipped jobs: a pull request into main runs no daily suite,
# and only what it changed. So a filter counts only when it was true for that
# pull request; the others run. Without filters in the arguments (security.yml:
# new CVEs arrive without a code change) a promotion runs everything.
#
# In every other case, including a failed API call, it is false: run
# everything. Needs the full history, GH_TOKEN with actions: read, and
# GITHUB_REPOSITORY, GITHUB_EVENT_NAME, GITHUB_REF and GITHUB_BASE_REF.
set -euo pipefail

[ $# -ge 1 ] || { echo "usage: hack/ci-tested.sh <workflow file> [<filter>...]" >&2; exit 2; }
workflow=$1
shift

result() { # <true|false|filters> <reason>
  echo "hack/ci-tested.sh: $2" >&2
  echo "tested=$1"
  exit 0
}
tree() { git rev-parse "$1^{tree}"; }

merge=HEAD # the merge whose pull request may have passed
from=""    # a promotion: the branch that pull request merged into
case "${GITHUB_EVENT_NAME:-}" in
  push) [[ "${GITHUB_REF:-}" == refs/heads/* ]] || result false "not a branch" ;;
  pull_request)
    case "${GITHUB_BASE_REF:-}" in
      release-candidate) from=main ;;
      release) from=release-candidate ;;
      *) result false "not a promotion" ;;
    esac
    [ $# -gt 0 ] || result false "$workflow always runs on a promotion"
    # The checkout is GitHub's merge of the pull request into its base.
    merge=$(git rev-parse -q --verify 'HEAD^2') || result false "HEAD is not the merge of a pull request"
    [ "$(tree HEAD)" = "$(tree "$merge")" ] ||
      result false "the merge into $GITHUB_BASE_REF differs from the promoted branch" ;;
  *) result false "not a push or a pull request" ;;
esac

read -r -a parents <<<"$(git show -s --format=%P "$merge")"
[ "${#parents[@]}" -eq 2 ] || result false "$merge is not a merge of two parents"
base=${parents[0]} head=${parents[1]}
[ "$(tree "$merge")" = "$(tree "$head")" ] ||
  result false "the merge differs from the pull request's head"

# `created` guards a candidate's run, below.
run=$(gh api --method GET "repos/$GITHUB_REPOSITORY/actions/workflows/$workflow/runs" \
  -f head_sha="$head" -f event=pull_request -f per_page=100 \
  --jq '.workflow_runs | max_by(.run_number) // {} | "\(.conclusion // "none") \(.created_at // "1970-01-01T00:00:00Z" | fromdateiso8601)"') ||
  result false "the runs of $workflow on $head could not be read"
read -r conclusion created <<<"$run"

# The run tested the merge into the base as it was then. main is in the pull
# request's branch, so an older main gives the same tree. release-candidate
# has merge commits that main does not: its run must be newer than its tip.
if ! git merge-base --is-ancestor "$base" "$head"; then
  [ "$from" = release-candidate ] || result false "the pull request's branch was behind main"
  [ "${created:-0}" -ge "$(git show -s --format=%ct "$base")" ] ||
    result false "$workflow ran on $head before $base was in $from"
fi
[ "$conclusion" = success ] ||
  result false "$workflow on $head: ${conclusion:-none}"
[ -n "$from" ] || result true "$workflow passed on $head, the same tree"

# What that pull request ran: its filters, from the same script and files.
# Without a list of changes ci-changes.sh says true for every filter, which
# would claim too much here.
changes=$(git diff --name-only "$base...$head") && [ -n "$changes" ] ||
  result false "the changes of the pull request of $head could not be listed"
ran=$(BASE=$base HEAD=$head BASE_REF=$from TESTED='' "$(dirname "$0")/ci-changes.sh" "$@") ||
  result false "the filters of $head could not be read"
ran=$(sed -n 's/=true$//p' <<<"$ran" | paste -sd' ' -)
[ -n "$ran" ] || result false "$workflow passed on $head, the same tree, but skipped its jobs"
result "$ran" "$workflow passed on $head, the same tree, with: $ran"
