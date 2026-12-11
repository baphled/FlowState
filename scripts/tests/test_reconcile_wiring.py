"""Owning tests for scripts/reconcile_wiring.py: the packet binding helper, its command line, its import closure and the
pre-push hook's gate call it binds (WIRING1.2)."""
import contextlib
import io
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock
from scripts.admission_metadata import AdmissionError
from scripts.admission_tip import closure_failures
from scripts.base_checkers import GATE_FILES
from scripts import reconcile_wiring as wiring
from scripts.reconcile_config import ReconcileError
from scripts.reconcile_wiring import UNBOUND, main, packet_id

ROOT = Path(__file__).resolve().parents[2]
SHA, ATTEMPT = "0f" * 20, "dropbox:/FlowState/Metadata/attempts/2026-12-02-sdlc-wiring11/"
ADMISSION, LOAD, TOKEN = ATTEMPT + "admission.json", "PLAN-SDLC-001/LOAD1.1", "zzk9vV7vQq2R7pX4hT1wY8uI3oP6nB5c"
KIB, LONG = 128 * 1024, "PLAN-SDLC-001/LOAD1."  # the grammar admits any number of digits: the 64-character bound is the helper's own
REAL_IDS = {"bound": LOAD, "dotted": "PLAN-SDLC-001/WIRING1.2", "two digits": "PLAN-SDLC-001/RELEASE10", "lettered": "PLAN-SDLC-001/R1a"}
BAD_IDS = {"leading dash": "--x", "space": "A1 B", "newline": "A1\nB", "nul": "A1\x00B", "shell": "A1;touch PWNED",
           "empty": "", "65 characters": LONG + "1" * 45, "bare heading": "LOAD1.1", "review heading": "R1a",
           "lower-case heading": "PLAN-SDLC-001/load1.1", "malformed plan id": "PLAN-sdlc-001/LOAD1.1",
           "trailing newline": LOAD + "\n", "padded": " " + LOAD}


def admission(packet_id=LOAD, **extra):
    return json.dumps(dict({"record_type": "flowstate-project-metadata-v1", "packet_id": packet_id}, **extra)).encode()


def store_under(dropbox, reference, value):
    path = Path(str(dropbox) + reference.removeprefix("dropbox:"))  # concatenated: never an absolute path
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(value)


def padded(value, size):
    return b"{" + b" " * (size - len(value)) + value[1:]  # still the same JSON object, grown to exactly `size` bytes


BAD_RECORDS = {"missing": AdmissionError("Dropbox file missing, unreadable or behind a symlink: " + ADMISSION),
               "unreadable": PermissionError(13, "down"), "other reader error": ReconcileError("down"),
               "not bytes": admission().decode(), "oversized": padded(admission(), KIB + 1), "array": b"[1]", "null": b"null",
               "invalid JSON": b"{", "not UTF-8": b"\xff", "no packet_id": b'{"record_type": "x"}',
               "integer packet_id": b'{"packet_id": 1}', "list packet_id": b'{"packet_id": ["x"]}'}


def message(*references):
    return "feat: bind\n\n" + "".join("Project-Metadata: " + reference + "\n" for reference in references)


class Reader:
    """A Dropbox reader over reference to bytes, or to the exception the read raises; `default` answers every other reference."""

    def __init__(self, files=None, default=None):
        self.files, self.default, self.reads = files or {}, default, []

    def __call__(self, reference):
        self.reads.append(reference)
        value = self.files.get(reference, self.default)
        if isinstance(value, Exception):
            raise value
        return value


def invoke(*arguments, files=None, bind=None, sync=None):
    """Run `main` in this process with `GitSource`, `_sync_root` and optionally `packet_id` replaced: (exit, stdout, stderr, both mocks)."""
    source = mock.Mock()
    source.return_value.commit_message.return_value = message(ADMISSION)
    sync = mock.Mock(return_value=Reader(files)) if sync is None else sync
    out, err = io.StringIO(), io.StringIO()
    with mock.patch.object(wiring, "GitSource", source), mock.patch.object(wiring, "_sync_root", sync), \
            bind and mock.patch.object(wiring, "packet_id", bind) or contextlib.nullcontext(), \
            contextlib.redirect_stdout(out) as out, contextlib.redirect_stderr(err) as err:
        code = main(list(arguments))
    return code, out.getvalue(), err.getvalue(), source, sync


