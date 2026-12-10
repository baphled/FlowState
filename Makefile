# Canonical non-secret CI budget, overridden locally by a private .env.
-include .env.ci
-include .env
export FLOWSTATE_PR_MAX_LINES

.PHONY: all build run test test-e2e fmt lint check clean help ai-commit check-ai-attribution list-ai-commits install-tools check-pr-size check-size-live install-hooks check-python-contract test-store test-app test-cli test-tool test-rest worktree-new worktree-remove
.PHONY: web-install web-contract web-build web-typecheck web-lint web-lint-selftest web-test web-coverage web-test-contract web-test-contract-selftest web-size web-embed web-embed-check web-digest web-embed-verify web-e2e web-perf web-soak
.PHONY: check-admission-commits check-admission merge-pr preflight preflight-guard
.PHONY: reconcile check-reconciliation session-gate
.PHONY: package-admission-runner install-admission-runner admission-runner-start admission-runner-stop admission-runner-status

package-admission-runner: ## Package committed admission runner and its pinned dependency manifest
	python3 -B -m scripts.admission_service package

install-admission-runner: package-admission-runner ## Validate private config and install the packaged user service
	python3 -B -m scripts.admission_service install

admission-runner-start admission-runner-stop admission-runner-status: ## Manage the configured admission runner
	python3 -B -m scripts.admission_service $(patsubst admission-runner-%,%,$@)

check-admission-commits: ## Validate actual commit evidence before push (external cache or Dropbox read token)
	python3 -B -m scripts.admission_preflight --base "$(BASE_SHA)" --head "$(or $(HEAD_SHA),$(shell git rev-parse HEAD))"

check-admission: ## Validate live exact-head PR review/evidence/Build; never publish a status
	python3 -B -m scripts.admission_preflight --phase ready --repo baphled/FlowState --pr "$(PR)" --base "$(BASE_SHA)" --head "$(or $(HEAD_SHA),$(shell git rev-parse HEAD))"

reconcile: ## Run the reconciliation gate for one admitted packet (CHECKPOINT=<name> PACKET=<id> [CANDIDATE_SHA=<sha>])
	@python3 -B -m scripts.reconcile_gate --checkpoint "$(CHECKPOINT)" --packet "$(PACKET)" --candidate "$(or $(CANDIDATE_SHA),$(shell git rev-parse HEAD))"

check-reconciliation: ## Run the reconciliation gate test suites
	python3 -B -m unittest discover -s scripts/tests -p 'test_reconcile_*.py' -v

# The release tool is the software factory's, linked into the folder factory.toml names under [paths] links.
# The project's home is `.factory` beside its repository: beside the bare repository, or beside a normal clone's
# working tree. Nothing here names a user's folder; each can be overridden on the command line.
FACTORY_LINKS ?= $(shell python3 -c 'import os,tomllib;print(os.path.expanduser(tomllib.load(open("factory.toml","rb"))["paths"]["links"]))')
FACTORY_RELEASE ?= $(FACTORY_LINKS)/release_cli.py
FACTORY_RELEASE_HOME ?= $(shell git rev-parse --path-format=absolute --git-common-dir | sed 's#/\.git$$##')/.factory

release: ## Cut a release from the integration tip ([BOUNDARY=<sha>] [DRY_RUN=1])
	FACTORY_HOME="$(FACTORY_RELEASE_HOME)" python3 -B "$(FACTORY_RELEASE)" --worktree "$(CURDIR)" $(if $(BOUNDARY),--boundary $(BOUNDARY),) $(if $(DRY_RUN),--dry-run,)

release-restore: ## Restore main protection from a release record (RECORD=<dir>)
	FACTORY_HOME="$(FACTORY_RELEASE_HOME)" python3 -B "$(FACTORY_RELEASE)" --worktree "$(CURDIR)" --restore "$(RECORD)"

merge-pr: ## Squash-merge an admitted PR carrying exactly one Project-Metadata trailer (PR=N [BASE=next] [DRY_RUN=1])
	bash scripts/merge_pr.sh --pr "$(PR)" $(if $(BASE),--base "$(BASE)") $(if $(DRY_RUN),--dry-run)

check-pr-size: ## Bound the complete committed PR diff (BASE_SHA=actual target)
	python3 -B scripts/pr_size.py --base "$(BASE_SHA)" --head "$$(git rev-parse HEAD)"

check-size-live: ## Live working-tree (staged+unstaged+untracked) budget check, no commit needed
	@BASE="$${BASE_SHA:-$$(git merge-base HEAD origin/next 2>/dev/null || git rev-parse origin/next)}"; \
	python3 -B scripts/pr_size.py --live --base "$$BASE"

install-hooks: ## Point git at the repo-managed .githooks directory
	git config core.hooksPath .githooks

# Binary name
BINARY_NAME=flowstate
BUILD_DIR=./build

