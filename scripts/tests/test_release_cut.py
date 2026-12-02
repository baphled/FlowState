"""Behavioural specs for scripts/release_cut: the pure guards, the always-run restore/seal/finalize and the full
orchestration, including a regression test for every guard that protects ``main``.

The orchestration specs drive ``cut`` with a fake transport and a fake git runner over a real temporary record
directory. Each guard (integration tip, not already on main, restorable backup, green CI, something releasable,
two-parent merge, push, tag matches the release commit, published assets) has a spec that refuses when it is
violated, and the protection-affecting refusals assert that nothing was lifted or that the lift was restored. The
version is read from the fake ``chore(release)`` commit, never set.
"""
import dataclasses
import json
import os
import shutil
import tempfile
import unittest
from datetime import datetime, timezone

from scripts.release_git import Result
from scripts import release_record as rec
from scripts.release_cut import (Context, ReleaseError, RestoreMismatch, candidate_pr_only, ci_green, cut,
                                  has_releasable, release_contexts, restore)

CLOCK = datetime(2026, 11, 30, 18, 0, 0, tzinfo=timezone.utc)
CANDIDATE = "a1b2c3d4" * 5  # 40 hex, the integration tip
OTHER = "b" * 40
OLD_MAIN = "f" * 40
ASSETS = ["flowstate-linux-amd64"]


@dataclasses.dataclass(frozen=True)
class Config:
    repo: str = "o/r"
    release_branch: str = "main"
    integration_branch: str = "next"


def _backup():
    return {"required_status_checks": {"strict": True, "contexts": ["Build"]},
            "required_pull_request_reviews": {"required_approving_review_count": 1},
            "enforce_admins": {"enabled": True}, "restrictions": None,
            "allow_force_pushes": {"enabled": False}, "allow_deletions": {"enabled": False},
            "required_conversation_resolution": {"enabled": True}, "required_linear_history": {"enabled": False}}


class FakeTransport:
    def __init__(self, read_back=None, tag_ok=True, next_tip=CANDIDATE, backup=None):
        self.read_back = read_back if read_back is not None else _backup()
        self.first = backup if backup is not None else _backup()
        self.calls = 0
        self.puts = []
        self.tag_ok = tag_ok
        self.next_tip = next_tip

    def get_protection(self, repo, branch):
        self.calls += 1
        return self.first if self.calls == 1 else self.read_back

    def put_protection(self, repo, branch, body):
        self.puts.append(body)

    def combined_status(self, repo, sha):
        return {"statuses": [{"context": "Build", "state": "success"}]}

    def check_runs(self, repo, sha):
        return []

    def api(self, repo, branch):
        return ("o/r", self.next_tip if branch == "next" else OLD_MAIN)

    def tag_sha(self, repo, tag):
        return "botsha00000" if self.tag_ok else "wrongsha"

    def release_assets(self, repo, tag):
        return list(ASSETS)


class FakeGit:
    def __init__(self, messages="feat: a thing\x00fix: another\x00", bot="chore(release): 1.16.0",
                 merge_rc=0, parents="m o c", push_rc=0, on_main=False):
        self.messages, self.bot, self.merge_rc = messages, bot, merge_rc
        self.parents, self.push_rc, self.on_main = parents, push_rc, on_main
        self.calls = []

    def __call__(self, args):
        self.calls.append(args)
        if args[0] == "merge-base":
            commit, ref = args[2], args[3]
            if ref == "main" and commit == CANDIDATE:
                return Result(0 if self.on_main else 1, "", "")
            return Result(0, "", "")
        if args[0] == "merge":
            return Result(self.merge_rc, "", "conflict" if self.merge_rc else "")
        if args[0] == "push":
            return Result(self.push_rc, "", "rejected" if self.push_rc else "")
        if args[0] == "rev-parse":
            return Result(0, "botsha00000" if args[1].endswith("/main") else "merge000000", "")
        if args[0] == "rev-list":
            if args[1] == "--parents":
                return Result(0, self.parents, "")
            if args[1].startswith("--format"):
                return Result(0, self.messages, "")
            return Result(0, CANDIDATE, "")
        if args[0] == "log":
            return Result(0, self.bot, "")
        return Result(0, "", "")


