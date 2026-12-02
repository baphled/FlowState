"""Owning tests for scripts/reconcile_wiring.py: the packet binding helper, its command line, its import closure and the
pre-push hook's gate call it binds (WIRING1.2)."""
import contextlib
import io
import json
import os
import shutil
import signal
import subprocess
import sys
import tempfile
import time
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


HOOK, ZERO, TOKENS = ROOT / ".githooks/pre-push", "0" * 40, ("GH_TOKEN", "GITHUB_TOKEN")
DASH, SHELL = ATTEMPT + "dash.json", ATTEMPT + "shell.json"
STUBS = {
    # Every python call succeeds except the two gate commands: the real binding helper runs from this checkout under the
    # rig's private home, and `run-gate` records its argv and environment, drains stdin, sleeps when asked to and exits
    # as GATE_EXIT says; `unbound` blocks like the real gate. `make` records its environment too; `gh` is the login.
    "python3": '''#!/bin/sh
case "$2 $3" in "-m scripts.reconcile_wiring")
  if [ -n "${RIG_PACKET:-}" ]; then echo "$RIG_PACKET"; exit 0; fi  # a helper that misbehaves
  HOME="$RIG_HOME" PYTHONPATH="$RIG_SOURCE" exec "$RIG_PY" "$@" ;; esac
case "$2 $3" in "scripts/base_checkers.py run-gate")
  { echo "GATE $*"; env; echo END; } >> "$LOG"
  cat > /dev/null
  if [ -n "${GATE_SLEEP:-}" ]; then touch "$LOG.started"; sleep "$GATE_SLEEP"; fi
  if [ -n "${GATE_EXIT:-}" ]; then echo "FAIL: cannot use the base checkers: the live target did not resolve" >&2; exit "$GATE_EXIT"; fi
  case "$*" in *"--packet unbound"*) echo "reconcile pre-push blocked: no valid approval" >&2; exit 1 ;; esac
  exit 0 ;;
esac
exit 0
''',
    "make": '#!/bin/sh\n{ echo "MAKE $*"; env; echo END; } >> "$LOG"\nexit "${FAILURE:-0}"\n',
    "gh": '#!/bin/sh\n[ -z "${GH_FAIL:-}" ] || exit 1\necho "${GH_STUB_TOKEN:-stub-gh-token}"\n',
}


