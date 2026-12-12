"""Owning tests for scripts/reconcile_runner.py: the trusted runner's gate through `execute()`, the publisher and a scan."""
import gc

import contextlib
import hashlib
import io
import itertools
import json
import os
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import tomllib
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest import mock
from unittest.mock import Mock
from urllib.error import HTTPError

from scripts import reconcile_gate, reconcile_runner
from scripts.admission_budget import EXHAUSTED, STATUS_BUDGET
from scripts.admission_io import SUCCESS
from scripts.admission_local_dropbox import LocalDropbox
from scripts.admission_metadata import IN_PROGRESS, AdmissionPending
from scripts.admission_publish import ChangedStatusPublisher, PublishedRecords
from scripts.admission_runner import CandidatePublisher, run_candidate, scan
from scripts.admission_service import FIXED, OPTIONAL, archive
from scripts.admission_tip import closure_failures
from scripts.base_checkers import GATE_FILES
from scripts.reconcile_config import CONTEXTS
from scripts.reconcile_evidence import load
from scripts.reconcile_runner import API_ONLY, NO_ROOT, UNPAIRED
from scripts.review_signature import canonical_payload
from scripts.tests.test_admission_io import (
    EXECUTION_PRIVATE, EXECUTION_REF, REVIEW_PRIVATE, REVIEW_REF, FakeGitHub, agent_review, commit, pr,
    public, record, sign,
)
from scripts.tests.test_admission_runner import CONFIG, WAITING, issuing
from scripts.tests.test_reconcile_gate import AUTHOR, PACKET_RECORD as PLAIN_PACKET, REVIEWER, raw, settings, sha, signed
from scripts.tests.test_status_issuer import protection

ROOT = Path(__file__).resolve().parents[2]
HEAD, PARENT, TIP, MOVED = "2" * 40, "1" * 40, "a" * 40, "b" * 40
PACKET, NOPE, PATH, BLOB, BLOB_SHA = "PLAN-SDLC-001/LOAD1.1", "PLAN-SDLC-001/NOPE1", "docs/gate.md", b"gate\n", "c" * 40
ATTEMPT = "dropbox:/FlowState/Metadata/attempts/example-01/"
ADMISSION, PACKET_REF, APPROVAL_REF, ACTIVATION_REF = [ATTEMPT + name + ".json" for name in ("commit", "packet", "plan-approval", "activation")]
ACTIVE, PACK, TOKEN = "dropbox:/FlowState/Metadata/ACTIVE.json", "c" * 64, "ghp_" + "s3cr3t" * 8
PLAN_REF = "dropbox:/FlowState/Knowledge/Plans/PLAN-SDLC-001-r29-continuous-reconciliation.md"
PLAN = "---\nid: PLAN-SDLC-001\n---\n\n## 9. Delivery packets\n\n### LOAD1.1 \u2014 Load\n\n### OTHER1 \u2014 Other\n\n## 10. Verification\n".encode()
TREES = {HEAD: "d" * 40, TIP: "e" * 40, MOVED: "f" * 40}
GOVERNANCE = {"/FlowState/Dev/00-AGENT-READ-FIRST.md": b"first\n", "/FlowState/Dev/AGENTS.md": b"agents\n",
              "/FlowState/Dev/governance/OWNER-DECISIONS-AND-OPEN-QUESTIONS.md": b"decisions\n"}
PACKET_RECORD = dict(PLAIN_PACKET, packet_id=PACKET, plan_ref=PLAN_REF, plan_sha256=sha(PLAN))
RECEIPT = {"record_type": "flowstate-plan-approval-v1", "packet_id": PACKET, "packet_ref": PACKET_REF,
           "packet_sha256": sha(raw(PACKET_RECORD)), "plan_ref": PLAN_REF, "plan_sha256": sha(PLAN),
           "reviewer": {"actor": "QA-Engineer", "session": REVIEWER, "evidence": "persisted session read-back"},
           "author_session": AUTHOR, "protected_paths_approved": [], "verdict": "ACCEPT", "findings": [],
           "approved_at": "2026-11-26T10:00:00Z", "delivered_commit": ""}


def execution(review):
    """The signed execution record `authenticate_review` reads beside the review."""
    return sign({"record_type": "flowstate-review-execution-v1", "metadata_ref": EXECUTION_REF, "state": "completed",
                 "verdict": "PASS", "reviewer": review["reviewer"], "implementer": review["implementer"],
                 "review_payload_sha256": hashlib.sha256(canonical_payload(review)).hexdigest()}, EXECUTION_PRIVATE)


def admission(**changes):
    """The head's record: the shape `validate_record` checks, the binding the gate's `_bound` compares and governance
    read digests equal to the live files; `changes` override any key."""
    reads = [{"path": path, "file_id": f"id:{n}", "sha256": sha(content)} for n, (path, content) in enumerate(GOVERNANCE.items())]
    base = dict(record(local_candidate={"paths": {PATH: {"sha256": sha(BLOB), "bytes": len(BLOB)}}},
                       dropbox_reads=reads + [{"path": "/FlowState/Metadata/ACTIVE.json", "file_id": "id:3", "sha256": "b" * 64}],
                       docs_pack_manifest_sha256=PACK),
                packet_id=PACKET, packet_ref=PACKET_REF, approval_ref=APPROVAL_REF, packet_sha256=sha(raw(PACKET_RECORD)))
    return dict(base, **changes)


def files(**changes):
    """The Dropbox tree of a bound, approved and reviewed head; `changes` replace or add references (bytes)."""
    review = agent_review()
    tree = {ADMISSION: raw(admission()), PACKET_REF: raw(PACKET_RECORD), APPROVAL_REF: signed(RECEIPT), PLAN_REF: PLAN,
            REVIEW_REF: raw(review), EXECUTION_REF: raw(execution(review)), ACTIVE: raw({"docs_pack_manifest_sha256": PACK})}
    return dict(tree, **GOVERNANCE, **changes)


def fresh():
    """The review and execution records of a head reviewed now: `process` evaluates with the real clock, so the shared
    fixture (valid at 150 alone) is stale before the adapter runs."""
    review = agent_review(issued_at=int(time.time()) - 60, expires_at=int(time.time()) + 600)
    return {REVIEW_REF: raw(review), EXECUTION_REF: raw(execution(review))}


