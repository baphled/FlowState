"""Behavioural specs for scripts/release_cli: asset and check resolution, the Release-workflow wait and dry-run.

The wait is driven with an injected sleep and clock and a fake transport that returns pending then completed runs,
so the polling, the failure conclusion and the timeout are all exercised without real time or signals. Dry-run runs
the prepare checks over a real temporary record directory and writes the lift payload without touching protection.
"""
import argparse
import json
import os
import shutil
import tempfile
import unittest
from datetime import datetime, timedelta, timezone
from unittest import mock

from scripts import release_cut as rc
from scripts.release_cli import (dry_run, expected_assets, main, required_checks, restore_from_record,
                                 wait_for_release)
from scripts.release_git import ReleaseGitError, Result
from scripts.release_transport import TransportError

TIP = "a" * 40
LIVE = ["Test (ubuntu-latest)", "Build", "flowstate/merge-admission"]
EXCLUDED = ["Test (ubuntu-latest)", "Build"]
DOC = json.dumps({"repo": "o/r", "remote": {"name": "origin", "url": "https://example.test/o/r.git"},
                  "integration_branch": "next", "release_branch": "main",
                  "resolve_modes": {c: ["api"] for c in ("hook", "ci", "runner", "merge_script")},
                  "pr_only_contexts": ["flowstate/merge-admission"]})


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


ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))


class ProtectedGlobsSpec(unittest.TestCase):
    """The release scripts write main's protection, so they must stay in the committed protected set."""
    def _globs(self):
        with open(os.path.join(ROOT, "reconcile.json"), encoding="utf-8") as handle:
            return json.load(handle)["protected_globs"]

    def test_the_release_modules_and_tests_are_protected(self):
        self.assertIn("scripts/release_*.py", self._globs())
        self.assertIn("scripts/tests/test_release_*.py", self._globs())


class RestoreFromRecordSpec(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp, ignore_errors=True)
        with open(os.path.join(self.tmp, "main-protection-backup.json"), "w", encoding="utf-8") as handle:
            json.dump({"required_status_checks": {"strict": True, "contexts": ["Build"]},
                       "required_pull_request_reviews": {"required_approving_review_count": 1},
                       "enforce_admins": {"enabled": True}, "restrictions": None,
                       "allow_force_pushes": {"enabled": False}, "allow_deletions": {"enabled": False},
                       "required_conversation_resolution": {"enabled": True},
                       "required_linear_history": {"enabled": False}}, handle)

    def _ctx(self, read_back):
        transport = type("T", (), {"puts": [],
                                   "put_protection": lambda s, repo, branch, body: s.puts.append(body),
                                   "get_protection": lambda s, repo, branch: read_back})()
        config = type("C", (), {"repo": "o/r"})()
        return type("Ctx", (), {"transport": transport, "config": config})(), transport

    def test_restore_puts_the_backup_when_the_read_back_matches(self):
        matching = json.load(open(os.path.join(self.tmp, "main-protection-backup.json")))
        ctx, transport = self._ctx(matching)
        self.assertEqual(restore_from_record(ctx, self.tmp), self.tmp)
        self.assertEqual(len(transport.puts), 1)

    def test_restore_raises_on_a_read_back_mismatch(self):
        drift = json.load(open(os.path.join(self.tmp, "main-protection-backup.json")))
        drift["enforce_admins"] = {"enabled": False}
        ctx, _ = self._ctx(drift)
        with self.assertRaises(rc.RestoreMismatch):
            restore_from_record(ctx, self.tmp)


