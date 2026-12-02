"""Owning tests for scripts/admission_tip.py: validator parity, the git children's environment, the discovery-ceiling control,
the transport allow-list, the blob bounds and the closure detail. test_base_checkers.py proves the refusal rows through the verb."""
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock
from scripts import admission_tip
from scripts.reconcile_config import valid_branch as config_branch, valid_remote_url

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'scripts'))
import base_checkers  # noqa: E402

REAL_GIT = shutil.which('git')
PINNED = {'GIT_CONFIG_GLOBAL': '/dev/null', 'GIT_CONFIG_SYSTEM': '/dev/null', 'GIT_CONFIG_NOSYSTEM': '1', 'GIT_TERMINAL_PROMPT': '0', 'GIT_ALLOW_PROTOCOL': 'file:https:ssh'}
CONFIG = '{"remote": {"url": "/x"}, "integration_branch": "next"}'
SIGN = ('-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.invalid', 'commit', '-qm', 'fixture')


def git(*args):
    return subprocess.run([REAL_GIT, '-c', 'commit.gpgsign=false', *args], check=True, capture_output=True, text=True).stdout.strip()


def stub(root, body=''):
    """A `git` wrapper first on PATH: it appends `[args, cwd, environment]` to root/log, runs `body`, then execs the real git."""
    bindir = root / 'bin'
    bindir.mkdir(exist_ok=True)
    script = bindir / 'git'
    script.write_text('#!' + sys.executable + '\nimport json, os, sys\nargs = sys.argv[1:]\n'
                      'with open(%r, "a") as log:\n    log.write(json.dumps([args, os.getcwd(), dict(os.environ)]) + "\\n")\n'
                      % (str(root / 'log'),) + body + '\nos.execv(%r, [%r] + args)\n' % (REAL_GIT, REAL_GIT))
    script.chmod(0o755)
    return mock.patch.dict(os.environ, PATH=str(bindir) + os.pathsep + os.environ['PATH'])


def calls(root):
    """Every logged stub call, each `[args, cwd, environment]`."""
    return [json.loads(line) for line in (root / 'log').read_text().splitlines()] if (root / 'log').exists() else []


class World(unittest.TestCase):
    """A local bare repository `remote.git` holding `files` (a config, a module, a symlink and an oversized file) and `next`."""
    def setUp(self):
        self.root = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.remote = self.root / 'remote.git'
        self.url = 'file://' + str(self.remote)
        git('init', '-q', '--bare', self.remote)
        work = self.root / 'work'
        git('init', '-q', work)
        for name, text in (('reconcile.json', CONFIG), ('scripts/a.py', 'VALUE = 1\n'), ('big.json', 'x' * (admission_tip.CONFIG_LIMIT + 1))):
            (work / name).parent.mkdir(parents=True, exist_ok=True)
            (work / name).write_text(text)
        (work / 'scripts/link.py').symlink_to('a.py')
        for args in (('add', '-A'), (*SIGN, '--allow-empty')):
            git('-C', work, *args)
        for ref in ('next', 'files'):
            git('-C', work, 'push', '-q', '--force', str(self.remote), 'HEAD:refs/heads/' + ref)
        self.tip = git('--git-dir', str(self.remote), 'rev-parse', 'refs/heads/files')


class Validators(unittest.TestCase):
    def test_both_copies_agree_over_one_table_except_nul(self):
        """(d, parity) valid_url and valid_branch equal reconcile_config's validators over a shared table; only NUL differs."""
        urls = ('https://example.test/a.git', 'file:///srv/x.git', '/srv/x.git', 'git@github.com:o/r.git', 'ssh://h/x', 'x',
                'origin', '-oProxyCommand=x', 'ext::sh -c x', '--upload-pack=touch x', 'https://h/x\ny', 'https://h/x y', '', None, 7)
        for url in urls:
            with self.subTest(url=url):
                self.assertEqual(admission_tip.valid_url(url), valid_remote_url(url))
        for name in ('next', 'release/1.0', 'a-b', '--x', 'a..b', 'a b', 'x.lock', '', None, 'x/', 'a//b', '.x', 'x.'):
            with self.subTest(branch=name):
                self.assertEqual(admission_tip.valid_branch(name), config_branch(name))
        self.assertEqual((valid_remote_url('https://h/x\x00'), admission_tip.valid_url('https://h/x\x00')), (True, False))

    def test_remote_reads_the_url_and_branch_or_refuses(self):
        self.assertEqual(admission_tip.remote(CONFIG.encode()), ('/x', 'next'))
        for data in (b'', b'[]', b'{"remote": {}}', b'{"remote": {"url": "--x"}, "integration_branch": "next"}',
                     b'{"remote": {"url": "/x"}, "integration_branch": "a b"}'):
            with self.subTest(data=data), self.assertRaises(admission_tip.TipError):
                admission_tip.remote(data)


