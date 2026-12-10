"""Owning tests for scripts/reconcile_prepush.py: the old pre-push hook's gate cases (`PushHook`, `HookGateTest` in
test_reconcile_wiring.py) ported to HEAD only (SW2.2). Stubs first on PATH serve python3, make and gh."""
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from scripts import reconcile_prepush as prepush

ROOT = Path(__file__).resolve().parents[2]
LOAD, BASE, TOKENS = "PLAN-SDLC-001/LOAD1.1", "a" * 40, ("GH_TOKEN", "GITHUB_TOKEN")
STUBS = {
    # python3: the cryptography probe, the packet helper and `run-gate` (records argv and environment) are served here;
    # `make` records its environment; `gh` is the login.
    "python3": '''#!/bin/sh
case "$*" in "-c import cryptography") [ -z "${CRYPTO_FAIL:-}" ]; exit $? ;; esac
case "$*" in "-B -m scripts.reconcile_wiring "*)
  [ -z "${HELPER_FAIL:-}" ] || { printf '%s\\n' "${RIG_PACKET-PLAN-SDLC-001/LOAD1.1}"; exit 3; }
  printf '%s\\n' "${RIG_PACKET-PLAN-SDLC-001/LOAD1.1}"; exit 0 ;; esac
case "$*" in "-B scripts/base_checkers.py run-gate "*)
  { echo "GATE $*"; env; echo END; } >> "$LOG"
  cat > /dev/null
  [ -z "${GATE_SAY:-}" ] || echo "$GATE_SAY"
  if [ -n "${GATE_EXIT:-}" ]; then echo "FAIL: the live target did not resolve" >&2; exit "$GATE_EXIT"; fi
  exit 0 ;;
esac
exit 0
''',
    "make": '#!/bin/sh\n{ echo "MAKE $*"; env; echo END; } >> "$LOG"\nexit "${MAKE_EXIT:-0}"\n',
    "gh": '#!/bin/sh\n[ -z "${GH_FAIL:-}" ] || exit 1\necho "${GH_STUB_TOKEN:-stub-gh-token}"\n',
}


class Rig:
    """A checkout with one commit and stubs first on PATH; `run` executes the module and `calls` reads its log."""

    def __init__(self, test: unittest.TestCase) -> None:
        self.root = Path(test.enterContext(tempfile.TemporaryDirectory()))
        self.home, self.work, self.bin, self.log = (self.root / "home", self.root / "work", self.root / "bin", self.root / "log")
        for directory in (self.home, self.work, self.bin):
            directory.mkdir()
        self.install(self.bin, STUBS)
        self.git("init", "-q", "-b", "feature/x")
        self.git("commit", "--allow-empty", "-qm", "feat: x")
        self.head = self.git("rev-parse", "HEAD")

    @staticmethod
    def install(directory: Path, stubs: dict) -> None:
        for name, source in stubs.items():
            (directory / name).write_text(source)
            (directory / name).chmod(0o755)

    def git(self, *arguments: str) -> str:
        ident = {"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t"}
        done = subprocess.run(("git", "-c", "commit.gpgsign=false", *arguments), check=True, capture_output=True, text=True,
                              cwd=self.work, env=dict(os.environ, **ident))
        return done.stdout.strip()

    def run(self, *extra: str, **variables: str) -> subprocess.CompletedProcess:
        """Run the module with no caller token and the stubs first on PATH."""
        env = {k: v for k, v in os.environ.items() if k not in TOKENS}
        env.update(PATH=f"{self.bin}{os.pathsep}{os.environ['PATH']}", HOME=str(self.home), LOG=str(self.log))
        env.update(variables)
        return subprocess.run([sys.executable, "-B", str(ROOT / "scripts/reconcile_prepush.py"), *(extra or ("--base", BASE))],
                              cwd=self.work, env=env, capture_output=True, text=True, timeout=120, stdin=subprocess.DEVNULL)

    def calls(self, kind: str) -> list:
        """Every recorded `kind` call as (argv, environment)."""
        text = self.log.read_text() if self.log.exists() else ""
        found = []
        for block in filter(str.strip, text.split("\nEND\n")):
            head, *lines = block.splitlines()
            if head.startswith(kind + " "):
                found.append((head[len(kind) + 1:], dict(line.split("=", 1) for line in lines if "=" in line)))
        return found

    def packets(self) -> list:
        return [argv.split("--packet ")[1].split(" ")[0] for argv, _ in self.calls("GATE")]


