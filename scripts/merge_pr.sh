#!/usr/bin/env bash
# Squash-merge an admitted PR carrying exactly one Project-Metadata trailer.
# Implements rules/MERGE_ADMISSION.md 'Squash merge trailer policy': repo squash
# defaults (PR_TITLE + BLANK) produce a trailer-less tip, so every squash merge
# must pass an explicit --subject/--body built from the admitted PR head commit.
# The admission status the profile names (checks.admission_context in the
# factory.toml beside this script) must be SUCCESS on the head, and its
# description must name the tip of the base branch the publisher evaluated the
# head against; that tip must still be the live tip of the base when the merge
# is run: a success that stands on a moved tip is refused for every head, with
# no exemption path (PLAN-SDLC-001 WIRING2.2, the trusted-transition rule). The
# script runs no gate code and cannot check who published the status; branch
# protection pins the context to the publisher's App, which covers that.
# Usage: scripts/merge_pr.sh --pr <number> [--base <branch>] [--dry-run]
set -euo pipefail

readonly PROFILE="$(dirname "${BASH_SOURCE[0]}")/../factory.toml"
readonly TIP_RE='\(tip ([0-9a-f]{40})\)$'
readonly BASE_RE='^[A-Za-z0-9][A-Za-z0-9._/-]*$'
readonly SHA_RE='^[0-9a-f]{40}$'
readonly TRAILER_RE='^Project-Metadata: dropbox:/FlowState/Metadata/attempts/[^/]+/[^/]+\.json$'
readonly SUBJECT_RE='^(feat|fix|docs|style|refactor|perf|test|build|ci|chore|revert)(\([a-zA-Z0-9_-]+\))?!?: .+'

# The admission context is the profile's: read once, from the profile beside the
# script (never from the working directory, never from the environment, so no
# stray value can redirect the admission check). A profile that is missing,
# unreadable or names no context prints nothing here; the check after `usage`
# turns that into a usage error, before any gh call.
admission_context() {
    # Any failure (no file, malformed, no such key, a value of the wrong shape) is
    # the Python error's own exit: nothing is printed here and the caller refuses.
    python3 -I - "$PROFILE" 2>/dev/null <<'CONTEXT'
import sys, tomllib

with open(sys.argv[1], "rb") as handle:
    value = tomllib.load(handle)["checks"]["admission_context"]
if not (isinstance(value, str) and value.strip() == value and value):
    sys.exit(1)
sys.stdout.write(value)
CONTEXT
}

die() { echo "merge_pr: $*" >&2; exit 1; }
usage() {
    echo 'Usage: scripts/merge_pr.sh --pr <number> [--base <branch>] [--dry-run]' >&2
    exit "${1:-0}"
}
ADMISSION_CONTEXT=$(admission_context) || true
[[ -n $ADMISSION_CONTEXT ]] || { echo "merge_pr: $PROFILE names no checks.admission_context" >&2; usage 2; }
readonly ADMISSION_CONTEXT
# An interrupt during the checks ends the script before any merge, whatever the
# foreground gh call does with the signal.
trap 'die "interrupted"' INT

