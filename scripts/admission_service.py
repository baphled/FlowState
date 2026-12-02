"""Package the runner from the live tip and manage a validated Linux user service.

Packaging shares `admission_tip.resolve_tip` with `base_checkers.py run-gate` (the one choice of tip), refuses a
checkout that is not at that tip and reads every archived byte from the fetched tip, so the package holds the gate
the tip defines. `install` writes `reconcile.json` and `runner.pyz` as a digest-checked pair and `paired` proves it
after install and before every start: a failure between the two renames pairs a new configuration with an old
package, and that must never run.
"""
import argparse
import hashlib
import json
import os
import socket
import subprocess
import sys
import tempfile
import zipfile
from pathlib import Path, PureWindowsPath

from scripts import admission_tip
from scripts.admission_config import private_file
from scripts.admission_metadata import AdmissionError

EXCLUDED = ('scripts/reconcile_advisor.py', 'scripts/reconcile_release.py', 'scripts/reconcile_release_cli.py')
OPTIONAL = ('scripts/reconcile_runner.py', 'scripts/reconcile_wiring.py')
FIXED = ('scripts/app_credentials.py', 'scripts/status_issuer.py', 'scripts/requirements-admission.txt')
# Every member install reads, with the most bytes it may declare before anything is read.
LIMITS = {'reconcile.json': admission_tip.CONFIG_LIMIT, 'scripts/requirements-admission.txt': admission_tip.CONFIG_LIMIT,
          '__main__.py': admission_tip.CONFIG_LIMIT, 'scripts/admission_runner.py': admission_tip.CONFIG_LIMIT,
          'RECONCILE_SHA256': 256}
MAIN = ('import signal\nfrom scripts.admission_runner import main, terminate\n'
        'signal.signal(signal.SIGTERM, terminate)\nraise SystemExit(main())\n')
UNIT = 'flowstate-admission.service'


class ServiceError(Exception):
    """Packaging or installation refused; the caller fails closed."""


def command(*args):
    return subprocess.check_output(args, stderr=subprocess.PIPE)


def checkout(*args):
    """Run git in the checkout with replacement refs off, as the gate verb does."""
    return subprocess.check_output(['git', *args], env=dict(os.environ, GIT_NO_REPLACE_OBJECTS='1'),
                                   stderr=subprocess.PIPE)


def ready():
    """Tell systemd startup succeeded only after live authority validation."""
    address = os.environ.get('NOTIFY_SOCKET')
    if address:
        with socket.socket(socket.AF_UNIX, socket.SOCK_DGRAM) as notifier:
            notifier.connect('\0' + address[1:] if address.startswith('@') else address)
            notifier.sendall(b'READY=1')


def unsafe(name):
    """A zip member that is absolute, has a drive or climbs with `..`: it could name a file outside the root."""
    return bool(name[:1] in ('/', '\\') or '..' in PureWindowsPath(name).parts or PureWindowsPath(name).drive)


def member(archive, name, limit):
    """Read one named member of at most `limit` bytes, refused against its declared size before anything is read."""
    try:
        info = archive.getinfo(name)
    except KeyError as error:
        raise ServiceError('the archive lacks ' + name) from error
    if info.file_size > limit:
        raise ServiceError('archive member ' + name + ' exceeds ' + str(limit) + ' bytes')
    return archive.read(info)


def tip_names(bare, root, tip, timeout):
    """The paths to archive, all read at the tip: the admission and review modules, the fixed files, GATE_FILES and
    the runner modules when the tip holds them. GATE_FILES is imported here, not at module import, because the
    package never carries base_checkers and must stay importable without it."""
    from scripts.base_checkers import GATE_FILES
    with tempfile.TemporaryDirectory(dir=root) as empty:
        tree = set(admission_tip.git_at(['--git-dir=' + bare, 'ls-tree', '-r', '--name-only', tip, '--', 'scripts'],
                                        empty, timeout).decode().splitlines())
    modules = {n for n in tree if n.endswith('.py') and n.startswith(('scripts/admission_', 'scripts/review_'))}
    return sorted(modules | set(GATE_FILES) | set(FIXED) | (set(OPTIONAL) & tree))


