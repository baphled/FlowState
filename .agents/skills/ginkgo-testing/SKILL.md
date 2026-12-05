---
name: ginkgo-testing
description: "Write or change Go tests under FlowState's Ginkgo v2 and Gomega contract (one expectation per spec,
  parallel, randomised, race-safe). Use before adding or editing any *_test.go. Cucumber, Godog and Gherkin are
  forbidden."
---

# Ginkgo v2 / Gomega testing

Authority: `rules/BDD_WORKFLOW.md` and the Dropbox `/FlowState/Dev/governance/RULE-TEST-FRAMEWORK.md`
(read it before test work). A changed test file must satisfy the contract in full.

## Workflow (test first)

1. Write the spec for the behaviour; run it and confirm it fails *for the right reason*.
2. Make the smallest change that passes.
3. Refactor with the specs green.
4. Never delete a test to satisfy a gate; keep the failure cases.

## Shape

- The only `TestX` is the suite entry: `RegisterFailHandler(Fail)` then `RunSpecs`. No new plain `TestX` behaviour tests.
- `Describe` the unit, `When`/`Context` the situation, `It` the outcome. Names read as sentences.
- **One behavioural expectation per `It`/`Specify`/table `Entry`.** Setup error checks (`Expect(err).NotTo(HaveOccurred())`)
  are explicit and do not count as the behaviour. Do not hide assertions in helpers or bundle outcomes in composite matchers.
- Shared setup in `BeforeEach`, never in mutable container-level initialisers (spec pollution; `ginkgolinter` checks it).
- Use `DescribeTable` for input/output variations. Use `DeferCleanup` for teardown.

## Isolation (specs run in parallel processes, random order)

- Fresh fixtures per spec: `GinkgoT().TempDir()`, `httptest.NewServer`, ephemeral ports, injected dependencies.
- No shared files, databases or ambient process state (`os.Setenv`, `os.Chdir`); use `GinkgoT().Setenv`.
- No `Serial`/`Ordered`, no `t.Parallel()` inside Ginkgo, no focused (`F`) or pending (`P`/`X`) specs, no runtime `Skip`.
- Prefer fakes at consumer-owned ports over mocks of concrete types. No live provider or network calls.

## Async and time

- `Eventually` / `Consistently` with explicit timeout and polling interval, and a cancellable context.
- Never `time.Sleep` to wait for behaviour; inject a clock or wait on a signal.

## Failures matter

Cover error paths, cancellation, timeouts and cleanup (goroutine and file-handle leaks), not just the happy path.

## Verify

```sh
ginkgo --race --randomize-all -r ./internal/<pkg>   # narrow first
make test
make check-test-contract BASE_SHA=$(git rev-parse origin/next)
```

Reproduce a failure with the printed `--seed`. `ginkgolinter` enforces `Expect(...).To`, valid async intervals and
no focus containers. No retry-until-green.

## Sources (official)

- Ginkgo: <https://onsi.github.io/ginkgo/>
- Gomega: <https://onsi.github.io/gomega/>
- Go testing package: <https://pkg.go.dev/testing>
- Race detector: <https://go.dev/doc/articles/race_detector>
