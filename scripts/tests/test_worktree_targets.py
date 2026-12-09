"""`make worktree-new` and `make worktree-remove`, run in a scratch layout that never touches this repository.

The layout mirrors the bare root: the scratch root is itself a repository on a stale `next` (where the base
recipe's `cd ..` lands), `origin.git` is a bare repository whose `next` is one commit ahead, and `clone` is a
clone of it whose local `next` is still the stale commit. The checkout's Makefile, go.mod and module are copied
beside the clone, a logging `git` first on PATH records every call, and the child environment is the scrubbed
shape of `ls_remote` in `scripts/reconcile_target.py` plus the test identity. No network, no real worktree.
"""
import itertools
import os
import re
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

ROOT = Path(__file__).resolve().parents[2]
NEW, REMOVE = "worktree-new", "worktree-remove"
WORKFLOWS = ("ci-next.yml", "pr-validation.yml")
IDENTITY = {"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t",
            "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t"}
# Dropped from the inherited environment together with every GIT_* variable: the outer make's flags and the tokens.
UNWANTED = ("MAKEFLAGS", "MFLAGS", "MAKELEVEL", "NAME", "GITHUB_TOKEN", "GH_TOKEN")
GIT_STUB = '#!/bin/sh\nprintf \'%%s\\n\' "$*" >> "$GIT_LOG"\nexec %s "$@"\n'
# Every name here is refused by the workflow pattern itself. `fix/x-20261208-extra` is not here on purpose: the
# pattern reads `-20261208` as a slug segment, so CI accepts that name and the module, holding the same text, does too.
REFUSED = ("foo", "feature/Bad_Name", "Feature/x", "next", "", "fix/x_20261208", "a name with a space", "fix/x\n")
HOSTILE = ("fix/x;touch pwned", "fix/`touch pwned`", "fix/$(touch pwned)", "fix/$(shell touch pwned)")
# make exits 2 for every failed recipe, so through make the module's 1 (a git step failed) arrives as 2 as well;
# its FAIL line tells the two apart, and a direct run of the module returns 1.
FAILED_RECIPE = 2


def environment(**extra):
    """The child environment: as `ls_remote` builds it (every GIT_* and the tokens dropped, git pinned to no
    configuration), plus the outer make's flags dropped, the test identity and `extra`."""
    env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_") and k not in UNWANTED}
    env.update(GIT_CONFIG_GLOBAL="/dev/null", GIT_CONFIG_SYSTEM="/dev/null", GIT_CONFIG_NOSYSTEM="1",
               GIT_TERMINAL_PROMPT="0", GIT_CEILING_DIRECTORIES=tempfile.gettempdir(), **IDENTITY, **extra)
    return env


def git(*args, cwd=None):
    """The real git, for the layout, under the same environment; its standard output."""
    done = subprocess.run(["git", *args], cwd=cwd, env=environment(), check=True, capture_output=True, text=True)
    return done.stdout.strip()


def workflow_patterns():
    """Every `pattern='...'` value of both workflow files."""
    return [pattern for name in WORKFLOWS
            for pattern in re.findall(r"pattern='([^']+)'", (ROOT / ".github/workflows" / name).read_text())]


def rule_prefixes():
    """The prefixes the Allowed-prefixes table of rules/branch-naming.md lists."""
    return re.findall(r"^\| `([a-z]+)/`", (ROOT / "rules/branch-naming.md").read_text(), re.M)


