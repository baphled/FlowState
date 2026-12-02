"""Behavioural specs for scripts/release_git: command construction with a fake runner, and history behaviours
against throwaway git repositories.

The fake-runner specs pin the exact git arguments the release uses (``--no-ff`` and the fixed message on the
merge, ``--no-verify`` and the refspec and no ``--force`` on the push). The real-git specs prove the history
rules on actual commits: a no-ff merge has two parents, a squash does not, and every original commit stays
reachable.
"""
import os
import shutil
import subprocess
import tempfile
import unittest

from scripts.release_git import (MERGE_MESSAGE, ReleaseGitError, Result, git_runner, merge, parents, push,
                                 require_candidate, require_originals, require_two_parents)


class FakeRun:
    """Records git argument lists and replays canned Results by the first argument."""

    def __init__(self, replies):
        self.replies = replies
        self.calls = []

    def __call__(self, args):
        self.calls.append(args)
        return self.replies.get(args[0], Result(0, "", ""))


class CommandConstructionSpec(unittest.TestCase):
    def test_merge_uses_no_ff_and_the_fixed_release_message(self):
        run = FakeRun({"rev-parse": Result(0, "abc123", "")})
        self.assertEqual(merge("cand", run), "abc123")
        self.assertIn(["merge", "--no-ff", "-m", MERGE_MESSAGE, "cand"], run.calls)

    def test_push_uses_no_verify_and_the_main_refspec_and_no_force(self):
        run = FakeRun({})
        push("mergesha", "origin", run)
        self.assertEqual(run.calls, [["push", "--no-verify", "origin", "mergesha:refs/heads/main"]])
        self.assertNotIn("--force", run.calls[0])

    def test_a_failed_push_is_raised(self):
        run = FakeRun({"push": Result(1, "", "rejected")})
        with self.assertRaises(ReleaseGitError):
            push("mergesha", "origin", run)


class _Repo(unittest.TestCase):
    """A throwaway git repository with a main branch and a next branch ahead of it."""

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.dir, ignore_errors=True)
        self.run = git_runner(self.dir)
        env = {"GIT_CONFIG_COUNT": "4",
               "GIT_CONFIG_KEY_0": "user.name", "GIT_CONFIG_VALUE_0": "t",
               "GIT_CONFIG_KEY_1": "user.email", "GIT_CONFIG_VALUE_1": "t@e",
               "GIT_CONFIG_KEY_2": "commit.gpgsign", "GIT_CONFIG_VALUE_2": "false",
               "GIT_CONFIG_KEY_3": "init.defaultBranch", "GIT_CONFIG_VALUE_3": "main"}
        self.env = {**os.environ, **env}
        self._git("init")
        # Repo-local identity so merges via the production git_runner (which carries no env) have a committer.
        self._git("config", "user.name", "t")
        self._git("config", "user.email", "t@e")
        self._commit("base")
        self._git("branch", "next")
        self._git("checkout", "next")
        self.candidate = self._commit("feature on next")
        self._git("checkout", "main")
        self.old_main = self._rev("HEAD")

    def _git(self, *args):
        done = subprocess.run(["git", *args], cwd=self.dir, env=self.env,
                              capture_output=True, text=True, check=True)
        return done.stdout.strip()

    def _commit(self, message):
        name = message.replace(" ", "_")
        open(os.path.join(self.dir, name), "w").write(message)
        self._git("add", "-A")
        self._git("commit", "-m", message)
        return self._rev("HEAD")

    def _rev(self, ref):
        return self._git("rev-parse", ref)


class CandidateSpec(_Repo):
    def test_a_candidate_on_next_and_not_on_main_is_accepted(self):
        require_candidate(self.candidate, self.run, integration="next", release="main")

    def test_a_candidate_not_on_next_is_refused(self):
        with self.assertRaises(ReleaseGitError):
            require_candidate("0" * 40, self.run, integration="next", release="main")

    def test_a_candidate_already_on_main_is_refused(self):
        with self.assertRaises(ReleaseGitError):
            require_candidate(self.old_main, self.run, integration="next", release="main")


class HistorySpec(_Repo):
    def test_a_no_ff_merge_has_two_parents(self):
        merge_sha = merge(self.candidate, self.run)
        self.assertEqual(require_two_parents(merge_sha, self.run), [self.old_main, self.candidate])

    def test_a_squash_is_refused_for_not_being_a_two_parent_merge(self):
        self._git("merge", "--squash", self.candidate)
        self._git("commit", "-m", "squashed")
        with self.assertRaises(ReleaseGitError):
            require_two_parents(self._rev("HEAD"), self.run)

    def test_every_original_commit_stays_reachable_after_the_merge(self):
        merge(self.candidate, self.run)
        self.assertEqual(require_originals(self.old_main, self.candidate, self.run), [self.candidate])

    def test_a_missing_original_is_refused(self):
        # HEAD never merged the candidate, so the candidate is not reachable.
        with self.assertRaises(ReleaseGitError):
            require_originals(self.old_main, self.candidate, self.run)

    def test_parents_returns_the_single_parent_of_a_plain_commit(self):
        self.assertEqual(parents(self.candidate, self.run), [self.old_main])

    def test_the_root_commit_has_no_parents(self):
        self.assertEqual(parents(self.old_main, self.run), [])


if __name__ == "__main__":
    unittest.main()
