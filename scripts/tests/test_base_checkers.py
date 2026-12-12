"""Oracles: contract checkers run from the PR base, never from the pull request's own tree, and the reconcile gate from the live tip."""
import contextlib
import io
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

ROOT = Path(__file__).resolve().parents[2]
WRAPPER = ROOT / 'scripts/base_checkers.py'
sys.path.insert(0, str(ROOT / 'scripts'))
import base_checkers  # noqa: E402

REJECT = 'import sys\nprint("base checker verdict")\nsys.exit(1)\n'
ACCEPT = 'import sys\nsys.exit(0)\n'
SEES_CANDIDATE = 'import subprocess, sys\nsys.stdout.write(subprocess.check_output(["git", "show", "HEAD:candidate.txt"]).decode())\n'
ENTRY = 'scripts/check_code_contract.py'
REAL_GIT = shutil.which('git')
STUB_GATE = ('import json, os, sys\n\n\ndef main():\n    with open(%r, "w") as handle:\n'
             '        json.dump({"cwd": os.getcwd(), "file": __file__, "path": sys.path, "env": dict(os.environ)}, handle)\n    print("allowed")\n    return %d\n')
PASS = 'VALUE = 1\n'


def settings(source):
    """The minimal reconcile.json naming `source`: a path (a file:// URL is built) or a URL string."""
    return json.dumps({'remote': {'url': source if isinstance(source, str) else 'file://' + str(source)}, 'integration_branch': 'next'})


