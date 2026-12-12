"""Packaging from the live tip, the verified install pair and the managed user service contracts."""
import hashlib
import io
import json
import os
import shutil
import subprocess
import sys
import tempfile
import re
import unittest
import zipfile
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest import mock

from scripts import admission_service as service
from scripts import admission_tip
from scripts import base_checkers
from scripts.admission_metadata import AdmissionError
from scripts.reconcile_config import load_config

ROOT = Path(__file__).resolve().parents[2]
REAL_GIT = shutil.which('git')
PASS = 'VALUE = 1\n'
RUNNER = 'def main():\n    return 7\n\n\ndef terminate(*args):\n    pass\n'
GATE = {name: PASS for name in base_checkers.GATE_FILES}
TIP = {'scripts/admission_runner.py': RUNNER, 'scripts/admission_extra.py': PASS, 'scripts/app_credentials.py': PASS,
       'scripts/status_issuer.py': PASS, 'scripts/requirements-admission.txt': 'cryptography\n',
       'scripts/tests/test_secret.py': PASS, **{name: PASS for name in service.EXCLUDED}}
RECONCILE = (ROOT / 'reconcile.json').read_bytes()  # a real configuration, which the gate's own loader accepts
SIGN = ('-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.invalid', 'commit', '-qm', 'fixture')


def git(*args):
    return subprocess.run([REAL_GIT, '-c', 'commit.gpgsign=false', *args], check=True, capture_output=True, text=True).stdout.strip()


def settings(source):
    """The minimal reconcile.json naming the bare repository `source`."""
    return json.dumps({'remote': {'url': 'file://' + str(source)}, 'integration_branch': 'next'})


class World(unittest.TestCase):
    """A local bare `remote.git` whose `next` holds the stub tip (every GATE_FILES member, the admission files, the three
    excluded modules and a reconcile.json naming the remote) and `checkout`, a clone at it that is the working directory."""

    def setUp(self):
        self.root = Path(self.enterContext(tempfile.TemporaryDirectory()))
        (self.root / 'home').mkdir()
        self.enterContext(mock.patch.dict(os.environ, HOME=str(self.root / 'home')))
        self.remote = self.root / 'remote.git'
        git('init', '-q', '--bare', self.remote)
        self.url = 'file://' + str(self.remote)
        self.pushes = 0
        self.base = self.push()
        self.checkout = self.root / 'checkout'
        git('clone', '-q', '--branch', 'next', self.remote, self.checkout)
        self.out = self.root / 'out' / 'runner.pyz'
        self.addCleanup(os.chdir, os.getcwd())
        os.chdir(self.checkout)

    def push(self, extra=None, config=None):
        """Commit the tip's files plus `extra` in a fresh work tree, force-push them to `next` and return the commit."""
        self.pushes += 1
        work = self.root / ('push-%d' % self.pushes)
        files = dict(GATE, **TIP, **(extra or {}), **{'reconcile.json': config or settings(self.remote)})
        git('init', '-q', work)
        for name, text in files.items():
            path = work / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(text)
        git('-C', work, 'add', '-A')
        git('-C', work, *SIGN)
        git('-C', work, 'push', '-q', '--force', self.remote, 'HEAD:refs/heads/next')
        return git('-C', work, 'rev-parse', 'HEAD')

    def at_tip(self):
        """Move the checkout to the remote's `next` and return its head."""
        git('-C', self.checkout, 'fetch', '-q')
        git('-C', self.checkout, 'reset', '-q', '--hard', 'refs/remotes/origin/next')
        return git('-C', self.checkout, 'rev-parse', 'HEAD')

    def cli(self, *argv):
        """The real command line from the checkout; returns the exit code and stderr."""
        errors = io.StringIO()
        with redirect_stdout(io.StringIO()), redirect_stderr(errors):
            code = service.main(list(argv))
        return code, errors.getvalue()

    def pack(self):
        with redirect_stdout(io.StringIO()):
            service.package(self.out)

    def leftovers(self):
        return sorted(p.name for p in self.out.parent.iterdir()) if self.out.parent.exists() else []

    def stub(self, body=''):
        """A `git` wrapper first on PATH: it appends `[args, cwd]` to git.log, runs `body`, then execs the real git."""
        bindir = self.root / 'bin'
        bindir.mkdir(exist_ok=True)
        script = bindir / 'git'
        script.write_text('#!' + sys.executable + '\nimport json, os, sys\nargs = sys.argv[1:]\n'
                          'with open(%r, "a") as log:\n    log.write(json.dumps([args, os.getcwd()]) + "\\n")\n'
                          % (str(self.root / 'git.log'),) + body + '\nos.execv(%r, [%r] + args)\n' % (REAL_GIT, REAL_GIT))
        script.chmod(0o755)
        return mock.patch.dict(os.environ, PATH=str(bindir) + os.pathsep + os.environ['PATH'])

    def calls(self):
        log = self.root / 'git.log'
        return [json.loads(line)[0] for line in log.read_text().splitlines()] if log.exists() else []


