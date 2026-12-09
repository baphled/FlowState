"""Owning tests for scripts/reconcile_plan_commands.py: the three verbs as the factory's signer runs them."""
import hashlib
import importlib.util
import io
import json
import os
import subprocess
import sys
import tempfile
import tomllib
import unittest
from pathlib import Path
from unittest import mock
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from cryptography.hazmat.primitives.serialization import Encoding, PublicFormat
from scripts.admission_metadata import AdmissionError
from scripts.reconcile_config import ReconcileError
from scripts.reconcile_disposition import TOPICS
from scripts.review_signature import canonical_payload

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / "scripts" / "reconcile_plan_commands.py"
PREFIX = "## 9. "
PLAN = "PLAN-TEST-001"
PLAN_BYTES = (
    "---\nid: PLAN-TEST-001\n---\n\n## 1. Objective\n\n### Z9 — Outside the packet section\n\n"
    "## 9. Delivery packets\n\n### B2 — Second\n\n### A1 — First\n\n```text\n### A2 — In a backtick fence\n```\n\n"
    "~~~text\n### A4 — In a tilde fence\n~~~\n\n### A1 — Repeated\n\n## 10. Verification\n\n### A3 — After\n"
).encode()
IDS = [PLAN, PLAN + "/A1", PLAN + "/B2"]
PLAN_REF = "dropbox:/FlowState/Knowledge/Plans/PLAN-TEST-001-r1-commands.md"
STATEMENT = "This packet touches nothing in this area, so there is no behaviour or record for the topic to constrain."
AUTHOR, REVIEWER = "01a217ce-07d3-738b-9863-28a360afef28", "01a21a01-9dc3-7036-8939-65f53321682d"
KEY, OTHER = Ed25519PrivateKey.generate(), Ed25519PrivateKey.generate()


def digest(raw):
    return hashlib.sha256(raw).hexdigest()


def public(key):
    return key.public_key().public_bytes(Encoding.Raw, PublicFormat.Raw).hex()


def signed(record, key=KEY):
    """The record with an attestation over its canonical payload, as the signer issues it."""
    attestation = {"algorithm": "Ed25519", "key_id": digest(bytes.fromhex(public(key))),
                   "signature": key.sign(canonical_payload(record)).hex()}
    return dict(record, attestation=attestation)


PACKET = {
    "record_type": "flowstate-work-packet-v1", "packet_id": PLAN + "/A1", "title": "First", "plan_ref": PLAN_REF,
    "plan_sha256": digest(PLAN_BYTES), "author_session": AUTHOR, "allowed_paths": ["docs/a.md"], "protected_paths": [],
    "deliverables_new": ["docs/a.md"], "watched": [], "dependencies": [],
    "release_disposition": {topic: {"status": "not-applicable", "statement": STATEMENT} for topic in TOPICS},
}
PACKET_BYTES = json.dumps(PACKET).encode()
RECEIPT = {
    "record_type": "flowstate-plan-approval-v1", "packet_id": PLAN + "/A1",
    "packet_ref": "dropbox:/FlowState/Metadata/attempts/2026-12-09-x/packet.json", "packet_sha256": digest(PACKET_BYTES),
    "plan_ref": PLAN_REF, "plan_sha256": digest(PLAN_BYTES),
    "reviewer": {"actor": "QA-Engineer", "session": REVIEWER, "evidence": "persisted session read-back"},
    "author_session": AUTHOR, "protected_paths_approved": [], "verdict": "ACCEPT", "findings": [],
    "approved_at": "2026-12-09T10:00:00Z", "delivered_commit": "",
}
RECEIPT_BYTES = json.dumps(signed(RECEIPT)).encode()


def run(*args, stdin=b"", code=None):
    """The command as the signer runs it: isolated, no bytecode, cwd the checkout, PATH and LC_ALL only."""
    env = {"PATH": os.environ.get("PATH", ""), "LC_ALL": "C.UTF-8"}
    argv = [sys.executable, "-I", "-B", *(["-c", code] if code else [str(SCRIPT)]), *args]
    return subprocess.run(argv, input=stdin, capture_output=True, cwd=ROOT, env=env, timeout=60, check=False)


