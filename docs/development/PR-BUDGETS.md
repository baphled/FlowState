# Change-type PR review budgets

The *protected target* `.env.ci` defines the default and typed budgets; PRs never read their own edited
policy. The line budget is added lines minus deleted lines over the whole PR, floored at zero, including tests and
docs; a move counts zero lines. Added-byte
(128 KiB, added bytes only) and changed-blob (1 MiB) caps remain in force. This is not an exemption from
cohesive scope, actual agent verification, exact-head CI or source guards.

| Conventional title | Branch prefix | Line limit | Path limit |
| --- | --- | ---: | ---: |
| `feat(...)` | `feature/` | 1,200 | 15 |
| `docs(...)` | `docs/` | 2,000 | 999,999 |
| `fix`, `refactor`, `test`, `perf`, `chore`, `revert` | the matching prefix | 600 | 10 |

These are the values in `.env.ci` (`FLOWSTATE_PR_MAX_LINES`, `_FEAT`, `_DOCS`, `FLOWSTATE_PR_MAX_FILES`,
`_FEAT`, `_DOCS`); a kind without its own key uses the default. A test pins them. The docs path limit is the
largest value the checker accepts (it requires a positive integer of at most 999999), so documentation is bounded
by its 2,000 lines and 128 KiB, not by path count; cohesion is still a review matter.

## Checking a change against its own tier

`make check-pr-size` and `make check-size-live` call the software factory's `pr-budget` and `size-live` gates.
Each gate reads the protected `.env.ci` from the base commit and selects the tier for the branch prefix. The
factory holds the logic, so this repository keeps no selector to run by hand:

```sh
make check-pr-size BASE_SHA="$(git rev-parse origin/next)"   # the committed diff
make check-size-live                                         # the working tree
```

The selector refuses a title whose change type differs from the branch prefix. The `pre-commit` and `pre-push`
stubs run the same gates.

An exception is a policy change, not a waiver: on 2026-11-21 the owner approved one pull request above the
bounds (#373), and it was made by raising the bounds in two reviewed policy changes (#372, #376) and
restoring them in a third once it had merged.

The protected selector requires matching title and branch types. Misclassification
is a review finding, not a workaround for the size limit. CI uses the protected
base policy and selector (once rolled out), and `pre-push` uses the corresponding
trusted local base. Merges into `next` re-evaluate the squash subject's change
type. A larger cross-package feature may still require splitting for semantic
cohesion; reclassifying an oversized change without changing its behaviour is
not a valid correction.