class GuardSpec(unittest.TestCase):
    def test_ci_green_requires_every_required_context_success(self):
        self.assertTrue(ci_green(["Build"], [{"context": "Build", "state": "success"}], []))
        self.assertFalse(ci_green(["Build", "Test"], [{"context": "Build", "state": "success"}], []))

    def test_ci_green_reads_check_runs_and_needs_at_least_one_required(self):
        self.assertTrue(ci_green(["Build"], [], [{"name": "Build", "conclusion": "success"}]))
        self.assertFalse(ci_green([], [], []))

    def test_releasable_detects_feat_fix_breaking_bang_and_footer(self):
        self.assertTrue(has_releasable(["feat: x"]))
        self.assertTrue(has_releasable(["fix(scope): y"]))
        self.assertTrue(has_releasable(["refactor!: z"]))
        self.assertTrue(has_releasable(["docs!: drop thing"]))
        self.assertTrue(has_releasable(["chore: bump\n\nBREAKING CHANGE: drops the old api"]))

    def test_non_releasable_only_is_false(self):
        self.assertFalse(has_releasable(["docs: d", "chore: c", "test: t"]))

    def test_a_mere_mention_of_breaking_change_is_not_releasable(self):
        self.assertFalse(has_releasable(["docs: explain the BREAKING CHANGE policy"]))


LIVE = ["Test (ubuntu-latest)", "Build", "flowstate/merge-admission"]


class ReleaseContextsSpec(unittest.TestCase):
    def test_only_the_exact_name_is_removed(self):
        self.assertEqual(release_contexts(["Build", "Build (macos-latest)", "build"], ("Build",)),
                         ["Build (macos-latest)", "build"])

    def test_pr_only_contexts_are_removed_by_exact_name(self):
        self.assertEqual(release_contexts(LIVE, ("flowstate/merge-admission",)), ["Test (ubuntu-latest)", "Build"])

    def test_no_pr_only_contexts_leaves_the_protection_unchanged(self):
        self.assertEqual(release_contexts(LIVE, ()), LIVE)

    def test_a_pr_only_name_absent_from_protection_is_refused(self):
        with self.assertRaises(ReleaseError) as caught:
            release_contexts(["Build"], ("flowstate/merge-admission",))
        self.assertIn("flowstate/merge-admission", str(caught.exception))

    def test_a_prefix_case_variant_or_glob_never_excludes(self):
        for name in ("flowstate/", "Flowstate/merge-admission", "flowstate/*"):
            with self.subTest(name=name), self.assertRaises(ReleaseError):
                release_contexts(LIVE, (name,))


class CandidatePrOnlySpec(unittest.TestCase):
    def _git(self, code=0, out="{}"):
        calls = []

        def git(args):
            calls.append(args)
            return Result(code, out, "")
        git.calls = calls
        return git

    def _ctx(self, git):
        return type("Ctx", (), {"git": staticmethod(git)})()

    def _doc(self, **extra):
        data = {"repo": "o/r", "remote": {"name": "origin", "url": "https://example.test/o/r.git"},
                "integration_branch": "next", "release_branch": "main",
                "resolve_modes": {c: ["api"] for c in ("hook", "ci", "runner", "merge_script")}}
        data.update(extra)
        return json.dumps(data)

    def test_candidate_pr_only_contexts_are_read_from_the_candidate_tree(self):
        git = self._git(out=self._doc(pr_only_contexts=["flowstate/merge-admission"]))
        self.assertEqual(candidate_pr_only(self._ctx(git), CANDIDATE), ("flowstate/merge-admission",))
        self.assertEqual(git.calls, [["show", CANDIDATE + ":reconcile.json"]])

    def test_an_unreadable_candidate_config_is_a_release_error(self):
        for git in (self._git(code=128), self._git(out="{not json"), self._git(out=self._doc(pr_only_contexts="x"))):
            with self.subTest(out=git(["x"]).stdout), self.assertRaises(ReleaseError):
                candidate_pr_only(self._ctx(git), CANDIDATE)

    def test_a_non_sha_boundary_is_refused_before_git_show(self):
        for bad in ("--output=x", "HEAD", CANDIDATE.upper(), "a" * 39, "a" * 41):
            git = self._git()
            with self.subTest(bad=bad), self.assertRaises(ReleaseError):
                candidate_pr_only(self._ctx(git), bad)
            self.assertEqual(git.calls, [])