class HookRig:
    """The real hook in a checkout whose origin is a local bare remote: the real `scripts.reconcile_wiring` runs under a
    private home with an owner-private Dropbox tree, and stubs first on PATH serve gh, make and every python call."""

    def __init__(self, test):
        self.root = Path(test.enterContext(tempfile.TemporaryDirectory()))
        self.home, self.work, self.bin, self.tmp = [self.root / name for name in ("home", "work", "bin", "tmp")]
        self.dropbox, self.log = self.home / "dropbox", self.root / "log"
        for directory in (self.bin, self.tmp, self.dropbox):
            directory.mkdir(parents=True, mode=0o700)
        self.dropbox.chmod(0o700)
        private = self.home / ".config/flowstate/admission.json"
        private.parent.mkdir(parents=True)
        private.write_text(json.dumps({"dropbox_local_path": str(self.dropbox)}))
        private.chmod(0o600)
        for reference, value in ((ADMISSION, admission(LOAD)), (DASH, admission("--x")), (SHELL, admission("A1;touch PWNED"))):
            store_under(self.dropbox, reference, value)
        remote = self.root / "remote.git"
        self.git("init", "-q", "--bare", "-b", "next", str(remote))
        self.git("clone", "-q", str(remote), str(self.work))
        (self.work / "scripts").mkdir()
        for name in (".env.ci", "scripts/pr_review_budget.py"):
            shutil.copy(ROOT / name, self.work / name)
            self.git("add", name)
        self.git("commit", "-qm", "chore: base")
        self.git("push", "-q", "origin", "next")
        self.base = self.git("rev-parse", "HEAD")
        self.git("checkout", "-q", "-b", "feature/x")
        self.plain = self.commit("feat: no trailer")
        self.dash = self.commit("feat: dash\n\nProject-Metadata: " + DASH)
        self.shell = self.commit("feat: shell\n\nProject-Metadata: " + SHELL)
        self.bound = self.commit("feat: bound\n\nProject-Metadata: " + ADMISSION)
        for name, source in STUBS.items():
            (self.bin / name).write_text(source)
            (self.bin / name).chmod(0o755)

    def git(self, *arguments):
        ident = {"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t"}
        done = subprocess.run(("git", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", *arguments),
                              check=True, capture_output=True, text=True, cwd=self.work if self.work.exists() else self.root,
                              env=dict(os.environ, **ident))
        return done.stdout.strip()

    def commit(self, text):
        self.git("commit", "--allow-empty", "-qm", text)
        return self.git("rev-parse", "HEAD")

    def environment(self, **variables):
        """The hook's environment: stubs first on PATH, the rig's private home and TMPDIR; the caller's tokens never reach it."""
        env = {k: v for k, v in os.environ.items() if k not in TOKENS}
        env.update(PATH=str(self.bin) + os.pathsep + os.environ["PATH"], HOME=str(self.home), TMPDIR=str(self.tmp), LOG=str(self.log),
                   RIG_PY=sys.executable, RIG_HOME=str(self.home), RIG_SOURCE=str(ROOT), REAL_GIT=shutil.which("git"))
        return dict(env, **variables)

    def reset(self):
        for path in (self.log, Path(str(self.log) + ".started")):
            path.unlink(missing_ok=True)

    def push(self, tips, **variables):
        """Run the hook over the tip lines from a fresh log; return the completed process."""
        self.reset()
        return subprocess.run(["/bin/sh", str(HOOK)], input=tips, text=True, cwd=self.work, capture_output=True,
                              env=self.environment(**variables), timeout=120)

    def start(self, tips, **variables):
        """Start the hook over the tip lines in its own session, so a signal reaches the whole group as a terminal's Ctrl-C would."""
        self.reset()
        run = subprocess.Popen(["/bin/sh", str(HOOK)], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                               text=True, cwd=self.work, env=self.environment(**variables), start_new_session=True)
        run.stdin.write(tips)
        run.stdin.close()
        return run

    def calls(self, kind):
        """Every recorded `kind` call of the stubs as (argv, environment)."""
        calls = []
        for block in filter(str.strip, self.log.read_text().split("\nEND\n") if self.log.exists() else []):
            head, *lines = block.splitlines()
            if head.startswith(kind + " "):
                calls.append((head[len(kind) + 1:], dict(line.split("=", 1) for line in lines if "=" in line)))
        return calls

    def packets(self):
        return [argv.split("--packet ")[1].split(" ")[0] for argv, _ in self.calls("GATE")]


class HookGateTest(unittest.TestCase):
    """The hook runs `base_checkers.py run-gate` for each pushed branch tip before admission, with the packet this module
    binds from that tip's own trailer and with the tip's own sha, never HEAD's (WIRING1.2)."""

    def setUp(self):
        self.rig = HookRig(self)

    def line(self, ref, sha):
        return f"{ref} {sha} {ref} {ZERO}\n"

    def makes(self):
        return [argv.split()[0] for argv, _ in self.rig.calls("MAKE")]

    def test_a_bound_tip_passes_the_gate_then_admission_then_the_preflight_and_leaves_no_temporary_file(self):
        done = self.rig.push(self.line("refs/heads/x", self.rig.bound))
        self.assertEqual((done.returncode, "qualified" in done.stdout), (0, True), done.stderr)
        self.assertEqual(self.rig.calls("GATE"), [(f"-B scripts/base_checkers.py run-gate --checkpoint pre-push --packet {LOAD} --candidate {self.rig.bound}", mock.ANY)])
        self.assertEqual((self.makes(), list(self.rig.tmp.iterdir())), (["check-admission-commits", "preflight"], []))

    def test_a_blocked_gate_stops_the_push_before_admission_and_the_preflight_and_cleans_up(self):
        done = self.rig.push(self.line("refs/heads/x", self.rig.plain))
        self.assertEqual((done.returncode, "qualified" in done.stdout), (1, False))
        self.assertIn("reconcile pre-push blocked: no valid approval", done.stderr)  # the gate's own diagnostic passes through
        self.assertIn(f"pre-push: the reconciliation gate stopped refs/heads/x ({self.rig.plain}), exit 1; nothing was pushed", done.stderr)
        self.assertEqual((self.rig.calls("MAKE"), list(self.rig.tmp.iterdir())), ([], []))

    def test_each_tip_is_judged_with_its_own_sha_and_trailer_never_heads_and_one_unapproved_tip_blocks_all(self):
        done = self.rig.push(self.line("refs/heads/x", self.rig.bound) + self.line("refs/heads/other", self.rig.plain))
        self.assertEqual((done.returncode, "qualified" in done.stdout), (1, False))
        gates = [argv for argv, _ in self.rig.calls("GATE")]
        self.assertEqual([argv.split("--candidate ")[1] for argv in gates], [self.rig.bound, self.rig.plain])
        self.assertEqual(self.rig.packets(), [LOAD, "unbound"])
        self.assertEqual(self.makes(), ["check-admission-commits"])

    def test_an_unresolvable_target_exits_2_naming_the_tip_and_a_failed_fetch_stops_before_any_gate(self):
        done = self.rig.push(self.line("refs/heads/x", self.rig.bound), GATE_EXIT="2")
        self.assertEqual((done.returncode, self.rig.calls("MAKE"), list(self.rig.tmp.iterdir())), (2, [], []))
        self.assertIn("FAIL: cannot use the base checkers: the live target did not resolve", done.stderr)
        self.assertIn(f"the reconciliation gate stopped refs/heads/x ({self.rig.bound}), exit 2", done.stderr)
        (self.rig.bin / "git").write_text('#!/bin/sh\ncase "$1" in fetch) exit 1;; esac\nexec "$REAL_GIT" "$@"\n')
        (self.rig.bin / "git").chmod(0o755)
        done = self.rig.push(self.line("refs/heads/x", self.rig.bound))
        self.assertEqual((done.returncode, "cannot refresh next" in done.stderr), (1, True))
        self.assertEqual(self.rig.calls("GATE"), [])

    def test_the_token_reaches_the_gate_command_alone_and_is_never_echoed(self):
        cases = {"gh login": ({}, "stub-gh-token"), "GITHUB_TOKEN": ({"GITHUB_TOKEN": "stub-env-token"}, "stub-env-token"),
                 "GH_TOKEN": ({"GH_TOKEN": "caller-token"}, "caller-token")}
        for name, (variables, token) in cases.items():
            with self.subTest(name=name):
                done = self.rig.push(self.line("refs/heads/x", self.rig.bound), **variables)
                self.assertEqual(done.returncode, 0, done.stderr)
                gate, = self.rig.calls("GATE")
                self.assertEqual((token in gate[0], gate[1].get("GH_TOKEN")), (False, token))
                self.assertNotIn(token, done.stdout + done.stderr)
                self.assertEqual(["GH_TOKEN" in env for _, env in self.rig.calls("MAKE")], [name == "GH_TOKEN"] * 2)
        done = self.rig.push(self.line("refs/heads/x", self.rig.bound), GH_FAIL="1")
        self.assertEqual((done.returncode, self.rig.calls("GATE")), (1, []))
        self.assertIn("pre-push: no GITHUB_TOKEN, GH_TOKEN or gh login; set one", done.stderr)

    def test_branch_names_and_trailers_with_shell_metacharacters_are_never_interpreted(self):
        cases = {"command substitution": (self.line("refs/heads/feat/$(touch>PWNED)", self.rig.bound), 0, [LOAD]),
                 "option-like trailer": (self.line("refs/heads/dash", self.rig.dash), 1, ["unbound"]),
                 "shell trailer": (self.line("refs/heads/shell", self.rig.shell), 1, ["unbound"]),
                 "leading dash": (self.line("-x", self.rig.bound), 0, []),
                 "a space in the line": (f"refs/heads/a b {self.rig.bound} refs/heads/a b {ZERO}\n", 1, ["unbound"])}
        for name, (tip, code, packets) in cases.items():
            with self.subTest(name=name):
                done = self.rig.push(tip)
                self.assertEqual((done.returncode, list(self.rig.root.rglob("PWNED"))), (code, []), done.stderr)
                self.assertEqual(self.rig.packets(), packets)
        for packet in ("--x", "A1;touch PWNED", "PLAN-SDLC-001/LOAD1.1 --config x"):
            with self.subTest(packet=packet):  # only the validated grammar or `unbound` reaches the gate
                done = self.rig.push(self.line("refs/heads/x", self.rig.bound), RIG_PACKET=packet)
                self.assertEqual((done.returncode, list(self.rig.root.rglob("PWNED"))), (1, []))
                self.assertEqual(self.rig.packets(), ["unbound"])

    def test_sigint_while_the_gate_runs_ends_the_hook_non_zero_without_a_qualified_line_and_cleans_up(self):
        run, started = self.rig.start(self.line("refs/heads/x", self.rig.bound), GATE_SLEEP="30"), Path(str(self.rig.log) + ".started")
        try:
            deadline = time.monotonic() + 30
            while not started.exists() and time.monotonic() < deadline:
                time.sleep(0.05)
            self.assertTrue(started.exists(), "the stub gate never started")
            os.killpg(run.pid, signal.SIGINT)
            out, err = run.communicate(timeout=30)
        finally:
            if run.poll() is None:
                os.killpg(run.pid, signal.SIGKILL)
                run.communicate()
        self.assertNotEqual(run.returncode, 0)
        self.assertNotIn("qualified", out)
        self.assertEqual(list(self.rig.tmp.iterdir()), [])


if __name__ == "__main__":
    unittest.main()
