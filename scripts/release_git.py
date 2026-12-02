"""Git operations for the release tool: validate the candidate, merge the integration branch into the release
branch with ``--no-ff`` preserving history, check that history, and push the merge.

A release is a ``git merge --no-ff`` of ``next`` into ``main`` with a fixed message, so ``main`` keeps every
original commit by its original SHA. ``require_candidate`` refuses a candidate that is not on the integration
branch or is already on the release branch. ``merge`` performs the no-ff merge and returns the merge SHA.
``require_two_parents`` refuses anything but a two-parent merge, which is how a squash or a fast-forward is
rejected. ``require_originals`` checks every commit in ``old_main..candidate`` is reachable from the merge.
``push`` pushes the merge to the release branch with ``--no-verify`` (the one authorised hook exemption, since
the repository pre-push hook rejects ``main``) and never ``--force``.

Every git call goes through an injected ``run`` returning ``Result(returncode, stdout, stderr)``, so the command
construction is testable with a fake and the behaviours with throwaway repositories. ``git_runner`` binds the
real git to a working directory.
"""
import subprocess
from collections import namedtuple

MERGE_MESSAGE = "Merge branch 'next' into main for release"

Result = namedtuple("Result", "returncode stdout stderr")


class ReleaseGitError(RuntimeError):
    """A release git operation that failed or would break history."""


def git_runner(cwd):
    """A ``run(args)`` that executes ``git <args>`` in ``cwd`` and returns a Result."""
    def run(args):
        done = subprocess.run(["git", *args], cwd=cwd, capture_output=True, text=True, check=False)
        return Result(done.returncode, done.stdout.strip(), done.stderr.strip())
    return run


def _check(result, what):
    if result.returncode != 0:
        raise ReleaseGitError(what + ": " + (result.stderr or result.stdout))
    return result.stdout


def _is_ancestor(commit, ref, run):
    return run(["merge-base", "--is-ancestor", commit, ref]).returncode == 0


def require_candidate(candidate, run, integration="origin/next", release="main"):
    """Refuse a candidate that is not on the integration branch or is already on the release branch."""
    if not _is_ancestor(candidate, integration, run):
        raise ReleaseGitError("candidate is not on %s: %s" % (integration, candidate))
    if _is_ancestor(candidate, release, run):
        raise ReleaseGitError("candidate is already on %s: %s" % (release, candidate))


def merge(candidate, run):
    """Merge the candidate with ``--no-ff`` and the fixed release message; return the merge SHA."""
    _check(run(["merge", "--no-ff", "-m", MERGE_MESSAGE, candidate]), "merge")
    return _check(run(["rev-parse", "HEAD"]), "rev-parse HEAD")


def parents(commit, run):
    """The parent SHAs of a commit, in order."""
    return _check(run(["rev-list", "--parents", "-n", "1", commit]), "rev-list parents").split()[1:]


def require_two_parents(merge_sha, run):
    """Refuse anything but a two-parent merge; this is how a squash or a fast-forward is rejected."""
    got = parents(merge_sha, run)
    if len(got) != 2:
        raise ReleaseGitError("not a two-parent merge (got %d parents): a squash or rebase is refused" % len(got))
    return got


def require_originals(old_release, candidate, run):
    """Refuse unless every commit in ``old_release..candidate`` is reachable from the merge by original SHA."""
    revs = _check(run(["rev-list", old_release + ".." + candidate]), "rev-list range").split()
    for rev in revs:
        if not _is_ancestor(rev, "HEAD", run):
            raise ReleaseGitError("original commit not preserved on the release branch: " + rev)
    return revs


def push(merge_sha, remote, run):
    """Push the merge to the release branch with ``--no-verify`` and never ``--force``."""
    _check(run(["push", "--no-verify", remote, merge_sha + ":refs/heads/main"]), "push")