def sync_tree(root, tree):
    """Write `tree` under an owner-private `root`; the runner's reader is the real `LocalDropbox` over it."""
    for reference, content in tree.items():
        path = Path(root + reference.removeprefix("dropbox:"))  # concatenated: never an absolute path
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(content)
    os.chmod(root, 0o700)
    return LocalDropbox(root)


def config(**changes):
    """The runner's `reconcile.json`: every context resolves through the API alone, `next` is the integration branch,
    the receipts' key is pinned and the activation record is the gate's."""
    document = dict(settings(), repo="baphled/FlowState", integration_branch="next", activation_ref=ACTIVATION_REF,
                    resolve_modes={context: ["api"] for context in CONTEXTS})
    return json.dumps(dict(document, **changes)).encode()


def package(*without):
    """Every member `tip_names` archives as this tree holds it (the admission and review modules, GATE_FILES, the fixed
    files and the optional runner modules), less `without`: a tip that holds no such file."""
    scripts = Path(ROOT, "scripts")
    names = {p.relative_to(ROOT).as_posix() for pattern in ("admission_*.py", "review_*.py") for p in scripts.glob(pattern)} | set(GATE_FILES) | set(FIXED) | set(OPTIONAL)
    return names - set(without)


START = '''
import importlib.util, json, sys, types
archive, install, cache, checkout = sys.argv[1:]
sys.path.insert(0, archive)  # the package alone: every scripts.* module the runner loads comes from the archive
fixtures = types.ModuleType("scripts.tests")
fixtures.__path__ = [checkout + "/scripts/tests"]  # the checkout's fixtures, never its scripts/ directory
sys.modules["scripts.tests"] = fixtures
import scripts.admission_runner  # what __main__.py imports: the start that died before main() without the wiring
from scripts.admission_io import execute
from scripts.tests.test_admission_io import EXECUTION_PRIVATE, HEAD, REVIEW_PRIVATE, FakeDropbox, FakeGitHub, FakePublisher, public
assert importlib.util.find_spec("scripts.reconcile_wiring") is None
assert all(m.__file__.startswith(archive) for n, m in sys.modules.items() if n.startswith("scripts.") and not n.startswith("scripts.tests"))
class Reader(FakeDropbox):
    def read_bytes(self, path):
        raise AssertionError(path)
github = FakeGitHub()
try:
    execute({"pull_request": {"number": 225}}, github, Reader(), FakePublisher(github), public(REVIEW_PRIVATE), public(EXECUTION_PRIVATE), lambda: 150, ("Build",), scripts.admission_runner.gate(install, cache))
except Exception as error:
    print(type(error).__name__, str(error))
print(json.dumps(github.statuses))
'''

# The stub answers the context the repository's profile names (make_merge runs the real script against that profile),
# so this value follows `checks.admission_context` in factory.toml and changes with it, never before it.
CONTEXT, TIPPED = "flowstate/merge-admission", SUCCESS + " (tip " + TIP + ")"
GH_STUB = '''#!%s
# The merge script's `gh`: every call is logged as one JSON argv line, then answered from GH_STUB_* (a PR view,
# an api path ending in /status, one holding /branches/ or another commit path). A call holding GH_STUB_FAIL fails,
# one holding GH_STUB_EMPTY prints nothing and one holding GH_STUB_SLEEP answers after a second, so a spec can
# interrupt the script meanwhile; SIGINT is ignored, as a foreground call that survives Ctrl-C would.
import json, os, signal, subprocess, sys, time
signal.signal(signal.SIGINT, signal.SIG_IGN)
argv = sys.argv[1:]
with open(os.environ["GH_STUB_LOG"], "a") as log:
    log.write(json.dumps(argv) + "\\n")
joined = " ".join(argv)
if os.environ.get("GH_STUB_SLEEP") and os.environ["GH_STUB_SLEEP"] in joined:
    time.sleep(1)
if os.environ.get("GH_STUB_FAIL") and os.environ["GH_STUB_FAIL"] in joined:
    sys.exit("gh: stub refusal")
if os.environ.get("GH_STUB_EMPTY") and os.environ["GH_STUB_EMPTY"] in joined:
    sys.exit(0)
if argv[:2] == ["pr", "merge"]:
    sys.exit(int(os.environ.get("GH_STUB_MERGE_EXIT", "0")))
if argv[0] == "pr":
    answer = os.environ["GH_STUB_PR"]
elif argv[1].endswith("/status"):
    answer = os.environ["GH_STUB_STATUS"]
elif "/branches/" in argv[1]:
    answer = os.environ["GH_STUB_BRANCH"]
else:
    answer = os.environ["GH_STUB_COMMIT"]
if "--jq" in argv:
    answer = subprocess.run(["jq", "-r", argv[argv.index("--jq") + 1]], input=answer, capture_output=True, text=True, check=True).stdout
sys.stdout.write(answer)
'''
BASH_STUB = '''#!%s
# The `bash` make runs the merge script with: its argv is logged as one JSON line, then the real bash runs it.
import json, os, sys
with open(os.environ["BASH_STUB_LOG"], "a") as log:
    log.write(json.dumps(sys.argv[1:]) + "\\n")
REAL = %r
os.execv(REAL, [REAL] + sys.argv[1:])
'''
GREP_STUB = '''#!%s
# The merge script's `grep`: SIGINT is ignored, as a foreground check that survives Ctrl-C would; a call holding GREP_STUB_SLEEP is logged to GREP_STUB_LOG and answered a second later by the real grep.
import os, signal, sys, time
signal.signal(signal.SIGINT, signal.SIG_IGN)
if os.environ.get("GREP_STUB_SLEEP") and os.environ["GREP_STUB_SLEEP"] in " ".join(sys.argv):
    with open(os.environ["GREP_STUB_LOG"], "a") as log:
        log.write(" ".join(sys.argv) + "\\n")
    time.sleep(1)
REAL = %r
os.execv(REAL, [REAL] + sys.argv[1:])
'''


def admission_status(*rows, context=CONTEXT):
    """A combined commit status document: `rows` newest first, each a `(state, description)` of the context."""
    return {"state": rows[0][0], "statuses": [{"context": context, "state": state, "description": description} for state, description in rows]}