class Packaging(World):
    def refuse(self, message):
        code, errors = self.cli('package', '--artifact', str(self.out))
        self.assertEqual((code, self.leftovers(), errors), (1, [], 'FAIL: admission runner package: ' + message + '\n'))
        self.assertFalse(list(self.root.rglob('*.partial')))

    def test_a_dirty_working_tree_at_the_tip_never_reaches_the_archive(self):
        """Tip bytes alone are archived: a tracked change and an untracked file in a checkout whose HEAD equals the tip never enter the package."""
        (self.checkout / 'scripts/admission_extra.py').write_text('VALUE = "candidate"\n')
        (self.checkout / 'scripts/admission_evil.py').write_text('VALUE = "untracked"\n')
        git('-C', self.checkout, 'add', '-A')
        self.pack()
        with zipfile.ZipFile(self.out) as packed:
            self.assertEqual(packed.read('scripts/admission_extra.py'), PASS.encode())
            self.assertNotIn('scripts/admission_evil.py', packed.namelist())

    def test_packages_the_tip_alone_with_the_gate_files_the_config_and_its_digest(self):
        """The admission files stay, the reconcile set equals GATE_FILES as the tip defines it, the excluded modules at
        the tip stay out, a tip without reconcile_runner.py still packages, and SOURCE_SHA is resolve_tip's answer."""
        with mock.patch.object(admission_tip, 'resolve_tip', return_value=self.base) as resolved:
            self.pack()
        resolved.assert_called_once_with(self.url, 'next', admission_tip.TIMEOUT)
        with zipfile.ZipFile(self.out) as packed:
            names = packed.namelist()
            self.assertEqual(packed.read('SOURCE_SHA'), (self.base + '\n').encode())
            self.assertEqual(packed.read('reconcile.json'), settings(self.remote).encode())
            self.assertEqual(packed.read('RECONCILE_SHA256'), (hashlib.sha256(settings(self.remote).encode()).hexdigest() + '\n').encode())
            self.assertEqual({n for n in names if n.startswith('scripts/reconcile_')},
                             {n for n in base_checkers.GATE_FILES if n.startswith('scripts/reconcile_')})
            for name in ('scripts/admission_runner.py', 'scripts/admission_extra.py', 'scripts/app_credentials.py',
                         'scripts/status_issuer.py', 'scripts/requirements-admission.txt', 'scripts/__init__.py', '__main__.py'):
                self.assertIn(name, names)
            for name in service.EXCLUDED + service.OPTIONAL + ('scripts/tests/test_secret.py',):
                self.assertNotIn(name, names)
        self.assertEqual(subprocess.run([sys.executable, str(self.out)]).returncode, 7)
        self.assertEqual(self.leftovers(), ['runner.pyz'])

    def test_a_checkout_behind_or_ahead_of_the_tip_is_refused_with_no_archive(self):
        later = self.push(extra={'later.txt': 'later\n'})
        self.assertEqual(self.at_tip(), later)
        git('-C', self.checkout, 'reset', '-q', '--hard', self.base)
        self.refuse('checkout HEAD is not the live tip; update it before packaging')
        self.at_tip()
        git('-C', self.checkout, '-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.invalid', 'commit', '-q', '--allow-empty', '-m', 'ahead')
        self.refuse('checkout HEAD is not the live tip; update it before packaging')

    def test_a_tip_that_differs_from_the_fetched_commit_is_refused(self):
        """(a, moved) resolve_tip answers the parent of the remote's next while the checkout is at it: the fetched commit differs."""
        self.push(extra={'later.txt': 'later\n'})
        git('-C', self.checkout, 'reset', '-q', '--hard', self.base)
        with mock.patch.object(admission_tip, 'resolve_tip', return_value=self.base):
            self.refuse('the fetched commit is not the resolved tip')

    def test_the_one_tip_function_decides_and_a_stub_naming_another_sha_refuses_a_head_that_differs(self):
        """(a, one choice) Packaging holds no tip logic of its own: resolve_tip is asked with the checkout's url and
        branch, and its answer alone decides whether HEAD passes; nothing is fetched once it refuses."""
        with mock.patch.object(admission_tip, 'resolve_tip', return_value='b' * 40) as resolved, \
                mock.patch.object(admission_tip, 'fetch_tip') as fetch:
            self.refuse('checkout HEAD is not the live tip; update it before packaging')
        self.assertEqual(resolved.call_args.args, (self.url, 'next', admission_tip.TIMEOUT))
        fetch.assert_not_called()

    def test_an_unreachable_remote_or_a_failing_call_refuses_with_no_archive_even_at_origin_next(self):
        """(a, remote) The tip's own reconcile.json names a missing remote although HEAD equals refs/remotes/origin/next;
        a stub that fails ls-remote or fetch alone against the real remote does the same; credentials never reach the output."""
        missing = self.push(config=settings('file://user:secret@' + str(self.root / 'missing.git')))
        self.assertEqual((self.at_tip(), git('-C', self.checkout, 'rev-parse', 'refs/remotes/origin/next')), (missing, missing))
        self.refuse('git ls-remote exited 128')
        self.push()
        self.at_tip()
        for body, step in (('if args[:1] == ["ls-remote"]:\n    sys.exit(128)\n', 'git ls-remote exited 128'),
                           ('if "fetch" in args:\n    sys.exit(128)\n', 'git fetch exited 128')):
            with self.subTest(step=step), self.stub(body):
                self.refuse(step)

    def test_option_like_urls_and_branches_in_the_checkout_config_are_refused_before_any_subprocess(self):
        """(b, git input) The stub records the checkout's own read and nothing else: no ls-remote, init or fetch; PWNED is never created."""
        hostile = [('--upload-pack=touch PWNED', 'next'), ('ext::sh -c touch% PWNED', 'next'), (self.url, '--x')]
        with self.stub():
            for url, branch in hostile:
                with self.subTest(url=url, branch=branch):
                    (self.checkout / 'reconcile.json').write_text(json.dumps({'remote': {'url': url}, 'integration_branch': branch}))
                    git('-C', self.checkout, 'add', 'reconcile.json')
                    git('-C', self.checkout, *SIGN)
                    (self.root / 'git.log').unlink(missing_ok=True)
                    self.refuse('remote url or integration branch is not valid')
                    self.assertEqual(self.calls(), [['show', 'HEAD:reconcile.json']])
        self.assertEqual(list(self.root.rglob('PWNED')), [])

    def test_a_gate_files_entry_naming_an_excluded_module_fails_on_the_finished_archive(self):
        with mock.patch.object(base_checkers, 'GATE_FILES', base_checkers.GATE_FILES + ('scripts/reconcile_advisor.py',)):
            with self.assertRaises(service.ServiceError) as refused:
                self.pack()
        self.assertEqual((str(refused.exception), self.leftovers()), ('the package must not hold scripts/reconcile_advisor.py', []))

    def test_a_tip_holding_the_runner_and_wiring_modules_packages_them_and_they_import_from_the_archive_alone(self):
        wiring = ('import json, sys\nfrom scripts import reconcile_config, reconcile_runner\n'
                  'json.dump({name: getattr(module, "__file__") for name, module in (("wiring", sys.modules[__name__]),'
                  ' ("config", reconcile_config), ("runner", reconcile_runner))} | {"path": sys.path}, sys.stdout)\n')
        self.push(extra={'scripts/reconcile_wiring.py': wiring, 'scripts/reconcile_runner.py': PASS})
        self.at_tip()
        self.pack()
        with zipfile.ZipFile(self.out) as packed:
            self.assertEqual(set(packed.namelist()) & set(service.OPTIONAL), set(service.OPTIONAL))
        done = subprocess.run([sys.executable, '-I', '-B', '-c', 'import sys\nsys.path.insert(0, %r)\nimport scripts.reconcile_wiring' % str(self.out)],
                              cwd=self.root, capture_output=True, text=True, check=True)
        seen = json.loads(done.stdout)
        self.assertEqual({k: v.startswith(str(self.out) + '/') for k, v in seen.items() if k != 'path'}, {'wiring': True, 'config': True, 'runner': True})
        self.assertFalse([p for p in seen['path'] if self.checkout == Path(p) or p == ''])

    def test_a_failure_while_writing_the_zip_leaves_no_file_at_the_output_path(self):
        """(c, partial archive) The temporary name goes on every exit path."""
        with mock.patch.object(zipfile.ZipFile, 'writestr', side_effect=OSError('disk full')):
            with self.assertRaises(OSError):
                self.pack()
        self.assertEqual(self.leftovers(), [])