class MainExitSpec(unittest.TestCase):
    def _ctx(self, show=Result(0, DOC, ""), protection=None):
        ctx = mock.Mock()
        ctx.transport.api.return_value = ("o/r", TIP)
        ctx.config.repo, ctx.config.integration_branch = "o/r", "next"
        if protection is not None:
            ctx.transport.get_protection.side_effect = protection
        else:
            ctx.transport.get_protection.return_value = {"required_status_checks": {"contexts": LIVE}}
        ctx.git.return_value = show
        return ctx

    def _main(self, argv, ctx, cut_result="/record", cut_error=None, dry=None):
        with mock.patch("scripts.release_cli.build_context", return_value=ctx), \
             mock.patch("scripts.release_cli.expected_assets", return_value=["a"]), \
             mock.patch("scripts.release_cli.dry_run", return_value="/dry", side_effect=dry) as dry_run_mock, \
             mock.patch("scripts.release_cli.rc.cut", return_value=cut_result, side_effect=cut_error) as cut:
            code = main(argv)
        return code, cut, dry_run_mock

    def _run(self, cut_result=None, cut_error=None):
        return self._main([], self._ctx(), cut_result, cut_error)[0]

    def test_a_stray_pr_only_name_exits_2_before_any_lift(self):
        ctx = self._ctx(protection=[{"required_status_checks": {"contexts": ["Build"]}}])
        code, cut, _ = self._main([], ctx)
        self.assertEqual(code, 2)
        cut.assert_not_called()
        ctx.transport.put_protection.assert_not_called()

    def test_an_unreadable_candidate_config_exits_2_not_a_traceback(self):
        code, cut, _ = self._main([], self._ctx(show=Result(128, "", "bad object")))
        self.assertEqual(code, 2)
        cut.assert_not_called()

    def test_a_failed_protection_read_exits_2_not_a_traceback(self):
        ctx = self._ctx(protection=TransportError("gh failed"))
        with mock.patch("sys.stderr") as err:
            code, cut, _ = self._main([], ctx)
        self.assertEqual(code, 2)
        self.assertIn("release refused:", "".join(c.args[0] for c in err.write.call_args_list if c.args))
        cut.assert_not_called()
        ctx.transport.put_protection.assert_not_called()

    def test_a_non_sha_boundary_exits_2_before_git_show(self):
        for argv in (["--boundary=--output=x"], ["--boundary", "HEAD"], ["--boundary", "A" * 40]):
            ctx = self._ctx()
            with self.subTest(argv=argv):
                code, cut, _ = self._main(argv, ctx)
                self.assertEqual(code, 2)
                cut.assert_not_called()
                ctx.git.assert_not_called()

    def test_an_option_like_boundary_never_reaches_git_show(self):
        ctx = self._ctx()
        with self.assertRaises((SystemExit, argparse.ArgumentError)):
            self._main(["--boundary", "--output=x"], ctx)
        ctx.git.assert_not_called()

    def test_dry_run_and_release_use_the_same_excluded_set(self):
        _, cut, _ = self._main([], self._ctx())
        _, _, dry = self._main(["--dry-run"], self._ctx())
        self.assertEqual(cut.call_args.args[2], EXCLUDED)
        self.assertEqual(dry.call_args.args[2], EXCLUDED)

    def test_restore_does_not_read_the_candidate_config(self):
        ctx = self._ctx()
        with mock.patch("scripts.release_cli.build_context", return_value=ctx), \
             mock.patch("scripts.release_cli.restore_from_record", return_value="/r"):
            self.assertEqual(main(["--restore", "/r"]), 0)
        ctx.git.assert_not_called()

    def test_a_successful_release_exits_0(self):
        self.assertEqual(self._run(cut_result="/record"), 0)

    def test_a_git_refusal_exits_2_not_a_traceback(self):
        self.assertEqual(self._run(cut_error=ReleaseGitError("already on main")), 2)

    def test_a_release_refusal_exits_2(self):
        self.assertEqual(self._run(cut_error=rc.ReleaseError("red ci")), 2)

    def test_a_restore_mismatch_exits_6(self):
        self.assertEqual(self._run(cut_error=rc.RestoreMismatch("drift")), 6)

    def test_an_empty_restore_record_exits_2_and_does_not_release(self):
        ctx = mock.Mock()
        ctx.config.repo, ctx.config.integration_branch = "o/r", "next"
        with mock.patch("scripts.release_cli.build_context", return_value=ctx), \
             mock.patch("scripts.release_cli.rc.cut") as cut, \
             mock.patch("scripts.release_cli.restore_from_record") as restore:
            self.assertEqual(main(["--restore", ""]), 2)
        cut.assert_not_called()
        restore.assert_not_called()


if __name__ == "__main__":
    unittest.main()