def archive(output, tip, blobs):
    """Write the zipapp to a temporary name beside `output` and rename it on success; any failure leaves no file."""
    output, partial = Path(output), Path(str(output) + '.partial')
    output.parent.mkdir(parents=True, exist_ok=True)
    try:
        with zipfile.ZipFile(partial, 'w', zipfile.ZIP_DEFLATED) as packed:
            for name, blob in sorted(blobs.items()):
                packed.writestr(name, blob)
            packed.writestr('scripts/__init__.py', '')
            packed.writestr('__main__.py', MAIN)
            packed.writestr('RECONCILE_SHA256', hashlib.sha256(blobs['reconcile.json']).hexdigest() + '\n')
            packed.writestr('SOURCE_SHA', tip + '\n')
        with zipfile.ZipFile(partial) as done:
            refused = set(done.namelist()) & set(EXCLUDED)
        if refused:
            raise ServiceError('the package must not hold ' + ', '.join(sorted(refused)))
        os.replace(partial, output)
    finally:
        partial.unlink(missing_ok=True)


def package(output, timeout=admission_tip.TIMEOUT):
    """Build the runner zipapp from the live tip alone: `resolve_tip` is the one choice of tip, the checkout must be at
    it and every archived byte comes from the fetched tip. Any failure refuses and leaves no archive behind."""
    url, branch = admission_tip.remote(checkout('show', 'HEAD:reconcile.json'))
    tip = admission_tip.resolve_tip(url, branch, timeout)
    if checkout('rev-parse', 'HEAD').decode().strip() != tip:
        raise ServiceError('checkout HEAD is not the live tip; update it before packaging')
    with tempfile.TemporaryDirectory(prefix='admission-package-') as root:
        bare = admission_tip.fetch_tip(url, branch, tip, root, timeout)
        blobs = admission_tip.tip_blobs(bare, root, tip, tip_names(bare, root, tip, timeout) + ['reconcile.json'], timeout)
    archive(output, tip, blobs)
    print('Packaged admission runner at ' + str(output) + ' from ' + tip)


def unit(root, config):
    """Keep credentials outside the package and never stop restarting the runner.

    A start limit turns a few quick failures (a GitHub outage, a clock a moment
    out of step) into a publisher that stays dead until someone notices, which
    blocks every merge; restart for ever instead, with a pause between tries.
    """
    args = [root / 'venv/bin/python', '-B', root / 'runner.pyz', '--config', config]
    start = ' '.join(json.dumps(str(arg), ensure_ascii=False).replace('%', '%%') for arg in args)
    return ('[Unit]\nDescription=FlowState merge admission\nStartLimitIntervalSec=0\n'
            '[Service]\nType=notify\nTimeoutStartSec=120\nExecStart=' + start +
            '\nRestart=always\nRestartSec=30\nTimeoutStopSec=30\n'
            '[Install]\nWantedBy=default.target\n')


def matches(reconcile, digest):
    """True when `reconcile` hashes to the `RECONCILE_SHA256` member `digest`."""
    return hashlib.sha256(reconcile).hexdigest().encode() == digest.strip()


def paired(root):
    """True when `root/reconcile.json` hashes to the `RECONCILE_SHA256` inside `root/runner.pyz`; a missing file, an
    unreadable archive or a mismatch is False, so a half-installed pair never starts."""
    try:
        with zipfile.ZipFile(root / 'runner.pyz') as packed:
            return matches((root / 'reconcile.json').read_bytes(), member(packed, 'RECONCILE_SHA256', LIMITS['RECONCILE_SHA256']))
    except (OSError, ValueError, zipfile.BadZipFile, ServiceError):
        return False