class BindingTest(unittest.TestCase):
    """`packet_id(message, read)`: one bounded read through the trailer, or `unbound`."""

    def test_one_valid_trailer_whose_record_names_a_real_packet_id_yields_it_after_one_read(self):
        for name, value in REAL_IDS.items():
            with self.subTest(name=name):
                read = Reader({ADMISSION: admission(value)})
                self.assertEqual((packet_id(message(ADMISSION), read), read.reads), (value, [ADMISSION]))

    def test_no_doubled_or_traversing_trailer_reaches_a_permissive_reader(self):
        cases = {"no trailer": message(), "two trailers": message(ADMISSION, ADMISSION),
                 "parent component": message(ATTEMPT + "../admission.json"),
                 "second dropbox:": message(ATTEMPT + "dropbox:/FlowState/Metadata/attempts/x/y.json")}
        for name, text in cases.items():
            with self.subTest(name=name):
                read = Reader(default=admission())
                self.assertEqual((packet_id(text, read), read.reads), (UNBOUND, []))

    def test_a_missing_unreadable_oversized_or_malformed_record_is_unbound_after_its_one_read(self):
        for name, value in BAD_RECORDS.items():
            with self.subTest(name=name):
                read = Reader({ADMISSION: value})
                self.assertEqual((packet_id(message(ADMISSION), read), read.reads), (UNBOUND, [ADMISSION]))

    def test_a_record_at_exactly_128_kib_naming_an_id_of_exactly_64_characters_binds(self):
        exact = padded(admission(LONG + "1" * 44), KIB)
        read = Reader({ADMISSION: exact})
        self.assertEqual((len(exact), packet_id(message(ADMISSION), read)), (KIB, LONG + "1" * 44))

    def test_an_id_no_argument_parser_or_the_gate_could_misread_is_unbound(self):
        for name, value in BAD_IDS.items():
            with self.subTest(name=name):
                self.assertEqual(packet_id(message(ADMISSION), Reader({ADMISSION: admission(value)})), UNBOUND)


class CommandLineTest(unittest.TestCase):
    """`main` in this process: exactly one line on stdout, usage on stderr, nothing else."""

    def test_a_commit_argument_that_is_not_a_full_lowercase_sha_is_usage_before_any_git_call(self):
        cases = {"--help": ["--help"], "a ref": ["HEAD"], "39 hex": ["a" * 39], "upper hex": ["A" * 40], "none": [], "two": [SHA, SHA], "dash": ["-" + SHA]}
        for name, arguments in cases.items():
            with self.subTest(name=name):
                code, out, err, source, sync = invoke(*arguments)
                self.assertEqual((code, out, "usage" in err), (2, "", True))
                source.assert_not_called()
                sync.assert_not_called()

    def test_the_command_line_binds_through_packet_id_alone_with_the_commit_message_and_one_reader(self):
        bind = mock.Mock(return_value="SENTINEL")
        code, out, err, source, sync = invoke(SHA, files={ADMISSION: admission()}, bind=bind)
        self.assertEqual((code, out, err, bind.call_args, sync.call_count, source.return_value.commit_message.call_args),
                         (0, "SENTINEL\n", "", mock.call(message(ADMISSION), sync.return_value), 1, mock.call(SHA)))
        self.assertEqual(invoke(SHA, files={ADMISSION: admission()})[:3], (0, LOAD + "\n", ""))

    def test_an_unbindable_record_prints_exactly_unbound(self):
        for name, value in BAD_IDS.items():
            with self.subTest(name=name):
                code, out, err, _, _ = invoke(SHA, files={ADMISSION: admission(value)})
                self.assertEqual((code, out, err), (0, "unbound\n", ""))

    def test_no_record_content_reader_error_or_token_reaches_the_output(self):
        cases = {"bound record": admission(LOAD, note=TOKEN), "reader error naming it": AdmissionError("down " + TOKEN),
                 "oversized record holding it": padded(admission(LOAD, note=TOKEN), KIB + 1)}
        for name, value in cases.items():
            with self.subTest(name=name):
                code, out, err, _, _ = invoke(SHA, files={ADMISSION: value})
                self.assertEqual((TOKEN in out + err, err, out.count("\n")), (False, "", 1))