class BaseCheckers(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        for name in base_checkers.CHECKER_FILES:
            self.write(name, ACCEPT)
        for tree in base_checkers.CHECKER_TREES:
            self.write(tree + '/main.go', 'package main\n')
        self.write(base_checkers.CONFIG_FILE, 'version: "2"\n')
        self.write('candidate.txt', 'candidate\n')

    def git(self, *args):
        return subprocess.check_output(['git', *args], cwd=self.root, stderr=subprocess.STDOUT).decode().strip()

    def write(self, name, text):
        path = self.root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text)

    def commit(self):
        self.git('add', '-A')
        self.git('commit', '-qm', 'fixture')
        return self.git('rev-parse', 'HEAD')

    def start(self, entry_source):
        subprocess.check_call(['git', 'init', '-q'], cwd=self.root)
        self.write(ENTRY, entry_source)
        for key, value in (('user.name', 'Fixture'), ('user.email', 'fixture@example.invalid'), ('commit.gpgsign', 'false')):
            self.git('config', key, value)
        return self.commit()

    def run_base(self, base, *command):
        return subprocess.run([sys.executable, '-B', str(WRAPPER), 'run', '--base', base, '--', *command],
                              cwd=self.root, capture_output=True, text=True)

    def test_rewritten_checker_does_not_weaken_its_own_review(self):
        base = self.start(REJECT)
        self.write(ENTRY, ACCEPT)
        self.commit()
        self.assertEqual(self.run_base(base, sys.executable, '-B', ENTRY).returncode, 1)

    def test_base_checker_output_is_what_the_pull_request_sees(self):
        base = self.start(REJECT)
        self.write(ENTRY, ACCEPT)
        self.commit()
        self.assertIn('base checker verdict', self.run_base(base, sys.executable, '-B', ENTRY).stdout)

    def test_checkout_checker_alone_would_pass(self):
        self.start(REJECT)
        self.write(ENTRY, ACCEPT)
        self.commit()
        self.assertEqual(subprocess.run([sys.executable, '-B', ENTRY], cwd=self.root).returncode, 0)

    def test_legitimate_checker_change_is_judged_by_the_old_checker(self):
        base = self.start(ACCEPT)
        self.write(ENTRY, REJECT)
        self.commit()
        self.assertEqual(self.run_base(base, sys.executable, '-B', ENTRY).returncode, 0)

    def test_new_checker_applies_from_the_next_pull_request(self):
        self.start(ACCEPT)
        self.write(ENTRY, REJECT)
        merged = self.commit()
        self.write('next.txt', 'next pull request\n')
        self.commit()
        self.assertEqual(self.run_base(merged, sys.executable, '-B', ENTRY).returncode, 1)

    def test_missing_base_checker_path_fails_closed(self):
        self.start(REJECT)
        self.git('rm', '-q', '-r', 'scripts/test-contract')
        base = self.commit()
        self.write('scripts/test-contract/main.go', 'package main\n')
        self.commit()
        self.assertEqual(self.run_base(base, sys.executable, '-B', ENTRY).returncode, 2)

    def test_base_that_is_not_an_ancestor_fails_closed(self):
        self.start(ACCEPT)
        self.git('checkout', '-q', '-b', 'sibling')
        self.write('sibling.txt', 'sibling\n')
        sibling = self.commit()
        self.git('checkout', '-q', '-')
        self.write('head.txt', 'head\n')
        self.commit()
        self.assertEqual(self.run_base(sibling, sys.executable, '-B', ENTRY).returncode, 2)

    def test_unknown_base_fails_closed(self):
        self.start(ACCEPT)
        self.assertEqual(self.run_base('0' * 40, sys.executable, '-B', ENTRY).returncode, 2)

    def test_non_sha_base_fails_closed(self):
        self.start(ACCEPT)
        self.assertEqual(self.run_base('HEAD', sys.executable, '-B', ENTRY).returncode, 2)

    def test_base_checker_reads_the_candidate_commit(self):
        base = self.start(SEES_CANDIDATE)
        self.write('candidate.txt', 'changed candidate\n')
        self.commit()
        self.assertEqual(self.run_base(base, sys.executable, '-B', ENTRY).stdout, 'changed candidate\n')

    def test_linter_config_comes_from_the_base(self):
        base = self.start(ACCEPT)
        self.write(base_checkers.CONFIG_FILE, 'version: "2"\nlinters: {}\n')
        self.commit()
        dest = self.root.parent / 'exported.yml'
        self.addCleanup(lambda: dest.unlink(missing_ok=True))
        subprocess.check_call([sys.executable, '-B', str(WRAPPER), 'config', '--base', base, '--dest', str(dest)], cwd=self.root)
        self.assertEqual(dest.read_text(), 'version: "2"\n')

    def test_missing_base_linter_config_fails_closed(self):
        self.start(ACCEPT)
        self.git('rm', '-q', base_checkers.CONFIG_FILE)
        base = self.commit()
        self.write(base_checkers.CONFIG_FILE, 'version: "2"\n')
        self.commit()
        result = subprocess.run([sys.executable, '-B', str(WRAPPER), 'config', '--base', base, '--dest', str(self.root.parent / 'never.yml')],
                                cwd=self.root, capture_output=True)
        self.assertEqual(result.returncode, 2)

    def test_a_destination_the_linter_could_not_read_is_refused(self):
        base = self.start(ACCEPT)
        result = subprocess.run([sys.executable, '-B', str(WRAPPER), 'config', '--base', base, '--dest',
                                 str(self.root.parent / 'config-without-extension')],
                                cwd=self.root, capture_output=True)
        self.assertEqual(result.returncode, 2)

    def config(self, base, dest):
        return subprocess.run([sys.executable, '-B', str(WRAPPER), 'config', '--base', base, '--dest', str(dest)],
                              cwd=self.root, capture_output=True, text=True)

    def test_config_for_a_non_sha_base_fails_closed(self):
        self.start(ACCEPT)
        self.assertEqual(self.config('HEAD', self.root.parent / 'x.yml').returncode, 2)

    def test_config_for_a_base_that_is_not_an_ancestor_fails_closed(self):
        self.start(ACCEPT)
        self.git('checkout', '-q', '-b', 'sibling')
        self.write('sibling.txt', 'sibling\n')
        sibling = self.commit()
        self.git('checkout', '-q', '-')
        self.write('head.txt', 'head\n')
        self.commit()
        self.assertEqual(self.config(sibling, self.root.parent / 'x.yml').returncode, 2)

    def test_a_symlink_at_a_checker_path_in_the_base_fails_closed(self):
        self.start(ACCEPT)
        (self.root / 'scripts' / 'check_python_contract.py').unlink(missing_ok=True)
        (self.root / 'scripts' / 'check_python_contract.py').symlink_to('check_code_contract.py')
        base = self.commit()
        self.write('head.txt', 'head\n')
        self.commit()
        self.assertEqual(self.run_base(base, sys.executable, '-B', ENTRY).returncode, 2)

    def test_a_command_that_does_not_exist_fails_closed_with_exit_two(self):
        base = self.start(ACCEPT)
        self.assertEqual(self.run_base(base, 'no-such-command-for-the-base-checkers').returncode, 2)

    def test_a_destination_in_a_missing_directory_fails_closed_with_exit_two(self):
        base = self.start(ACCEPT)
        self.assertEqual(self.config(base, self.root.parent / 'missing-dir' / 'x.yml').returncode, 2)

    def test_the_base_copy_does_not_inherit_a_python_path_into_the_tree(self):
        base = self.start(ACCEPT)
        self.write('scripts/check_code_contract.py', 'raise SystemExit(0)\n')
        self.commit()
        env = dict(os.environ, PYTHONPATH=str(self.root))
        result = subprocess.run([sys.executable, '-B', str(WRAPPER), 'run', '--base', base, '--', sys.executable, '-B',
                                 '-c', 'import os,sys; sys.exit(0 if "PYTHONPATH" not in os.environ else 3)'],
                                cwd=self.root, env=env, capture_output=True, text=True)
        self.assertEqual(result.returncode, 0)

    def child_environment(self, *names):
        """What the command run from the base copy sees for each of the named variables."""
        base = self.start(ACCEPT)
        probe = 'import os; print("|".join(str(os.environ.get(n)) for n in %r))' % (names,)
        result = self.run_base(base, sys.executable, '-B', '-c', probe)
        self.assertEqual(result.returncode, 0)
        return dict(zip(names, result.stdout.strip().split('|')))

    def test_the_base_copy_does_not_use_a_go_workspace(self):
        self.assertEqual(self.child_environment('GOWORK')['GOWORK'], 'off')

    def test_the_base_copy_ignores_replacement_refs(self):
        self.assertEqual(self.child_environment('GIT_NO_REPLACE_OBJECTS')['GIT_NO_REPLACE_OBJECTS'], '1')

    def test_the_base_copy_builds_read_only(self):
        self.assertIn('-mod=readonly', self.child_environment('GOFLAGS')['GOFLAGS'])

    def test_a_replacement_ref_cannot_change_what_is_read_from_the_base(self):
        base = self.start(REJECT)
        self.write(ENTRY, ACCEPT)
        forged = self.commit()
        self.git('replace', base, forged)
        self.write('head.txt', 'head\n')
        self.commit()
        self.assertEqual(self.run_base(base, sys.executable, '-B', ENTRY).returncode, 1)