class Api(FakeGitHub):
    """The runner's GitHub reader over one repository. `prs` maps a number to its PR, `message` is the head commit's
    message, `rows` its changed-file rows, `tips` is read once per resolution and repeats TIP, `diffs` maps a compare
    range to its changed paths, `trees` a tree sha to its paths (a missing tree is empty), `truncated` names trees whose
    listing is cut and `faults` holds `(path prefix, exception)` pairs the next matching request raises; `paths`
    records every request."""

    def __init__(self, tips=None, prs=None, message=None, rows=None, diffs=None, trees=None, truncated=(), faults=()):
        super().__init__()
        self.prs, self.message, self.rows = prs or {225: pr()}, message or commit()["commit"]["message"], rows or [{"filename": PATH, "status": "modified", "sha": BLOB_SHA}]
        self.diffs, self.trees = {(TIP, HEAD): [PATH], **(diffs or {})}, {TREES[HEAD]: [PATH], **(trees or {})}
        self.tips, self.truncated, self.faults, self.paths = itertools.repeat(TIP) if tips is None else iter(tips), set(truncated), list(faults), []

    def pr(self, number):
        return self.prs[number]

    def pages(self, path):
        return list(self.prs.values()) if path.startswith("/pulls?") else [commit()]

    def commit_files(self, sha):
        return self.rows

    def blob(self, sha):
        return BLOB

    def request(self, method, path):
        self.paths.append(path)
        for fault in [f for f in self.faults if path.startswith(f[0])]:
            self.faults.remove(fault)
            raise fault[1]
        name, _, _ = path.partition("?")
        if name == "":
            return {"full_name": self.repository}
        if name == "/branches/next":
            return {"commit": {"sha": next(self.tips)}}
        if name.startswith("/compare/"):
            base, head = name[len("/compare/"):].split("...")
            return {"status": "ahead", "files": [{"filename": p, "status": "modified"} for p in self.diffs.get((base, head), [])]}
        if "/statuses" in path:
            return []
        if "/check-runs" in path:
            return {"check_runs": self.checks}
        if name.startswith("/git/trees/"):
            tree = name[len("/git/trees/"):]
            return {"sha": tree, "truncated": tree in self.truncated, "tree": [{"path": p, "mode": "100644", "type": "blob", "sha": BLOB_SHA} for p in self.trees.get(tree, [])]}
        if name.startswith("/commits/"):
            sha = name[len("/commits/"):]
            return {"sha": sha, "parents": [{"sha": PARENT}], "commit": {"message": self.message, "tree": {"sha": TREES[HEAD]}}, "files": self.rows} if sha == HEAD else {"sha": sha, "commit": {"tree": {"sha": TREES[sha]}}}
        raise AssertionError(path)


