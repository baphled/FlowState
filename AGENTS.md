# FlowState contributor and agent bootstrap

Before starting, delegating or resuming, read the actual current Dropbox files:

1. `/FlowState/Dev/00-AGENT-READ-FIRST.md` and `/FlowState/Dev/AGENTS.md`.
2. Current owner decisions, code/documentation contract and relevant M1 contracts.
3. `/FlowState/Metadata/ACTIVE.json`, the assigned packet and referenced evidence.

Pass verified source text/hashes and the bounded contract to children; do not
assume prompt inheritance. Missing sources, changed scope or failed checks stop
writes to the affected packet. Follow current roles, one item per agent and shared
budgets. The coordinator arranges genuinely separate review.

## Source and documentation contracts

Read [code ownership](rules/ARCHITECTURE.md), [documentation standards](rules/DOCUMENTATION.md)
and [Ginkgo testing](rules/BDD_WORKFLOW.md). Keep domain/port/adaptor boundaries,
explicit composition and cohesive packages. Named types belong in owning-package
`types.go` or `*_types.go`; implementation and mutable variables stay elsewhere.
No catch-all types/common/util packages or inline rule waivers.

Document public APIs, invariants, ownership, errors and concurrency/cancellation
where relevant. Update affected guides with the code. Check local links and
examples against the candidate. A linter cannot establish semantic quality.

Use Ginkgo v2/Gomega with one behavioural expectation per spec, explicit setup
checks, isolated fixtures, cleanup and parallel randomized race tests. Preserve
failure coverage during refactoring. No Cucumber/Godog/Gherkin or new plain TestX
behavioural functions. Read the current Dropbox test rule before test work.

## Delivery and evidence

Read [CI and merge admission](rules/CI_QUALITY.md) before changing CI.
Every mandatory Build prerequisite must succeed. Separate exact-head review,
observed agent identity and merge authorisation remain required.

Fetch actual `origin/next`; work in a registered feature worktree inside the
verified bare root. Do not commit directly to `main`/`next` or transplant prototype
runtime. An unmerged prerequisite needs an explicit scoped disposition in Dropbox.
Keep PRs small and run the actual commands/hooks; never bypass protection. Work on one PR at a time, and
read [the delivery process](docs/development/DELIVERY-PROCESS.md) for the review bar and the practices that keep
delivery fast.
Read [the PR review budget](rules/PR_SCOPE.md): one outcome, with the changed-line
limit set by `FLOWSTATE_PR_MAX_LINES` in the protected target branch's `.env.ci`
(currently 600), and at most 10 paths including tests/docs. Estimate before delegation; checkpoint
and split before exceeding it. Refactoring is a separate prerequisite, not padding.

```sh
make check
make check-size-live        # live working-tree budget check after each save, before ai-commit
make check-pr-size BASE_SHA=<actual-pr-base-sha>
make check-code-quality BASE_SHA=<actual-pr-base-sha>
make check-documentation BASE_SHA=<actual-pr-base-sha>
make install-hooks          # once per clone: repo-managed pre-commit/pre-push hooks
make check-admission-commits BASE_SHA=<actual-pr-base-sha>
make check-admission PR=<number> BASE_SHA=<actual-pr-base-sha> # after review and CI
make session-start          # requires installed/configured admission runner; fails on startup errors
```

Read [admission preflight setup](rules/CI_QUALITY.md#local-admission-preflight).
Before every push, validate actual parent-bound metadata and manifests, not only
the admission unit tests. After a rebase/amend, refresh affected external records
and obtain exact-head re-review. Before merge, attach the real `Agent-Review:`
reference to the PR description and run the live read-only preflight. A local
pass never substitutes for the trusted `flowstate/merge-admission` status.
Install the [packaged admission runner](rules/STATUS_ISSUER.md#packaged-development-runner)
before development. Never replace a missing publisher with a green source-test status.

Keep packets, outputs, qualifications, AI attribution and review receipts only in
Dropbox Metadata. Never guess a model/provider/harness or synthesize human review.
Commit only the neutral Project-Metadata reference to a real external record.
Native Git identity and GitHub checks/reviews remain native facts.

Re-query exact-candidate checks and material review findings before any separately
authorized merge. This contract grants no merge authority. After actual exact-head
approval, clean only registered, safely pushed, clean worktrees; preserve hidden,
ignored, untracked, unpushed work and unmerged branches. Installed harness identity,
leases, budgets and live compliance are not proved by these offline source gates.
