#!/usr/bin/env python3
"""Run the contract checkers exactly as they are on the PR base, against the checked-out tree.

A pull request must not be able to rewrite the checker that judges it, so the
checker code and its configuration are read from the protected base commit,
never from the checkout. The base copy is materialised in a private directory
and executed there with the repository's own git database, so the checkers
still read the candidate (HEAD) objects but run base code. Every failure to
produce the base copy is fatal: there is no fallback to the checkout.

`run-gate` does the same for the reconcile gate from the live tip of the integration branch: a pull
request must not rewrite the gate that judges it either, and the tip is the one authority.
"""
import argparse
import os
import re
import subprocess
import sys
import tempfile
from pathlib import Path, PurePosixPath

try:
    from scripts import admission_tip  # imported as scripts.base_checkers
except ImportError:  # run as a script, when scripts/ itself is sys.path[0]
    import admission_tip

CHECKER_FILES = (
    'go.mod', 'go.sum',
    'scripts/check_code_contract.py', 'scripts/check_test_contract.py', 'scripts/check_python_contract.py',
    'scripts/contract_sources.py', 'scripts/python_contract_ast.py', 'scripts/test_layout.py',
)
CHECKER_TREES = ('scripts/code-contract', 'scripts/test-contract')
CONFIG_FILE = '.golangci-contract.yml'
REGULAR_MODES = (b'100644', b'100755')
# The reconcile gate materialised from the live tip (section 6), closed over imports; LOAD1.2 packages the same list.
GATE_FILES = (
    'scripts/reconcile_config.py', 'scripts/reconcile_target.py', 'scripts/reconcile_paths.py', 'scripts/reconcile_glob.py',
    'scripts/reconcile_classify.py', 'scripts/reconcile_evidence.py', 'scripts/reconcile_records.py', 'scripts/reconcile_disposition.py',
    'scripts/reconcile_approval.py', 'scripts/reconcile_changes.py', 'scripts/reconcile_scope.py', 'scripts/reconcile_protect.py',
    'scripts/reconcile_gate.py', 'scripts/admission_transport.py', 'scripts/admission_metadata.py', 'scripts/admission_manifest.py',
    'scripts/admission_local_dropbox.py', 'scripts/review_signature.py',
)
LAUNCHER = 'from scripts.reconcile_gate import main\nraise SystemExit(main())\n'


class BaseCopyError(Exception):
    """The base copy of the checkers could not be produced; callers must fail closed."""


def git(*args, env=None):
    """Run git in the current repository and return raw stdout.

    Replacement refs are switched off, so a local `refs/replace` entry cannot change what is read
    from the base."""
    return subprocess.check_output(['git', *args], env=dict(env or os.environ, GIT_NO_REPLACE_OBJECTS='1'))


def check_base(base):
    """Require an exact commit SHA that is an ancestor of HEAD."""
    if not re.fullmatch('[0-9a-f]{40}', base):
        raise BaseCopyError('base must be the exact 40-character PR base SHA')
    if subprocess.run(['git', 'merge-base', '--is-ancestor', base, 'HEAD']).returncode:
        raise BaseCopyError('base is not an ancestor of HEAD')


def base_entries(base, paths):
    """Map each regular blob under the given base paths to its object id."""
    out = git('ls-tree', '-rz', base, '--', *paths)
    entries = {}
    for row in filter(None, out.split(b'\0')):
        attrs, name = row.split(b'\t', 1)
        mode, kind, oid = attrs.split()
        if mode not in REGULAR_MODES or kind != b'blob':
            raise BaseCopyError('checker inputs must be regular files: ' + name.decode())
        entries[name.decode()] = oid.decode()
    return entries


def materialise(base, dest):
    """Write the base copy of every checker path into dest; fail if any is absent."""
    check_base(base)
    entries = base_entries(base, CHECKER_FILES + CHECKER_TREES)
    missing = [p for p in CHECKER_FILES if p not in entries]
    missing += [t for t in CHECKER_TREES if not any(PurePosixPath(t) in PurePosixPath(e).parents for e in entries)]
    if missing:
        raise BaseCopyError('base ' + base + ' lacks checker paths: ' + ', '.join(missing))
    for name, oid in entries.items():
        target = Path(dest, name)
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(git('cat-file', 'blob', oid))


def run_in_base_copy(base, command):
    """Run command inside the base copy with the real repository as its git database."""
    git_dir = git('rev-parse', '--absolute-git-dir').decode().strip()
    with tempfile.TemporaryDirectory(prefix='base-checkers-') as dest:
        materialise(base, dest)
        env = {k: v for k, v in os.environ.items() if k not in ('PYTHONPATH', 'PYTHONHOME')}
        env.update(GIT_DIR=git_dir, GIT_WORK_TREE=dest, GOWORK='off', GIT_NO_REPLACE_OBJECTS='1')
        env['GOFLAGS'] = (env.get('GOFLAGS', '') + ' -buildvcs=false -mod=readonly').strip()
        try:
            return subprocess.run(command, cwd=dest, env=env).returncode
        except OSError as error:
            raise BaseCopyError('cannot run ' + command[0] + ': ' + str(error)) from error