def stderr_lines(done):
    return [line for line in done.stderr.decode().splitlines() if line.strip()]


def wrapped(prelude):
    """Child code that runs `prelude`, then the script as `__main__` with the child's own arguments."""
    return ("import runpy, sys\nsys.path.insert(0, %r)\n%s\nsys.argv = [%r] + sys.argv[1:]\n"
            "runpy.run_path(%r, run_name='__main__')" % (str(ROOT), prelude, str(SCRIPT), str(SCRIPT)))


class Refused:
    """Mixin: a refusal is exit 1, exactly one non-blank stderr line and empty stdout."""

    def assertRefused(self, done, text=""):
        self.assertEqual((done.returncode, done.stdout), (1, b""))
        self.assertEqual(len(stderr_lines(done)), 1)
        self.assertIn(text, done.stderr.decode())


class PacketIdsTest(Refused, unittest.TestCase):
    def test_lists_the_plan_id_and_unfenced_section_packets_sorted(self):
        done = run("packet-ids", PREFIX, stdin=PLAN_BYTES)
        self.assertEqual((done.returncode, json.loads(done.stdout)), (0, {"packet_ids": IDS}))

    def test_stdout_is_one_object_and_stderr_is_empty(self):
        done = run("packet-ids", PREFIX, stdin=PLAN_BYTES)
        self.assertEqual((done.stdout.decode().count("\n"), done.stderr), (0, b""))

    def test_another_prefix_selects_another_section(self):
        done = run("packet-ids", "## 10. ", stdin=PLAN_BYTES)
        self.assertEqual(json.loads(done.stdout)["packet_ids"], [PLAN, PLAN + "/A3"])

    def test_takes_the_first_id_line_anywhere_in_the_text(self):
        done = run("packet-ids", PREFIX, stdin=b"intro\nid: PLAN-AB-123\n## 9. P\n### A1 \xe2\x80\x94 x\nid: PLAN-ZZ-999\n")
        self.assertEqual(json.loads(done.stdout)["packet_ids"], ["PLAN-AB-123", "PLAN-AB-123/A1"])

    def test_no_id_line_is_refused(self):
        self.assertRefused(run("packet-ids", PREFIX, stdin=b"## 9. P\n### A1 \xe2\x80\x94 x\n"), "id")

    def test_unclosed_fence_is_refused(self):
        self.assertRefused(run("packet-ids", PREFIX, stdin=PLAN_BYTES + b"```text\n"), "fence")

    def test_bytes_that_are_not_utf8_are_refused(self):
        self.assertRefused(run("packet-ids", PREFIX, stdin=b"id: PLAN-TEST-001\n\xff\xfe\n"), "UTF-8")

    def test_input_over_the_bound_is_refused(self):
        self.assertRefused(run("packet-ids", PREFIX, stdin=PLAN_BYTES + b"x" * (1024 * 1024)), "over")

    def test_empty_input_is_refused(self):
        self.assertRefused(run("packet-ids", PREFIX))


class LoadPacketTest(Refused, unittest.TestCase):
    def test_prints_the_loaded_record(self):
        done = run("load-packet", json.dumps(IDS), stdin=PACKET_BYTES)
        self.assertEqual((done.returncode, json.loads(done.stdout)), (0, {"packet": PACKET}))

    def test_a_bad_record_passes_the_loader_message_through(self):
        done = run("load-packet", json.dumps(IDS), stdin=json.dumps(dict(PACKET, title="")).encode())
        self.assertRefused(done, "work-packet record title is invalid")

    def test_an_id_not_in_the_list_is_refused(self):
        self.assertRefused(run("load-packet", json.dumps([PLAN]), stdin=PACKET_BYTES), "packet_id")

    def test_ids_that_are_not_a_json_list_of_strings_are_refused(self):
        for bad in ("not json", '{"a": 1}', "[1, 2]", "null"):
            with self.subTest(bad=bad):
                self.assertRefused(run("load-packet", bad, stdin=PACKET_BYTES), "JSON list of strings")


