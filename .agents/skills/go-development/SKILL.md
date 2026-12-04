---
name: go-development
description: "Write, change or review FlowState Go code (internal/, cmd/) to the official Go guidance and the
  repository's layering, error, concurrency and documentation rules. Use before any Go edit."
---

# Go development

Authority: repository rules win over general advice. Read `rules/ARCHITECTURE.md`, `rules/CODE_STYLE.md`
and `rules/DOCUMENTATION.md` first. Toolchain is Go 1.26 (`go.mod`).

## Layout and layering (ADR-001)

- `cmd/flowstate` calls `internal/app` only. Never import `session` or `store` from `cmd`.
- `app` composes consumer-owned ports (`provider`, `tool`) over adapters (`store`, `oauth`, provider packages).
- Define interfaces in the package that *consumes* them, small ones ("accept interfaces, return structs").
- Named types live in `types.go` or `*_types.go`; functions and mutable variables elsewhere.
- No `util`, `common` or `types` catch-all packages. snake_case file names, lowercase package names.

## Errors

- Return errors; do not panic for expected failures. Wrap with context: `fmt.Errorf("load skill %q: %w", name, err)`.
- Compare with `errors.Is` / `errors.As`, never `==` or type assertions (`errorlint` enforces it).
- Error strings are lowercase, unpunctuated. Handle every returned error (`errcheck`); never discard to get CI green.
- Define sentinel or typed errors only when callers branch on them.

## Concurrency and cancellation

- Pass `context.Context` as the first parameter; never store it in a struct (`containedctx`). Use
  `NewRequestWithContext` (`noctx`).
- Every goroutine has an owner, a stop signal and a way to be waited on. Document who closes each channel (the sender).
- Guard shared state with a mutex or confine it to one goroutine; run tests with `-race`.
- Close what you open (`bodyclose`, `rowserrcheck`); `defer` cleanup right after the successful acquire.

## Style

- Run `gofmt`/`goimports` output as-is; group imports std, external, internal.
- Short names for short scopes; exported names are PascalCase and need a doc comment that starts with the identifier
  and states errors, ownership and concurrency contracts (see `go.dev/doc/comment`).
- Prefer early returns, no `else` after `return`; keep functions small (`gocyclo` limit 25).
- Zero values should be useful; avoid ambient mutable globals and `init()` wiring. Compose explicitly in `internal/app`.
- Use `os.Root` / `filepath` rules for untrusted paths; use `crypto/rand` for secrets.

## Verify

```sh
go build ./... && go vet ./...
make fmt lint          # golangci-lint v2 config in .golangci.yml
make test              # Ginkgo, race, randomised (see ginkgo-testing)
make check-code-contract BASE_SHA=$(git rev-parse origin/next)
```

Run the narrowest package first (`go test ./internal/<pkg>/...`), then the make targets.

## Sources (official)

- Effective Go: <https://go.dev/doc/effective_go>
- Code Review Comments: <https://go.dev/wiki/CodeReviewComments>
- Google Go Style Guide: <https://google.github.io/styleguide/go/>
- Doc comments: <https://go.dev/doc/comment>
- Module layout: <https://go.dev/doc/modules/layout>
- Errors: <https://go.dev/blog/go1.13-errors>
- Context: <https://go.dev/blog/context>
- Pipelines and cancellation: <https://go.dev/blog/pipelines>
- Race detector: <https://go.dev/doc/articles/race_detector>
- Diagnostics (pprof, trace): <https://go.dev/doc/diagnostics>
- golangci-lint: <https://golangci-lint.run/docs/>
