# Delivery process

How a change goes from an idea to `next`, and the practices that keep it fast. It records what cost time on the
ADR-012, ADR-013 and ADR-014 work (22 to 29 November 2026) so a new session does not repeat it. The merge gates
themselves are in [CI and merge admission](../../rules/CI_QUALITY.md) and the size limits in
[the PR budgets](PR-BUDGETS.md); this page covers how people and agents work within them.

## Rules

1. **One PR at a time**, from implementation to merge. Do not start, stack, prepare, push, review or attest a second
   PR while one is open, and do not create a worktree for further work. Parallel PRs cause rebases, stale line cites,
   repeated reviews and lost staged work. The coordinator moves on only after the merge.
2. **Decide, do not invent.** Take the design from what Pi, Claude Code and OpenCode do, and mark claims about the last
   two that cannot be checked as *recalled*. Configuration is the source of truth. Ask the owner only for a genuine
   unknown.
3. **A PR's size is measured, not estimated.** Before shipping, check `git diff --cached --numstat` (added lines only;
   deletions are free) and the path count against the budget (feature changes 1200 lines and 15 paths, others 600 and
   10, docs 2000 lines and 999999 paths).
   A review fix that needs a new path goes into the next packet and the PR body says so.

## Review

- **Do not assume a defect exists.** P0 to P2 block the merge. Report P2 only for a false claim that would mislead a
  reader, a behaviour that breaks a gate or a stated contract, or, in a design document, something that would make an
  implementer build the wrong thing. Wording, style, stale line cites in dated text and gaps the PR body already
  states are P3 and do not block.
- **ADRs and design documents get at most two review rounds.** What is left becomes a P3 or is carried by the packet
  that implements it, which is reviewed on its own. ADR-014 took seven rounds of about 30 minutes each; the later
  rounds found wording and plan accuracy, not wrong designs.
- **A delta round checks only the delta**, in about 10 minutes.
- Verify a claim against the code (`git log -S <symbol>`, grep), never against a PR title: "built in #N" must name
  the commit that introduced the symbol.

## Mistakes that cost a full cycle

| Mistake | Practice |
|---|---|
| A non-table line over 120 columns, found by the full preflight about 8 minutes into a ship | Run `make check-documentation BASE_SHA=<sha>` first. A line over the limit is only exempt when no whitespace follows column 120. |
| A cited `file.go:line` or PR number that is stale | Cite by symbol; where a line number is kept, check it against the candidate. Say in the document which cites are dated. |
| Reflowing a paragraph that contains list items or table rows | Edit the one sentence or row in place. |
| A README sentence that promises a change that was then reverted | Re-read the prose after every revert. |
| A fix that pushes a packet over its budget | Re-type it as a feature PR, or take it in the next packet. |
| A flaky test that fails a mandatory job three times | Rerun once; if it recurs, fix the test in its own PR before anything else merges. |

## Models and tools

Use the strongest model for design and security-shaped review, and a mid-tier model for implementation. Later docs
rounds and delta rounds do not need high thinking. A local model (Ollama) is free and offline, and is suitable only where
the proof is a command's output: running the gate commands and reporting pass or fail with the failing lines, counting
changed lines and paths, listing lines over 120 columns, checking that cited files and PR numbers exist. It must not
give a review verdict or a design or security judgement. Where a check is deterministic, a script beats any model.

## Releasing

A release promotes the integration branch (`next`) to `main`, where the Release workflow and semantic-release
cut the version, tag, GitHub release, `CHANGELOG.md`, `VERSION` and the `chore(release)` commit. The release tool
(the software factory's release tool, run by `make release`) is the only route; it never chooses a version
or creates a tag.

What the tool does, in order:

1. **Prepare.** Refuse a candidate that is not the live `next` tip (an explicit `--boundary` SHA must be on it),
   whose required checks are not all green, or whose `main..candidate` range holds nothing releasable. The required
   checks are `next`'s live contexts minus the names in the candidate's `reconcile.json` `pr_only_contexts`
   (`flowstate/merge-admission`, which a squash commit never carries). Back up
   `main`'s branch protection and refuse a backup that could not be restored.
2. **Lift.** Relax `main`'s protection (admins no longer enforced, the pull-request requirement dropped); nothing
   else changes, and force-push and deletion stay off.
3. **Publish.** `git merge --no-ff` of the candidate into `main` with the message
   `Merge branch 'next' into main for release`, assert the two-parent merge and that every original commit stays
   reachable, then push with `--no-verify` (the one authorised hook exemption, since the pre-push hook rejects
   `main`).
4. **Wait** for the Release workflow on the pushed merge. The wait is interrupt-safe: a first interrupt keeps
   waiting so the bot's release push is not blocked; a second aborts.
5. **Verify.** Observe the `chore(release)` bot commit and its tag — the version is read, never chosen — and
   confirm the published assets.
6. **Restore, always.** Restore the protection backup on every path, read it back and compare it; a mismatch is an
   incident (exit 6) even when the release itself succeeded.

Every step is logged to a dated evidence record under `Metadata/attempts/YYYY-MM-DD-release-*`, sealed with the
sha256 of each file. Use `--dry-run` to run the prepare checks and record the lift payload without lifting,
merging or pushing. Exit codes: `0` released, `2` a refused release, `6` a protection restore mismatch. Wait for
the `chore(release)` commit before the next release, and cut one coherent theme at a time.