class CheckApprovalTest(Refused, unittest.TestCase):
    def test_prints_the_key_id_of_a_valid_receipt(self):
        done = run("check-approval", json.dumps(IDS), public(KEY), stdin=RECEIPT_BYTES)
        self.assertEqual((done.returncode, json.loads(done.stdout)), (0, {"key_id": digest(bytes.fromhex(public(KEY)))}))

    def test_a_tampered_signature_is_refused(self):
        receipt = signed(RECEIPT)
        receipt["attestation"]["signature"] = "0" * 128
        done = run("check-approval", json.dumps(IDS), public(KEY), stdin=json.dumps(receipt).encode())
        self.assertRefused(done, "authentication failed")

    def test_a_tampered_field_is_refused(self):
        receipt = signed(RECEIPT)
        receipt["verdict"] = "REJECT"
        done = run("check-approval", json.dumps(IDS), public(KEY), stdin=json.dumps(receipt).encode())
        self.assertRefused(done, "authentication failed")

    def test_a_wrong_key_is_refused(self):
        self.assertRefused(run("check-approval", json.dumps(IDS), public(OTHER), stdin=RECEIPT_BYTES), "mismatch")

    def test_a_malformed_key_is_refused(self):
        self.assertRefused(run("check-approval", json.dumps(IDS), "zz", stdin=RECEIPT_BYTES), "public verification key")

    def test_an_id_not_in_the_list_is_refused(self):
        self.assertRefused(run("check-approval", json.dumps([PLAN]), public(KEY), stdin=RECEIPT_BYTES), "packet_id")

    def test_ids_that_are_not_a_json_list_of_strings_are_refused(self):
        self.assertRefused(run("check-approval", "[1]", public(KEY), stdin=RECEIPT_BYTES), "JSON list of strings")


class UsageTest(unittest.TestCase):
    def test_wrong_use_exits_two_with_one_usage_line(self):
        for args in ((), ("frobnicate",), ("packet-ids",), ("load-packet",), ("check-approval", "[]"), ("packet-ids", "a", "b")):
            with self.subTest(args=args):
                done = run(*args, stdin=PLAN_BYTES)
                self.assertEqual((done.returncode, done.stdout, len(stderr_lines(done))), (2, b"", 1))
                self.assertTrue(stderr_lines(done)[0].startswith("usage:"))


class FailureTest(Refused, unittest.TestCase):
    def test_a_loader_that_raises_after_decoding_leaves_stdout_empty(self):
        module = load_module()
        out, err = io.StringIO(), io.StringIO()
        with mock.patch("scripts.reconcile_records.load_packet", side_effect=ReconcileError("late failure")):
            code = module.main(["load-packet", json.dumps(IDS)], io.BytesIO(PACKET_BYTES), out, err)
        self.assertEqual((code, out.getvalue(), err.getvalue()), (1, "", "late failure\n"))

    def test_a_multiline_loader_message_is_one_line(self):
        module = load_module()
        out, err = io.StringIO(), io.StringIO()
        with mock.patch("scripts.reconcile_records.load_packet", side_effect=AdmissionError("one\ntwo")):
            module.main(["load-packet", json.dumps(IDS)], io.BytesIO(PACKET_BYTES), out, err)
        self.assertEqual(err.getvalue(), "one two\n")

    def test_an_unexpected_error_exits_non_zero_and_names_the_exception(self):
        code = wrapped("import scripts.reconcile_records as r\n"
                       "r.load_packet = lambda raw, ids: (_ for _ in ()).throw(RuntimeError('boom'))")
        done = run("load-packet", json.dumps(IDS), stdin=PACKET_BYTES, code=code)
        self.assertEqual((done.returncode, done.stdout, stderr_lines(done)[-1]), (1, b"", "RuntimeError: boom"))

    def test_packet_ids_needs_no_cryptography(self):
        done = run("packet-ids", PREFIX, stdin=PLAN_BYTES, code=wrapped("sys.modules['cryptography'] = None"))
        self.assertEqual((done.returncode, json.loads(done.stdout)), (0, {"packet_ids": IDS}))

    def test_check_approval_without_cryptography_ends_on_the_import_error(self):
        done = run("check-approval", json.dumps(IDS), public(KEY), stdin=RECEIPT_BYTES,
                   code=wrapped("sys.modules['cryptography'] = None"))
        self.assertEqual((done.returncode, done.stdout), (1, b""))
        self.assertIn("ModuleNotFoundError", stderr_lines(done)[-1])
        self.assertIn("cryptography", stderr_lines(done)[-1])