class _Staged(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp, ignore_errors=True)
        self.attempts = os.path.join(self.tmp, "attempts")
        os.makedirs(self.attempts)

    def _ctx(self, transport, git):
        return Context(Config(), transport, git, self.attempts, lambda: CLOCK)

    def _names(self):
        return os.listdir(self.attempts)

    def _failed(self):
        return ["2026-11-30-release-failed-" + CANDIDATE[:12]]


class _ReadBack:
    def __init__(self, body):
        self.body = body

    def put_protection(self, repo, branch, body):
        pass

    def get_protection(self, repo, branch):
        return self.body


class RestoreSpec(_Staged):
    def test_a_matching_read_back_records_and_does_not_raise(self):
        staging = rec.start(self.attempts, "abc", CLOCK)
        restore(self._ctx(_ReadBack(_backup()), FakeGit()), staging, _backup())
        self.assertTrue(os.path.exists(os.path.join(staging, "main-protection-after.json")))

    def test_a_differing_read_back_raises_restore_mismatch(self):
        staging = rec.start(self.attempts, "abc", CLOCK)
        drift = _backup()
        drift["enforce_admins"] = {"enabled": False}
        with self.assertRaises(RestoreMismatch):
            restore(self._ctx(_ReadBack(drift), FakeGit()), staging, _backup())


class CutHappySpec(_Staged):
    def test_happy_path_releases_restores_pushes_and_names_the_version(self):
        transport, git = FakeTransport(), FakeGit()
        final = cut(self._ctx(transport, git), CANDIDATE, ["Build"], ASSETS, lambda s: None)
        self.assertEqual(os.path.basename(final), "2026-11-30-release-v1.16.0")
        self.assertEqual(len(transport.puts), 2)  # lift then restore
        self.assertTrue(any(call[0] == "push" for call in git.calls))


    def test_a_candidate_without_merge_admission_is_green_once_excluded(self):
        transport, git = FakeTransport(), FakeGit()
        required = release_contexts(["Build", "flowstate/merge-admission"], ("flowstate/merge-admission",))
        final = cut(self._ctx(transport, git), CANDIDATE, required, ASSETS, lambda s: None)
        self.assertEqual(len(transport.puts), 2)
        self.assertTrue(final)