class PrePushTest(unittest.TestCase):
    """The gate then admission for HEAD, with the old hook's token, interpreter and exit-code rules."""

    def setUp(self) -> None:
        self.rig = Rig(self)

    def test_a_passing_gate_runs_admission_with_both_shas_and_exits_0(self) -> None:
        done = self.rig.run(GH_TOKEN="t0")
        self.assertEqual(done.returncode, 0, done.stderr)
        gate, = self.rig.calls("GATE")
        self.assertEqual(gate[0], f"-B scripts/base_checkers.py run-gate --checkpoint pre-push --packet {LOAD} --candidate {self.rig.head}")
        self.assertEqual([argv for argv, _ in self.rig.calls("MAKE")],
                         [f"check-admission-commits BASE_SHA={BASE} HEAD_SHA={self.rig.head}"])

    def test_the_budget_in_the_environment_reaches_make(self) -> None:
        self.rig.run(GH_TOKEN="t0", FLOWSTATE_PR_MAX_LINES="600", FLOWSTATE_PR_MAX_FILES="7")
        env = self.rig.calls("MAKE")[0][1]
        self.assertEqual((env["FLOWSTATE_PR_MAX_LINES"], env["FLOWSTATE_PR_MAX_FILES"]), ("600", "7"))

    def test_each_token_source_reaches_the_gate_as_gh_token_and_never_the_output_or_make(self) -> None:
        cases = {"gh login": ({}, "stub-gh-token"), "GITHUB_TOKEN": ({"GITHUB_TOKEN": "stub-env-token"}, "stub-env-token"),
                 "GH_TOKEN": ({"GH_TOKEN": "caller-token"}, "caller-token")}
        for name, (variables, token) in cases.items():
            with self.subTest(name=name):
                self.rig.log.unlink(missing_ok=True)
                done = self.rig.run(**variables)
                self.assertEqual(done.returncode, 0, done.stderr)
                gate, = self.rig.calls("GATE")
                self.assertEqual((token in gate[0], gate[1].get("GH_TOKEN")), (False, token))
                self.assertNotIn(token, done.stdout + done.stderr)
                self.assertEqual([[k for k in env if k in TOKENS] for _, env in self.rig.calls("MAKE")], [[]])

    def test_no_token_and_no_gh_login_exits_1_with_the_old_message_and_runs_nothing(self) -> None:
        done = self.rig.run(GH_FAIL="1")
        self.assertEqual((done.returncode, self.rig.calls("GATE")), (1, []))
        self.assertIn("pre-push: no GITHUB_TOKEN, GH_TOKEN or gh login; set one", done.stderr)

    def test_a_gate_exit_code_is_the_modules_and_make_does_not_run(self) -> None:
        done = self.rig.run(GH_TOKEN="t0", GATE_EXIT="7")
        self.assertEqual((done.returncode, self.rig.calls("MAKE")), (7, []))
        self.assertIn(f"the reconciliation gate stopped HEAD ({self.rig.head}), exit 7; nothing was pushed", done.stderr)

    def test_a_gate_that_prints_then_fails_keeps_both_outputs(self) -> None:
        done = self.rig.run(GH_TOKEN="t0", GATE_EXIT="2", GATE_SAY="reconcile says hello")
        self.assertIn("reconcile says hello", done.stdout)
        self.assertIn("FAIL: the live target did not resolve", done.stderr)

    def test_a_packet_that_is_not_one_plan_id_binds_unbound(self) -> None:
        cases = ("PLAN-SDLC-001/LOAD1.1 --config x", "PLAN-SDLC-001/A\nPLAN-SDLC-001/B", "--x", "A1;touch PWNED", "")
        for packet in cases:
            with self.subTest(packet=packet):
                self.rig.log.unlink(missing_ok=True)
                done = self.rig.run(GH_TOKEN="t0", RIG_PACKET=packet)
                self.assertEqual((done.returncode, self.rig.packets()), (0, ["unbound"]))
                self.assertEqual(list(self.rig.root.rglob("PWNED")), [])

    def test_a_failing_helper_binds_unbound(self) -> None:
        self.rig.run(GH_TOKEN="t0", HELPER_FAIL="1")
        self.assertEqual(self.rig.packets(), ["unbound"])

    def test_no_python3_with_cryptography_exits_1_with_the_old_message(self) -> None:
        done = self.rig.run(GH_TOKEN="t0", CRYPTO_FAIL="1")
        self.assertEqual((done.returncode, self.rig.calls("GATE")), (1, []))
        self.assertIn("pre-push: no python3 with cryptography for the reconciliation gate; run make install-admission-runner", done.stderr)

    def test_the_admission_venv_is_used_when_it_has_cryptography_and_the_path_python_does_not(self) -> None:
        venv = self.rig.home / prepush.VENV_BIN
        venv.mkdir(parents=True)
        self.rig.install(venv, {"python3": STUBS["python3"].replace('[ -z "${CRYPTO_FAIL:-}" ]; exit $?', "exit 0")})
        done = self.rig.run(GH_TOKEN="t0", CRYPTO_FAIL="1")
        self.assertEqual((done.returncode, len(self.rig.calls("GATE"))), (0, 1), done.stderr)
        self.assertTrue(self.rig.calls("GATE")[0][1]["PATH"].startswith(str(venv)))
        self.assertTrue(self.rig.calls("MAKE")[0][1]["PATH"].startswith(str(venv)))

    def test_github_token_is_preferred_over_gh_token(self) -> None:
        self.rig.run(GITHUB_TOKEN="first", GH_TOKEN="second")
        self.assertEqual(self.rig.calls("GATE")[0][1]["GH_TOKEN"], "first")

    def test_a_helper_that_prints_a_valid_id_and_fails_binds_unbound(self) -> None:
        self.rig.run(GH_TOKEN="t0", HELPER_FAIL="1", RIG_PACKET="PLAN-X-001/A1")
        self.assertEqual(self.rig.packets(), ["unbound"])

    def test_a_make_failure_is_the_modules_exit_code(self) -> None:
        self.assertEqual(self.rig.run(GH_TOKEN="t0", MAKE_EXIT="5").returncode, 5)

    def test_base_must_be_40_lower_case_hex(self) -> None:
        for bad in ("abc", "A" * 40, "--x", "a" * 41):
            with self.subTest(bad=bad):
                done = self.rig.run("--base=" + bad, GH_TOKEN="t0")
                self.assertEqual((done.returncode, self.rig.calls("GATE")), (2, []))


if __name__ == "__main__":
    unittest.main()