class Resolve(World):
    def test_resolves_the_live_tip_pinned_without_the_callers_variables_and_only_over_allowed_transports(self):
        """(b, environment, protocol) The stub dumps its context: the one ls-remote call, no inherited GIT_* variable or
        token, the pinned configuration, the allow-list, and an empty cwd, now removed, whose parent was the ceiling;
        with the URL check bypassed, ext:: and fd:: are still refused."""
        caller = dict(GIT_DIR='/x', GIT_SSH_COMMAND='touch PWNED', GIT_CONFIG_COUNT='9', GH_TOKEN='ghp_x', GITHUB_TOKEN='ghp_y')
        with stub(self.root), mock.patch.dict(os.environ, caller):
            self.assertEqual(admission_tip.resolve_tip(self.url, 'next'), self.tip)
        [[args, cwd, env]] = calls(self.root)
        self.assertEqual(args, ['ls-remote', '--', self.url, 'refs/heads/next'])
        self.assertEqual({k: v for k, v in env.items() if k.startswith('GIT_')}, dict(PINNED, GIT_CEILING_DIRECTORIES=str(Path(cwd).parent)))
        self.assertEqual(({'GH_TOKEN', 'GITHUB_TOKEN'} & set(env), Path(cwd).parent, Path(cwd).exists()), (set(), Path(tempfile.gettempdir()), False))
        with mock.patch.object(admission_tip, 'valid_url', lambda url: True):
            for url in ('ext::sh -c touch%20PWNED', 'fd::3'):
                with self.subTest(url=url), self.assertRaises(admission_tip.TipError):
                    admission_tip.resolve_tip(url, 'next')
        self.assertFalse((self.root / 'PWNED').exists())

    def test_a_repository_around_the_temporary_directory_cannot_rewrite_the_remote(self):
        """(b, rewrite) A checkout whose .git/config rewrites the real URL to another remote never takes part, even
        with the temporary directory inside it: the ceiling stops discovery. Without the ceiling the rewrite is
        seen, which is the control (the RESOLVER1 defect)."""
        evil = self.root / 'evil.git'
        git('init', '-q', '--bare', evil)
        other = self.root / 'other'
        git('init', '-q', other)
        git('-C', other, *SIGN, '--allow-empty')
        git('-C', other, 'push', '-q', str(evil), 'HEAD:refs/heads/next')
        rewritten = git('--git-dir', str(evil), 'rev-parse', 'refs/heads/next')
        checkout = self.root / 'checkout'
        git('init', '-q', checkout)
        git('-C', checkout, 'config', 'url.file://' + str(evil) + '.insteadOf', self.url)
        inside = checkout / 'tmp'
        inside.mkdir()
        original = admission_tip.pinned_env

        def unceiling(ceiling):
            return {k: v for k, v in original(ceiling).items() if k != 'GIT_CEILING_DIRECTORIES'}
        with mock.patch.object(tempfile, 'tempdir', str(inside)):
            self.assertEqual(admission_tip.resolve_tip(self.url, 'next'), self.tip)
            with mock.patch.object(admission_tip, 'pinned_env', unceiling):
                self.assertEqual(admission_tip.resolve_tip(self.url, 'next'), rewritten)


class Blobs(World):
    def test_reads_regular_blobs_and_refuses_missing_symlinked_or_oversized_entries(self):
        """Each entry is bounded before it is read: the stub records no cat-file for the oversized entry."""
        (self.root / 'run').mkdir()
        bare = admission_tip.fetch_tip(self.url, 'files', self.tip, self.root / 'run')
        self.assertEqual(git('--git-dir', bare, 'rev-parse', '--verify', 'FETCH_HEAD'), self.tip)
        self.assertEqual(admission_tip.tip_blobs(bare, self.root / 'run', self.tip, ['reconcile.json', 'scripts/a.py']),
                         {'reconcile.json': CONFIG.encode(), 'scripts/a.py': b'VALUE = 1\n'})
        rows = ((['scripts/none.py'], 'lacks gate files: scripts/none.py'), (['scripts/link.py'], 'not a regular bounded blob'),
                (['big.json'], 'not a regular bounded blob'))
        with stub(self.root):
            for paths, reason in rows:
                with self.subTest(paths=paths), self.assertRaises(admission_tip.TipError) as refused:
                    admission_tip.tip_blobs(bare, self.root / 'run', self.tip, paths)
                self.assertIn(reason, str(refused.exception))
        self.assertFalse(any('cat-file' in args for args, _, _ in calls(self.root)))


class Closure(unittest.TestCase):
    def test_the_repository_gate_files_are_closed_over_their_imports(self):
        """Every listed file exists here, and the real tip's gate imports nothing outside the list."""
        sources = {name: (ROOT / name).read_bytes() for name in base_checkers.GATE_FILES}
        self.assertEqual(admission_tip.closure_failures(sources, base_checkers.GATE_FILES), [])

    def test_an_import_outside_the_list_importlib_or_a_dunder_import_fails_the_closure(self):
        """(c, closure) In-list absolute and relative imports and stdlib imports pass; a module outside the list (also relative or beyond the package), a bare `import scripts`, importlib, `__import__` and invalid Python fail."""
        gate = {'scripts/reconcile_gate.py': b'from scripts.reconcile_config import ReconcileError\nfrom . import reconcile_paths\nimport re\nfrom scripts import reconcile_glob\nimport scripts.reconcile_scope\n',
                'scripts/sub/x.py': b'from .. import reconcile_config\n'}  # relative names resolve against the module's own directory
        self.assertEqual(admission_tip.closure_failures(gate, base_checkers.GATE_FILES), [])
        for source in (b'from scripts.reconcile_advisor import advise\n', b'import scripts.reconcile_advisor\n', b'from . import reconcile_advisor\n',
                       b'from .reconcile_advisor import advise\n', b'from .. import x\n', b'import scripts\n', b'import importlib.util\n',
                       b'from importlib import import_module\n', b'importlib.import_module("x")\n', b'__import__("os")\n', b'def f(:\n'):
            with self.subTest(source=source):
                self.assertTrue(admission_tip.closure_failures({'scripts/reconcile_gate.py': source}, base_checkers.GATE_FILES))


if __name__ == '__main__':
    unittest.main()