# Go parameters
GOCMD=go
GOBUILD=$(GOCMD) build
GOTEST=$(GOCMD) test
GOFMT=$(GOCMD) fmt
GOVET=$(GOCMD) vet
GOMOD=$(GOCMD) mod
GINKGO_PROCS ?= 2
GINKGO_COMPILERS ?= 2
# make test runs five Ginkgo invocations, not one recursive run, because a
# recursive run has one --timeout shared by every suite: a slow suite spent the
# budget of the suites after it. Each heavy suite (store, app, CLI, tool) runs
# alone with its own deadline; the 15 light suites share the last one. make -k
# runs every shard after a failure and exits non-zero. Each shard prints its
# own random seed. The defaults are overridable: make test-cli TEST_CLI_TIMEOUT=30s.
GINKGO ?= $(GOCMD) run github.com/onsi/ginkgo/v2/ginkgo
GINKGO_FLAGS := --procs=$(GINKGO_PROCS) --compilers=$(GINKGO_COMPILERS) --randomize-all --randomize-suites --fail-on-pending --fail-on-empty --keep-going --race
TEST_CLI_TIMEOUT ?= 7m
TEST_STORE_TIMEOUT ?= 7m
TEST_APP_TIMEOUT ?= 6m
TEST_TOOL_TIMEOUT ?= 6m
TEST_REST_TIMEOUT ?= 4m
TEST_REST_DIRS := ./scripts ./internal/agent ./internal/metadata ./internal/provider ./internal/providerhealth ./internal/server ./internal/session ./internal/skill ./internal/swarm ./internal/webui

# Default target
all: check build

#
# Build
#

build: ## Build the binary
	@echo "Building $(BINARY_NAME)..."
	@mkdir -p $(BUILD_DIR)
	$(GOBUILD) -o $(BUILD_DIR)/$(BINARY_NAME) ./cmd/flowstate

run: build ## Build and run the application
	@echo "Running $(BINARY_NAME)..."
	$(BUILD_DIR)/$(BINARY_NAME)

clean: ## Clean build artifacts
	@echo "Cleaning..."
	@rm -rf $(BUILD_DIR)
	@rm -f coverage.out

#
# Testing
#

test: ## Run every non-e2e Ginkgo spec once in five bounded shards (make test-e2e runs the e2e specs; make check runs both)
	$(MAKE) -k test-store test-app test-cli test-tool test-rest

test-store: ## Run the Store suite with its own deadline
	$(GINKGO) -r $(GINKGO_FLAGS) --timeout=$(TEST_STORE_TIMEOUT) ./internal/store

test-app: ## Run the App suite with its own deadline
	$(GINKGO) -r $(GINKGO_FLAGS) --timeout=$(TEST_APP_TIMEOUT) ./internal/app

test-cli: ## Run the non-e2e CLI suite with its own deadline
	$(GINKGO) -r $(GINKGO_FLAGS) --label-filter='!e2e' --timeout=$(TEST_CLI_TIMEOUT) ./cmd/flowstate

test-tool: ## Run the Tool suite with its own deadline
	$(GINKGO) -r $(GINKGO_FLAGS) --timeout=$(TEST_TOOL_TIMEOUT) ./internal/tool

test-rest: ## Run the 15 light suites with one shared deadline
	$(GINKGO) -r $(GINKGO_FLAGS) --timeout=$(TEST_REST_TIMEOUT) $(TEST_REST_DIRS)

test-e2e: ## Run the CLI end-to-end matrix suite against the real built binary
	$(GOCMD) run github.com/onsi/ginkgo/v2/ginkgo --procs=$(GINKGO_PROCS) --compilers=$(GINKGO_COMPILERS) --label-filter=e2e --fail-on-pending --race --timeout=8m ./cmd/flowstate

check-test-contract: ## Check changed tests (BASE_SHA=exact PR base)
	python3 -B -m unittest discover -s scripts/tests -p test_test_contract.py
	python3 -B -m unittest discover -s scripts/tests -p test_test_layout.py
	python3 -B scripts/base_checkers.py run --base "$(BASE_SHA)" -- python3 -B scripts/check_test_contract.py --base "$(BASE_SHA)"

test-coverage: ## Run tests with coverage
	@echo "Running tests with coverage..."
	$(GOTEST) -v -coverprofile=coverage.out ./...
	$(GOCMD) tool cover -html=coverage.out

#
# Code Quality
#

fmt: ## Format code
	@echo "Formatting code..."
	$(GOFMT) ./...

lint: ## Run linters, then prove the five defect linters fire on the probe module
	@echo "Running linters..."
	$(GOVET) ./...
	@if command -v staticcheck >/dev/null 2>&1; then staticcheck ./...; fi
	@if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run && sh scripts/lint_probe.sh "$$(command -v golangci-lint)"; fi
	@if command -v deadcode >/dev/null 2>&1 && go list -f '{{if eq .Name "main"}}{{.ImportPath}}{{end}}' ./... 2>/dev/null | grep -q .; then deadcode ./...; fi

check: fmt lint test test-e2e ## Run all checks

# Local mirror of most blocking CI jobs, run on the committed HEAD. The tools
# are pinned to the versions CI uses and everything runs on the Go toolchain
# go.mod names: the pinned linter cannot read export data from a newer Go,
# which is how a machine with a newer system Go ends up with a linter that
# reports nothing but typecheck errors.
# Both lint targets end with scripts/lint_probe.sh: a clean run proves nothing fires,
# so the probe lints a deliberately violating module and fails unless each of the five
# defect linters reports its shape (the config tripwire covers drift; this covers inertia).
GOLANGCI_LINT_VERSION := v2.11.3
GOSEC_VERSION := v2.30.0
REPO_GOTOOLCHAIN := go$(shell sed -n 's/^go //p' go.mod)
# Targets stay relative: make cannot use a prerequisite path containing a space.
TOOLS_BIN := bin/tools
GOLANGCI_LINT := $(TOOLS_BIN)/golangci-lint-$(GOLANGCI_LINT_VERSION)
GOSEC := $(TOOLS_BIN)/gosec-$(GOSEC_VERSION)