class EntryTest(unittest.TestCase):
    """The real `python -B -m scripts.reconcile_wiring` from a checkout, under a private home and an owner-private tree."""

    def setUp(self):
        self.root = self.enterContext(tempfile.TemporaryDirectory())
        self.home, self.work, self.dropbox = [os.path.join(self.root, name) for name in ("home", "work", "dropbox")]
        self.private = Path(self.home, ".config/flowstate/admission.json")
        self.private.parent.mkdir(parents=True)
        self.private.write_text(json.dumps({"dropbox_local_path": self.dropbox}))
        os.mkdir(self.dropbox, 0o700)
        os.chmod(self.dropbox, 0o700)
        os.mkdir(self.work)
        self.git("init", "-q", self.work)
        self.head, self.plain = self.commit("candidate\n\nProject-Metadata: " + ADMISSION), self.commit("feat: no trailer")

    def git(self, *arguments):
        ident = {"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t"}
        done = subprocess.run(("git", "-C", self.work, "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", *arguments),
                              check=True, capture_output=True, text=True, env=dict(os.environ, **ident))
        return done.stdout.strip()

    def commit(self, text):
        self.git("commit", "--allow-empty", "-m", text)
        return self.git("rev-parse", "HEAD")

    def store(self, reference, value):
        store_under(self.dropbox, reference, value)

    def command(self, *arguments, stubs=None):
        env = {"HOME": self.home, "PATH": (stubs + os.pathsep if stubs else "") + os.environ["PATH"], "PYTHONPATH": str(ROOT), "TMPDIR": self.root}
        return subprocess.run([sys.executable, "-B", "-m", "scripts.reconcile_wiring", *arguments],
                              cwd=self.work, env=env, capture_output=True, text=True)

    def test_a_bound_head_prints_its_id_and_an_unbound_head_prints_unbound(self):
        self.store(ADMISSION, admission(LOAD, note=TOKEN))
        bound, plain = self.command(self.head), self.command(self.plain)
        self.assertEqual((bound.returncode, bound.stdout, TOKEN in bound.stdout + bound.stderr), (0, LOAD + "\n", False))
        self.assertEqual((plain.returncode, plain.stdout, plain.stderr), (0, "unbound\n", ""))

    def test_a_record_missing_or_behind_a_symlink_is_unbound_through_the_private_reader(self):
        real = Path(self.root, "real.json")
        real.write_bytes(admission())
        for name in ("missing", "symlinked"):
            with self.subTest(name=name):
                if name == "symlinked":
                    link = Path(self.dropbox + ADMISSION.removeprefix("dropbox:"))
                    link.parent.mkdir(parents=True, exist_ok=True)
                    os.symlink(real, link)
                done = self.command(self.head)
                self.assertEqual((done.returncode, done.stdout, done.stderr), (0, "unbound\n", ""))

    def test_a_malformed_commit_argument_exits_2_before_any_git_call(self):
        stubs, marker = Path(self.root, "stubs"), Path(self.root, "git-was-run")
        stubs.mkdir()
        (stubs / "git").write_text('#!/bin/sh\ntouch "' + str(marker) + '"\nexit 1\n')
        os.chmod(stubs / "git", 0o755)
        for name, argument in {"--help": "--help", "a ref": "HEAD", "39 hex": "a" * 39, "upper hex": "A" * 40}.items():
            with self.subTest(name=name):
                done = self.command(argument, stubs=str(stubs))
                self.assertEqual((done.returncode, done.stdout, "usage" in done.stderr, marker.exists()), (2, "", True, False))

    def test_no_private_setting_or_no_such_commit_is_unbound_and_still_one_line(self):
        self.private.write_text("{}")
        done = self.command(self.head)
        self.assertEqual((done.returncode, done.stdout, done.stderr), (0, "unbound\n", ""))
        self.private.write_text(json.dumps({"dropbox_local_path": self.dropbox}))
        self.store(ADMISSION, admission())
        done = self.command("e" * 40)
        self.assertEqual((done.returncode, done.stdout, done.stderr), (0, "unbound\n", ""))


class SourceTest(unittest.TestCase):
    def test_the_module_imports_only_what_the_runner_package_holds(self):
        self.assertEqual(closure_failures({"scripts/reconcile_wiring.py": (ROOT / "scripts/reconcile_wiring.py").read_text()}, GATE_FILES), [])