def replace(root, files):
    """Write each file to `<name>.new` in the root with mode 0o600, flush it, then rename them all, the package
    last. A failure removes every `.new` file: one left behind would be half an install."""
    written = []
    try:
        for name, data in files.items():
            target = root / (name + '.new')
            try:
                descriptor = os.open(target, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
            except FileExistsError as error:
                raise ServiceError('a previous install left ' + target.name + ' behind; remove it') from error
            written.append(target)
            with os.fdopen(descriptor, 'wb') as handle:
                handle.write(data)
                handle.flush()
                os.fsync(handle.fileno())
        for target in written:
            os.replace(target, root / target.name[:-len('.new')])
    finally:
        for target in written:
            target.unlink(missing_ok=True)


def install(artifact, root, config):
    """Validate the private configuration first, read the named members only (bounded, inside the package) and refuse
    an archive whose pair disagrees before anything is written; then install the dependencies and the pair."""
    private_file(config)
    with zipfile.ZipFile(artifact) as packed:
        if any(unsafe(info.filename) for info in packed.infolist()):
            raise ServiceError('archive members must be relative paths inside the package')
        members = {name: member(packed, name, limit) for name, limit in LIMITS.items()}
        if not matches(members['reconcile.json'], members['RECONCILE_SHA256']):
            raise ServiceError('the archive reconcile.json does not match its RECONCILE_SHA256')
    root.mkdir(parents=True, exist_ok=True)
    command(sys.executable, '-m', 'venv', str(root / 'venv'))
    (root / 'requirements.txt').write_bytes(members['scripts/requirements-admission.txt'])
    command(str(root / 'venv/bin/pip'), 'install', '-r', str(root / 'requirements.txt'))
    command(str(root / 'venv/bin/python'), '-B', str(Path(artifact).resolve()), '--config', str(config), '--check-config')
    replace(root, {'reconcile.json': members['reconcile.json'], 'runner.pyz': Path(artifact).read_bytes()})
    if not paired(root):
        raise ServiceError('the installed runner.pyz and reconcile.json are not a pair')
    service = Path.home() / '.config/systemd/user' / UNIT
    service.parent.mkdir(parents=True, exist_ok=True)
    service.write_text(unit(root, config))
    command('systemctl', '--user', 'daemon-reload')


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('action', choices=('package', 'install', 'start', 'stop', 'status'))
    parser.add_argument('--artifact', default='build/admission-runner.pyz')
    parser.add_argument('--config', type=Path, default=Path.home() / '.config/flowstate/admission.json')
    args = parser.parse_args(argv)
    root = Path.home() / '.local/share/flowstate-admission'
    try:
        if args.action == 'package':
            package(args.artifact)
        elif args.action == 'install':
            install(args.artifact, root, args.config)
        else:
            if args.action == 'start':
                private_file(args.config)
                if not paired(root):
                    raise ServiceError('runner.pyz and reconcile.json are not a pair; run make install-admission-runner')
                command(str(root / 'venv/bin/python'), '-B', str(root / 'runner.pyz'),
                        '--config', str(args.config), '--check-config')
            # show first: `systemctl status` exits nonzero for a stopped unit.
            if args.action == 'status':
                print(command('systemctl', '--user', 'show', '-p', 'ActiveState,SubState,NRestarts,Result',
                              UNIT).decode())
            print(command('systemctl', '--user', args.action, UNIT).decode())
            if args.action == 'start':
                command('systemctl', '--user', 'is-active', '--quiet', UNIT)
        return 0
    except (Exception, KeyboardInterrupt) as error:
        named = (AdmissionError, ServiceError, admission_tip.TipError)
        message = str(error) if isinstance(error, named) else type(error).__name__
        print('FAIL: admission runner ' + args.action + ': ' + message, file=sys.stderr)
        return 1


if __name__ == '__main__':
    raise SystemExit(main())
