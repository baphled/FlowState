"""Behavioural specs for scripts/release_cli: asset and check resolution, the Release-workflow wait and dry-run.

The wait is driven with an injected sleep and clock and a fake transport that returns pending then completed runs,
so the polling, the failure conclusion and the timeout are all exercised without real time or signals. Dry-run runs
the prepare checks over a real temporary record directory and writes the lift payload without touching protection.
"""
import json
import os
import shutil
import tempfile
import unittest
from datetime import datetime, timedelta, timezone
from unittest import mock

from scripts import release_cut as rc
from scripts.release_cli import (dry_run, expected_assets, main, required_checks, wait_for_release)
from scripts.release_git import ReleaseGitError, Result


class ResolveSpec(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp, ignore_errors=True)

    def test_expected_assets_are_the_github_plugin_basenames(self):
        path = os.path.join(self.tmp, ".releaserc.json")
        with open(path, "w", encoding="utf-8") as handle:
            json.dump({"plugins": [["@semantic-release/github",
                                     {"assets": [{"path": "release-assets/flowstate-linux-amd64"},
                                                 {"path": "release-assets/flowstate-windows-amd64.exe"}]}]]}, handle)
        self.assertEqual(expected_assets(path), ["flowstate-linux-amd64", "flowstate-windows-amd64.exe"])

    def test_required_checks_reads_the_branch_protection_contexts(self):
        transport = type("T", (), {"get_protection": lambda self, repo, branch:
                                   {"required_status_checks": {"contexts": ["Build", "Lint"]}}})()
        self.assertEqual(required_checks(transport, "o/r", "next"), ["Build", "Lint"])


class _Clock:
    """A clock that advances by a fixed step every time it is read."""
    def __init__(self, step=15):
        self.at = datetime(2026, 11, 30, 18, 0, 0, tzinfo=timezone.utc)
        self.step = timedelta(seconds=step)

    def __call__(self):
        now = self.at
        self.at += self.step
        return now


class _Ctx:
    def __init__(self, runs, clock):
        self.config = type("C", (), {"repo": "o/r"})()
        self.transport = type("T", (), {"release_runs": lambda s, repo, sha: runs.pop(0) if runs else []})()
        self.now = clock


class WaitSpec(unittest.TestCase):
    def test_it_returns_on_a_completed_successful_run(self):
        runs = [[{"name": "Release", "status": "in_progress"}],
                [{"name": "Release", "status": "completed", "conclusion": "success"}]]
        slept = []
        self.assertEqual(wait_for_release(_Ctx(runs, _Clock()), "sha", slept.append, interval=5, timeout=600),
                         "success")
        self.assertEqual(slept, [5])

    def test_a_failed_conclusion_raises(self):
        runs = [[{"name": "Release", "status": "completed", "conclusion": "failure"}]]
        with self.assertRaises(rc.ReleaseError):
            wait_for_release(_Ctx(runs, _Clock()), "sha", lambda s: None, interval=5, timeout=600)

    def test_a_timeout_raises(self):
        with self.assertRaises(rc.ReleaseError):
            wait_for_release(_Ctx([], _Clock(step=400)), "sha", lambda s: None, interval=5, timeout=600)


class DryRunSpec(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp, ignore_errors=True)
        self.attempts = os.path.join(self.tmp, "attempts")
        os.makedirs(self.attempts)

    def _ctx(self):
        import dataclasses

        @dataclasses.dataclass(frozen=True)
        class Config:
            repo: str = "o/r"
            release_branch: str = "main"
            integration_branch: str = "next"

        candidate = "a1b2c3d4" * 5
        backup = {"required_status_checks": {"strict": True, "contexts": ["Build"]},
                  "required_pull_request_reviews": {"required_approving_review_count": 1},
                  "enforce_admins": {"enabled": True}, "restrictions": None,
                  "allow_force_pushes": {"enabled": False}, "allow_deletions": {"enabled": False},
                  "required_conversation_resolution": {"enabled": True},
                  "required_linear_history": {"enabled": False}}

        class Transport:
            puts = []

            def combined_status(self, repo, sha):
                return {"statuses": [{"context": "Build", "state": "success"}]}

            def check_runs(self, repo, sha):
                return []

            def api(self, repo, branch):
                return ("o/r", candidate if branch == "next" else "f" * 40)

            def get_protection(self, repo, branch):
                return backup

            def put_protection(self, repo, branch, body):
                Transport.puts.append(body)

        def git(args):
            if args[0] == "merge-base":
                return Result(1, "", "") if args[3] == "main" else Result(0, "", "")
            if args[0] == "rev-list":
                return Result(0, "feat: a\x00", "") if args[1].startswith("--format") else Result(0, candidate, "")
            return Result(0, "", "")

        self.transport = Transport()
        return rc.Context(Config(), self.transport, git, self.attempts,
                          lambda: datetime(2026, 11, 30, tzinfo=timezone.utc)), candidate

    def test_dry_run_validates_and_writes_the_lift_payload_without_lifting(self):
        ctx, candidate = self._ctx()
        final = dry_run(ctx, candidate, ["Build"])
        self.assertTrue(os.path.basename(final).endswith("-release-dryrun-" + candidate[:12]))
        self.assertTrue(os.path.exists(os.path.join(final, "dry-run-put.json")))
        self.assertTrue(os.path.exists(os.path.join(final, "seal.json")))
        payload = json.load(open(os.path.join(final, "dry-run-put.json")))
        self.assertIs(payload["enforce_admins"], False)
        self.assertEqual(self.transport.puts, [])  # nothing was lifted
        self.assertEqual(os.listdir(self.attempts), [os.path.basename(final)])  # no pending record left

    def test_dry_run_is_repeatable_for_the_same_candidate_and_day(self):
        ctx, candidate = self._ctx()
        dry_run(ctx, candidate, ["Build"])
        final = dry_run(ctx, candidate, ["Build"])  # must not crash on a leftover record
        self.assertEqual(os.listdir(self.attempts), [os.path.basename(final)])


class MainExitSpec(unittest.TestCase):
    def _run(self, cut_result=None, cut_error=None):
        ctx = mock.Mock()
        ctx.transport.api.return_value = ("o/r", "a" * 40)
        ctx.config.repo, ctx.config.integration_branch = "o/r", "next"
        with mock.patch("scripts.release_cli.build_context", return_value=ctx), \
             mock.patch("scripts.release_cli.required_checks", return_value=["Build"]), \
             mock.patch("scripts.release_cli.expected_assets", return_value=["a"]), \
             mock.patch("scripts.release_cli.rc.cut", return_value=cut_result, side_effect=cut_error):
            return main([])

    def test_a_successful_release_exits_0(self):
        self.assertEqual(self._run(cut_result="/record"), 0)

    def test_a_git_refusal_exits_2_not_a_traceback(self):
        self.assertEqual(self._run(cut_error=ReleaseGitError("already on main")), 2)

    def test_a_release_refusal_exits_2(self):
        self.assertEqual(self._run(cut_error=rc.ReleaseError("red ci")), 2)

    def test_a_restore_mismatch_exits_6(self):
        self.assertEqual(self._run(cut_error=rc.RestoreMismatch("drift")), 6)


if __name__ == "__main__":
    unittest.main()