$(GOLANGCI_LINT):
	GOTOOLCHAIN='$(REPO_GOTOOLCHAIN)' GOCMD='$(GOCMD)' bash scripts/install_go_tool.sh github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) golangci-lint "$@"

$(GOSEC):
	GOTOOLCHAIN='$(REPO_GOTOOLCHAIN)' GOCMD='$(GOCMD)' bash scripts/install_go_tool.sh github.com/securego/gosec/v2/cmd/gosec@$(GOSEC_VERSION) gosec "$@"

# CI sees the committed tree, so uncommitted edits must not decide the result.
preflight-guard:
	@test -n "$(BASE_SHA)" || { echo 'preflight: BASE_SHA=<PR base sha> is required' >&2; exit 2; }
	@test -z "$$(git status --porcelain)" || { echo 'preflight: it verifies the committed HEAD; commit or discard local changes first' >&2; exit 2; }

preflight: export GOTOOLCHAIN := $(REPO_GOTOOLCHAIN)
preflight: preflight-guard $(GOLANGCI_LINT) $(GOSEC) ## Run most blocking CI checks on the committed HEAD (BASE_SHA=PR base)
	$(GOBUILD) ./...
	GOOS=windows $(GOVET) ./...
	GOOS=darwin $(GOVET) ./...
	"$(CURDIR)/$(GOLANGCI_LINT)" run
	sh scripts/lint_probe.sh "$(CURDIR)/$(GOLANGCI_LINT)"
	cfgdir=$$(mktemp -d) && { python3 -B scripts/base_checkers.py config --base "$(BASE_SHA)" --dest "$$cfgdir/golangci-contract.yml" && "$(CURDIR)/$(GOLANGCI_LINT)" run --config "$$cfgdir/golangci-contract.yml" --new-from-rev="$(BASE_SHA)" --whole-files; rc=$$?; rm -rf "$$cfgdir"; exit $$rc; }
	out=$$(mktemp -d) && { python3 -B scripts/security_gate.py --base "$(BASE_SHA)" --scanner "$(CURDIR)/$(GOSEC)" --output "$$out/reports"; rc=$$?; rm -rf "$$out"; exit $$rc; }
	@sh scripts/ensure_node_modules.sh
	python3 -B -m unittest scripts.tests.test_admission_preflight.ToolPins scripts.tests.test_admission_preflight.UnrecognisedToolInstall
	$(MAKE) check-documentation BASE_SHA="$(BASE_SHA)"
	$(GOTEST) -race -count=1 ./...

check-code-contract: ## Check committed changed Go structure (BASE_SHA=PR base)
	python3 -B -m unittest discover -s scripts/tests -p 'test_*code_contract*.py'
	python3 -B scripts/base_checkers.py run --base "$(BASE_SHA)" -- python3 -B scripts/check_code_contract.py --base "$(BASE_SHA)"

check-python-contract: ## Check committed Python complexity and test ownership (BASE_SHA=PR base)
	python3 -B -m unittest discover -s scripts/tests -p 'test_*python_contract*.py' -v
	python3 -B scripts/base_checkers.py run --base "$(BASE_SHA)" -- python3 -B -m scripts.check_python_contract --base "$(BASE_SHA)"

check-code-quality: check-code-contract ## Run pinned contract linter after installation
	cfgdir=$$(mktemp -d) && { python3 -B scripts/base_checkers.py config --base "$(BASE_SHA)" --dest "$$cfgdir/golangci-contract.yml" && golangci-lint run --config "$$cfgdir/golangci-contract.yml" --new-from-rev="$(BASE_SHA)" --whole-files; rc=$$?; rm -rf "$$cfgdir"; exit $$rc; }


check-documentation: ## Check committed documentation (BASE_SHA=PR base)
	node --test scripts/tests/docs_contract.test.mjs
	node scripts/check_docs.mjs --base "$(BASE_SHA)"


#
# Web console (vite + vue). Every path outside /ui/ is an API path, so the build must
# reference assets under /ui/ only. The base check is an independent oracle: it reads the
# built index.html, not vite.config.ts. The router history must sit on that same Vite base,
# which the built bundle inlines, so web-build checks the router source instead: it fails
# unless router/index.ts creates its history with createWebHistory(import.meta.env.BASE_URL)
# and names no other base. The check reads every createWebHistory( occurrence, comments
# included, so a comment cannot satisfy it. web-install guards both manifest files: without
# them npm resolves the repository root package.json (commitlint) instead and reports success.
#
# web-lint runs the ESLint binary that npm ci installed inside web/ and nothing else: never one that
# npx downloads, a global install or a parent directory supplies, so a missing web/node_modules
# fails the target instead of linting with a different linter. ESLint lints the JavaScript, the
# TypeScript and the Vue single-file components with the three recommended rule sets, and
# eslint.config.js adds the layer direction as no-restricted-imports pattern groups keyed on the
# file's own directory under src/, which hold before those directories exist. The target then
# runs Prettier --check over the console's own files, never the lockfile or the fixtures: an
# unformatted file fails it like a lint error. eslint.config.js ends with eslint-config-prettier,
# which turns off the ESLint formatting rules Prettier owns, so ESLint judges behaviour and
# Prettier alone judges layout. ESLint runs with --max-warnings 0: a warning fails the target like
# an error, so no rule can be relaxed to "warn" to get a file through the gate.
# The files under web/eslint-fixtures/ are intentionally violating and ignored by web-lint.
# web-lint-selftest lints each with --no-ignore and passes only when the tool exits exactly 1 with
# the expected finding, so an inert rule set (exit 0) and a crash or config error (exit 2) both
# fail it; each layer finding is asserted by its import path, so a dropped pattern group fails it
# too. A stdin probe feeds the same violation to ESLint under an ordinary file name without
# --no-ignore, so a config that ignores every file fails it as well.
#

