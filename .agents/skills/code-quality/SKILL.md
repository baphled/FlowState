---
name: code-quality
description: "Keep FlowState changes small, cohesive, readable and measurably clean (size budgets, complexity limits,
  refactoring discipline, documentation, commit hygiene). Use before finishing any change and when a function, file or
  PR is growing."
---

# Code quality

Authority: `rules/PR_SCOPE.md` and `docs/development/PR-BUDGETS.md` (size), `rules/CODE_STYLE.md` and
`rules/DOCUMENTATION.md` (style and docs). This skill restates none of their figures.

## Budgets (hard gates, no waivers)

- Figures live in `docs/development/PR-BUDGETS.md` and the protected `.env.ci`; read them there, they differ by commit type.
- `make check-size-live` and `make check-pr-size` measure the default tier only. Use the kind-aware check in
  `docs/development/PR-BUDGETS.md` for the tier of your commit type.
- Go and Python structure limits are enforced by `make check-code-contract` and `make check-python-contract`.
- One PR delivers one outcome. Refactoring is a separate prerequisite PR, never padding.

## Principles

- **Cohesion**: one reason to change per package, file and function. Dependencies point inward (`rules/ARCHITECTURE.md`).
- **Simplicity**: smallest change that satisfies the spec; no speculative abstraction, no dead code, no commented-out code.
- **Names** explain intent; comments explain *why* and contracts, not what.
- **Duplication**: remove after the third occurrence, not before; wrong abstractions cost more than copies.
- **Refactor on green**: behaviour-preserving steps with specs passing at every step; never mix with behaviour change.
- **Errors and edges** are part of the feature: handle, test and document them.
- **Docs travel with code**: update guides, ADRs and examples in the same change (`rules/DOCUMENTATION.md`); check local
  links.
- **Commits**: Conventional Commits subject (`feat(scope): ...`); commit only via `make ai-commit FILE=<message-file>`;
  never `git commit` directly, never skip hooks (`RECORD=` is the fetched
  Project-Metadata cache the target requires).

## Definition of done

```sh
make fmt lint
make test
make check                 # fmt, lint, test and e2e; the contracts below run separately
make check-code-contract BASE_SHA=$(git rev-parse origin/next)
make check-python-contract BASE_SHA=$(git rev-parse origin/next)
make check-documentation BASE_SHA=$(git rev-parse origin/next)
```

State only gates you actually ran, with their output.

## Smells to act on

Long parameter lists, boolean flags, deep nesting, god structs, shared mutable state, `interface{}`/`any` leaks,
tests that mirror the implementation, TODOs without an owner, magic numbers, copy-pasted blocks.

## Sources (official)

- Refactoring (Fowler): <https://martinfowler.com/books/refactoring.html>
- Effective Go: <https://go.dev/doc/effective_go>
- Google Go Style Guide: <https://google.github.io/styleguide/go/>
- Conventional Commits: <https://www.conventionalcommits.org/en/v1.0.0/>
- Google engineering practices (small changes): <https://google.github.io/eng-practices/review/developer/small-cls.html>