class CutRefusalSpec(_Staged):
    def _refuses(self, transport, git, assets=ASSETS, error=Exception):
        with self.assertRaises(error):
            cut(self._ctx(transport, git), CANDIDATE, ["Build"], assets, lambda s: None)

    def test_a_candidate_that_is_not_the_integration_tip_is_refused_before_lift(self):
        transport = FakeTransport(next_tip=OTHER)
        self._refuses(transport, FakeGit(), error=ReleaseError)
        self.assertEqual(transport.puts, [])

    def test_a_candidate_already_on_main_is_refused_before_lift(self):
        transport = FakeTransport()
        self._refuses(transport, FakeGit(on_main=True))  # ReleaseGitError from require_candidate
        self.assertEqual(transport.puts, [])

    def test_an_unrestorable_backup_is_refused_before_lift(self):
        broken = _backup()
        del broken["required_pull_request_reviews"]
        transport = FakeTransport(backup=broken)
        self._refuses(transport, FakeGit())
        self.assertEqual(transport.puts, [])

    def test_red_ci_is_refused_before_lift_and_names_the_context(self):
        transport = FakeTransport()
        transport.combined_status = lambda repo, sha: {"statuses": [{"context": "Build", "state": "failure"}]}
        with self.assertRaises(ReleaseError) as caught:
            cut(self._ctx(transport, FakeGit()), CANDIDATE, ["Build"], ASSETS, lambda s: None)
        self.assertIn("Build", str(caught.exception))
        self.assertEqual(transport.puts, [])

    def test_excluding_every_context_is_refused_before_lift(self):
        transport = FakeTransport()
        required = release_contexts(["flowstate/merge-admission"], ("flowstate/merge-admission",))
        with self.assertRaises(ReleaseError) as caught:
            cut(self._ctx(transport, FakeGit()), CANDIDATE, required, ASSETS, lambda s: None)
        self.assertIn("no required checks configured", str(caught.exception))
        self.assertEqual(transport.puts, [])

    def test_a_red_build_is_still_refused_after_exclusion(self):
        transport = FakeTransport()
        transport.combined_status = lambda repo, sha: {"statuses": [{"context": "Build", "state": "failure"}]}
        required = release_contexts(["Build", "flowstate/merge-admission"], ("flowstate/merge-admission",))
        with self.assertRaises(ReleaseError) as caught:
            cut(self._ctx(transport, FakeGit()), CANDIDATE, required, ASSETS, lambda s: None)
        self.assertIn("Build", str(caught.exception))
        self.assertEqual(transport.puts, [])

    def test_a_no_op_release_is_refused_before_lift_and_recorded_failed(self):
        transport = FakeTransport()
        self._refuses(transport, FakeGit(messages="docs: only\x00chore: nope\x00"), error=ReleaseError)
        self.assertEqual(transport.puts, [])
        self.assertEqual(self._names(), self._failed())


class CutAfterLiftSpec(_Staged):
    """Refusals after the lift must still restore and record failed."""

    def _restores_after_lift(self, transport, git, assets=ASSETS):
        with self.assertRaises(Exception):
            cut(self._ctx(transport, git), CANDIDATE, ["Build"], assets, lambda s: None)
        self.assertEqual(len(transport.puts), 2)  # lifted then restored
        self.assertEqual(self._names(), self._failed())

    def test_a_one_parent_merge_is_refused_and_restored(self):
        self._restores_after_lift(FakeTransport(), FakeGit(parents="m o"))

    def test_a_merge_conflict_is_refused_and_restored(self):
        self._restores_after_lift(FakeTransport(), FakeGit(merge_rc=1))

    def test_a_push_failure_is_refused_and_restored(self):
        self._restores_after_lift(FakeTransport(), FakeGit(push_rc=1))

    def test_a_tag_at_the_wrong_commit_is_refused_and_restored(self):
        self._restores_after_lift(FakeTransport(tag_ok=False), FakeGit())

    def test_missing_published_assets_are_refused_and_restored(self):
        self._restores_after_lift(FakeTransport(), FakeGit(), assets=[])

    def test_a_pushed_merge_with_no_bot_commit_is_a_partial_release_failure(self):
        self._restores_after_lift(FakeTransport(), FakeGit(bot="Merge branch 'next' into main for release"))

    def test_a_restore_mismatch_after_a_good_release_still_fails(self):
        drift = _backup()
        drift["required_conversation_resolution"] = {"enabled": False}
        with self.assertRaises(RestoreMismatch):
            cut(self._ctx(FakeTransport(read_back=drift), FakeGit()), CANDIDATE, ["Build"], ASSETS, lambda s: None)


if __name__ == "__main__":
    unittest.main()