web-install: ## Install web console dependencies with npm ci (fails on lockfile drift)
	@for f in package.json package-lock.json; do test -f web/$$f || { echo "web-install: web/$$f is missing" >&2; exit 1; }; done
	cd web && npm ci --ignore-scripts
	@test -d web/node_modules/json-schema-to-typescript || { echo "web-install: json-schema-to-typescript is not installed; web/package.json must pin it as a devDependency for make web-contract" >&2; exit 1; }

# web-contract generates web/src/contract/http.ts fresh from schemas/http.json on every run: one
# exported TypeScript type per top-level key (api-error becomes ApiError), compiled by the
# json-schema-to-typescript devDependency that web-install put in web/node_modules, so it makes no
# network call. The file is gitignored (web/.gitignore) and inside the tsconfig src include, so
# web-typecheck consumes it; it is rebuilt from the live keys, so it cannot drift from the schema.
# A key the generator cannot compile fails the target and leaves no partial file behind.
web-contract: ## Generate web/src/contract/http.ts from schemas/http.json (one exported type per top-level key)
	@test -f schemas/http.json || { echo "web-contract: schemas/http.json is missing" >&2; exit 1; }
	@test -d web/node_modules/json-schema-to-typescript || { echo "web-contract: json-schema-to-typescript is not installed; run make web-install" >&2; exit 1; }
	@mkdir -p web/src/contract
	@cd web && node -e 'const fs=require("fs");const {compile}=require("json-schema-to-typescript");const defs=JSON.parse(fs.readFileSync("../schemas/http.json","utf8"));const pascal=k=>k.split(/[^A-Za-z0-9]+/).filter(Boolean).map(w=>w[0].toUpperCase()+w.slice(1)).join("");(async()=>{let out="/* eslint-disable */\n/* Generated by make web-contract from schemas/http.json. Do not edit; do not commit. */\n";for(const k of Object.keys(defs)){const n=pascal(k);out+="\n"+await compile({...defs[k],title:n},n,{bannerComment:"",additionalProperties:false,cwd:".."});}fs.writeFileSync("src/contract/http.ts.tmp",out);fs.renameSync("src/contract/http.ts.tmp","src/contract/http.ts");})().catch(e=>{console.error("web-contract: "+e.message);process.exit(1)})' || { rm -f web/src/contract/http.ts.tmp; exit 1; }

web-build: ## Build the web console; fail unless the router history base is the Vite base and index.html refs /ui/ only
	@router=web/src/router/index.ts; \
	test -f "$$router" || { echo "web-build: $$router is missing" >&2; exit 1; }; \
	bases=$$(grep -oE 'createWebHistory\([^)]*\)' "$$router"); \
	test "$$bases" = 'createWebHistory(import.meta.env.BASE_URL)' || { \
		echo "web-build: $$router must create its history with createWebHistory(import.meta.env.BASE_URL) and no other base; found:" >&2; \
		printf '%s\n' "$${bases:-(no createWebHistory call)}" >&2; exit 1; }
	rm -rf web/dist
	cd web && npm run build
	@html=web/dist/index.html; \
	test -f "$$html" || { echo "web-build: $$html was not built" >&2; exit 1; }; \
	refs=$$(grep -oE '(src|href)="[^"]*"' "$$html"); \
	test -n "$$refs" || { echo "web-build: $$html references no script or stylesheet" >&2; exit 1; }; \
	bad=$$(printf '%s\n' "$$refs" | grep -v '="/ui/'); \
	test -z "$$bad" || { echo "web-build: $$html references assets outside /ui/:" >&2; printf '%s\n' "$$bad" >&2; exit 1; }

web-typecheck: ## Typecheck the web console with vue-tsc under strict TypeScript
	cd web && npm run typecheck

web-lint: ## Lint the web console strictly: ESLint over .js, .ts and .vue, zero warnings allowed, then Prettier --check
	@test -x web/node_modules/.bin/eslint || { echo "web-lint: web/node_modules/.bin/eslint is missing; run make web-install" >&2; exit 1; }
	@test -x web/node_modules/.bin/prettier || { echo "web-lint: web/node_modules/.bin/prettier is missing; run make web-install" >&2; exit 1; }
	cd web && ./node_modules/.bin/eslint . --max-warnings 0
	cd web && ./node_modules/.bin/prettier --check src '*.ts' '*.js' index.html '*.json' '!package-lock.json'