class Install(unittest.TestCase):
    """A private configuration, HOME under the test root (the runner root below it), `systemctl`, `venv` and `pip` stubbed."""

    def setUp(self):
        self.root = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.home = self.root / 'home'
        self.enterContext(mock.patch.dict(os.environ, HOME=str(self.home)))
        self.target = self.home / '.local/share/flowstate-admission'
        self.config = self.root / 'admission.json'
        self.config.write_text('{}')
        self.config.chmod(0o600)
        self.commands = self.enterContext(mock.patch('scripts.admission_service.command', return_value=b''))

    def build(self, name, reconcile=RECONCILE, digest=None, extra=None, drop=()):
        """An archive with the package's named members (or `drop`ped ones) plus `extra` members; `digest` overrides the
        member RECONCILE_SHA256."""
        files = {'reconcile.json': reconcile, 'RECONCILE_SHA256': hashlib.sha256(reconcile).hexdigest() + '\n' if digest is None else digest,
                 '__main__.py': PASS, 'scripts/admission_runner.py': RUNNER, 'scripts/requirements-admission.txt': 'cryptography\n', **(extra or {})}
        path = self.root / name / 'runner.pyz'
        path.parent.mkdir(parents=True, exist_ok=True)
        with zipfile.ZipFile(path, 'w') as packed:
            for member, data in files.items():
                if member not in drop:
                    packed.writestr(member, data)
        return path

    def call(self, *argv):
        """The real command line; returns the exit code and the stderr of that call alone."""
        errors = io.StringIO()
        with redirect_stderr(errors):
            code = service.main(list(argv))
        return code, errors.getvalue()

    def install(self, artifact):
        return self.call('install', '--artifact', str(artifact), '--config', str(self.config))

    def pair(self):
        return [(self.target / name).read_bytes() for name in ('reconcile.json', 'runner.pyz')]

    def start(self):
        return self.call('start', '--config', str(self.config))

    def test_install_writes_the_pair_beside_each_other_and_the_gate_loads_the_config_from_there(self):
        """reconcile.json sits beside runner.pyz with the archive's bytes, the pair is verified after install, the gate's
        own loader reads the configuration from that path, the files carry no group or other bits (d, permissions) and the
        unit keeps the private configuration as the runner's --config."""
        artifact = self.build('a')
        self.assertEqual(self.install(artifact), (0, ''))
        self.assertEqual(self.pair(), [RECONCILE, artifact.read_bytes()])
        self.assertTrue(service.paired(self.target))
        self.assertEqual(load_config(str(self.target / 'reconcile.json')).integration_branch, 'next')
        for name in ('reconcile.json', 'runner.pyz'):
            self.assertEqual((self.target / name).stat().st_mode & 0o077, 0)
        self.assertEqual(sorted(p.name for p in self.target.iterdir()), ['reconcile.json', 'requirements.txt', 'runner.pyz'])
        text = (self.home / '.config/systemd/user/flowstate-admission.service').read_text()
        self.assertIn('"--config" ' + json.dumps(str(self.config)), text)
        self.assertNotIn('reconcile.json', text)
        self.assertEqual(self.commands.call_args_list[-1].args, ('systemctl', '--user', 'daemon-reload'))

    def test_a_failed_or_interrupted_second_rename_leaves_an_unpaired_pair_that_start_refuses_and_no_new_file(self):
        """(c, pairing) The second os.replace raises OSError or KeyboardInterrupt after the first went through: install
        exits non-zero, the new configuration sits beside the old package, paired is False, start refuses before any
        command and no .new file remains."""
        old = self.build('old', reconcile=b'{"old": true}\n')
        self.assertEqual(self.install(old), (0, ''))
        real = os.replace
        for failure in (OSError('renamed'), KeyboardInterrupt()):
            def failing(source, target):
                if Path(source).name == 'runner.pyz.new':
                    raise failure
                return real(source, target)
            with self.subTest(failure=type(failure).__name__), mock.patch('scripts.admission_service.os.replace', side_effect=failing):
                self.assertEqual(self.install(self.build('new'))[0], 1)
            self.assertEqual(self.pair(), [RECONCILE, old.read_bytes()])
            self.assertFalse(service.paired(self.target))
            calls = self.commands.call_count
            self.assertEqual(self.start(), (1, 'FAIL: admission runner start: runner.pyz and reconcile.json are not a pair; run make install-admission-runner\n'))
            self.assertEqual((self.commands.call_count, [p.name for p in self.target.glob('*.new')]), (calls, []))

    def test_a_failure_before_any_rename_leaves_the_old_pair_byte_identical(self):
        """pip fails or the operator interrupts before the first rename: nothing of the old pair changes, no .new file
        remains and the old pair still starts."""
        old = self.build('old', reconcile=b'{"old": true}\n')
        self.assertEqual(self.install(old), (0, ''))
        before = self.pair()
        for failure in (subprocess.CalledProcessError(1, 'pip'), KeyboardInterrupt()):
            with self.subTest(failure=type(failure).__name__), mock.patch('scripts.admission_service.command', side_effect=failure):
                self.assertEqual(self.install(self.build('new'))[0], 1)
            self.assertEqual((self.pair(), service.paired(self.target), list(self.target.glob('*.new'))), (before, True, []))

    def test_a_stale_configuration_beside_the_package_is_refused_by_start(self):
        """(c, stale) A missing file already failed closed; a configuration that no longer matches the package must too."""
        self.assertEqual(self.install(self.build('a')), (0, ''))
        self.commands.reset_mock()
        (self.target / 'reconcile.json').write_bytes(b'{"stale": true}\n')
        self.assertEqual(self.start(), (1, 'FAIL: admission runner start: runner.pyz and reconcile.json are not a pair; run make install-admission-runner\n'))
        self.commands.assert_not_called()

    def test_a_traversing_member_or_an_oversized_config_is_refused_and_nothing_is_written(self):
        """(d, archive input) Members named ../x, /abs/x or ..\\x, and a reconcile.json over 128 KiB, are refused before
        the virtualenv step: nothing is written inside or outside the root."""
        rows = (({'../x': b'1', '/abs/x': b'1', '..\\x': b'1'}, RECONCILE, None, (), 'archive members must be relative paths inside the package'),
                ({}, b'x' * (admission_tip.CONFIG_LIMIT + 1), None, (), 'archive member reconcile.json exceeds 131072 bytes'),
                ({}, RECONCILE, '0' * 64 + '\n', (), 'the archive reconcile.json does not match its RECONCILE_SHA256'),
                ({}, RECONCILE, None, ('reconcile.json',), 'the archive lacks reconcile.json'))
        for extra, reconcile, digest, drop, message in rows:
            with self.subTest(message=message), self.assertRaises(service.ServiceError) as refused:
                service.install(self.build('bad', reconcile, digest, extra, drop), self.target, self.config)
            self.assertEqual(str(refused.exception), message)
        self.assertEqual((self.target.exists(), self.commands.call_args_list, list(self.root.rglob('x'))), (False, [], []))

    def test_invalid_config_never_installs_or_starts_a_service(self):
        with mock.patch('scripts.admission_service.private_file', side_effect=AdmissionError('missing config')):
            self.assertEqual(self.start(), (1, 'FAIL: admission runner start: missing config\n'))
            with self.assertRaises(AdmissionError):
                service.install('absent', Path('/unused'), Path('/missing'))
        self.commands.assert_not_called()

    def test_start_requires_a_paired_root_before_any_command(self):
        """paired() runs before every start: with no root at all, start refuses and nothing is run."""
        self.assertEqual(self.start(), (1, 'FAIL: admission runner start: runner.pyz and reconcile.json are not a pair; run make install-admission-runner\n'))
        self.commands.assert_not_called()


