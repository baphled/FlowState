# FlowState contributor and agent bootstrap

Before starting, delegating or resuming, read the actual current Dropbox files:

1. `/FlowState/Dev/00-AGENT-READ-FIRST.md` and `/FlowState/Dev/AGENTS.md`.
2. Current owner decisions, code/documentation contract and relevant M1 contracts.
3. `/FlowState/Metadata/ACTIVE.json`, the assigned packet and referenced evidence.

Pass verified source text/hashes and the bounded contract to children; do not
assume prompt inheritance. Missing sources, changed scope or failed checks stop
writes to the affected packet. Follow current roles, one item per agent and shared
budgets. The coordinator arranges genuinely separate review.

## Route by task

| Task | Governing files | Skill under `.agents/skills/` |
| --- | --- | --- |
| Go code, package boundaries, types | [`rules/ARCHITECTURE.md`](rules/ARCHITECTURE.md), [`rules/CODE_STYLE.md`](rules/CODE_STYLE.md) | [`go-development`](.agents/skills/go-development/SKILL.md) |
| Go tests | [`rules/BDD_WORKFLOW.md`](rules/BDD_WORKFLOW.md) | [`ginkgo-testing`](.agents/skills/ginkgo-testing/SKILL.md) |
| Python scripts | [`rules/PYTHON_SOURCE_CONTRACT.md`](rules/PYTHON_SOURCE_CONTRACT.md) | [`python-scripts`](.agents/skills/python-scripts/SKILL.md) |
| Shell and Make | the [`Makefile`](Makefile) | [`shell-and-make`](.agents/skills/shell-and-make/SKILL.md) |
| Workflows and CI | [`rules/CI_QUALITY.md`](rules/CI_QUALITY.md) | [`github-actions-ci`](.agents/skills/github-actions-ci/SKILL.md) |
| Web console | [`rules/ARCHITECTURE.md`](rules/ARCHITECTURE.md) (the `internal/webui` row) | [`vue-typescript-web`](.agents/skills/vue-typescript-web/SKILL.md) |
| Documentation | [`rules/DOCUMENTATION.md`](rules/DOCUMENTATION.md) | [`code-quality`](.agents/skills/code-quality/SKILL.md) |
| Branches and commits | [`rules/branch-naming.md`](rules/branch-naming.md) | [`shell-and-make`](.agents/skills/shell-and-make/SKILL.md) |
| PR size and scope | [`rules/PR_SCOPE.md`](rules/PR_SCOPE.md), [`docs/development/PR-BUDGETS.md`](docs/development/PR-BUDGETS.md) | [`code-quality`](.agents/skills/code-quality/SKILL.md) |
| Shipping a change | [`docs/development/DELIVERY-PROCESS.md`](docs/development/DELIVERY-PROCESS.md), [`rules/CI_QUALITY.md#local-admission-preflight`](rules/CI_QUALITY.md#local-admission-preflight), [`rules/STATUS_ISSUER.md#packaged-development-runner`](rules/STATUS_ISSUER.md#packaged-development-runner) | [`shell-and-make`](.agents/skills/shell-and-make/SKILL.md) |
| Reviewing | [`docs/development/REVIEW-DISPATCH.md`](docs/development/REVIEW-DISPATCH.md), [`docs/development/REVIEW-HANDOFF.md`](docs/development/REVIEW-HANDOFF.md), [`rules/REVIEW_SIGNATURE.md`](rules/REVIEW_SIGNATURE.md) | [`code-review`](.agents/skills/code-review/SKILL.md) |
| Merge admission | [`rules/MERGE_ADMISSION.md`](rules/MERGE_ADMISSION.md) | [`code-review`](.agents/skills/code-review/SKILL.md) |
| Security | [`rules/CI_QUALITY.md`](rules/CI_QUALITY.md) | [`secure-development`](.agents/skills/secure-development/SKILL.md) |
| Planning | the start-here list | [`planning-and-design`](.agents/skills/planning-and-design/SKILL.md) |

## Always-rules

- Work only in a registered feature worktree from fetched `origin/next`, never on
  `main` or `next` (`/FlowState/Dev/AGENTS.md`).
- One PR at a time ([`docs/development/DELIVERY-PROCESS.md`](docs/development/DELIVERY-PROCESS.md));
  no hook skipped on a feature branch and no protection bypassed (`/FlowState/Dev/AGENTS.md`;
  `/FlowState/Dev/governance/DELIVERY-PIPELINE.md` names the one release exemption).
- Ginkgo v2 and Gomega only, no Cucumber, Godog or Gherkin
  ([`rules/BDD_WORKFLOW.md`](rules/BDD_WORKFLOW.md)).
- Packets, evidence, attribution and review receipts live only in Dropbox Metadata,
  and a commit carries only the Project-Metadata reference (`/FlowState/Dev/AGENTS.md`).
- This file grants no merge authority: separate exact-head review and the trusted
  `flowstate/merge-admission` status are required ([`rules/CI_QUALITY.md`](rules/CI_QUALITY.md)).