web-lint-selftest: ## Prove that web-lint rejects each violation: every fixture must exit exactly 1 with its expected finding (0 = inert, 2 = crash)
	@cd web || exit 1; eslint=./node_modules/.bin/eslint; prettier=./node_modules/.bin/prettier; fixtures=eslint-fixtures; \
	test -x "$$eslint" || { echo "web-lint-selftest: $$eslint is missing; run make web-install" >&2; exit 1; }; \
	test -x "$$prettier" || { echo "web-lint-selftest: $$prettier is missing; run make web-install" >&2; exit 1; }; \
	probe() { bin=$$1; want=$$2; shift 2; if out=$$("$$bin" "$$@" 2>&1); then rc=0; else rc=$$?; fi; \
		test "$$rc" -eq 1 || { echo "web-lint-selftest: $${bin##*/} $$* exited $$rc, expected exactly 1 (0 = inert, 2 = crash or config error):" >&2; printf '%s\n' "$$out" >&2; exit 1; }; \
		printf '%s' "$$out" | grep -q "$$want" || { echo "web-lint-selftest: $${bin##*/} $$* exited 1 without the expected $$want finding:" >&2; printf '%s\n' "$$out" >&2; exit 1; }; }; \
	probe "$$eslint" no-unused-vars --no-ignore "$$fixtures/bad.js"; \
	probe "$$eslint" no-unused-vars --stdin --stdin-filename lint-probe.js < "$$fixtures/bad.js"; \
	probe "$$eslint" stores/x --no-ignore "$$fixtures/src/api/bad-import.ts"; \
	probe "$$eslint" internal/x --no-ignore "$$fixtures/src/api/bad-import.ts"; \
	probe "$$eslint" stores/x --stdin --stdin-filename src/api/probe.ts < "$$fixtures/src/api/bad-import.ts"; \
	probe "$$eslint" no-explicit-any --no-ignore "$$fixtures/src/api/bad-any.ts"; \
	probe "$$eslint" jsdoc/require-jsdoc --no-ignore "$$fixtures/src/api/missing-jsdoc.ts"; \
	probe "$$eslint" multi-word-component-names --no-ignore "$$fixtures/Bad.vue"; \
	probe "$$prettier" unformatted.ts --check "$$fixtures/unformatted.ts"; \
	echo "web-lint-selftest: eslint rejects bad.js, bad-import.ts, bad-any.ts, missing-jsdoc.ts and Bad.vue and prettier rejects unformatted.ts, each with exit 1 and the expected finding"

# web-test runs the console's Vitest suites once under jsdom: the test script of web/package.json is
# `vitest run`, no watch mode, UI or coverage package. vitest.config.ts merges vite.config.ts, so
# the specs run under the build's base and plugin-vue, and collects src/**/*.spec.ts only, with no
# --passWithNoTests: nothing outside web/src is ever run and a tree without a spec fails instead of
# passing. Vitest transforms without typechecking, so web-typecheck is the type gate. A focused or
# skipped spec passes this run; the Given/one-expectation structure is a later checker's job.
web-test: ## Run the web console's Vitest suites once under jsdom (src/**/*.spec.ts; no spec fails)
	cd web && npm run test

# web-coverage runs the same suites under v8 coverage (@vitest/coverage-v8) and fails if ANY source
# file under web/src is below its per-file threshold (literals in web/vitest.config.ts), so an
# untested new file fails directly. Text reporter only: no report directory. web-test stays the fast default.
web-coverage: ## Run the web console's Vitest suites under v8 coverage; fail if any src file is below its per-file floor
	cd web && npx vitest run --coverage

# web-test-contract runs the checker's unittest suite, then the checker on the real tree. The checker
# (scripts/check_web_test_contract.py) is standard-library Python and lexical: it blanks comments, string,
# template and regex literals before it counts, walks web/ outside node_modules, dist, eslint-fixtures
# and test-contract-fixtures, and prints one FAIL <path>:<line> <finding-id> line per finding, every
# finding, exiting 1 on any and 0 on none. The contract it reads: a spec is src/**/*.spec.ts; every it
# sits in a describe whose title starts with `Given ` and holds exactly one expect( (expect.any( and its
# kind do not count); no .only, .skip, .skipIf, .runIf, .todo, xit or xdescribe; no empty it or empty
# describe; a file it cannot read or decode is the unreadable finding and a symlink is the symlink finding,
# never followed, never a traceback. No allowlist, comment or marker silences a finding.
web-test-contract: ## Check every web console spec against the test contract (the checker's unittest suite runs first)
	python3 -B -m unittest discover -s scripts/tests -p test_check_web_test_contract.py
	python3 -B scripts/check_web_test_contract.py

# web-test-contract-selftest copies each fixture under web/test-contract-fixtures/ into a scratch src/
# and passes only when the checker exits exactly 1 with that fixture's finding id alone (0 = an inert
# rule, 2 or more = a crash read as a rejection, a second id = a fixture breaking two rows), then copies
# web/src/views/HomeView.spec.ts the same way and requires exit 0. The copies sit in a scratch tree because
# the fixtures live outside src/ on purpose (W2b.1's include never collects them) and a spec outside src/
# is itself the wrong-file-name finding.
web-test-contract-selftest: ## Prove that web-test-contract rejects each fixture with its finding alone and passes the smoke spec
	@checker=scripts/check_web_test_contract.py; scratch=$$(mktemp -d); trap 'rm -rf "$$scratch"' EXIT; \
	copy() { rm -rf "$$scratch/src"; mkdir -p "$$scratch/src/views"; cp "$$1" "$$scratch/src/views/"; out=$$(python3 -B "$$checker" "$$scratch" 2>&1); rc=$$?; }; \
	rejects() { copy "web/test-contract-fixtures/$$1.spec.ts"; \
	test "$$rc" -eq 1 || { echo "web-test-contract-selftest: $$1.spec.ts exited $$rc, expected exactly 1 (0 = inert rule, 2+ = crash):" >&2; printf '%s\n' "$$out" >&2; exit 1; }; \
	test "$$(printf '%s\n' "$$out" | grep -c '^FAIL ')" -eq 1 && printf '%s\n' "$$out" | grep -qx "FAIL $$scratch/src/views/$$1.spec.ts:[0-9]* $$2" || { echo "web-test-contract-selftest: $$1.spec.ts must report exactly $$2, got:" >&2; printf '%s\n' "$$out" >&2; exit 1; }; }; \
	accepts() { copy "$$1"; test "$$rc" -eq 0 || { echo "web-test-contract-selftest: $$1 exited $$rc, expected 0:" >&2; printf '%s\n' "$$out" >&2; exit 1; }; }; \
	rejects focused it-only; rejects skipped it-skip; rejects empty empty-test; rejects multi-expectation multi-expectation; rejects unstructured no-given-context; \
	rejects rendered-text-literal rendered-text-literal; rejects tautology tautology; \
	accepts web/src/views/HomeView.spec.ts; \
	echo "web-test-contract-selftest: focused, skipped, empty, multi-expectation, unstructured, rendered-text-literal and tautology are each rejected with exactly their finding and HomeView.spec.ts passes"

