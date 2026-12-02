"""Command-line entry for the release tool.

``main`` resolves the candidate (the integration tip, or an explicit ``--boundary`` on it), the required checks
(the integration branch's own protection contexts, read live), and the expected release assets (from
``.releaserc.json``), then runs ``release_cut.cut`` with a wait for the Release workflow. The wait polls the
workflow runs for the pushed merge and is interrupt-safe: the first SIGINT or SIGTERM is logged and the wait
continues, so restoring protection does not block the bot's release push; a second signal aborts the wait and the
cut's ``finally`` restores. ``--dry-run`` runs every prepare check and writes the lift payload it would apply,
without lifting, merging or pushing. Exit codes: 0 success, 2 a refused release, 6 a protection restore mismatch.
"""
import argparse
import json
import os
import shutil
import signal
import sys
import time
from datetime import datetime, timedelta, timezone

from scripts import release_cut as rc
from scripts import release_protection as prot
from scripts import release_record as rec
from scripts.reconcile_config import load_config
from scripts.release_git import ReleaseGitError, git_runner
from scripts.release_transport import Transport, TransportError, gh_runner

RELEASE_RUN = "Release"
POLL_INTERVAL, POLL_TIMEOUT = 30, 2700


def expected_assets(releaserc_path):
    """The basenames of the ``@semantic-release/github`` assets declared in ``.releaserc.json``."""
    data = json.load(open(releaserc_path, encoding="utf-8"))
    for plugin in data.get("plugins", []):
        if isinstance(plugin, list) and plugin and plugin[0] == "@semantic-release/github":
            return [os.path.basename(asset["path"]) for asset in plugin[1].get("assets", [])]
    return []


def required_checks(transport, repo, branch):
    """The required status-check contexts on a branch, read live from its protection."""
    protection = transport.get_protection(repo, branch)
    return list((protection.get("required_status_checks") or {}).get("contexts") or [])


def wait_for_release(ctx, merge_sha, sleep, interval=POLL_INTERVAL, timeout=POLL_TIMEOUT, logger=None):
    """Poll the Release workflow run for ``merge_sha`` until it is terminal; interrupt-safe (see module docstring)."""
    note = logger or (lambda message: None)
    deadline = ctx.now() + timedelta(seconds=timeout)
    state = {"count": 0}

    def handler(signum, frame):
        state["count"] += 1
        note("interrupt %d; still waiting so the release push is not blocked" % state["count"])
        if state["count"] >= 2:
            raise rc.ReleaseError("second interrupt during the release wait")

    previous = [(sig, signal.getsignal(sig)) for sig in (signal.SIGINT, signal.SIGTERM)]
    for sig, _ in previous:
        signal.signal(sig, handler)
    try:
        while ctx.now() < deadline:
            run = next((r for r in ctx.transport.release_runs(ctx.config.repo, merge_sha)
                        if r.get("name") == RELEASE_RUN), None)
            if run and run.get("status") == "completed":
                if run.get("conclusion") == "success":
                    return "success"
                raise rc.ReleaseError("Release workflow concluded " + str(run.get("conclusion")))
            sleep(interval)
        raise rc.ReleaseError("timed out waiting for the Release workflow on " + merge_sha)
    finally:
        for sig, original in previous:
            signal.signal(sig, original)


def _finalize_dry(ctx, staging, candidate, failed):
    """Seal the dry-run record and rename it off the pending name, replacing a prior dry-run of the same day."""
    outcome = "dry-run-failed" if failed else "dry-run"
    rec.seal(staging, {"candidate": candidate, "outcome": outcome}, outcome)
    suffix = "dryrun-failed" if failed else "dryrun"
    target = os.path.join(os.path.dirname(staging),
                          "%s-release-%s-%s" % (ctx.now().strftime("%Y-%m-%d"), suffix, candidate[:12]))
    if os.path.isdir(target):
        shutil.rmtree(target)
    os.rename(staging, target)
    return target


def dry_run(ctx, candidate, required):
    """Run every prepare check and write the lift payload that would be applied; no lift, merge or push."""
    staging = rec.start(ctx.attempts, candidate[:12], ctx.now())
    try:
        backup = rc.prepare(ctx, candidate, required, staging)
        rec.write_json(staging, "dry-run-put.json", prot.lift_payload(backup))
        rec.log(staging, "dry-run: candidate validated; no lift, merge or push", ctx.now())
    except Exception:
        _finalize_dry(ctx, staging, candidate, failed=True)
        raise
    return _finalize_dry(ctx, staging, candidate, failed=False)


def restore_from_record(ctx, record_dir):
    """Restore ``main``'s protection from a release record's backup, read it back and compare."""
    with open(os.path.join(record_dir, "main-protection-backup.json"), encoding="utf-8") as handle:
        backup = json.load(handle)
    ctx.transport.put_protection(ctx.config.repo, "main", prot.restore_payload(backup))
    matched, field = prot.restored_matches(backup, ctx.transport.get_protection(ctx.config.repo, "main"))
    if not matched:
        raise rc.RestoreMismatch("restore did not match; first differing field: " + field)
    return record_dir


def build_context(worktree, now=None):
    """A release ``Context`` for a worktree: live transport, git runner, config and Dropbox attempts root."""
    config = load_config(os.path.join(worktree, "reconcile.json"))
    clock = now or (lambda: datetime.now(timezone.utc))
    return rc.Context(config, Transport(gh_runner()), git_runner(worktree), rec.records_root(), clock,
                      config.remote_name)


def _parser():
    parser = argparse.ArgumentParser(prog="release", description="Cut a release from the integration branch.")
    parser.add_argument("--worktree", default=os.getcwd(), help="repository worktree (default: cwd)")
    parser.add_argument("--boundary", help="an explicit candidate SHA on the integration tip (default: the tip)")
    parser.add_argument("--dry-run", action="store_true", help="run the prepare checks only; no lift/merge/push")
    parser.add_argument("--restore", metavar="RECORD", help="restore main protection from a release record dir")
    return parser


def main(argv=None):
    """Resolve the candidate, checks and assets and run the release; returns the process exit code."""
    args = _parser().parse_args(argv)
    ctx = build_context(args.worktree)
    if args.restore is not None:
        if not args.restore:
            print("release-restore needs RECORD=<dir>", file=sys.stderr)
            return 2
        try:
            print("protection restored from", restore_from_record(ctx, args.restore))
        except rc.RestoreMismatch as error:
            print("RESTORE MISMATCH (exit 6):", error, file=sys.stderr)
            return 6
        except (OSError, ValueError) as error:
            print("release-restore failed:", error, file=sys.stderr)
            return 2
        return 0
    assets = expected_assets(os.path.join(args.worktree, ".releaserc.json"))
    try:
        candidate = args.boundary or ctx.transport.api(ctx.config.repo, ctx.config.integration_branch)[1]
        live = required_checks(ctx.transport, ctx.config.repo, ctx.config.integration_branch)
        required = rc.release_contexts(live, rc.candidate_pr_only(ctx, candidate))
        if args.dry_run:
            path = dry_run(ctx, candidate, required)
        else:
            path = rc.cut(ctx, candidate, required, assets, lambda sha: wait_for_release(ctx, sha, time.sleep))
    except rc.RestoreMismatch as error:
        print("RESTORE MISMATCH (exit 6):", error, file=sys.stderr)
        return 6
    except (rc.ReleaseError, ReleaseGitError, prot.ProtectionError, rec.RecordError,
            TransportError) as error:
        print("release refused:", error, file=sys.stderr)
        return 2
    print("release record:", path)
    return 0


if __name__ == "__main__":
    sys.exit(main())