class WorktreeTargets(unittest.TestCase):
    """Each test gets its own layout; `stale` is the commit the local branches hold, `ahead` the tip of origin.git."""

    def setUp(self):
        self.root = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.origin, self.clone, self.bin = self.root / "origin.git", self.root / "clone", self.root / "bin"
        seed = self.root / "seed"
        self.log = self.root / "git.log"
        self.log.touch()
        self.bin.mkdir()
        (self.bin / "git").write_text(GIT_STUB % shutil.which("git"))
        (self.bin / "git").chmod(0o755)
        git("init", "-q", "-b", "next", seed)
        git("commit", "-q", "--allow-empty", "-m", "stale", cwd=seed)
        git("init", "-q", "--bare", "-b", "next", self.origin)
        git("push", "-q", self.origin.as_uri(), "next", cwd=seed)
        git("init", "-q", "-b", "next", self.root)
        git("remote", "add", "origin", self.origin.as_uri(), cwd=self.root)
        git("fetch", "-q", "origin", cwd=self.root)
        git("reset", "-q", "--hard", "origin/next", cwd=self.root)
        git("clone", "-q", self.origin.as_uri(), self.clone)
        self.stale = git("rev-parse", "HEAD", cwd=self.clone)
        git("commit", "-q", "--allow-empty", "-m", "ahead", cwd=seed)
        git("push", "-q", self.origin.as_uri(), "next", cwd=seed)
        self.ahead = git("rev-parse", "next", cwd=self.origin)
        for name in ("Makefile", "go.mod"):
            shutil.copy(ROOT / name, self.clone / name)
        module = ROOT / "scripts/worktree_targets.py"
        if module.exists():  # absent in the red control: the suite then runs the base recipe
            (self.clone / "scripts").mkdir()
            shutil.copy(module, self.clone / "scripts" / module.name)

    def env(self, **extra):
        """The child environment with the logging git first on PATH."""
        return environment(PATH=f"{self.bin}:{os.environ['PATH']}", GIT_LOG=str(self.log), **extra)

    def make(self, target, name=None, **variables):
        """`make --no-print-directory <target>` in the clone; NAME on the command line unless `name` is None."""
        command = ["make", "--no-print-directory", target] + ([] if name is None else [f"NAME={name}"])
        done = subprocess.run(command, cwd=self.clone, env=self.env(**variables), capture_output=True, text=True,
                              timeout=120)
        self.assertNotIn("can't read go.mod", done.stderr)  # go.mod belongs to the layout: make parses it
        return done

    def module(self, *args, **variables):
        """`python3 -B -m scripts.worktree_targets <args>` in the clone, with the logging git first on PATH."""
        command = [sys.executable, "-B", "-m", "scripts.worktree_targets", *args]
        return subprocess.run(command, cwd=self.clone, env=self.env(**variables), capture_output=True, text=True, timeout=60)

    def calls(self):
        """The git calls the log recorded, one per line."""
        return self.log.read_text().splitlines()

    def branch(self, name):
        """The tip of branch `name` in the clone, or None when it does not exist."""
        done = subprocess.run(["git", "rev-parse", "--verify", "--quiet", "refs/heads/" + name], cwd=self.clone,
                              env=environment(), capture_output=True, text=True)
        return done.stdout.strip() if done.returncode == 0 else None

    def branches(self):
        """The branches of the clone."""
        return git("for-each-ref", "--format=%(refname)", "refs/heads", cwd=self.clone).splitlines()

    def recipe(self, target):
        """The recipe lines of `target` in the copied Makefile, as one text."""
        lines = (self.clone / "Makefile").read_text().splitlines()
        start = lines.index(next(line for line in lines if line.startswith(target + ":"))) + 1
        return "\n".join(itertools.takewhile(lambda line: line.startswith("\t"), lines[start:]))

    def test_new_creates_the_worktree_on_a_new_branch_at_the_fetched_tip_with_no_upstream(self):
        done = self.make(NEW, "fix/scroll-offset")
        tip = self.branch("fix/scroll-offset")
        self.assertEqual(tip, self.ahead, "no branch fix/scroll-offset at the fetched tip; stderr: " + done.stderr)
        self.assertNotEqual(tip, git("rev-parse", "next", cwd=self.clone))
        self.assertEqual(done.returncode, 0)
        self.assertEqual(done.stdout, "worktree-new: ../scroll-offset on fix/scroll-offset from origin/next\n")
        self.assertRaises(subprocess.CalledProcessError, git, "rev-parse", "--abbrev-ref", "fix/scroll-offset@{upstream}",
                          cwd=self.clone)
        self.assertEqual(git("rev-parse", "HEAD", cwd=self.root / "scroll-offset"), self.ahead)
        self.assertEqual(self.calls(), ["fetch origin next",
                                        "worktree add --no-track -b fix/scroll-offset ../scroll-offset origin/next"])

    def test_new_accepts_a_dated_name_and_names_the_directory_by_the_slug(self):
        done = self.make(NEW, "chore/x-20261208")
        self.assertEqual(self.branch("chore/x-20261208"), self.ahead, done.stderr)
        self.assertEqual((done.returncode, git("rev-parse", "HEAD", cwd=self.root / "x-20261208")), (0, self.ahead))

    def test_remove_deletes_a_worktree_the_target_created_and_its_merged_branch(self):
        git("fetch", "-q", "origin", "next", cwd=self.clone)
        git("merge", "-q", "--ff-only", "origin/next", cwd=self.clone)  # the clone's HEAD now holds the tip to come
        self.assertEqual(self.make(NEW, "fix/merged").returncode, 0)
        done = self.make(REMOVE, "fix/merged")
        self.assertEqual((done.returncode, done.stdout), (0, "worktree-remove: ../merged and branch fix/merged removed\n"))
        self.assertFalse((self.root / "merged").exists())
        self.assertIsNone(self.branch("fix/merged"))
        self.assertEqual(self.calls()[2:],
                         ["worktree list --porcelain -z", "worktree remove ../merged", "branch -d fix/merged"])

    def test_a_name_off_the_pattern_is_refused_before_any_git_call_on_both_targets(self):
        before = (sorted(p.name for p in self.root.iterdir()), self.branches())
        for target in (NEW, REMOVE):
            for name in REFUSED + (None,):
                with self.subTest(target=target, name=name):
                    done = self.make(target, name)
                    self.assertEqual(done.returncode, 2, done.stderr)
                    self.assertIn("rules/branch-naming.md", done.stderr)
                    for text in workflow_patterns() + rule_prefixes():
                        self.assertIn(text, done.stderr)
                    self.assertEqual(self.calls(), [])
                    self.assertEqual((sorted(p.name for p in self.root.iterdir()), self.branches()), before)

    def test_shell_text_in_the_name_never_runs_and_no_recipe_expands_the_name(self):
        for name in HOSTILE:
            for target in (NEW, REMOVE):
                with self.subTest(name=name, target=target):
                    done = self.make(target, None, NAME=name)  # through the environment: text the caller did not type
                    self.assertEqual(done.returncode, 2, done.stderr)
            self.assertEqual(self.calls(), [])
            self.assertEqual([p for p in self.root.rglob("pwned")], [])
        for target in (NEW, REMOVE):
            self.assertNotIn("$(NAME)", self.recipe(target))

    def test_an_origin_that_cannot_be_reached_creates_nothing(self):
        git("remote", "set-url", "origin", (self.root / "absent.git").as_uri(), cwd=self.clone)
        done = self.make(NEW, "fix/scroll-offset")
        self.assertEqual(done.returncode, FAILED_RECIPE)
        self.assertIn("nothing was created", done.stderr)
        self.assertIsNone(self.branch("fix/scroll-offset"))
        self.assertFalse((self.root / "scroll-offset").exists())
        self.assertEqual(self.calls(), ["fetch origin next"])
        self.assertEqual(self.module("new", NAME="fix/scroll-offset").returncode, 1)  # the module's own code

    def test_an_occupied_directory_leaves_the_branch_git_made_and_removes_nothing(self):
        occupied = self.root / "occupied"
        occupied.mkdir()
        (occupied / "keep").write_text("keep")
        done = self.make(NEW, "fix/occupied")
        self.assertEqual(done.returncode, FAILED_RECIPE)
        self.assertIn("fatal: '../occupied' already exists", done.stderr)
        report = [line for line in done.stderr.splitlines() if line.startswith("FAIL: worktree-new:")]
        self.assertEqual(len(report), 2, done.stderr)
        self.assertIn("branch fix/occupied exists", report[1])
        self.assertIn("../occupied exists", report[1])
        self.assertEqual((occupied / "keep").read_text(), "keep")
        self.assertEqual(self.branch("fix/occupied"), self.ahead)  # git makes the branch before it refuses
        self.assertNotIn(str(occupied), git("worktree", "list", "--porcelain", cwd=self.clone))
        again = self.make(NEW, "fix/occupied")
        self.assertEqual(again.returncode, FAILED_RECIPE)
        self.assertIn("a branch named 'fix/occupied' already exists", again.stderr)

    def test_an_existing_branch_is_refused_and_left_at_its_tip(self):
        git("branch", "fix/taken", "next", cwd=self.clone)
        git("worktree", "add", "-q", "-b", "fix/elsewhere", self.root / "taken-wt", cwd=self.clone)
        for name in ("fix/taken", "fix/elsewhere"):
            with self.subTest(name=name):
                before = self.branch(name)
                done = self.make(NEW, name)
                self.assertEqual(done.returncode, FAILED_RECIPE)
                self.assertIn(f"a branch named '{name}' already exists", done.stderr)
                self.assertFalse((self.root / name.split("/")[1]).exists())
                self.assertEqual(self.branch(name), before)

    def test_an_empty_directory_is_used_as_git_does(self):
        (self.root / "empty").mkdir()
        done = self.make(NEW, "fix/empty")
        self.assertEqual((done.returncode, git("rev-parse", "HEAD", cwd=self.root / "empty")), (0, self.ahead))

    def test_remove_refuses_a_worktree_with_an_untracked_file_and_keeps_the_branch(self):
        self.assertEqual(self.make(NEW, "fix/dirty").returncode, 0)
        (self.root / "dirty" / "untracked").write_text("x")
        done = self.make(REMOVE, "fix/dirty")
        self.assertEqual(done.returncode, FAILED_RECIPE)
        self.assertIn("branch fix/dirty is kept", done.stderr)
        self.assertTrue((self.root / "dirty" / "untracked").exists())
        self.assertEqual(self.branch("fix/dirty"), self.ahead)
        self.assertEqual(self.calls()[-1], "worktree remove ../dirty")

    def test_remove_keeps_a_branch_the_head_does_not_contain_and_says_so(self):
        self.assertEqual(self.make(NEW, "fix/unmerged").returncode, 0)
        done = self.make(REMOVE, "fix/unmerged")
        self.assertEqual(done.returncode, FAILED_RECIPE)
        self.assertFalse((self.root / "unmerged").exists())
        self.assertEqual(self.branch("fix/unmerged"), self.ahead)
        self.assertIn("../unmerged is gone; branch fix/unmerged is kept", done.stderr)
        self.assertEqual(self.calls()[-1], "branch -d fix/unmerged")

    def assert_remove_refused(self, name, held, directory):
        """`remove` of `name` fails, names `directory` and what it holds, and changes no worktree and no branch."""
        before, tree = self.branches(), git("worktree", "list", "--porcelain", cwd=self.clone)
        done = self.make(REMOVE, name)
        self.assertEqual(done.returncode, FAILED_RECIPE, done.stderr)
        line = [text for text in done.stderr.splitlines() if text.startswith("FAIL: worktree-remove:")]
        self.assertEqual(len(line), 1, done.stderr)
        for text in (directory, held, "nothing was removed"):
            self.assertIn(text, line[0])
        self.assertEqual(self.module("remove", NAME=name).returncode, 1)
        self.assertEqual((self.branches(), git("worktree", "list", "--porcelain", cwd=self.clone)), (before, tree))
        self.assertFalse([call for call in self.calls() if call.startswith(("worktree remove", "branch -"))])

    def test_remove_refuses_a_directory_whose_worktree_holds_another_prefix_and_keeps_both_branches(self):
        self.assertEqual(self.make(NEW, "fix/shared").returncode, 0)
        git("branch", "chore/shared", self.stale, cwd=self.clone)  # merged: `branch -d` alone would delete it
        self.assert_remove_refused("chore/shared", "branch fix/shared", "../shared")
        self.assertTrue((self.root / "shared" / ".git").exists())
        self.assertEqual((self.branch("fix/shared"), self.branch("chore/shared")), (self.ahead, self.stale))

    def test_remove_refuses_a_detached_worktree(self):
        git("worktree", "add", "-q", "--detach", self.root / "det", self.stale, cwd=self.clone)
        git("branch", "chore/det", self.stale, cwd=self.clone)
        self.assert_remove_refused("chore/det", "a detached HEAD or bare entry", "../det")

    def test_remove_refuses_a_directory_that_is_not_a_registered_worktree(self):
        (self.root / "plain").mkdir()
        git("branch", "chore/plain", self.stale, cwd=self.clone)
        self.assert_remove_refused("chore/plain", "no registered worktree", "../plain")
        self.assert_remove_refused("chore/absent", "no registered worktree", "../absent")

    def test_remove_refuses_a_prunable_worktree_whose_directory_is_gone(self):
        self.assertEqual(self.make(NEW, "fix/gone").returncode, 0)
        shutil.rmtree(self.root / "gone")
        self.assert_remove_refused("fix/gone", "a prunable entry", "../gone")

    def test_the_branch_a_worktree_holds_is_found_through_a_symlink_and_a_trailing_slash(self):
        from scripts import worktree_targets
        self.assertEqual(self.make(NEW, "fix/linked").returncode, 0)
        (self.root / "alias").symlink_to(self.root / "linked")
        cwd = os.getcwd()
        self.addCleanup(os.chdir, cwd)
        os.chdir(self.clone)
        for directory in ("../linked/", "../alias", "../x/../linked"):
            with self.subTest(directory=directory):
                with mock.patch.dict(os.environ, self.env(), clear=True):  # git sees the scrubbed environment only
                    self.assertIsNone(worktree_targets.mismatch("fix/linked", directory))

    def test_a_wrong_word_or_an_argument_prints_the_usage_and_runs_no_git_command(self):
        for args in ((), ("bogus",), ("new", "extra"), ("remove", "new")):
            with self.subTest(args=args):
                done = self.module(*args)
                self.assertEqual(done.returncode, 2)
                self.assertIn("usage", done.stderr)
        self.assertEqual(self.calls(), [])

    def test_the_module_holds_the_pattern_both_workflows_enforce_and_the_prefixes_the_rule_allows(self):
        from scripts import worktree_targets  # imported here: the rest of the suite runs against a Makefile without it
        self.assertEqual(workflow_patterns(), [worktree_targets.PATTERN] * len(WORKFLOWS))
        self.assertEqual(tuple(worktree_targets.PREFIXES), tuple(rule_prefixes()))

    def test_the_targets_are_phony_print_one_command_and_describe_the_interface(self):
        phony = " ".join(line for line in (self.clone / "Makefile").read_text().splitlines() if line.startswith(".PHONY"))
        for target, action in ((NEW, "new"), (REMOVE, "remove")):
            with self.subTest(target=target):
                self.assertIn(target, phony.split())
                command = ["make", "--no-print-directory", "-n", target, "NAME=fix/scroll-offset"]
                done = subprocess.run(command, cwd=self.clone, env=self.env(), capture_output=True, text=True)
                self.assertEqual((done.returncode, done.stdout, done.stderr), (0, f"python3 -B -m scripts.worktree_targets {action}\n", ""))
        done = subprocess.run(["make", "--no-print-directory", "help"], cwd=self.clone, env=self.env(), capture_output=True, text=True)
        self.assertIn("Create a worktree and branch NAME=<type>/<slug>[-YYYYMMDD] from the fetched origin/next", done.stdout)
        self.assertIn("Remove the worktree and branch NAME=<type>/<slug>[-YYYYMMDD] (safe delete only)", done.stdout)
        self.assertNotIn("NAME=feature-name", done.stdout)

    def test_an_inherited_git_environment_and_a_hostile_global_config_never_reach_git(self):
        home, other = self.root / "home", self.root / "other.git"
        home.mkdir()
        git("init", "-q", "--bare", "-b", "next", other)
        git("push", "-q", other.as_uri(), f"{self.stale}:refs/heads/next", cwd=self.clone)
        (home / ".gitconfig").write_text(f'[user]\n\tname = Evil\n[url "{other.as_uri()}"]\n\tinsteadOf = {self.origin.as_uri()}\n')
        leaked = {"GIT_DIR": str(self.root / "nowhere"), "GIT_INDEX_FILE": str(self.root / "nowhere"), "NAME": "leak/name"}
        with mock.patch.dict(os.environ, {**leaked, "HOME": str(home)}):
            done = self.make(NEW, "fix/scroll-offset")
        self.assertEqual((done.returncode, self.branch("fix/scroll-offset")), (0, self.ahead), done.stderr)


if __name__ == "__main__":
    unittest.main()