# web-size is the console's budget gate on the built tree, so run make web-build first: it fails
# when web/dist/index.html is absent instead of measuring a stale bundle. Two halves, each failing
# closed. First size-limit with web/size-limit.json: the gzip bytes of the entry chunk (Initial JS,
# 120 KB) and of every script and stylesheet of the build (Total route, 250 KB), the provisional
# PLAN-WEB-001 section 7 targets, hard until W3 recalibrates them. size-limit searches for dot-files
# only, so the target names the plan's config with --config. It exits 1 without a plugin, which is
# why @size-limit/file is a dependency: it measures built files, and no bundler runs here. The
# target first proves the gate live: with every limit lowered to 1 KB size-limit must exit exactly
# 1 (0 = an inert gate, 2 or more = a crash), then it applies the budget. Second the perf harness
# (web/src/perf/budget.e2e.ts), which make web-test never collects: the unit config includes
# src/**/*.spec.ts only, so the target starts Vitest through its Node API on that config with the
# include overridden to the e2e label. The harness mounts the real shell 30 times (D7: at least 30
# runs), prints one perf-budget-report line holding every metric's name, sample count, p50 and p95
# with its raw samples, and fails on a hard gate exceeded, today the shell's DOM nodes (1,500). Its
# timings and the Core Web Vitals are reported, not gated, until D7 is calibrated. The vitals come
# from a synthetic timeline, because jsdom has no PerformanceObserver: they prove the harness, not
# the console. Last, a budget no CI step enforces is no budget: the target fails unless a step that
# pull requests reach runs make web-size, read from the workflow by scripts/ci_coverage.py.
web-size: ## Enforce the web console budgets on the built bundle: size-limit bytes, then the perf harness (make web-build first)
	@test -f web/dist/index.html || { echo "web-size: web/dist/index.html is missing; run make web-build" >&2; exit 1; }
	@test -x web/node_modules/.bin/size-limit || { echo "web-size: web/node_modules/.bin/size-limit is missing; run make web-install" >&2; exit 1; }
	@python3 -B -c "import sys; from scripts import ci_coverage as c; t = c.make_targets(c.workflow_commands(open('.github/workflows/ci-next.yml').read())); sys.exit(0 if 'web-size' in t else 1)" || \
		{ echo "web-size: no step that pull requests reach in .github/workflows/ci-next.yml runs make web-size; a budget no CI step enforces is no budget" >&2; exit 1; }
	@cd web || exit 1; size_limit=./node_modules/.bin/size-limit; \
	if out=$$($$size_limit --config size-limit.json --limit "1 KB" 2>&1); then rc=0; else rc=$$?; fi; \
	test "$$rc" -eq 1 || { echo "web-size: size-limit --limit '1 KB' exited $$rc, expected exactly 1 (0 = inert gate, 2+ = crash):" >&2; printf '%s\n' "$$out" >&2; exit 1; }
	@echo "web-size: size-limit rejects an over-budget bundle (--limit '1 KB' exits 1)"
	cd web && ./node_modules/.bin/size-limit --config size-limit.json
	cd web && node --input-type=module -e "import { startVitest } from 'vitest/node'; await startVitest('test', [], { include: ['src/**/*.e2e.ts'], watch: false, silent: false, hookTimeout: 60000, testTimeout: 60000 })"

# The binary embeds internal/webui/assets (go:embed all:assets in internal/webui/webui.go), whose only
# committed file is the .keep placeholder. The contents rule rejects every dot-file, so a binary built
# from a fresh checkout answers 404 usage "web console not built" under /ui/ and serves none of the
# tree. web-embed replaces that tree, placeholder included, with the built web/dist, and .gitignore
# keeps the copies out of a commit: nothing built is ever committed. web-embed-check then runs the
# specs labelled embedded against the tree the test binary really embeds. It fails first when
# index.html is absent, so the fail-closed answers make test accepts cannot satisfy it, and a file
# the contents rule rejects (a source map, a dot-file, anything unhashed) makes the specs fail.
# Back to the placeholder: git clean -fdX internal/webui/assets && git checkout -- internal/webui/assets/.keep
#