pr='' base='' dry_run=false
while [[ $# -gt 0 ]]; do
    case "$1" in
        --pr) [[ $# -ge 2 ]] || usage 1; pr=$2; shift 2 ;;
        --base) [[ $# -ge 2 && -n $2 ]] || usage 1; base=$2; shift 2 ;;
        --dry-run) dry_run=true; shift ;;
        -h|--help) usage 0 ;;
        *) echo "merge_pr: unknown argument: $1" >&2; usage 1 ;;
    esac
done
[[ $pr =~ ^[0-9]+$ ]] || usage 1
# The base is placed in an API path, so it is validated before any gh call.
base=${base:-next}
[[ $base =~ $BASE_RE && $base != *..* && $base != *//* && $base != */ && $base != *.lock ]] \
    || die "invalid --base $(printf '%q' "$base")"

# Step 1: the PR must exist, be OPEN, non-draft, mergeable, and target the base.
if ! pr_json=$(gh pr view "$pr" --json state,isDraft,mergeable,baseRefName,headRefOid,title); then
    die "PR $pr not found"
fi
field() { jq -r "$1" <<<"$pr_json"; }
[[ $(field .state) == OPEN ]] || die "PR $pr state is '$(field .state)', expected OPEN"
[[ $(field .isDraft) == false ]] || die "PR $pr is a draft"
[[ $(field .mergeable) == MERGEABLE ]] || die "PR $pr is not mergeable"
[[ $(field .baseRefName) == "$base" ]] || die "PR $pr base is '$(field .baseRefName)', expected '$base'"
# The trailing `\n.` keeps $() from trimming the id's own trailing newline
# off before it is validated.
head=$(field .headRefOid && echo .)
head=${head%$'\n.'}
[[ $head =~ $SHA_RE ]] || die "PR $pr headRefOid is not a 40-character lowercase hex object id"
title=$(field .title)

# Resolve the repository for gh api calls: GH_REPO wins, else the origin remote
# (git@github.com:OWNER/REPO.git or https://github.com/OWNER/REPO.git).
repo=${GH_REPO:-$(git remote get-url origin \
    | sed -E 's#.*github\.com[:/]##; s#\.git$##')}
[[ $repo =~ ^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$ ]] \
    || die "cannot resolve repository (set GH_REPO=OWNER/REPO); got '$repo'"

# Step 2: the admission status must be SUCCESS on the head
# (its newest status of the context), and its description must name the tip the
# runner evaluated the head against: `... (tip <40-hex>)` on one line (WIRING2.1).
# A success published before that carries no tip and is refused until the
# runner's next scan republishes it.
if ! status_json=$(gh api "repos/$repo/commits/$head/status"); then
    die "cannot read commit status for $head"
fi
# One selection chooses the state and the description together, so the two can
# never come from different statuses; the trailing `\n.` keeps $() from trimming
# the description's own trailing newline off before it is validated.
selected=$(jq -r --arg ctx "$ADMISSION_CONTEXT" \
    '[.statuses[]? | select(.context == $ctx)] | first | (.state // "ABSENT") + "\t" + (.description // "")' <<<"$status_json" && echo .)
selected=${selected%$'\n.'}
state=${selected%%$'\t'*}
state=${state^^}
description=${selected#*$'\t'}
[[ $state == SUCCESS ]] || die "status $ADMISSION_CONTEXT on $head is '$state', expected SUCCESS"
[[ $description != *$'\n'* && $description != *$'\r'* ]] \
    || die "status $ADMISSION_CONTEXT on $head spans more than one line"
[[ $description =~ $TIP_RE ]] || die "status $ADMISSION_CONTEXT on $head names no tip"
tip=${BASH_REMATCH[1]}

# Steps 3+4: the head commit must carry exactly one well-formed trailer.
if ! commit_json=$(gh api "repos/$repo/commits/$head"); then
    die "cannot read commit $head"
fi
message=$(jq -r .commit.message <<<"$commit_json")
count=$(grep -cE '^Project-Metadata:' <<<"$message" || true)
[[ $count -eq 1 ]] || die "expected exactly 1 Project-Metadata trailer on $head, found $count"
trailer=$(grep -E '^Project-Metadata:' <<<"$message" || true)
grep -Eq "$TRAILER_RE" <<<"$trailer" || die "trailer '$trailer' does not match the dropbox attempts pattern"

# Step 5: the subject is the PR title suffixed with the PR number (next
# convention: every final merged commit is traceable to its PR): single
# line, Conventional-Commit-like before suffixing.
[[ $title != *$'\n'* ]] || die 'PR title spans multiple lines'
grep -Eq "$SUBJECT_RE" <<<"$title" || die "PR title '$title' is not a Conventional Commit subject"
subject="$title (#$pr)"

# Step 6: the tip the success was published at must still be the live tip of
# the base branch, read afresh now: a success standing on a moved tip is refused.
if ! live=$(gh api "repos/$repo/branches/$base" --jq .commit.sha && echo .); then
    die "cannot read the tip of $base"
fi
live=${live%$'\n.'}
[[ $live =~ $SHA_RE ]] \
    || die "the tip of $base read back as $(printf '%q' "${live:0:80}") is not a 40-character lowercase hex sha"
[[ $live == "$tip" ]] \
    || die "tip moved: $ADMISSION_CONTEXT on $head was published at $tip, but $base is now $live"

# Step 7: squash-merge with the explicit subject and the single trailer body.
if [[ $dry_run == true ]]; then
    echo "gh pr merge $pr --squash --subject $(printf '%q' "$subject") --body $(printf '%q' "$trailer")"
    exit 0
fi
# The checks are done: from here the signal is gh's to report, so a merge that
# gh completes is not reported as interrupted.
trap - INT
gh pr merge "$pr" --squash --subject "$subject" --body "$trailer"
