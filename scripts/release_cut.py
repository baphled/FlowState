"""Release cut orchestration: prepare, publish and verify a release, and always restore ``main``'s protection,
leaving a sealed evidence record.

The flow is fixed. Prepare refuses a candidate that is not the live integration tip (``reconcile_release``'s own
check), whose required checks are not all green, or whose range holds nothing releasable, then reads and keeps
``main``'s protection backup — it does not lift yet. ``cut`` lifts, publishes (``--no-ff`` merge, history checks,
push), waits for the Release workflow (injected, so the polling lives in the CLI), and verifies by observing the
``chore(release)`` bot commit and its tag — the version is read, never chosen; a pushed merge with no bot commit
is a partial-release failure. Restore, seal and finalize always run after the main steps — on success and on any
caught failure — so protection is restored and the record is sealed on every path, including an exception after
the lift. Restore reads the protection back and compares it, and a mismatch raises ``RestoreMismatch`` (exit 6),
which takes priority over any other failure, even when the release itself succeeded.

Every collaborator — the config, the transport, the git runner, the clock, the attempts directory and the remote —
is injected through a ``Context``, so the whole flow is testable with fakes.
"""
import dataclasses
import json
import re

from scripts import release_git as rgit
from scripts import release_protection as prot
from scripts import release_record as rec
from scripts.reconcile_config import ReconcileError, parse_config
from scripts.reconcile_release import check_candidate, verify_after

RELEASABLE = ("feat", "fix", "perf", "refactor")
HEADER = re.compile(r"^([a-z]+)(\([^)]*\))?(!)?:")
BREAKING = re.compile(r"^BREAKING[ -]CHANGE:", re.M)
COMMIT_SHA = re.compile(r"[0-9a-f]{40}")
BOT = re.compile(r"^chore\(release\): ([0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?)")


class ReleaseError(RuntimeError):
    """A release step that refused: a bad candidate, red CI, a no-op release or a verification failure."""


class RestoreMismatch(RuntimeError):
    """The protection read back after restore did not match the backup; the overall exit is 6."""


@dataclasses.dataclass(frozen=True)
class Context:
    """One release's injected collaborators."""
    config: object
    transport: object
    git: object
    attempts: str
    now: object
    remote: str = "origin"


def failing_checks(required, statuses, check_runs):
    """The required contexts that are not a success; a missing context counts as not success."""
    state = {s.get("context"): s.get("state") for s in statuses}
    state.update({c.get("name"): c.get("conclusion") for c in check_runs})
    return [name for name in required if state.get(name) != "success"]


def ci_green(required, statuses, check_runs):
    """True iff there is at least one required context and none of them is failing or missing."""
    return bool(required) and not failing_checks(required, statuses, check_runs)


def release_contexts(protection, pr_only):
    """``protection`` minus the exact ``pr_only`` names; a name absent from ``protection`` is refused.

    An empty result is left to ``prepare``'s ``ci_green`` refusal, the single empty-set guard.
    """
    absent = [name for name in pr_only if name not in protection]
    if absent:
        raise ReleaseError("pr_only_contexts not in the integration protection: " + ", ".join(absent))
    return [name for name in protection if name not in pr_only]


def candidate_pr_only(ctx, candidate):
    """The ``pr_only_contexts`` in the candidate's own ``reconcile.json``; any unreadable input is a ``ReleaseError``."""
    if not COMMIT_SHA.fullmatch(candidate):
        raise ReleaseError("candidate must be a 40-character lowercase hexadecimal SHA: " + candidate)
    shown = ctx.git(["show", candidate + ":reconcile.json"])
    if shown.returncode != 0:
        raise ReleaseError("cannot read reconcile.json at the candidate: " + shown.stderr.strip())
    try:
        return parse_config(json.loads(shown.stdout)).pr_only_contexts
    except (ValueError, ReconcileError) as error:
        raise ReleaseError("candidate reconcile.json is invalid: " + str(error)) from error


def _releasable(message):
    """True iff a full commit message is a releasable type on its first line, or declares a breaking change."""
    head = message.splitlines()[0] if message else ""
    match = HEADER.match(head)
    typed = bool(match) and (bool(match.group(3)) or match.group(1) in RELEASABLE)
    return typed or bool(BREAKING.search(message))


def has_releasable(messages):
    """True iff any commit message is a releasable conventional type or declares a breaking change."""
    return any(_releasable(message) for message in messages)


def _messages(ctx, old_main, candidate):
    """The full commit messages in ``old_main..candidate``, null-separated so bodies and footers are kept."""
    out = ctx.git(["rev-list", "--format=%B%x00", "--no-commit-header", old_main + ".." + candidate])
    return [message.strip() for message in out.stdout.split("\0") if message.strip()]