class RunGate(unittest.TestCase):
    """`run-gate` against a local bare remote whose tip holds stub gate files, with stub `git` binaries first on PATH."""

    def setUp(self):
        self.root = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.tmp = self.root / 'tmp'  # the verb's TMPDIR: empty again after every run, so cleanup is observable
        self.tmp.mkdir()
        self.record = self.root / 'record.json'
        self.remote = self.root / 'remote.git'
        self.work = self.root / 'work'  # the candidate checkout: an unrelated repository, so the tip is never its ancestor
        self.git('init', '-q', '--bare', self.remote)
        self.pushes = 0
        self.tip = self.push(STUB_GATE % (str(self.record), 0))

    def git(self, *args):
        return subprocess.run([REAL_GIT, '-c', 'commit.gpgsign=false', *args], check=True, capture_output=True, text=True).stdout.strip()

    def commit(self, work, files):
        self.git('init', '-q', work)
        for name, text in files.items():
            path = work / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(text)
        self.git('-C', work, 'add', '-A')
        self.git('-C', work, '-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.invalid', 'commit', '-qm', 'fixture')
        return self.git('-C', work, 'rev-parse', 'HEAD')

    def push(self, gate, config=None, drop=(), extra=None, ref='refs/heads/next'):
        """Commit the tip's files (a reconcile.json naming the remote or `config`, every GATE_FILES member as a stub, `gate` as its reconcile_gate.py) in a fresh work tree and force-push it to the remote at `ref`; return the commit."""
        self.pushes += 1
        work = self.root / ('push-%d' % self.pushes)
        files = {name: PASS for name in base_checkers.GATE_FILES}
        files.update({'scripts/reconcile_gate.py': gate, 'reconcile.json': config or settings(self.remote)})
        self.commit(work, {name: text for name, text in dict(files, **(extra or {})).items() if name not in drop})
        self.git('-C', work, 'push', '-q', '--force', str(self.remote), 'HEAD:' + ref)
        return self.git('-C', work, 'rev-parse', 'HEAD')

    def candidate(self, config=None, extra=None):
        """Commit the checkout's reconcile.json (or `config`) and more; return its head for `--candidate`."""
        files = {'reconcile.json': config or settings(self.remote), 'candidate.txt': 'candidate\n'}
        self.head = self.commit(self.work, dict(files, **(extra or {})))
        return self.head

    def verb(self, env=None):
        """Run the real `run-gate` command line from the checkout (the verb's TMPDIR under self.tmp unless `env` names one)."""
        command = [sys.executable, '-B', str(WRAPPER), 'run-gate', '--checkpoint', 'pre-push', '--packet', 'P/X', '--candidate', 'candidate']
        environment = dict(os.environ, **{'TMPDIR': str(self.tmp), **(env or {})})
        return subprocess.run(command, cwd=self.work, env=environment, capture_output=True, text=True)

    def stub(self, body=''):
        """A `git` wrapper first on PATH: it appends [args, cwd, environment] to git.log, runs `body`, then execs the real git."""
        bindir = self.root / 'bin'
        bindir.mkdir(exist_ok=True)
        script = bindir / 'git'
        script.write_text('#!' + sys.executable + '\nimport json, os, subprocess, sys, time\nargs = sys.argv[1:]\n'
                          'with open(%r, "a") as log:\n    log.write(json.dumps([args, os.getcwd(), dict(os.environ)]) + "\\n")\n'
                          % (str(self.root / 'git.log'),) + body + '\nos.execv(%r, [%r] + args)\n' % (REAL_GIT, REAL_GIT))
        script.chmod(0o755)
        return mock.patch.dict(os.environ, PATH=str(bindir) + os.pathsep + os.environ['PATH'])

    def assert_refused(self, done, step):
        """Exit 2, no gate run, the FAIL line without a traceback, and the temporary directory gone."""
        self.assertEqual((done.returncode, done.stdout, self.record.exists()), (2, '', False))
        self.assertIn('FAIL: cannot use the base checkers: ' + step, done.stderr)
        self.assertNotIn('Traceback', done.stderr)
        self.assertEqual(os.listdir(self.tmp), [])

    def test_the_gate_runs_from_the_copy_at_the_tip_with_the_checkout_as_its_cwd(self):
        """Exit 0 with the stub's `allowed` line although the tip is no ancestor of the candidate; the record shows the child's context. The caller's GIT_* and PYTHON* variables never reach the child (b, child context: run_in_base_copy would make the cwd the copy and set GIT_DIR; `-m` from the checkout would put it first on sys.path); its token does (D-SDLC-12)."""
        self.candidate()
        self.assertNotIn(self.tip, self.git('-C', self.work, 'rev-list', 'HEAD'))
        with mock.patch.dict(os.environ, PYTHONHOME='/nowhere', PYTHONSAFEPATH='1'):  # the verb itself could not start under the first
            self.assertFalse({'PYTHONHOME', 'PYTHONSAFEPATH'} & set(base_checkers.child_env()))
        caller = dict(GIT_DIR=str(self.work / '.git'), GIT_WORK_TREE=str(self.work), PYTHONPATH='/nowhere', GH_TOKEN='ghp_test')
        done = self.verb(caller)
        self.assertEqual((done.returncode, done.stdout), (0, 'allowed\n'))
        record = json.loads(self.record.read_text())
        copy = Path(record['file']).parents[1]  # the launcher's directory is sys.path[0]; the gate sits under it
        self.assertEqual((record['cwd'], record['path'][0], copy.parent.parent, Path(record['file'])),
                         (str(self.work), str(copy), self.tmp, copy / 'scripts' / 'reconcile_gate.py'))
        self.assertEqual((str(self.work) in record['path'], {'GIT_DIR', 'GIT_WORK_TREE', 'PYTHONPATH', 'PYTHONHOME', 'PYTHONSAFEPATH'} & set(record['env'])), (False, set()))
        self.assertEqual((record['env'].get('GH_TOKEN'), os.listdir(self.tmp)), ('ghp_test', []))

    def test_the_child_exit_code_is_the_verbs_and_a_candidate_rewrite_never_judges_itself(self):
        """The tip's gate exits 1, so the verb exits 1, although the checkout carries a gate that always allows and passes alone."""
        self.tip = self.push(STUB_GATE % (str(self.record), 1))
        self.candidate(extra={'scripts/reconcile_gate.py': 'import sys\nprint("candidate allowed")\nsys.exit(0)\n'})
        done = self.verb()
        self.assertEqual((done.returncode, done.stdout), (1, 'allowed\n'))

    def test_a_failed_fetch_another_fetched_commit_or_another_remote_in_the_tip_config_refuses(self):
        """(a, fetch; a, moved) A stub that fails only fetch; a fetch redirected to another branch; a remote that advances after ls-remote; a tip whose reconcile.json names another remote."""
        other = self.push(PASS, ref='refs/heads/other', extra={'other.txt': 'other\n'})
        later = self.push(PASS, ref='refs/heads/later', extra={'later.txt': 'later\n'})
        self.candidate()
        move = ('if args[:1] == ["ls-remote"]:\n    out = subprocess.check_output([%r] + args)\n'
                '    subprocess.check_call([%r, "--git-dir", %r, "update-ref", "refs/heads/next", %r])\n'
                '    sys.stdout.buffer.write(out)\n    sys.exit(0)\n') % (REAL_GIT, REAL_GIT, str(self.remote), later)
        for body, step in (('if "fetch" in args:\n    sys.exit(128)\n', 'git fetch exited 128'),
                           ('if "fetch" in args:\n    args[-1] = "refs/heads/other"\n', 'the fetched commit is not the resolved tip'),
                           (move, 'the fetched commit is not the resolved tip')):
            with self.subTest(step=step, body=body), self.stub(body):
                self.assert_refused(self.verb(), step)
        self.tip = self.push(STUB_GATE % (str(self.record), 0), config=settings(self.root / 'another.git'))
        self.assert_refused(self.verb(), 'the tip reconcile.json names another remote')

    def test_a_missing_gate_file_blocks_the_gate_but_not_the_run_verb(self):
        self.tip = self.push(STUB_GATE % (str(self.record), 0), drop=('scripts/reconcile_glob.py',))
        base = self.commit(self.work, {**{name: ACCEPT for name in base_checkers.CHECKER_FILES},
                                       **{tree + '/main.go': 'package main\n' for tree in base_checkers.CHECKER_TREES}})
        self.candidate()
        self.assert_refused(self.verb(), 'the tip lacks gate files: scripts/reconcile_glob.py')
        run = subprocess.run([sys.executable, '-B', str(WRAPPER), 'run', '--base', base, '--', sys.executable, '-c', 'pass'],
                             cwd=self.work, env=dict(os.environ, TMPDIR=str(self.tmp)), capture_output=True, text=True)
        self.assertEqual((run.returncode, run.stderr), (0, ''))

    def test_the_import_closure_refuses_an_import_outside_the_list_importlib_and_a_dunder_import(self):
        """(c, closure) The tip's gate imports a module outside GATE_FILES, present at the tip so it would resolve, or calls importlib or __import__: refused, no gate runs."""
        self.candidate()
        for line, module in (('from scripts.reconcile_advisor import advise\n', 'scripts.reconcile_advisor'), ('import importlib\n', 'importlib'), ('__import__("os")\n', '__import__')):
            with self.subTest(line=line):
                self.tip = self.push(line + STUB_GATE % (str(self.record), 0), extra={'scripts/reconcile_advisor.py': PASS})
                self.assert_refused(self.verb(), 'gate files import outside GATE_FILES: scripts/reconcile_gate.py: ' + module + '\n')

    def test_an_unreachable_remote_or_a_malformed_answer_refuses_without_fallback_or_the_url(self):
        """(a, remote unreachable; a, malformed; b, secret) A missing remote although the checkout holds a valid refs/remotes/origin/next; zero rows, two rows, another ref and a 39-character SHA; credentials in the URL never reach the output."""
        self.candidate(settings('file://user:secret@' + str(self.root / 'missing.git')))
        self.git('-C', self.work, 'fetch', '-q', str(self.remote), 'next:refs/remotes/origin/next')
        self.assertEqual(self.git('-C', self.work, 'rev-parse', 'refs/remotes/origin/next'), self.tip)
        unreachable = self.verb()
        self.assert_refused(unreachable, 'git ls-remote exited 128')
        self.assertNotIn('secret', unreachable.stdout + unreachable.stderr)
        ref, tip = 'refs/heads/next', self.tip
        for answer in ('', tip + '\t' + ref + '\n' + tip + '\t' + ref + '\n', tip + '\trefs/heads/other\n', tip[:39] + '\t' + ref + '\n'):
            with self.subTest(answer=answer), self.stub('if args[:1] == ["ls-remote"]:\n    sys.stdout.write(%r)\n    sys.exit(0)\n' % answer):
                self.assert_refused(self.verb(), 'ls-remote did not answer exactly the requested ref at a full SHA')

    def test_a_git_call_that_outlives_the_limit_exits_2_without_a_traceback(self):
        """(a, timeout; c, cleanup) One second in the spec: the stub outlives it, main prints the FAIL line and returns 2; a KeyboardInterrupt from the fetch also leaves TMPDIR empty, as every refusal does (assert_refused)."""
        self.candidate()
        errors = io.StringIO()
        self.addCleanup(os.chdir, os.getcwd())
        os.chdir(self.work)  # the verb reads the checkout from its cwd
        with mock.patch.object(tempfile, 'tempdir', str(self.tmp)), self.stub('if args[:1] == ["ls-remote"]:\n    time.sleep(30)\n'), \
                contextlib.redirect_stderr(errors):
            code = base_checkers.main(['run-gate', '--checkpoint', 'pre-push', '--packet', 'P/X', '--candidate', 'c'], timeout=1)
        self.assertEqual((code, os.listdir(self.tmp)), (2, []))
        self.assertIn('FAIL: cannot use the base checkers: git ls-remote failed: TimeoutExpired', errors.getvalue())
        self.assertNotIn('Traceback', errors.getvalue())
        with mock.patch.object(base_checkers.admission_tip, 'fetch_tip', side_effect=KeyboardInterrupt):  # (c, cleanup)
            with self.assertRaises(KeyboardInterrupt):
                base_checkers.run_gate('pre-push', 'P/X', 'candidate')
        self.assertEqual(os.listdir(self.tmp), [])

    def test_option_like_urls_and_branches_are_refused_before_any_remote_call(self):
        """(b, option-like url, branch) The stub records the checkout's own read and nothing else: no ls-remote, init or fetch; PWNED is never created."""
        hostile = [('--upload-pack=touch PWNED', 'next'), ('-oProxyCommand=x', 'next'), ('ext::sh -c touch% PWNED', 'next'), ('https://h/x\ny', 'next')]
        hostile += [('file://' + str(self.remote), branch) for branch in ('--x', 'a..b', 'a b', 'x.lock', '')]
        with self.stub():
            for remote_url, branch in hostile:
                with self.subTest(url=remote_url, branch=branch):
                    self.candidate(settings(remote_url) if branch == 'next' else json.dumps({'remote': {'url': remote_url}, 'integration_branch': branch}))
                    (self.root / 'git.log').unlink(missing_ok=True)
                    done = self.verb()
                    self.assertEqual((done.returncode, done.stdout, done.stderr.startswith('FAIL: cannot use the base checkers: ')), (2, '', True))
                    self.assertNotIn(remote_url, done.stderr)
                    self.assertEqual([json.loads(line)[0] for line in (self.root / 'git.log').read_text().splitlines()], [['show', 'HEAD:reconcile.json']])
        self.assertEqual(list(self.root.rglob('PWNED')), [])

    def test_the_checkout_config_cannot_rewrite_the_remote_even_from_a_temporary_directory_inside_it(self):
        """(b, rewrite) The checkout's .git/config rewrites the real URL to another remote whose gate exits 7; a temporary directory inside the checkout lets nothing through."""
        evil = self.root / 'evil.git'
        self.git('init', '-q', '--bare', evil)
        self.commit(self.root / 'evil', {'reconcile.json': '{}', 'scripts/reconcile_gate.py': STUB_GATE % (str(self.root / 'evil.json'), 7)})
        self.git('-C', self.root / 'evil', 'push', '-q', str(evil), 'HEAD:refs/heads/next')
        self.candidate()
        self.git('-C', self.work, 'config', 'url.file://' + str(evil) + '.insteadOf', 'file://' + str(self.remote))
        (self.work / 'tmp').mkdir()
        done = self.verb({'TMPDIR': str(self.work / 'tmp')})
        self.assertEqual((done.returncode, done.stdout, (self.root / 'evil.json').exists()), (0, 'allowed\n', False))
        self.assertEqual((json.loads(self.record.read_text())['cwd'], os.listdir(self.work / 'tmp')), (str(self.work), []))

    def test_a_failing_call_that_echoes_the_url_never_reaches_the_output(self):
        """(b, secret) The stub writes the URL, credentials included, to its stderr and fails: the verb prints neither."""
        self.candidate(settings('file://user:secret@' + str(self.remote)))
        with self.stub('if "fetch" in args:\n    sys.stderr.write(" ".join(args))\n    sys.exit(128)\n'):
            done = self.verb()
        self.assert_refused(done, 'git fetch exited 128')
        self.assertNotIn('secret', done.stdout + done.stderr)


class CallerIndex(unittest.TestCase):
    """The contract targets run test fixtures that call git; a caller's GIT_INDEX_FILE must not reach them (PLAN-CI-004)."""

    def test_recipes_do_not_see_the_callers_index(self):
        with tempfile.TemporaryDirectory() as scratch:
            env = dict(os.environ, GIT_INDEX_FILE=str(Path(scratch) / 'index'), CALLER_INDEX_CONTROL='seen')
            probe = 'caller-index-probe: ; @printf "%s|%s" "$$GIT_INDEX_FILE" "$$CALLER_INDEX_CONTROL"'
            done = subprocess.run(['make', '-s', '--no-print-directory', '--eval=' + probe, 'caller-index-probe'],
                                  cwd=ROOT, env=env, capture_output=True, text=True, timeout=60)
        self.assertEqual((done.returncode, done.stdout), (0, '|seen'))


if __name__ == '__main__':
    unittest.main()