def load_module():
    spec = importlib.util.spec_from_file_location("plan_commands_under_test", SCRIPT)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def outside(code):
    """Child code that runs the command in-process then prints the top-level modules it loaded (not the ones the interpreter
    started with: a CI runner's sitecustomize and friends) that are neither standard library
    (by `sys.stdlib_module_names`, not by directory: site-packages can sit under the stdlib directory) nor in the checkout."""
    return ("import json, sys, io\nsys.path.insert(0, %r)\nstarted = set(sys.modules)\n%s\n"
            "root = %r\nfound = set()\n"
            "for name, mod in list(sys.modules.items()):\n    top = name.split('.')[0]\n"
            "    path = getattr(mod, '__file__', None)\n"
            "    if name in started or top in sys.stdlib_module_names or not path or path.startswith(root):\n        continue\n"
            "    found.add(top)\n"
            "print(json.dumps(sorted(found)))" % (str(ROOT), code, str(ROOT)))


class IsolationTest(unittest.TestCase):
    ALLOWED = {"cryptography", "_cffi_backend"}

    def test_third_party_imports_are_only_cryptography_and_its_backend(self):
        call = ("import scripts.reconcile_plan_commands as m\nsys.stdin = io.TextIOWrapper(io.BytesIO(%r))\n"
                "m.main(['check-approval', %r, %r], io.BytesIO(%r), io.StringIO(), io.StringIO())"
                % (RECEIPT_BYTES, json.dumps(IDS), public(KEY), RECEIPT_BYTES))
        listing = json.loads(run(code=outside(call)).stdout)
        self.assertEqual(set(listing) - self.ALLOWED, set())
        self.assertIn("cryptography", listing)

    def test_importing_the_module_adds_nothing_to_the_path_and_starts_no_process(self):
        before = list(sys.path)
        with mock.patch("subprocess.Popen") as popen:
            load_module()
        self.assertEqual((sys.path, popen.called), (before, False))

    def test_the_command_finds_its_modules_without_the_working_directory_on_the_path(self):
        env = {"PATH": os.environ.get("PATH", ""), "LC_ALL": "C.UTF-8"}
        done = subprocess.run([sys.executable, "-I", "-B", str(SCRIPT), "load-packet", json.dumps(IDS)], input=PACKET_BYTES,
                              capture_output=True, cwd=tempfile.gettempdir(), env=env, timeout=60, check=False)
        self.assertEqual(json.loads(done.stdout), {"packet": PACKET})


class ProfileTest(unittest.TestCase):
    """The repository's factory.toml names this script for the three commands."""

    @classmethod
    def setUpClass(cls):
        cls.profile = tomllib.loads((ROOT / "factory.toml").read_text(encoding="utf-8"))

    def test_the_three_keys_name_the_script_and_their_verbs(self):
        source = self.profile["source"]
        script = "scripts/reconcile_plan_commands.py"
        self.assertEqual((source["packet_ids"][:2], source["load_packet"], source["check_approval"]),
                         ([script, "packet-ids"], [script, "load-packet"], [script, "check-approval"]))

    def test_the_packet_ids_prefix_equals_the_packets_heading(self):
        self.assertEqual(self.profile["source"]["packet_ids"][2:], [self.profile["evidence"]["packets_heading"]])

    def test_the_script_the_keys_name_exists(self):
        self.assertTrue((ROOT / self.profile["source"]["packet_ids"][0]).is_file())


if __name__ == "__main__":
    unittest.main()