web-embed: ## Replace internal/webui/assets with the built web console (make web-build first)
	@test -f web/dist/index.html || { echo "web-embed: web/dist/index.html is missing; run make web-build" >&2; exit 1; }
	rm -rf internal/webui/assets
	mkdir -p internal/webui/assets
	cp -R web/dist/. internal/webui/assets/

web-embed-check: ## Prove the embedded console: index.html must be embedded and the embedded-labelled specs must pass
	@test -f internal/webui/assets/index.html || \
		{ echo "web-embed-check: internal/webui/assets/index.html is absent; run make web-build web-embed" >&2; exit 1; }
	$(GOCMD) run github.com/onsi/ginkgo/v2/ginkgo --race --label-filter=embedded ./internal/webui ./internal/server

# web-digest prints the asset-manifest digest of web/dist: one sha256 over the byte-sorted
# `<sha256>  <relative path>` lines of every file (.keep excluded), so two clean builds that match
# print the same value. web-embed-verify recomputes it over internal/webui/assets and fails unless it
# equals DIGEST, index.html exists and every /ui/assets/ file index.html names is embedded.
# WEB_MANIFEST_DIGEST takes the directory as $(1); sha256sum is on every release runner.
define WEB_MANIFEST_DIGEST
cd $(1) && find . -type f ! -name .keep -exec sha256sum {} + | sed 's# \./# #' | LC_ALL=C sort | sha256sum | cut -d' ' -f1
endef

web-digest: ## Print the asset-manifest sha256 of every file under web/dist
	@test -d web/dist || { echo "web-digest: web/dist is missing; run make web-build" >&2; exit 1; }
	@$(call WEB_MANIFEST_DIGEST,web/dist)

web-embed-verify: ## Fail unless the embedded console is complete and its manifest digest equals DIGEST
	@test -n "$(DIGEST)" || { echo "web-embed-verify: DIGEST is empty; pass DIGEST=<make web-digest output>" >&2; exit 1; }
	@html=internal/webui/assets/index.html; \
	test -f "$$html" || { echo "web-embed-verify: $$html is absent" >&2; exit 1; }; \
	for ref in $$(grep -oE '/ui/assets/[^"'"'"' )>]+' "$$html" | sort -u); do \
		test -f "internal/webui/assets/assets/$${ref#/ui/assets/}" || { echo "web-embed-verify: $$ref is referenced by index.html but not embedded" >&2; exit 1; }; \
	done; \
	got=$$($(call WEB_MANIFEST_DIGEST,internal/webui/assets)) || exit 1; \
	test "$$got" = "$(DIGEST)" || { echo "web-embed-verify: embedded digest $$got differs from built digest $(DIGEST)" >&2; exit 1; }; \
	echo "web-embed-verify: embedded console matches digest $$got"

#
# Dependencies
#

deps: ## Download dependencies
	$(GOMOD) download

deps-tidy: ## Tidy dependencies
	$(GOMOD) tidy

install-tools: ## Install development tools
	@echo "Installing development tools..."
	@go install golang.org/x/tools/cmd/deadcode@latest

#
# Git Worktree Helpers
#

worktree-list: ## List all worktrees
	@git worktree list

# Both targets take NAME=<type>/<slug>[-YYYYMMDD] and refuse anything else before git runs. The module reads NAME
# from the environment and never from a recipe, so a name is data, never shell text.
worktree-new: ## Create a worktree and branch NAME=<type>/<slug>[-YYYYMMDD] from the fetched origin/next
	@python3 -B -m scripts.worktree_targets new

worktree-remove: ## Remove the worktree and branch NAME=<type>/<slug>[-YYYYMMDD] (safe delete only)
	@python3 -B -m scripts.worktree_targets remove

#
# Development
#

session-start: admission-runner-start session-gate ## Start development session; fail when the admission runner cannot start or the reconcile gate refuses
	@echo "FlowState Development Session"
	@echo "============================="
	@echo ""
	@echo "Worktree: $$(pwd)"
	@echo "Branch: $$(git branch --show-current)"
	@echo ""
	@go version
	@echo ""
	@if command -v ollama &> /dev/null; then \
		echo "Ollama: installed"; \
	else \
		echo "Ollama: not installed"; \
	fi
	@echo ""

# The gate half of session-start (the runner start needs systemctl, so this part is testable alone): check the gate's
# `cryptography`, export GH_TOKEN, then run `session` (no PACKET) or `dispatch` (PACKET=<id>, HEAD already bound to it).
# The gate needs cryptography, which the admission runner's own virtualenv has; use that interpreter when it exists.
ADMISSION_PY ?= $(firstword $(wildcard $(HOME)/.local/share/flowstate-admission/venv/bin/python) python3)

session-gate:
	@$(ADMISSION_PY) -c "import cryptography" 2>/dev/null || { echo "session-start: $(ADMISSION_PY) lacks cryptography; run make install-admission-runner, or set ADMISSION_PY to a Python with scripts/requirements-admission.txt installed (the runner virtualenv is ~/.local/share/flowstate-admission/venv)" >&2; exit 1; }
	@token="$${GITHUB_TOKEN:-$${GH_TOKEN:-$$(gh auth token 2>/dev/null)}}"; [ -n "$$token" ] || { echo "session-start: no GITHUB_TOKEN, GH_TOKEN or gh login; set one" >&2; exit 1; }; \
	export GH_TOKEN="$$token"; $(ADMISSION_PY) -B -m scripts.reconcile_gate --checkpoint $(if $(PACKET),dispatch,session) --packet "$(PACKET)" --candidate "$(or $(CANDIDATE_SHA),$(shell git rev-parse HEAD))"

