"""Read-only commit evidence and exact-head PR preflight using admission validators.

Run as python3 -B -m scripts.admission_preflight from the checkout root.
No mode publishes statuses, signs reviews or grants merge authorisation. The ready phase runs the
reconciliation gate for the head first, through the same verb as the pre-push hook (WIRING1.2).
"""
import argparse
import os
import subprocess
import sys
import time

from scripts.admission_authentication import authenticate_review
from scripts.admission_candidate import candidate_snapshot, verify_candidate, verify_commit_chain
from scripts.admission_checks import verify_required_checks
from scripts.admission_config import present, private_directory, private_file
from scripts.admission_io import Dropbox, GitHub, record_readset
from scripts.admission_local import CachedRecords, LocalGit, local_commits
from scripts.admission_local_dropbox import LocalDropbox, sha256_under, verify_read_evidence
from scripts.admission_metadata import AdmissionError, metadata_reference
from scripts.admission_review import agent_review_reference
from scripts.admission_transport import strict_json
from scripts.reconcile_changes import GitSource
from scripts.reconcile_gate import PRIVATE, _sync_root
from scripts.reconcile_wiring import UNBOUND, packet_id
from scripts.review_execution import validate_review_scope

CONFIG = os.path.expanduser('~/.config/flowstate/admission.json')
ACTIVE = '/FlowState/Metadata/ACTIVE.json'
GATE_TIMEOUT = 300
TOKEN_VARIABLES = ('GITHUB_TOKEN', 'GH_TOKEN')
NO_TOKEN = 'no GITHUB_TOKEN, GH_TOKEN or gh login; set one'


def commit_preflight(base, head, records):
    """Check each commit's parent-bound metadata and complete content manifest."""
    commits = local_commits(base, head)
    read, recheck = record_readset(records.record)
    verify_commit_chain(base, commits, read, LocalGit())
    recheck()


def dropbox_root(config):
    """Take the sync root from the private configuration; fail closed naming the setting."""
    try:
        value = strict_json(private_file(config))
        if not isinstance(value, dict) or not present(value.get('dropbox_local_path')):
            raise AdmissionError('the setting is absent')
        return str(private_directory(value['dropbox_local_path']))
    except AdmissionError as error:
        raise AdmissionError(f'read evidence needs the dropbox_local_path setting in {config}: {error}') from error


def verify_live(record, root):
    """Compare one record's read evidence with the live Dropbox bytes under the sync root."""
    active = strict_json(LocalDropbox(root).read_bytes(ACTIVE))
    declared = active.get('docs_pack_manifest_sha256') if isinstance(active, dict) else None
    if not isinstance(declared, str):
        raise AdmissionError(f'{ACTIVE} does not declare docs_pack_manifest_sha256')
    verify_read_evidence(record, lambda path: sha256_under(root, path), declared)


def live_evidence_preflight(base, head, records, root):
    """Check every commit's record against live Dropbox bytes; shape checks run separately."""
    for commit in local_commits(base, head):
        verify_live(records.record(metadata_reference(commit['commit']['message'])), root)


def api_token(environ=os.environ):
    """The API token as D-SDLC-12 states: GITHUB_TOKEN, else GH_TOKEN, else `gh auth token`; empty when there is none."""
    for name in TOKEN_VARIABLES:
        if environ.get(name):
            return environ[name]
    try:
        done = subprocess.run(['gh', 'auth', 'token'], capture_output=True, text=True, stdin=subprocess.DEVNULL, timeout=30)
    except (OSError, subprocess.SubprocessError):
        return ''
    return done.stdout.strip() if done.returncode == 0 else ''


def head_packet(head):
    """The head's packet id through `reconcile_wiring.packet_id` alone, bound as the gate binds it: the message from the
    checkout's repository and the record from the private configuration's Dropbox root. Any failure is `unbound`."""
    try:
        return packet_id(GitSource(os.getcwd()).commit_message(head), _sync_root(PRIVATE))
    except Exception:  # no checkout, no such commit or no private setting: nothing to bind, and the gate names it
        return UNBOUND


