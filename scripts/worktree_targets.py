"""Create or remove a worktree whose branch follows rules/branch-naming.md.

Usage: python3 -B -m scripts.worktree_targets new|remove

The branch name is read from the environment variable NAME, which make exports when it comes from the command
line or its own environment; it is never spliced into shell text. The name is checked against the pattern the
workflows enforce before any git command runs, so a refused name reaches neither git nor a shell. Every git call
is an argument list. Nothing is forced, and nothing is repaired or deleted after a failure: the state is
reported instead. Exit codes: 0 success, 1 a git step failed or refused, 2 wrong use; make exits 2 for every
failed recipe, so through make the two failures differ only in their FAIL line.
"""
import os
import re
import subprocess
import sys

# The pattern of .github/workflows/pr-validation.yml and ci-next.yml, held once here; a test compares all three.
PATTERN = r"^(feature|fix|chore|docs|refactor|test|perf|revert)/[a-z0-9]+(-[a-z0-9]+)*(-[0-9]{8})?$"
PREFIXES = ("feature", "fix", "chore", "docs", "refactor", "test", "perf", "revert")
RULE = "rules/branch-naming.md"
FETCH_TIMEOUT = 300  # seconds: a fetch may need the network
STEP_TIMEOUT = 120  # seconds: a local worktree or branch step


def fail(target: str, message: str) -> None:
    """Print one failure line for `target` on standard error."""
    print(f"FAIL: {target}: {message}", file=sys.stderr)


def refuse_name(target: str, name: str | None) -> int:
    """Refuse a NAME that is unset, empty or off the pattern, before any git command; exit 2."""
    what = "NAME is unset" if name is None else f"NAME {name!r} does not match the branch pattern"
    fail(target, f"{what}: {PATTERN}; use <type>/<slug>[-YYYYMMDD] with <type> one of {', '.join(PREFIXES)}; see {RULE}")
    return 2


def git(*args: str, timeout: int) -> tuple[str, str]:
    """Run one git command by argument list from the caller's directory.

    Return (status, output). The status is "exited <code>", or "timed out after <n> s" or "could not start: <reason>"
    when git did not finish; the output is what git printed, for the caller to show on failure.
    """
    try:
        done = subprocess.run(["git", *args], capture_output=True, text=True, errors="replace", timeout=timeout)
    except subprocess.TimeoutExpired:
        return f"timed out after {timeout} s", ""
    except OSError as error:
        return f"could not start: {error}", ""
    return f"exited {done.returncode}", (done.stdout + done.stderr).strip()


def step(target: str, args: list[str], timeout: int, consequence: str = "") -> bool:
    """Run one git step; on failure show its output and one summary line. True when it exited 0."""
    status, output = git(*args, timeout=timeout)
    if status == "exited 0":
        return True
    if output:
        print(output, file=sys.stderr)
    fail(target, f"git {' '.join(args)} {status}" + (f"; {consequence}" if consequence else ""))
    return False


def report(target: str, name: str, directory: str) -> None:
    """Say on one line whether the branch and the directory exist after a failed step; nothing is removed."""
    status, output = git("rev-parse", "--verify", "--quiet", "refs/heads/" + name, timeout=STEP_TIMEOUT)
    if status == "exited 0":
        branch = f"exists at {output}"
    elif status == "exited 1":
        branch = "does not exist"
    else:
        branch = "is unknown"
    place = "exists" if os.path.exists(directory) else "does not exist"
    fail(target, f"branch {name} {branch}; {directory} {place}; nothing was removed")


def new(name: str) -> int:
    """Fetch origin next, then add ../<slug> on a new branch `name` (already matched against PATTERN) at the
    fetched tip, with no upstream; return the exit code."""
    directory = os.path.join("..", name.split("/", 1)[1])
    if not step("worktree-new", ["fetch", "origin", "next"], FETCH_TIMEOUT, "nothing was created"):
        return 1
    if step("worktree-new", ["worktree", "add", "--no-track", "-b", name, directory, "origin/next"], STEP_TIMEOUT):
        print(f"worktree-new: {directory} on {name} from origin/next")
        return 0
    report("worktree-new", name, directory)  # git makes the branch before it may refuse the directory
    return 1


def mismatch(name: str, directory: str) -> str | None:
    """None when `directory` is a registered, present worktree checked out on exactly refs/heads/`name`; else
    what it holds instead. Directories compare by resolved path; a prunable, detached or bare entry holds no branch."""
    status, output = git("worktree", "list", "--porcelain", "-z", timeout=STEP_TIMEOUT)
    if status != "exited 0":
        return f"git worktree list {status}"
    wanted, held = os.path.realpath(directory), "no registered worktree"
    for record in output.split("\0\0"):  # -z ends each record with an empty field
        fields = record.split("\0")
        if not fields[0].startswith("worktree ") or os.path.realpath(fields[0][len("worktree "):]) != wanted:
            continue
        branch = next((f[len("branch "):] for f in fields if f.startswith("branch ")), None)
        if any(f.startswith("prunable") for f in fields):
            held = "a prunable entry"
        elif branch == "refs/heads/" + name:
            return None
        else:
            held = "branch " + branch.removeprefix("refs/heads/") if branch else "a detached HEAD or bare entry"
        break
    return f"{directory} holds {held}, not branch {name}"


def remove(name: str) -> int:
    """Remove ../<slug>, then delete branch `name` (already matched against PATTERN) with a safe delete only,
    but only when that directory is the worktree of `name`: fix/x and chore/x share ../x."""
    directory = os.path.join("..", name.split("/", 1)[1])
    wrong = mismatch(name, directory)
    if wrong:
        fail("worktree-remove", f"{wrong}; nothing was removed")
        return 1
    if not step("worktree-remove", ["worktree", "remove", directory], STEP_TIMEOUT, f"branch {name} is kept"):
        return 1
    if not step("worktree-remove", ["branch", "-d", name], STEP_TIMEOUT):
        gone = "is gone" if not os.path.exists(directory) else "still exists"
        fail("worktree-remove", f"{directory} {gone}; branch {name} is kept")
        return 1
    print(f"worktree-remove: {directory} and branch {name} removed")
    return 0


def main(argv: list[str] | None = None) -> int:
    """Run `new` or `remove` on the NAME the environment holds; return the exit code."""
    argv = sys.argv[1:] if argv is None else argv
    if len(argv) != 1 or argv[0] not in ("new", "remove"):
        print("usage: python3 -B -m scripts.worktree_targets new|remove (NAME is read from the environment)", file=sys.stderr)
        return 2
    target, name = "worktree-" + argv[0], os.environ.get("NAME")
    if not name or not re.fullmatch(PATTERN, name):
        return refuse_name(target, name)
    return new(name) if argv[0] == "new" else remove(name)


if __name__ == "__main__":
    raise SystemExit(main())