#
# AI Attribution
#

ai-commit: ## Commit with external metadata (FILE=message RECORD=fetched-cache)
	@bash scripts/ai-commit.sh "$(FILE)" "$(RECORD)"

check-ai-attribution: ## Validate latest neutral metadata reference
	@python3 scripts/project_metadata.py --changed --base HEAD~1

list-ai-commits: ## List commits carrying neutral external metadata references
	@git log --all --grep="^Project-Metadata:" --oneline

#
# Task Management
#

new-task: ## Show external task-record policy
	@echo "Create task packets in Dropbox /FlowState/Metadata/attempts, outside this checkout."

list-tasks: ## Show external task-record location
	@echo "Read current task pointers in Dropbox /FlowState/Metadata/ACTIVE.json."

#
# Help
#

help: ## Show this help
	@echo "FlowState - headless agent harness"
	@echo ""
	@echo "Usage: make [target]"
	@echo ""
	@grep -hE '^[a-zA-Z_-]+:.*?## .*$$' Makefile | sort | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2}'

# web-e2e drives the REAL built binary (`flowstate serve`, built into ./build by the existing build
# target) from Playwright against a loopback fake provider that the binary reaches only through
# ZAI_BASE_URL (web/e2e/fixture). The guard runs first and fails on any .only, .skip, .fixme or .todo
# on test or describe in an e2e spec: Playwright's forbidOnly covers .only alone and never fails a
# skipped, fixme or empty test. Browsers install with: cd web && npx playwright install --with-deps chromium
# The console is embedded before the build (PLAN-WEB-001 W1f): web-build rebuilds web/dist and
# web-embed replaces internal/webui/assets with it, so the binary the browser specs drive serves
# the console at /ui/. build itself stays Go-only, so a Go-only contributor build is unchanged.
# web-embed removes the tracked .keep, which the embed contents rule rejects; a contributor
# restores the placeholder with: git clean -fdX internal/webui/assets && git checkout -- internal/webui/assets/.keep
web-e2e: ## Run the Playwright e2e suite against the built binary (console embedded) and the fake provider (guard first)
	@bad=$$(grep -rnE '\b(test|describe)(\.[A-Za-z]+)*\.(only|skip|fixme|todo)\b' --include='*.spec.ts' web/e2e); \
	test -z "$$bad" || { echo "web-e2e: focused or skipped e2e tests are forbidden:" >&2; printf '%s\n' "$$bad" >&2; exit 1; }
	@test -x web/node_modules/.bin/playwright || { echo "web-e2e: web/node_modules/.bin/playwright is missing; run make web-install" >&2; exit 1; }
	$(MAKE) web-build
	$(MAKE) web-embed
	$(MAKE) build
	cd web && FLOWSTATE_E2E_BIN="$(CURDIR)/$(BUILD_DIR)/$(BINARY_NAME)" ./node_modules/.bin/playwright test --project=chromium

# web-perf is the real-browser qualification harness (PLAN-WEB-001 W6a.1): the perf Playwright project
# against the same embedded binary, serial (--workers=1). It never runs under web-e2e. It writes
# web/test-results/perf/report.json; the timings in it are informational (D7), the two count gates
# (open event streams, DOM node and listener growth) are hard.
web-perf: ## Run the real-browser qualification harness (perf project) against the built binary; writes web/test-results/perf/report.json
	@bad=$$(grep -rnE '\b(test|describe)(\.[A-Za-z]+)*\.(only|skip|fixme|todo)\b' --include='*.spec.ts' web/e2e); \
	test -z "$$bad" || { echo "web-perf: focused or skipped e2e tests are forbidden:" >&2; printf '%s\n' "$$bad" >&2; exit 1; }
	@test -x web/node_modules/.bin/playwright || { echo "web-perf: web/node_modules/.bin/playwright is missing; run make web-install" >&2; exit 1; }
	$(MAKE) web-build
	$(MAKE) web-embed
	$(MAKE) build
	cd web && FLOWSTATE_E2E_BIN="$(CURDIR)/$(BUILD_DIR)/$(BINARY_NAME)" ./node_modules/.bin/playwright test --project=perf --workers=1

# web-soak is the nightly soak (PLAN-WEB-001 W6a.7): the soak Playwright project against the same
# embedded binary, serial. SOAK_MINUTES (default 60, at least 2) sets its length; it writes
# web/test-results/soak/report.json. It never runs under web-e2e or web-perf.
web-soak: ## Run the nightly soak (soak project, SOAK_MINUTES, default 60) against the built binary; writes web/test-results/soak/report.json
	@bad=$$(grep -rnE '\b(test|describe)(\.[A-Za-z]+)*\.(only|skip|fixme|todo)\b' --include='*.spec.ts' web/e2e); \
	test -z "$$bad" || { echo "web-soak: focused or skipped e2e tests are forbidden:" >&2; printf '%s\n' "$$bad" >&2; exit 1; }
	@test -x web/node_modules/.bin/playwright || { echo "web-soak: web/node_modules/.bin/playwright is missing; run make web-install" >&2; exit 1; }
	$(MAKE) web-build
	$(MAKE) web-embed
	$(MAKE) build
	cd web && FLOWSTATE_E2E_BIN="$(CURDIR)/$(BUILD_DIR)/$(BINARY_NAME)" ./node_modules/.bin/playwright test --project=soak --workers=1
