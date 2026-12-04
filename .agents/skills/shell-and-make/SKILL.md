---
name: shell-and-make
description: "Write or change shell scripts (scripts/*.sh, hooks) and Makefile targets safely, to the Google Shell Style
  Guide, POSIX/Bash manuals, ShellCheck and GNU Make guidance. Use before editing any .sh file or the Makefile."
---

# Shell and Make

Authority: `scripts/ai-commit.sh` (hooks are never skipped) and the Dropbox
`/FlowState/Dev/governance/DELIVERY-PIPELINE.md`. No file under `rules/` covers shell or Make yet; the rest is general
guidance from the sources below.

## When shell is the wrong tool

Beyond a short script, or with real data structures or parsing, write Python (`python-scripts`) or Go instead.

## Shell rules

- Shebang `#!/usr/bin/env bash` (or `#!/bin/bash` matching neighbours); start with `set -euo pipefail`.
- Quote every expansion: `"$var"`, `"${arr[@]}"`. Use `[[ ... ]]`, `$(...)`, `local` for function variables.
- Never `eval`, never build commands from untrusted strings; use arrays. Use `--` before user-supplied arguments.
- `mktemp` plus `trap 'rm -rf "$tmp"' EXIT` for temporary files. Never write predictable `/tmp` names.
- Validate arguments and print usage to stderr with a non-zero exit. Errors go to stderr (`>&2`).
- Do not bypass hooks (`--no-verify`, `NO_VERIFY`); `scripts/ai-commit.sh` refuses them on purpose.
- Never echo secrets; avoid `set -x` around credentials.
- Functions small; comment the *why*, header comment states purpose and usage (as `scripts/ai-commit.sh` does).

## Verify

```sh
shellcheck scripts/<file>.sh     # fix findings; do not blanket-disable codes
bash -n scripts/<file>.sh
shfmt -d scripts/<file>.sh       # if installed
```

## Make rules

- Every target that is not a file is `.PHONY`. Targets are small, composable and documented in `make help`.
- Recipes fail fast; do not hide errors with a leading `-` or `|| true`. Use `$(MAKE)` for sub-makes.
- Quote and parameterise (`BASE_SHA=...`) rather than hard-coding refs; no network side effects in default targets.
- Use `make -n <target>` to preview. Keep logic in scripts, wiring in the Makefile.

## Sources (official)

- Google Shell Style Guide: <https://google.github.io/styleguide/shellguide.html>
- ShellCheck wiki (per-code explanations): <https://www.shellcheck.net/wiki/>
- POSIX shell command language: <https://pubs.opengroup.org/onlinepubs/9699919799/utilities/V3_chap02.html>
- Bash reference manual: <https://www.gnu.org/software/bash/manual/bash.html>
- GNU Make manual: <https://www.gnu.org/software/make/manual/make.html>
