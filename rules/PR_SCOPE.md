# Pull request scope

Each PR delivers one bounded behaviour with its tests and necessary documentation.
Refactoring, package migrations and unrelated fixes use separate prerequisite PRs.
Split vertically along contracts; every intermediate PR must remain tested and usable.

## Hard review budget

- Counted text lines (added minus deleted lines over the whole PR, floored at zero) are capped by
  `FLOWSTATE_PR_MAX_LINES` in the
  protected target branch's [`.env.ci`](../.env.ci) (currently 600), with
  per-kind overrides selected from the commit type: `FEAT` carries 1200 so a
  complete feature surface (schema, tests and wiring in one reviewed unit)
  ships as one PR, and `DOCS` carries 2000. Every other kind uses the default.
  Aim below 800 for feature PRs where the surface allows it — the wider bound
  is a ceiling for genuinely wide packets, not a target.
- Changed paths are capped by `FLOWSTATE_PR_MAX_FILES` in the same trusted
  `.env.ci` (currently 10), selected by the same commit type: `FEAT` carries
  15 so a complete surface is not split below reviewable granularity, and
  `DOCS` carries 999999 (the largest value the checker accepts), so a
  documentation set is bounded by its line and byte caps rather than its path
  count. Every other kind uses the default; completeness never excuses
  unrelated files.
- Tests, documentation, dependency files and generated files all count; deleted lines are deducted from the total.
- A move counts zero lines; added text/binary bytes (additions only) share a 128 KiB cap.
- A changed blob larger than 1 MiB fails closed. No label, title, environment flag,
  generated marker or inline waiver raises these limits.

Before pushing, from the checkout with committed work and a freshly fetched target:

```sh
make check-pr-size BASE_SHA="$(git rev-parse origin/next)"
```

Before committing further, get live feedback on the uncommitted working tree
(staged, unstaged and untracked all count) with no commit required:

```sh
make check-size-live
```

Run it after each save and before `make ai-commit`. With `make install-hooks`
(run once per clone) the factory's hook stubs run the same check at commit time,
and the committed-diff check at push time.

The target must be an ancestor. Refresh stale branches before checking. Budget the
whole diff before delegation; checkpoint and split before exceeding the cap. Keep
each agent on one item. Size is necessary, but separate review still checks cohesion.

CI uses the base revision's checker once installed, so a candidate cannot enlarge
its own allowance. Required Build depends on the size gate and fails if it fails,
skips or cancels. Expensive CI waits for this early gate. Initial installation runs
the candidate checker. Policy changes
need their own bounded PR; oversized implementation PRs are not exempted.
