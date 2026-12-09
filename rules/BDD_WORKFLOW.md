# Go testing contract

Read the current Dropbox `/FlowState/Dev/governance/RULE-TEST-FRAMEWORK.md` before
work or resumption. Use Ginkgo v2 and Gomega, pinned in go.mod; Cucumber, Godog,
Gherkin, and new plain TestX behavioural functions are forbidden. The ordinary
TestX entry point only registers Gomega failure handling and calls RunSpecs.

Each It/Specify/table-entry body owns one behavioural expectation. Keep required
setup error checks explicit; move shared setup into BeforeEach, not mutable
container initializers. Do not hide extra behavioural assertions in helpers or
bundle unrelated outcomes in composite matchers. The AST gate checks syntax;
independent review checks the meaning and preserved failure coverage.

Specs run in parallel processes and randomized order. Use independent temporary
resources, httptest servers and ports, explicit dependency injection, fresh
fixtures and DeferCleanup. Do not share files/databases, mutate ambient process
state or rely on another spec's results. Serial/Ordered need a separately reviewed
policy change rather than a local waiver. Do not call t.Parallel inside Ginkgo.

Use bounded Eventually/Consistently for observable asynchronous behaviour, with
explicit timeouts/polling and cancellation. No arbitrary time.Sleep, live provider
calls, focused/pending specs or runtime Skip in required coverage. Prefer fakes at
ports and local fixtures. Exercise failures, cancellation and resource cleanup.

## Migration and required checks

Existing unchanged legacy tests continue to execute with go test; migration is
in small package PRs. A changed test file must satisfy the new contract in full.
The guard compares actual PR base to committed HEAD, with rename detection off,
so a rename does not exempt legacy tests. Working-copy edits cannot hide a committed
violation; use explicit `--worktree` only for a precommit preview. Do not delete tests to make the gate pass;
retain the behavioural cases and review coverage changes.

`make test` runs five bounded Ginkgo invocations (Store, App, CLI, Tool and the
15 light suites), each with process parallelism, full randomization, race
detection, fail-on-pending, fail-on-empty and its own `--timeout`, so no suite
spends another's deadline. Suite order is random only inside the light shard.
Every shard runs after a failure (`make -k`) and `make test` then exits non-zero.
Each shard prints its own random seed; retain failures in Dropbox Metadata
and reproduce with that shard's command and `--seed`. No retry-until-green gate
or Copilot quota dependency.

Run `make check-test-contract BASE_SHA=<actual PR base SHA>`, `make check` and the
required Actions jobs. ginkgolinter additionally checks matcher usage, async
intervals, focused containers and container-state pollution. Passing syntax/lint
checks does not prove that an assertion is meaningful; independent review remains
required. No merge is authorized by this testing change.

## Test-file ownership and pairing

**One implementation file, at most one companion test file.** A changed or
new `foo_test.go` must have an existing `foo.go` in the same package and
directory in the committed candidate. A companion may contain many independent
Ginkgo `It`/table specifications; this is a file-ownership rule, **not** a
limit of one behavioural test. Do not introduce acceptance-number, fixture,
qualification, or catch-all `*_test.go` suites that are not companions to
an implementation file. Move coverage to its owning implementation's test
file, preserving existing behavioural assertions.

The sole structural exception is `suite_test.go`, which bootstraps Ginkgo.
That exception must not become a catch-all behavioural suite. Existing
untouched legacy files remain migration debt; any changed test file must
satisfy this rule. New implementation files should have an appropriately
scoped companion rather than gathering unrelated tests in a shared file.

`make check-test-contract BASE_SHA=<actual PR base>` now validates exact
committed test-to-implementation pairing before the AST/Ginkgo contract.
The same command is enforced in PR CI against `next`. An explicit
`--worktree` run is only a local preview, not a merge receipt. Semantic
ownership of methods spanning files is still checked by independent review.