class GateTest(unittest.TestCase):
    """The adapter through `execute()` (`run_candidate`), the real publisher and a scan: the statuses posted per head."""

    def setUp(self):
        self.root = self.enterContext(tempfile.TemporaryDirectory())
        self.sync, self.install, self.cache = [os.path.join(self.root, name) for name in ("sync", "install", "cache")]
        os.mkdir(self.sync)
        self.pair(config())

    def pair(self, reconcile, modules=()):
        """Install `reconcile.json` beside a package holding its digest and `modules` read from this tree, as LOAD1.2 does."""
        archive(os.path.join(self.install, "runner.pyz"), TIP, {name: (ROOT / name).read_bytes() for name in modules} | {"reconcile.json": reconcile})
        Path(self.install, "reconcile.json").write_bytes(reconcile)

    def reader(self, **changes):
        return sync_tree(self.sync, files(**changes))

    def settings_for(self, reader):
        return dict(CONFIG, dropbox_read_token=reader, github_read_token=TOKEN, review_public_key=public(REVIEW_PRIVATE),
                    execution_public_key=public(EXECUTION_PRIVATE))

    def cycle(self, api, reader, published=None):
        """One `run_candidate` of PR 225 over the real publisher and the adapter; returns the statuses posted."""
        issuer, self.posted = issuing(protection())
        publisher = CandidatePublisher(ChangedStatusPublisher(issuer, published or PublishedRecords(), api), api.prs[225]["head"]["sha"])
        gc.collect()  # finalizers from earlier suites must not land inside the captured stderr
        self.errors = io.StringIO()
        with mock.patch("sys.stderr", self.errors):
            self.admitted = run_candidate(225, api, publisher, self.settings_for(reader), lambda: 150, reconcile_runner.gate(self.install, self.cache))
        return self.posted

    def scan(self, api, issuer, posted, **changes):
        """One `scan` of the open PRs with the runner's GitHub reader, credentials and issuer stubbed, the installed pair
        injected and the Dropbox tree built with `changes`: (scan result, states posted, last description)."""
        errors = io.StringIO()
        with mock.patch("scripts.admission_runner.GitHub", return_value=api), mock.patch("scripts.admission_runner.AppCredentials", return_value=Mock()), \
                mock.patch("scripts.admission_runner.StatusIssuer", return_value=issuer), mock.patch("sys.stderr", errors), \
                mock.patch.object(reconcile_runner, "install_root", return_value=Path(self.install)), mock.patch.object(reconcile_runner, "CACHE", self.cache):
            result = scan(self.settings_for(self.reader(**changes)), None, PublishedRecords())
        lines = errors.getvalue().splitlines()
        self.assertFalse("Traceback" in errors.getvalue() or [l for l in lines if l.startswith("PR #") and not (l.isprintable() and len(l) <= 200)])
        return result, [state for state, _ in posted], posted[-1][1]

    def states(self, posted):
        return [state for state, _ in posted]

    def cached(self):
        return load(Path(self.cache, "pre-merge-" + HEAD + ".json").read_bytes())

    def refused(self, posted):
        return self.states(posted)[-1], "success" in self.states(posted)

    def test_a_bound_approved_head_publishes_success_naming_the_live_tip_and_never_the_reported_base(self):
        api = Api()
        with mock.patch.object(reconcile_runner, "decide", wraps=reconcile_gate.decide) as gate:
            posted = self.cycle(api, self.reader())
        description = SUCCESS + " (tip " + TIP + ")"
        self.assertEqual((self.admitted, posted), (True, [("pending", IN_PROGRESS), ("success", description)]))
        compares = [p for p in api.paths if p.startswith("/compare/")]
        self.assertEqual((gate.call_args.args[0].packet_id, len(description), compares), (PACKET, 104, [f"/compare/{TIP}...{HEAD}"]))
        self.assertEqual((self.cached()["outcome"], self.errors.getvalue()), ("current", ""))

    def test_a_tip_that_advanced_with_a_watched_change_replaces_the_standing_success_with_failure(self):
        api, published, reader = Api(diffs={(TIP, MOVED): ["Makefile"]}), PublishedRecords(), self.reader()
        self.assertEqual(self.states(self.cycle(api, reader, published)), ["pending", "success"])
        api.tips = itertools.repeat(MOVED)
        self.assertEqual(self.cycle(api, reader, published), [("pending", IN_PROGRESS), ("failure", "reconcile material: WATCHED_PATH_CHANGED")])
        self.assertEqual(self.cached()["previous_sha"], TIP)

    def test_a_tip_that_advanced_with_no_watched_change_is_re_evaluated_and_allows_with_a_fresh_record_and_the_new_tip(self):
        api, published, reader = Api(diffs={(TIP, MOVED): ["docs/other.md"]}), PublishedRecords(), self.reader()
        self.cycle(api, reader, published)
        api.tips = itertools.repeat(MOVED)
        self.assertEqual(self.cycle(api, reader, published), [("pending", IN_PROGRESS), ("success", SUCCESS + " (tip " + MOVED + ")")])
        record = self.cached()
        self.assertEqual((record["outcome"], record["previous_sha"], record["resolved_sha"], record["upstream_paths"]), ("non_material", TIP, MOVED, ["docs/other.md"]))

    def test_a_tip_that_moves_between_the_two_resolutions_of_every_try_publishes_failure(self):
        self.assertEqual(self.refused(self.cycle(Api(tips=[TIP, MOVED, TIP, MOVED]), self.reader())), ("failure", False))

    def test_a_missing_trailer_attempt_directory_or_unapproved_packet_publishes_failure_never_success(self):
        packet = dict(PACKET_RECORD, packet_id=NOPE)
        cases = {"no trailer": (Api(message="feat: none"), {}),
                 "trailer naming a missing attempt directory": (Api(message="feat: x\n\nProject-Metadata: dropbox:/FlowState/Metadata/attempts/gone-01/commit.json"), {}),
                 "packet not in the approved plan": (Api(), {ADMISSION: raw(admission(packet_id=NOPE, packet_sha256=sha(raw(packet)))), PACKET_REF: raw(packet),
                                                             APPROVAL_REF: signed(dict(RECEIPT, packet_id=NOPE, packet_sha256=sha(raw(packet))))})}
        for name, (api, changes) in cases.items():
            with self.subTest(name=name):
                self.assertEqual(self.refused(self.cycle(api, self.reader(**changes))), ("failure", False))

    def test_a_404_compare_or_a_truncated_tree_listing_publishes_failure(self):
        cases = {"404 compare": Api(faults=[("/compare/", HTTPError("https://api.github.com", 404, "Not Found", None, io.BytesIO()))]),
                 "truncated tree": Api(truncated=[TREES[TIP]])}
        for name, api in cases.items():
            with self.subTest(name=name):
                api.hold = api.faults[0][1] if api.faults else None  # request drops the fault when it raises
                try:
                    self.assertEqual(self.refused(self.cycle(api, self.reader())), ("failure", False))
                finally:
                    held = getattr(api, "hold", None) or next((f for _, f in api.faults), None)
                    if isinstance(held, HTTPError):
                        held.close()

    def test_an_api_outage_on_one_candidate_publishes_failure_and_the_same_scan_still_evaluates_the_next_pr(self):
        for name, error in {"5xx": HTTPError("https://api.github.com", 503, "unavailable", None, io.BytesIO()),
                            "refused connection": ConnectionRefusedError(), "timeout": TimeoutError()}.items():
            with self.subTest(name=name):
                issuer, posted = issuing(protection())
                api = Api(prs={225: pr(), 226: pr(number=226, body="")}, faults=[("/compare/", error)])
                api.hold = error  # Api.request drops the fault when it raises; keep a handle to close
                try:
                    self.assertEqual(self.scan(api, issuer, posted, **fresh()), (False, ["pending", "failure", "pending"], WAITING))
                    self.assertEqual((api.faults, posted[1]), ([], ("failure", "reconcile refused: ReconcileError")))  # the adapter met the outage
                finally:
                    if isinstance(error, HTTPError):
                        error.close()

    def test_an_adapter_exception_after_the_marker_leaves_failure_or_pending_and_an_interrupt_escapes_after_failure(self):
        cases = {KeyError(TOKEN): (["pending", "failure"], "reconcile refused: KeyError"),
                 AdmissionPending("waiting"): (["pending", "pending"], "waiting"),
                 KeyboardInterrupt(): (["pending", "failure"], "internal admission error: KeyboardInterrupt")}
        for error, expected in cases.items():
            escape = self.assertRaises(KeyboardInterrupt) if isinstance(error, KeyboardInterrupt) else contextlib.nullcontext()
            with self.subTest(error=type(error).__name__), mock.patch.object(reconcile_runner, "decide", side_effect=error), escape:
                self.cycle(Api(), self.reader())
            self.assertEqual(((self.states(self.posted), self.posted[-1][1]), TOKEN in self.errors.getvalue() + str(self.posted)), (expected, False))

    def test_a_package_without_the_wiring_module_fails_every_head_closed_and_never_publishes_success(self):
        with mock.patch.dict(sys.modules, {"scripts.reconcile_wiring": None}):  # a package without the module: its import is halted
            posted = [self.cycle(Api(), self.reader()) for _ in range(2)]
        self.assertEqual(posted, [[("pending", IN_PROGRESS), ("failure", "reconcile refused: ModuleNotFoundError")]] * 2)

    def test_a_built_package_without_the_wiring_module_starts_and_its_refusal_reaches_the_published_status(self):
        """The package as a tip without `reconcile_wiring.py` archives it, started in a fresh interpreter with the package
        alone on the path: the runner module imports (nothing it reads at its top needs the wiring) and the gate's
        refusal of the head is the failure published."""
        self.pair(config(), package("scripts/reconcile_wiring.py"))
        done = subprocess.run([sys.executable, "-I", "-B", "-c", START, os.path.join(self.install, "runner.pyz"), self.install, self.cache, str(ROOT)], capture_output=True, text=True)
        self.assertEqual(done.returncode, 0, done.stderr)
        self.assertEqual(done.stdout.splitlines(), ["AdmissionError reconcile refused: ModuleNotFoundError",
                                                   json.dumps([[HEAD, "pending", IN_PROGRESS], [HEAD, "failure", "reconcile refused: ModuleNotFoundError"]])])

    def test_an_unpaired_reconcile_json_or_a_missing_half_makes_every_candidate_fail_until_repaired(self):
        target, package, good = Path(self.install, "reconcile.json"), Path(self.install, "runner.pyz"), Path(self.install, "reconcile.json").read_bytes()
        for name, break_pair in {"changed digest": lambda: target.write_bytes(good + b" "), "no configuration": target.unlink, "no package": package.unlink}.items():
            with self.subTest(name=name):
                break_pair()
                self.assertEqual(self.cycle(Api(), self.reader())[-1], ("failure", UNPAIRED))
                self.pair(config())
        self.assertEqual(self.states(self.cycle(Api(), self.reader())), ["pending", "success"])

    def test_a_runner_mode_other_than_api_or_a_reader_without_a_sync_root_is_refused_by_name(self):
        self.pair(config(resolve_modes={**{context: ["api"] for context in CONTEXTS}, "runner": ["ls-remote", "api"]}))
        self.assertEqual(self.cycle(Api(), self.reader())[-1], ("failure", API_ONLY))
        self.pair(config())
        reader = self.reader()
        self.assertEqual(self.cycle(Api(), SimpleNamespace(record=reader.record))[-1], ("failure", NO_ROOT))

    def test_a_head_that_binds_no_packet_reaches_the_gate_as_unbound_and_only_an_activation_record_allows_it(self):
        unbound = {key: value for key, value in admission().items() if key != "packet_id"}
        listed = {"record_type": "flowstate-activation-v1", "exempt": [{"pr_number": 225, "head_sha": HEAD}], "issued_at": "2026-11-27T11:00:00Z"}
        for name, changes, state in (("refused", {}, "failure"), ("exempt through the activation record", {ACTIVATION_REF: signed(listed)}, "success")):
            with self.subTest(name=name), mock.patch.object(reconcile_runner, "decide", wraps=reconcile_gate.decide) as gate:
                posted = self.cycle(Api(), self.reader(**changes, **{ADMISSION: raw(unbound)}))
            self.assertEqual((gate.call_args.args[0].packet_id, self.states(posted)), ("unbound", ["pending", state]))

    def test_a_record_with_placeholder_read_evidence_is_refused_naming_the_live_files(self):
        placeholder = admission(dropbox_reads=record()["dropbox_reads"], docs_pack_manifest_sha256="a" * 64)
        posted = self.cycle(Api(), self.reader(**{ADMISSION: raw(placeholder)}))
        self.assertEqual((self.states(posted)[-1], "read evidence differs" in posted[-1][1]), ("failure", True))

    def test_a_change_outside_the_packet_that_skipped_the_hook_is_still_refused(self):
        rogue = "internal/app/rogue.go"
        api = Api(rows=[{"filename": rogue, "status": "added", "sha": BLOB_SHA}], diffs={(TIP, HEAD): [rogue]}, trees={TREES[HEAD]: [rogue]})
        reader = self.reader(**{ADMISSION: raw(admission(local_candidate={"paths": {rogue: {"sha256": sha(BLOB), "bytes": len(BLOB)}}}))})
        self.assertEqual(self.states(self.cycle(api, reader)), ["pending", "failure"])

    def test_pr_content_a_trailer_and_a_token_never_reach_a_description_or_log_line_unbounded(self):
        evil = "::set-output name=x::" + "y" * 300 + "\n\x1b[31m\x00"
        cases = {"misspelled review line": (Api(prs={225: pr(title=evil, head={"sha": HEAD, "ref": evil}, body="agent-review: " + REVIEW_REF + evil)}), {}),
                 "traversal trailer": (Api(message="feat: x\n\nProject-Metadata: dropbox:/FlowState/Metadata/attempts/../commit.json"), {}),
                 "adapter raising a secret": (Api(), {})}
        for name, (api, changes) in cases.items():
            raising = mock.patch.object(reconcile_runner, "decide", side_effect=KeyError(TOKEN)) if "adapter" in name else contextlib.nullcontext()
            with self.subTest(name=name), raising:
                posted = self.cycle(api, self.reader(**changes))
            text = self.errors.getvalue() + "".join(description for _, description in posted)
            self.assertEqual(("success" in self.states(posted), TOKEN in text, evil in text), (False, False, False))
            self.assertTrue(all(d.isprintable() and len(d) <= 140 for _, d in posted) and all(line.isprintable() and len(line) <= 200 for line in self.errors.getvalue().splitlines()))

    def test_the_adapter_publishes_nothing_and_an_exhausted_head_gets_the_final_failure_and_no_success(self):
        api, issuer, posted = Api(), *issuing(protection())
        publisher = CandidatePublisher(ChangedStatusPublisher(issuer, PublishedRecords(), api), HEAD)
        with mock.patch("scripts.admission_publish.read_spent", return_value=(STATUS_BUDGET, False)):
            admitted = run_candidate(225, api, publisher, self.settings_for(self.reader()), lambda: 150, reconcile_runner.gate(self.install, self.cache))
        self.assertEqual((admitted, posted, f"/compare/{TIP}...{HEAD}" in api.paths, self.cached()["outcome"]), (False, [("failure", EXHAUSTED)], True, "current"))


