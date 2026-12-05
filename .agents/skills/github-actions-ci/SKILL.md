---
name: github-actions-ci
description: "Write or review GitHub Actions workflows (.github/workflows/) securely and reproducibly, following
  GitHub's hardening guidance and FlowState's CI rules. Use before editing any workflow or CI gate."
---

# GitHub Actions CI

Authority: `rules/CI_QUALITY.md`, `rules/MERGE_ADMISSION.md`. CI changes are policy changes: they need their own bounded
PR,
and a candidate cannot enlarge its own allowance (CI uses the base revision's checker).

## Rules

Targets for every workflow; `ci-next.yml` meets most of them and `ci.yml` does not yet (it grants
`security-events: write` at the top level and has no `timeout-minutes` or `concurrency`). Pinning by SHA
is current practice in both.

- Least privilege: top-level `permissions:` read-only (`contents: read`); widen per job, only where needed.
- Pin third-party actions to a full commit SHA with a version comment, as `ci.yml` does. Never a moving tag or branch.
- Treat all event data (PR title, branch name, body, issue text) as untrusted. Never interpolate `${{ github.event... }}`
  into `run:`; pass through `env:` and quote it in the script.
- Avoid `pull_request_target` and `workflow_run` with untrusted checkouts. Set `persist-credentials: false` on checkout
  where pushes are not needed.
- Secrets: scoped, never echoed, not available to fork PRs. Prefer OIDC short-lived credentials over stored keys.
- Every job has `timeout-minutes` and a `concurrency` group; caches are keyed on lockfile hashes.
- Required Build must depend on every mandatory prerequisite and fail if one fails, skips or cancels.
- Do not add retry-until-green. Fix flaky tests; a rerun is only for infrastructure failures.
- Keep logic in repo scripts (`make` targets) so it runs identically locally; the workflow only wires.

## Verify

```sh
actionlint                               # if installed; checks syntax and expressions
make check-documentation check-code-quality BASE_SHA=$(git rev-parse origin/next)
git diff --stat origin/next              # still within the PR budget
```

## Sources (official)

- Workflow syntax: <https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-syntax>
- Security hardening: <https://docs.github.com/en/actions/security-for-github-actions/security-guides/security-hardening-for-github-actions>
- Secure use reference: <https://docs.github.com/en/actions/reference/security/secure-use>
- SLSA supply-chain levels: <https://slsa.dev/spec/v1.0/>
