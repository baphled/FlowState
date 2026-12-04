---
name: python-scripts
description: "Write or change Python under scripts/ (admission, release, reconcile, checkers) to PEP 8/257/484 and the
  repository's Python source contract and unittest ownership rules. Use before editing any scripts/*.py."
---

# Python scripts

Authority: `rules/PYTHON_SOURCE_CONTRACT.md`, enforced by `make check-python-contract`. It applies to every
*changed* committed module under `scripts/`; unchanged legacy modules are not exempt once touched.

## Limits (the gate fails otherwise)

- Module and function size and complexity are bounded; the limits are in `rules/PYTHON_SOURCE_CONTRACT.md`.
- Each `scripts/<name>.py` has exactly one owning test `scripts/tests/test_<name>.py` with a real module-level
  `test_*` function or a `test_*` method on a `Test*` class. Skip, `skipIf`, `expectedFailure` do not count.
- Split by responsibility early (the `admission_*.py` and `reconcile_*.py` families show the pattern).

## Style

- PEP 8 layout and naming; PEP 257 docstrings (one summary line, imperative; explain invariants and failures).
- Type-annotate public functions (PEP 484); prefer `pathlib.Path` over string paths; `dataclasses` or `NamedTuple` over
  loose dicts.
- Explicit exceptions with context; never bare `except:` or swallow errors. Raise a specific error type; document
  exit codes.
- `logging` for diagnostics, not `print`, except for the documented CLI output. No import-time side effects; guard with
  `main()` and `if __name__ == "__main__"`.
- Standard library first; do not add dependencies without a reviewed reason.

## Safety

- `subprocess.run([...], check=True, timeout=...)` with an argument list. Never `shell=True` with interpolated input.
- Validate untrusted paths and JSON before use; refuse symlinks where the checkers do. Use `secrets` for tokens.
- Never print or log credentials. Read secrets from the environment or the approved store only.

## Tests (`unittest`)

- Isolated fixtures: `tempfile.TemporaryDirectory`, `unittest.mock.patch` at the seam, no network or real GitHub.
- Test failure paths and exit codes, not only success. Keep tests deterministic (inject clocks and runners).

## Verify

```sh
python3 -m unittest discover -s scripts/tests -p 'test_<name>.py'
make check-python-contract BASE_SHA=$(git rev-parse origin/next)
```

## Sources (official)

- PEP 8: <https://peps.python.org/pep-0008/>
- PEP 257: <https://peps.python.org/pep-0257/>
- PEP 484: <https://peps.python.org/pep-0484/>
- unittest: <https://docs.python.org/3/library/unittest.html>
- unittest.mock: <https://docs.python.org/3/library/unittest.mock.html>
- subprocess security: <https://docs.python.org/3/library/subprocess.html#security-considerations>
- pathlib: <https://docs.python.org/3/library/pathlib.html>
- logging HOWTO: <https://docs.python.org/3/howto/logging.html>
- secrets: <https://docs.python.org/3/library/secrets.html>
- Ruff (optional local linter): <https://docs.astral.sh/ruff/>