def export_config(base, dest):
    """Write the base copy of the contract linter configuration to dest (a .yml or .yaml path).

    The linter takes the configuration type from the file extension and rejects any other name, so a
    destination without one is refused up front rather than failing the lint step later.
    """
    if Path(dest).suffix not in ('.yml', '.yaml'):
        raise BaseCopyError('linter configuration destination needs a .yml or .yaml name: ' + str(dest))
    check_base(base)
    entries = base_entries(base, (CONFIG_FILE,))
    if CONFIG_FILE not in entries:
        raise BaseCopyError('base ' + base + ' lacks ' + CONFIG_FILE)
    try:
        Path(dest).write_bytes(git('cat-file', 'blob', entries[CONFIG_FILE]))
    except OSError as error:
        raise BaseCopyError('cannot write the linter configuration: ' + str(error)) from error


def child_env():
    """The gate child's environment: no inherited GIT_* variable (the gate reads the checkout from its cwd, as `make
    reconcile` does) and no Python path setting; the API token stays because the gate needs it (D-SDLC-12)."""
    return {k: v for k, v in os.environ.items()
            if not k.startswith('GIT_') and k not in ('PYTHONPATH', 'PYTHONHOME', 'PYTHONSAFEPATH')}


def launch(blobs, root, checkpoint, packet, candidate):
    """Write the copy and the fixed launcher into root, then run the gate from there with the checkout as its cwd.
    The launcher's directory is sys.path[0], so `scripts` is imported from the copy alone; `-m` from the checkout
    would put the candidate's scripts/ first."""
    dest = Path(root, 'gate')
    for name, blob in blobs.items():
        Path(dest, name).parent.mkdir(parents=True, exist_ok=True)
        Path(dest, name).write_bytes(blob)
    Path(dest, 'run_gate.py').write_text(LAUNCHER)
    command = ['python3', '-B', '-E', str(dest / 'run_gate.py'), '--checkpoint', checkpoint, '--packet', packet,
               '--candidate', candidate, '--config', str(dest / 'reconcile.json')]
    try:
        return subprocess.run(command, cwd=os.getcwd(), env=child_env()).returncode
    except OSError as error:
        raise BaseCopyError('cannot run the gate: ' + str(error)) from error


def run_gate(checkpoint, packet, candidate, timeout=admission_tip.TIMEOUT):
    """Run the reconcile gate from a copy materialised at the live tip of the integration branch.

    The URL and branch come from the checkout's committed reconcile.json, validated before any remote call;
    admission_tip resolves and fetches the tip with no fallback; the listed gate files must exist at the tip as
    regular blobs, name the same remote and be closed over their imports; the child runs the fixed launcher from
    the copy with the checkout as its cwd. Every failure raises and runs no gate; the temporary directory goes on
    every exit path, an interrupt included."""
    url, branch = admission_tip.remote(git('show', 'HEAD:reconcile.json'))
    tip = admission_tip.resolve_tip(url, branch, timeout)
    with tempfile.TemporaryDirectory(prefix='base-gate-') as root:
        bare = admission_tip.fetch_tip(url, branch, tip, root, timeout)
        blobs = admission_tip.tip_blobs(bare, root, tip, ('reconcile.json',) + GATE_FILES, timeout)
        if admission_tip.remote(blobs['reconcile.json'])[0] != url:
            raise BaseCopyError('the tip reconcile.json names another remote')
        failures = admission_tip.closure_failures({name: blobs[name] for name in GATE_FILES}, GATE_FILES)
        if failures:
            raise BaseCopyError('gate files import outside GATE_FILES: ' + '; '.join(failures))
        return launch(blobs, root, checkpoint, packet, candidate)


def main(argv=None, timeout=admission_tip.TIMEOUT):
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest='action', required=True)
    run = sub.add_parser('run', help='run a command, given after --, from the base copy')
    run.add_argument('--base', required=True)
    run.add_argument('command', nargs=argparse.REMAINDER)
    gate = sub.add_parser('run-gate', help='run the reconcile gate from the copy at the live tip')
    for name in ('checkpoint', 'packet', 'candidate'):
        gate.add_argument('--' + name, required=True)
    config = sub.add_parser('config', help='write the base contract linter configuration')
    config.add_argument('--base', required=True)
    config.add_argument('--dest', required=True)
    args = parser.parse_args(argv)
    try:
        if args.action == 'config':
            export_config(args.base, args.dest)
            return 0
        if args.action == 'run-gate':
            return run_gate(args.checkpoint, args.packet, args.candidate, timeout)
        command = args.command[1:] if args.command[:1] == ['--'] else args.command
        if not command:
            parser.error('run needs a command after --')
        return run_in_base_copy(args.base, command)
    except (BaseCopyError, admission_tip.TipError, subprocess.CalledProcessError, OSError) as error:
        print('FAIL: cannot use the base checkers: ' + str(error), file=sys.stderr)
        return 2


if __name__ == '__main__':
    sys.exit(main())