def prepare(ctx, candidate, required, staging):
    """Validate the candidate (integration tip, green CI, something releasable) and return the backup; no lift."""
    integration = dataclasses.replace(ctx.config, release_branch=ctx.config.integration_branch)
    decision = check_candidate(integration, candidate, ctx.transport)
    if not decision.allowed:
        raise ReleaseError("candidate is not the integration tip: " + decision.reason)
    rgit.require_candidate(candidate, ctx.git, integration=ctx.remote + "/next", release="main")
    statuses = ctx.transport.combined_status(ctx.config.repo, candidate).get("statuses", [])
    checks = ctx.transport.check_runs(ctx.config.repo, candidate)
    if not ci_green(required, statuses, checks):
        bad = ", ".join(failing_checks(required, statuses, checks)) or "no required checks configured"
        raise ReleaseError("candidate not green on required checks [" + bad + "]: " + candidate)
    old_main = ctx.transport.api(ctx.config.repo, "main")[1]
    if not has_releasable(_messages(ctx, old_main, candidate)):
        raise ReleaseError("nothing releasable in main..candidate; refusing a no-op release")
    backup = ctx.transport.get_protection(ctx.config.repo, "main")
    prot.require_restorable(backup)
    rec.write_json(staging, "main-protection-backup.json", backup)
    rec.log(staging, "prepared candidate " + candidate, ctx.now())
    return backup


def lift(ctx, staging, backup, branch="main"):
    """Lift ``main``'s protection for the release push."""
    ctx.transport.put_protection(ctx.config.repo, branch, prot.lift_payload(backup))
    rec.log(staging, "lifted protection on " + branch, ctx.now())


def restore(ctx, staging, backup, branch="main"):
    """Restore the backup, read the protection back, compare it and raise ``RestoreMismatch`` on any difference."""
    ctx.transport.put_protection(ctx.config.repo, branch, prot.restore_payload(backup))
    after = ctx.transport.get_protection(ctx.config.repo, branch)
    rec.write_json(staging, "main-protection-restore.json", prot.restore_payload(backup))
    rec.write_json(staging, "main-protection-after.json", after)
    matched, field = prot.restored_matches(backup, after)
    rec.log(staging, "restored protection; match=%s%s" % (matched, "" if matched else " diff=" + field), ctx.now())
    if not matched:
        raise RestoreMismatch("protection not restored; first differing field: " + field)


def publish(ctx, candidate, staging):
    """Merge the candidate with ``--no-ff``, check the history and push; returns the merge SHA."""
    old_main = ctx.transport.api(ctx.config.repo, "main")[1]
    merge_sha = rgit.merge(candidate, ctx.git)
    rgit.require_two_parents(merge_sha, ctx.git)
    rgit.require_originals(old_main, candidate, ctx.git)
    rgit.push(merge_sha, ctx.remote, ctx.git)
    rec.log(staging, "published merge " + merge_sha, ctx.now())
    return merge_sha


def _git_ok(result, what):
    if result.returncode != 0:
        raise ReleaseError(what + " failed: " + (result.stderr or result.stdout))
    return result.stdout


def verify(ctx, expected_assets, staging):
    """Observe the ``chore(release)`` bot commit and tag; run the post checks. Raises on a partial release."""
    _git_ok(ctx.git(["fetch", ctx.remote, "main"]), "fetch main")
    match = BOT.match(_git_ok(ctx.git(["log", "-1", "--format=%s", ctx.remote + "/main"]), "log main"))
    if not match:
        raise ReleaseError("merge pushed but no chore(release) commit on main: partial release; "
                           "re-run the Release workflow, then restore, before retrying")
    version, tag = match.group(1), "v" + match.group(1)
    if ctx.transport.tag_sha(ctx.config.repo, tag) != _git_ok(ctx.git(["rev-parse", ctx.remote + "/main"]),
                                                              "rev-parse main"):
        raise ReleaseError("tag %s does not point at the release commit" % tag)
    decision = verify_after(ctx.config, tag, version, expected_assets, ctx.transport)
    if not decision.allowed:
        raise ReleaseError("post-release verification failed: " + decision.reason)
    rec.log(staging, "verified " + tag, ctx.now())
    return version, tag


def _finish(ctx, staging, backup, candidate, outcome, version):
    """Always restore (if lifted), seal and finalize the record; return (final path, restore error or None)."""
    restore_error = None
    if backup is not None:
        try:
            restore(ctx, staging, backup)
        except RestoreMismatch as error:
            restore_error = error
        except Exception as error:  # noqa: BLE001 - still seal and finalize; surface as a mismatch (exit 6)
            rec.log(staging, "restore FAILED: " + str(error), ctx.now())
            restore_error = RestoreMismatch("restore failed: " + str(error))
    rec.seal(staging, {"candidate": candidate, "outcome": outcome}, outcome)
    final = rec.finalize(staging, "v" + version if version else None, outcome, ctx.now())
    return final, restore_error


def cut(ctx, candidate, required, expected_assets, wait):
    """Run the full release and always restore, seal and finalize. Raises on refusal or a restore mismatch."""
    staging = rec.start(ctx.attempts, candidate[:12], ctx.now())
    backup, outcome, version = None, "failed", None
    try:
        backup = prepare(ctx, candidate, required, staging)
        lift(ctx, staging, backup)
        merge_sha = publish(ctx, candidate, staging)
        wait(merge_sha)
        version = verify(ctx, expected_assets, staging)[0]
        outcome = "released"
    finally:
        # Runs on success, on any failure and on an interrupt (BaseException), so protection is always
        # restored and the record sealed. Re-raising a restore mismatch here deliberately replaces any
        # in-flight failure, so exit 6 dominates.
        final, restore_error = _finish(ctx, staging, backup, candidate, outcome, version)
        if restore_error is not None:
            raise restore_error
    return final