def gate(checkpoint, packet, candidate, timeout=None):
    """Run `base_checkers.py run-gate` for one candidate from the checkout root, the verb the pre-push hook runs.
    The gate child is `python3` on PATH, so this interpreter's directory (it has cryptography; the ready phase needed
    it) goes first, and the API token reaches this command alone (D-SDLC-12). A refused or unusable gate, a timeout
    and an unrunnable verb are AdmissionErrors naming no token; the gate's own diagnostic has already gone to stderr."""
    token, timeout = api_token(), timeout or GATE_TIMEOUT
    if not token:
        raise AdmissionError(NO_TOKEN)
    command = [sys.executable, '-B', 'scripts/base_checkers.py', 'run-gate', '--checkpoint', checkpoint,
               '--packet', packet, '--candidate', candidate]
    env = dict(os.environ, GH_TOKEN=token,
               PATH=os.path.dirname(sys.executable) + os.pathsep + (os.environ.get('PATH') or os.defpath))
    try:
        done = subprocess.run(command, env=env, stdin=subprocess.DEVNULL, timeout=timeout)
    except subprocess.TimeoutExpired:
        raise AdmissionError(f'the reconciliation gate did not finish within {timeout} seconds') from None
    except OSError as error:
        raise AdmissionError('the reconciliation gate could not run: ' + str(error)) from error
    if done.returncode:
        raise AdmissionError(f'the reconciliation gate exited {done.returncode} for {candidate}')


def ready_preflight(number, base, head, github, records, review_key, execution_key, clock, gate_timeout=None):
    """Recheck live PR/evidence/Build and authenticate review without a publisher; the reconciliation gate judges
    the head first, in the preflight checkpoint (merge_script context) through the hook's verb."""
    gate('preflight', head_packet(head), head, gate_timeout)
    pr = github.pr(number)
    initial = candidate_snapshot(pr)
    if pr.get('number') != number or (pr.get('base') or {}).get('sha') != base:
        raise AdmissionError('PR number or base differs from local candidate')
    read, recheck = record_readset(records.record)
    reference = agent_review_reference(pr.get('body') or '')
    review = read(reference)
    commits = github.pages(f'/pulls/{number}/commits')
    verify_candidate(pr, review, commits, read, head, github)
    candidate = {'repository': github.repository, 'pr_number': number,
                 'head_sha': head, 'base_sha': base}
    authenticate_review(review, reference, candidate, review_key, execution_key, read, int(clock()))
    recheck()
    if candidate_snapshot(github.pr(number)) != initial:
        raise AdmissionError('PR state changed during preflight')
    verify_required_checks(head, github, ('Build',))
    validate_review_scope(review, candidate, int(clock()))


def parser():
    arguments = argparse.ArgumentParser(description=__doc__)
    arguments.add_argument('--base', required=True)
    arguments.add_argument('--head', required=True)
    arguments.add_argument('--phase', choices=('commits', 'ready'), default='commits')
    arguments.add_argument('--records', default=os.environ.get('FLOWSTATE_ADMISSION_RECORDS'),
                           help='external JSON reference-to-record map; commits phase only')
    arguments.add_argument('--config', default=CONFIG,
                           help='private runner configuration naming dropbox_local_path; commits phase')
    arguments.add_argument('--repo', default='baphled/FlowState')
    arguments.add_argument('--pr', type=int)
    return arguments


def run(args):
    if args.phase == 'commits':
        records = CachedRecords(args.records) if args.records else Dropbox(
            os.environ.get('DROPBOX_READ_TOKEN', ''))
        root = dropbox_root(args.config)
        commit_preflight(args.base, args.head, records)
        live_evidence_preflight(args.base, args.head, records, root)
        return 'Commit evidence preflight passed; review and live admission still required'
    if args.records or not args.pr or args.pr <= 0:
        raise AdmissionError('ready phase requires --pr and live Dropbox reads (no cache)')
    github = GitHub(args.repo, os.environ.get('GITHUB_TOKEN', ''))
    ready_preflight(args.pr, args.base, args.head, github,
                    Dropbox(os.environ.get('DROPBOX_READ_TOKEN', '')),
                    os.environ.get('FLOWSTATE_REVIEW_PUBLIC_KEY', ''),
                    os.environ.get('FLOWSTATE_EXECUTION_PUBLIC_KEY', ''), time.time)
    return 'Read-only PR preflight passed; trusted admission status still required'


def main(argv=None):
    args = parser().parse_args(argv)
    try:
        print(run(args))
        return 0
    except (AdmissionError, OSError, ValueError, subprocess.CalledProcessError) as error:
        print('FAIL: ' + str(error), file=sys.stderr)
        return 1


if __name__ == '__main__':
    raise SystemExit(main())