class Service(unittest.TestCase):
    def test_start_checks_package_and_requires_active_service(self):
        with mock.patch('scripts.admission_service.private_file'), mock.patch('scripts.admission_service.paired', return_value=True), \
                mock.patch('scripts.admission_service.command', return_value=b'') as command, redirect_stderr(io.StringIO()):
            self.assertEqual(service.main(['start']), 0)
            self.assertIn('--check-config', command.call_args_list[0].args)
            self.assertEqual(command.call_args_list[-1].args[:4], ('systemctl', '--user', 'is-active', '--quiet'))
        self.assertIn('Restart=always', service.unit(Path('/safe'), Path('/config')))
        self.assertIn('Type=notify', service.unit(Path('/safe'), Path('/config')))

    def test_status_also_reports_restart_state_even_when_the_unit_is_not_active(self):
        calls = []

        def systemctl(*args):
            calls.append(args)
            if args[2] == 'status':
                raise subprocess.CalledProcessError(3, args)
            return b'ActiveState=activating\nSubState=auto-restart\nNRestarts=9\nResult=exit-code\n'
        with mock.patch('scripts.admission_service.command', side_effect=systemctl), mock.patch('builtins.print') as printed, \
                redirect_stderr(io.StringIO()):
            self.assertEqual(service.main(['status']), 1)
        show = ('systemctl', '--user', 'show', '-p', 'ActiveState,SubState,NRestarts,Result', 'flowstate-admission.service')
        self.assertEqual(calls[0], show)
        self.assertIn('NRestarts=9', printed.call_args_list[0].args[0])

    def test_status_runs_show_and_status_when_active(self):
        with mock.patch('scripts.admission_service.command', return_value=b'ok') as command, redirect_stderr(io.StringIO()):
            self.assertEqual(service.main(['status']), 0)
        self.assertEqual([c.args[2] for c in command.call_args_list], ['show', 'status'])

    def test_unit_never_stops_restarting_the_publisher(self):
        text = service.unit(Path('/safe'), Path('/config'))
        self.assertIn('StartLimitIntervalSec=0', text)
        self.assertNotIn('StartLimitBurst', text)
        self.assertIn('RestartSec=30', text)

    def test_monitor_follows_build_without_creating_a_dependency_cycle(self):
        workflow = (ROOT / '.github/workflows/ci-next.yml').read_text()
        monitor = workflow.split('  admission-result:', 1)[1].split('  scope:', 1)[0]
        self.assertIn('needs: [build]', monitor)
        self.assertIn("!github.event.pull_request.draft && github.event.pull_request.base.ref == 'next'", monitor)
        self.assertIn('timeout-minutes: 4', monitor)
        self.assertNotIn('scripts.admission_runner --watch', monitor)
        self.assertRegex(monitor, r'uses: baphled/software-factory/\.github/actions/merge-admission-result@[0-9a-f]{40}\b')
        pin = re.search(r'merge-admission-result@([0-9a-f]{40})', monitor).group(1)
        self.assertIn('factory-ref: ' + pin, monitor)
        self.assertIn('session-start: admission-runner-start', (ROOT / 'Makefile').read_text())


if __name__ == '__main__':
    unittest.main()
