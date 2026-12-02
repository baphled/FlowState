"""Find scripts/tests suites that no unfiltered CI workflow runs.

Only ci-next.yml, pr-validation.yml and the Makefile are read, as text, with
the standard library (line and indentation based, no YAML parser). Only the
bodies of active `run:` keys count, and only when no enclosing `if:` can skip
pull requests and the workflow runs on unfiltered pull_request. Comments are
ignored; `-p` and `scripts.tests.X` are read only from `unittest` commands.
Unreadable files raise OSError rather than passing.
"""
import fnmatch
from pathlib import Path
import re

ROOT = Path(__file__).resolve().parents[1]
WORKFLOWS = (".github/workflows/ci-next.yml", ".github/workflows/pr-validation.yml")
MAKE_CALL = re.compile(r"(?:\$\(MAKE\)|\bmake)\s+(?:-\S+\s+)*([A-Za-z0-9_.-]+)")
PATTERN = re.compile(r"""-p\s+['"]?([^'"\s]+)""")
MODULE = re.compile(r"scripts\.tests\.(\w+)")
PR_IF = ("github.event_name == 'pull_request'", "always()", "${{ always() }}")
BLOCK = ("|", "|-", "|+", ">", ">-", ">+")
INF = float("inf")
STEP_RUN = re.compile(r"jobs/[^/]+/steps/-\d+/run")
KEY = re.compile(r"^\s*((?:- )?)([\w-]+):\s*(.*)$")
RULE = re.compile(r"^([A-Za-z0-9_.% -]+?)\s*:(?!=)([^#\n]*)")


def parse_makefile(text):
    """Return {target: (prerequisites, recipe text)}."""
    rules, current = {}, []
    for line in text.splitlines():
        if line.startswith("\t"):
            for target in current:
                if not line.strip().startswith("#"):
                    rules[target][1].append(line)
            continue
        match = RULE.match(line)
        current = [] if not match else match[1].split()
        for target in current:
            rules.setdefault(target, ([], []))[0].extend(match[2].split())
    return {t: (p, "\n".join(r)) for t, (p, r) in rules.items()}


def parse_yaml_keys(text):
    """Map key path -> [value, *block lines] for a workflow (comments dropped).

    Sequence items get a unique marker in the path; block scalars (`|`, `>`)
    keep their lines as the entry's tail instead of being parsed as keys.
    """
    lines = [x for x in text.splitlines() if re.match(r"\s*[^\s#]", x)]
    entries, stack, block, last = {}, [], INF, ()
    for number, line in enumerate(lines):
        indent = len(line) - len(line.lstrip())
        if indent > block:
            entries[last].append(line.strip())
            continue
        block, match = INF, KEY.match(line)
        if match:
            column = indent + len(match[1])
            stack[:] = [entry for entry in stack if entry[0] < indent]
            stack += [(indent, f"-{number}")] * bool(match[1]) + [(column, match[2])]
            last, value = tuple(k for _, k in stack), match[3].strip()
            entries[last] = [value]
            block = (column, INF)[value not in BLOCK]
    return entries


def trigger_ok(entries):
    """True for a pull_request trigger under `on:` without paths filters."""
    inner = {p[2] for p in entries if p[:2] == ("on", "pull_request") and len(p) > 2}
    return ("on", "pull_request") in entries and not inner & {"paths", "paths-ignore"}


def if_ok(entries, path):
    """True when there is no `if:` at path, or it is exactly an allowed one."""
    return entries.get(path, [PR_IF[0]])[0] in PR_IF


def run_commands(entries, path):
    """Non-blank lines of the `run:` entry at path."""
    value = entries[path]
    return [x for x in (value[1:] if value[0] in BLOCK else value[:1]) if x]


def credited(entries, path):
    """True for a step's `run:` path whose job and step `if:` allow pull requests."""
    return bool(STEP_RUN.fullmatch("/".join(path))) and all(
        if_ok(entries, path[:n] + ("if",)) for n in (2, 4))


def workflow_commands(text):
    """Command lines of the active run bodies a pull request reaches."""
    entries = parse_yaml_keys(text)
    if not trigger_ok(entries):
        return []
    return [c for p in entries if credited(entries, p) for c in run_commands(entries, p)]


def make_targets(commands):
    return MAKE_CALL.findall("\n".join(commands))


def scanned_commands(commands, rules):
    """Workflow commands plus the recipe commands of every reachable make target."""
    seen, queue, found = set(), make_targets(commands), list(commands)
    while queue:
        target = queue.pop()
        if target in seen or target not in rules:
            continue
        seen.add(target)
        prerequisites, recipe = rules[target]
        found += recipe.splitlines()
        queue += prerequisites + make_targets(recipe.splitlines())
    return found


def uncovered(root=ROOT, allowlist=()):
    """Return sorted test_*.py names under scripts/tests that no step runs."""
    root = Path(root)
    commands = []
    for name in WORKFLOWS:
        commands += workflow_commands((root / name).read_text())
    rules = parse_makefile((root / "Makefile").read_text())
    unit = "\n".join(c for c in scanned_commands(commands, rules) if "unittest" in c)
    patterns = PATTERN.findall(unit)
    modules = {f"{name}.py" for name in MODULE.findall(unit)}
    suites = sorted(p.name for p in (root / "scripts/tests").glob("test_*.py"))
    return [s for s in suites if s not in allowlist and s not in modules
            and not any(fnmatch.fnmatchcase(s, pat) for pat in patterns)]