class MergeScriptTest(unittest.TestCase):
    """`scripts/merge_pr.sh` in a subprocess over the stub `gh` first on `PATH`: the tip the admission success records
    must equal a fresh resolution of the base branch, or no merge runs."""

    def setUp(self):
        self.root = self.enterContext(tempfile.TemporaryDirectory())
        self.bin, self.tmp, self.cwd = [Path(self.root, name) for name in ("bin", "tmp", "cwd")]
        for path in (self.bin, self.tmp, self.cwd):
            path.mkdir()
        self.log = Path(self.root, "gh.log")
        self.trailer = "Project-Metadata: dropbox:/FlowState/Metadata/attempts/wiring22-01/commit.json"
        stub = self.bin / "gh"
        stub.write_text(GH_STUB % sys.executable)
        stub.chmod(0o755)
        # The script under test is a copy beside its own profile: the script reads the admission context from the
        # profile next to itself, so what it reads is planted here, never the repository's.
        scripts = Path(self.root, "scripts")
        scripts.mkdir()
        self.profile = Path(self.root, "factory.toml")
        self.script = scripts / "merge_pr.sh"
        shutil.copy2(ROOT / "scripts/merge_pr.sh", self.script)
        self.plant_profile(CONTEXT)

    def plant_profile(self, context):
        """The scratch profile names `context` as its admission context (the stub answers that name)."""
        self.profile.write_text('[checks]\nadmission_context = "%s"\n' % context)

    def environment(self, status=None, branch=None, head=HEAD, title="feat: wire the merge script", base="next", context=CONTEXT, **faults):
        """The script's environment: the stub first on `PATH`, `GH_REPO` set, `TMPDIR` the empty directory the cleanup
        spec reads back, the PR targeting `base` at `head` with `title`, the admission status `status` (a success
        naming TIP), the branch document `branch` (TIP) and `faults` as further stub variables."""
        return {"PATH": f"{self.bin}:{os.environ['PATH']}", "GH_REPO": "example/flow", "TMPDIR": str(self.tmp), "GH_STUB_LOG": str(self.log),
                "GH_STUB_PR": json.dumps({"state": "OPEN", "isDraft": False, "mergeable": "MERGEABLE", "baseRefName": base, "headRefOid": head, "title": title}),
                "GH_STUB_STATUS": json.dumps(admission_status(("success", TIPPED), context=context) if status is None else status),
                "GH_STUB_BRANCH": json.dumps({"commit": {"sha": TIP}} if branch is None else branch),
                "GH_STUB_COMMIT": json.dumps({"commit": {"message": "feat: wire the merge script\n\n" + self.trailer + "\n"}}), **faults}

    def calls(self):
        """Every stub call so far, as the argv it received."""
        return [json.loads(line) for line in self.log.read_text().splitlines()] if self.log.exists() else []

    def merges(self, calls):
        return [call for call in calls if call[:2] == ["pr", "merge"]]

    def merge(self, *arguments, **fixtures):
        """One run of the script over the stub: (exit code, stdout, stderr, the stub calls)."""
        done = subprocess.run([str(self.script), "--pr", "507", *arguments], cwd=self.cwd, env={**os.environ, **self.environment(**fixtures)},                              capture_output=True, text=True, timeout=60)
        return done.returncode, done.stdout, done.stderr, self.calls()

    def test_a_matching_tip_prints_the_command_on_a_dry_run_and_the_merge_takes_the_subject_and_the_one_trailer(self):
        code, out, err, calls = self.merge("--dry-run")
        self.assertEqual((code, err, calls[-1], self.merges(calls)), (0, "", ["api", "repos/example/flow/branches/next", "--jq", ".commit.sha"], []))
        self.assertEqual(out, "gh pr merge 507 --squash --subject feat:\\ wire\\ the\\ merge\\ script\\ \\(#507\\) --body Project-Metadata:\\ dropbox:/FlowState/Metadata/attempts/wiring22-01/commit.json\n")
        code, out, err, calls = self.merge()
        self.assertEqual((code, out, err), (0, "", ""))
        self.assertEqual(self.merges(calls), [["pr", "merge", "507", "--squash", "--subject", "feat: wire the merge script (#507)", "--body", self.trailer]])
        code, out, err, calls = self.merge("--dry-run", "--base", "release/1.x", base="release/1.x")
        self.assertEqual((code, calls[-1]), (0, ["api", "repos/example/flow/branches/release/1.x", "--jq", ".commit.sha"]))

    def test_the_script_merges_on_the_context_the_profile_names(self):
        """The admission context is the profile's, read from beside the script: a profile naming another context and a
        success under that name merges, and the stub is asked for no other."""
        self.plant_profile("example/merge-admission")
        code, out, err, calls = self.merge("--dry-run", context="example/merge-admission")
        self.assertEqual((code, err, calls[-1]), (0, "", ["api", "repos/example/flow/branches/next", "--jq", ".commit.sha"]))
        code, out, err, calls = self.merge(context="example/merge-admission")
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(self.merges(calls), [["pr", "merge", "507", "--squash", "--subject", "feat: wire the merge script (#507)", "--body", self.trailer]])

    def test_a_missing_profile_is_usage_before_any_call(self):
        """With no profile beside it, or one that is unreadable, malformed or names no usable admission context, the script
        is usage: exit 2, one message naming the profile and the usage line, nothing else on stderr, and it asks `gh` nothing."""
        for planted in (None, "", "[checks]\n", "not toml\n", '[checks]\nadmission_context = ""\n',
                        '[checks]\nadmission_context = "  "\n', '[checks]\nadmission_context = " padded"\n',
                        '[checks]\nadmission_context = 7\n'):
            with self.subTest(profile=planted):
                self.profile.unlink(missing_ok=True)
                if planted is not None:
                    self.profile.write_text(planted)
                code, out, err, calls = self.merge("--dry-run")
                self.assertEqual((code, out, calls), (2, "", []))
                self.assertEqual(len(err.splitlines()), 2, err)  # the one message and the usage line: no traceback
                self.assertIn("factory.toml names no checks.admission_context", err)
                self.assertIn("Usage: scripts/merge_pr.sh", err)
        # A profile that cannot be opened at all is the same usage error, never a crash.
        self.profile.unlink(missing_ok=True)
        self.profile.mkdir()
        code, out, err, calls = self.merge("--dry-run")
        self.assertEqual((code, out, calls), (2, "", []))
        self.assertEqual(len(err.splitlines()), 2, err)

    def test_no_environment_variable_redirects_the_context(self):
        """The context comes from the profile alone: a variable that looks like an override is ignored, in either direction.
        With the profile naming the stub's context and a success under it, a variable naming another context does not
        prevent the merge; with the profile and the status under other names, the same variable naming the stub's
        context does not cause one."""
        overrides = {"ADMISSION_CONTEXT": "flowstate/merge-admission", "MERGE_ADMISSION_CONTEXT": "flowstate/merge-admission",
                     "MERGE_ADMISSION_OVERRIDE": "flowstate/merge-admission", "FLOWSTATE_ADMISSION_CONTEXT": "flowstate/merge-admission"}
        self.plant_profile("example/merge-admission")
        for name, value in overrides.items():
            with self.subTest(variable=name, case="ignored when it names a context nothing posted"):
                code, out, err, calls = self.merge("--dry-run", context="example/merge-admission", **{name: value})
                self.assertEqual((code, err, self.merges(calls)), (0, "", []))
                self.assertEqual(calls[-1], ["api", "repos/example/flow/branches/next", "--jq", ".commit.sha"])
        # The other direction: the profile names one context, the status was posted under another, and a variable names
        # the posted one. The script follows the profile, so it refuses.
        self.plant_profile("example/merge-admission")
        code, out, err, calls = self.merge("--dry-run", ADMISSION_CONTEXT=CONTEXT)
        self.assertNotEqual(code, 0)
        self.assertIn("status example/merge-admission on", err)
        self.assertEqual(self.merges(calls), [])

    def test_a_success_whose_recorded_tip_differs_from_the_fresh_tip_refuses_before_any_merge(self):
        for arguments in ((), ("--dry-run",)):
            with self.subTest(arguments=arguments):
                code, out, err, calls = self.merge(*arguments, branch={"commit": {"sha": MOVED}})
                self.assertNotEqual(code, 0)
                self.assertEqual((self.merges(calls), "tip moved" in err, out), ([], True, ""))

    def test_a_status_with_no_single_line_well_formed_tip_is_refused_before_any_merge(self):
        cases = {"no tip (published before WIRING2.1)": admission_status(("success", SUCCESS)),
                 "no description": admission_status(("success", None)),
                 "39 characters": admission_status(("success", SUCCESS + " (tip " + "a" * 39 + ")")),
                 "41 characters": admission_status(("success", SUCCESS + " (tip " + "a" * 41 + ")")),
                 "upper-case hex": admission_status(("success", SUCCESS + " (tip " + TIP.upper() + ")")),
                 "trailing text": admission_status(("success", TIPPED + " ok")),
                 "tip on a second line": admission_status(("success", SUCCESS + "\n(tip " + TIP + ")")),
                 "text after the tip on a second line": admission_status(("success", TIPPED + "\nmore")),
                 "a superseded success": admission_status(("failure", "reconcile material: WATCHED_PATH_CHANGED"), ("success", TIPPED)),
                 "another source's context": admission_status(("success", TIPPED), context=CONTEXT + "-ci"),
                 "a success without a tip over a success with one": admission_status(("success", SUCCESS), ("success", TIPPED)),
                 "a description ending in a newline": admission_status(("success", TIPPED + "\n"))}
        for name, status in cases.items():
            with self.subTest(name=name):
                code, out, err, calls = self.merge(status=status)
                self.assertNotEqual(code, 0)
                self.assertEqual((self.merges(calls), [c for c in calls if "/branches/" in " ".join(c)], out), ([], [], ""))  # refused before the fresh read

    def test_a_failed_empty_or_malformed_fresh_read_refuses_and_a_failing_merge_exits_non_zero_claiming_nothing(self):
        reads = {"reads " + name: ({"branch": {"commit": {"sha": sha}}}, "is not a 40-character") for name, sha in (("null", None), ("zz", "zz"), ("upper-case hex", TIP.upper()), ("a newline", "\n" + TIP), ("a trailing newline", TIP + "\n"))}
        cases = {"gh fails": ({"GH_STUB_FAIL": "/branches/"}, "cannot read the tip"), "prints nothing": ({"GH_STUB_EMPTY": "/branches/"}, "is not a 40-character"), **reads}
        for name, (fixtures, reason) in cases.items():
            with self.subTest(name=name):
                code, out, err, calls = self.merge("--dry-run", **fixtures)
                self.assertNotEqual(code, 0)
                self.assertEqual((self.merges(calls), reason in err, out), ([], True, ""))
        sha = "not-a-sha-" + "x" * 70 + "tail"
        code, out, err, calls = self.merge("--dry-run", branch={"commit": {"sha": sha}})
        self.assertEqual((code, self.merges(calls), sha[:80] in err, "tail" in err), (1, [], True, False))  # the value's first 80 characters
        code, out, err, calls = self.merge(GH_STUB_MERGE_EXIT="3")
        self.assertEqual((code, "merged" in (out + err).lower()), (3, False))
        self.assertEqual(self.merges(calls), [["pr", "merge", "507", "--squash", "--subject", "feat: wire the merge script (#507)", "--body", self.trailer]])

    def test_an_invalid_base_or_head_is_refused_before_any_api_call_and_shell_metacharacters_run_nothing(self):
        for base in ("--x", "a..b", "a b", "x.lock", "", "a/", "a//b", "next;touch PWNED"):
            with self.subTest(base=base):
                code, out, err, calls = self.merge("--dry-run", "--base", base)
                self.assertEqual((code, calls), (1, []))
        for head in ("zz", "a" * 39, "A" * 40, HEAD + "\nx", HEAD + "\n", "null"):
            with self.subTest(head=head):
                code, out, err, calls = self.merge("--dry-run", head=head)
                self.assertNotEqual(code, 0)
                self.assertEqual([call for call in calls if "api" in call], [])
        evil = "$(touch PWNED)"
        code, out, err, calls = self.merge("--dry-run", status=admission_status(("success", SUCCESS + " (tip " + evil + ")")))
        self.assertEqual((code, self.merges(calls)), (1, []))
        code, out, err, calls = self.merge("--dry-run", title="feat: " + evil)
        self.assertEqual((code, "touch\\ PWNED" in out), (0, True))  # printed %q-quoted, never run
        code, out, err, calls = self.merge(title="feat: " + evil)
        self.assertEqual((code, self.merges(calls)[-1][4:6]), (0, ["--subject", "feat: " + evil + " (#507)"]))
        self.assertFalse(Path(self.cwd, "PWNED").exists())

    def test_sigint_during_the_checks_exits_non_zero_before_the_merge(self):
        for delivery in ("process group", "script alone"):
            with self.subTest(delivery=delivery):
                self.log.unlink(missing_ok=True)
                process = subprocess.Popen([str(self.script), "--pr", "507"], cwd=self.cwd, env={**os.environ, **self.environment(GH_STUB_SLEEP="/branches/")},
                                           stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, start_new_session=True)
                deadline = time.time() + 10  # the branch lookup sleeps a second once its call is logged
                while not any("/branches/" in " ".join(call) for call in self.calls()) and process.poll() is None and time.time() < deadline:
                    time.sleep(0.01)
                (os.killpg if delivery == "process group" else os.kill)(process.pid, signal.SIGINT)
                out, err = process.communicate(timeout=30)
                self.assertNotEqual(process.returncode, 0)
                self.assertEqual((self.merges(self.calls()), out), ([], ""))

    def interrupt(self, path, marker, **fixtures):
        """Run the script and send SIGINT to it alone once a stub has logged a call holding `marker` in `path`, so the signal lands in that call's window: (exit code, stdout, stderr, the gh calls)."""
        path.unlink(missing_ok=True)
        process = subprocess.Popen([str(self.script), "--pr", "507"], cwd=self.cwd, env={**os.environ, **self.environment(**fixtures)},
                                   stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, start_new_session=True)
        deadline = time.time() + 10  # the delayed stub call sleeps a second once it is logged
        while marker not in (path.read_text() if path.exists() else "") and process.poll() is None and time.time() < deadline:
            time.sleep(0.01)
        if process.poll() is None:  # a process that left the window without the marker fails the assertions below
            os.kill(process.pid, signal.SIGINT)
        out, err = process.communicate(timeout=30)
        return process.returncode, out, err, self.calls()

    def test_sigint_to_the_script_alone_while_a_foreground_check_survives_it_exits_non_zero_before_the_merge(self):
        grep, seen = self.bin / "grep", Path(self.root, "grep.log")
        grep.write_text(GREP_STUB % (sys.executable, shutil.which("grep")))
        grep.chmod(0o755)
        code, out, err, calls = self.interrupt(seen, "(feat|fix|docs", GREP_STUB_SLEEP="(feat|fix|docs", GREP_STUB_LOG=str(seen))
        self.assertEqual((code, "interrupted" in err, self.merges(calls), out), (1, True, [], ""))

    def test_a_sigint_the_merge_command_survives_completes_the_merge_and_is_not_reported_as_an_interrupt(self):
        code, out, err, calls = self.interrupt(self.log, '"merge"', GH_STUB_SLEEP="pr merge")
        self.assertEqual((code, out, err, self.merges(calls)), (0, "", "", [["pr", "merge", "507", "--squash", "--subject", "feat: wire the merge script (#507)", "--body", self.trailer]]))

    def make_merge(self, *variables, **fixtures):
        """One `make merge-pr` in the repository, the stub `gh` and a logging `bash` first on `PATH` under an empty HOME: (exit code, stdout, stderr, the script's argv, the gh calls)."""
        bash, argv = self.bin / "bash", Path(self.root, "bash.log")
        bash.write_text(BASH_STUB % (sys.executable, shutil.which("bash")))
        bash.chmod(0o755)
        argv.unlink(missing_ok=True)
        home = Path(self.root, "home")
        home.mkdir(exist_ok=True)
        # A sub-make prints "Leaving directory" as its last stdout line (CI runs the suite through make
        # check-reconciliation), so the inner make must not print directory changes and must not inherit the
        # outer make's flags.
        env = {k: v for k, v in os.environ.items() if k not in ("MAKELEVEL", "MAKEFLAGS", "MFLAGS")}
        done = subprocess.run(["make", "--no-print-directory", "merge-pr", "PR=507", *variables], cwd=ROOT, capture_output=True, text=True, timeout=60,
                              env={**env, **self.environment(BASH_STUB_LOG=str(argv), **fixtures), "HOME": str(home)})
        script = json.loads(argv.read_text()) if argv.exists() else []  # make runs the script once
        return done.returncode, done.stdout, done.stderr, script, self.calls()

    def test_make_merge_pr_reads_the_repository_profile_so_a_status_under_another_context_refuses_at_step_two(self):
        """`make merge-pr` runs the repository's script, which reads the repository's profile: the stub must answer the
        context that profile names. A success under another context is refused at step two of the script (its admission
        check) and nowhere earlier, which pins that the repository's profile is what names the context."""
        profile = tomllib.loads((ROOT / "factory.toml").read_text())
        context = profile["checks"]["admission_context"]
        self.assertEqual(context, CONTEXT)  # the rig's context is the profile's: they change together (FP12), never one alone
        code, out, err, script, calls = self.make_merge("DRY_RUN=1", status=admission_status(("success", TIPPED), context=context + "-other"))
        self.assertNotEqual(code, 0)  # the script's 1, which make reports as its own error
        self.assertEqual(script, ["scripts/merge_pr.sh", "--pr", "507", "--dry-run"])
        self.assertIn("status %s on" % context, err)
        self.assertIn("is 'ABSENT', expected SUCCESS", err)
        self.assertEqual([call for call in calls if "/branches/" in " ".join(call)], [])  # refused before the fresh read
        self.assertEqual([call for call in calls if call[0] == "pr" and call[1] == "merge"], [])
        code, out, err, script, calls = self.make_merge("DRY_RUN=1")
        self.assertEqual((code, "usage" in err.lower()), (0, False))

    def test_make_merge_pr_with_base_unset_sends_no_base_flag_so_the_script_applies_its_default(self):
        cases = (("DRY_RUN=1",), "next", ["--pr", "507", "--dry-run"]), (("DRY_RUN=1", "BASE=release/1.x"), "release/1.x", ["--pr", "507", "--base", "release/1.x", "--dry-run"])
        for variables, base, arguments in cases:
            with self.subTest(variables=variables):
                self.log.unlink(missing_ok=True)
                code, out, err, script, calls = self.make_merge(*variables, base=base)
                self.assertEqual((code, "usage" in err.lower(), script), (0, False, ["scripts/merge_pr.sh", *arguments]))
                self.assertEqual((calls[0][:2], calls[-1], self.merges(calls)), (["pr", "view"], ["api", "repos/example/flow/branches/" + base, "--jq", ".commit.sha"], []))
                # The dry-run print is pinned by substance, not by exact bytes: CI runs this suite through
                # make, and quoting or directory lines may differ; the argv above is the pin for the defect.
                self.assertTrue(out.rstrip("\n").splitlines()[-1].startswith("gh pr merge 507 --squash --subject "),
                                "make output tail was: %r" % out[-160:])
                plain = out.replace("\\", "")  # the print escapes per the shell's %q dialect
                self.assertIn("(#507)", plain)
                self.assertIn("Project-Metadata:", plain)
                self.assertIn("dropbox:/FlowState/Metadata/attempts/wiring22-01/commit.json", out)

    def test_the_script_leaves_no_temporary_file(self):
        self.merge("--dry-run")
        self.merge(branch={"commit": {"sha": MOVED}})
        self.assertEqual((sorted(p.name for p in self.tmp.iterdir()), sorted(p.name for p in self.cwd.iterdir())), ([], []))


class SourceTest(unittest.TestCase):
    def test_the_module_imports_only_what_the_runner_package_holds_and_no_publisher(self):
        source = (ROOT / "scripts/reconcile_runner.py").read_text()
        self.assertEqual(closure_failures({"scripts/reconcile_runner.py": source}, package()), [])
        self.assertNotRegex(source, r"status_issuer|admission_publish|\.status\(")


if __name__ == "__main__":
    unittest.main()
