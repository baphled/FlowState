"""The pre-push reconciliation and admission-commit checks for HEAD, as one module (SW2.2).

Ports the old `.githooks/pre-push` for the checked-out HEAD only: pick the interpreter, find the API token, bind the
packet, run `base_checkers.py run-gate --checkpoint pre-push`, then `make check-admission-commits`. The token is set
as GH_TOKEN in the gate child's environment, never printed, and removed from the environment of `make`; `make` runs on
the same PATH as the gate (the admission virtualenv when it imports cryptography). Exit codes: 1 for a refusal this
module makes, the gate's or make's own code otherwise (an argparse usage error is 2). Run from the repository root.
"""
import argparse
import os
import re
import subprocess
import sys
from pathlib import Path
from typing import Mapping, Optional, Sequence

UNBOUND = "unbound"
VENV_BIN = ".local/share/flowstate-admission/venv/bin"
PACKET = re.compile(r"PLAN-[!-~]*/[!-~]*")  # `PLAN-*/*` with graphic characters only
SHA = re.compile(r"[0-9a-f]{40}")
NO_PYTHON = ("pre-push: no python3 with cryptography for the reconciliation gate; run make install-admission-runner "
             "(the runner virtualenv is ~/.local/share/flowstate-admission/venv)")
NO_TOKEN = "pre-push: no GITHUB_TOKEN, GH_TOKEN or gh login; set one"
TOKENS = ("GITHUB_TOKEN", "GH_TOKEN")


def say(text: str) -> None:
    """Write one diagnostic line to stderr (the token is never passed here)."""
    print(text, file=sys.stderr)


def run(argv: Sequence[str], env: Mapping[str, str], capture: bool = False) -> subprocess.CompletedProcess:
    """Run argv without a shell and with stdin closed; stdout is captured only when asked."""
    return subprocess.run(list(argv), env=dict(env), stdin=subprocess.DEVNULL, check=False,
                          stdout=subprocess.PIPE if capture else None, text=True)


def has_cryptography(path: str, env: Mapping[str, str]) -> bool:
    """True when the python3 found first on `path` imports cryptography."""
    try:
        done = subprocess.run(["python3", "-c", "import cryptography"], env=dict(env, PATH=path), stdin=subprocess.DEVNULL,
                              stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False)
    except OSError:
        return False
    return done.returncode == 0


def gate_path(env: Mapping[str, str]) -> Optional[str]:
    """The PATH for the two gate commands: the admission venv first when it has cryptography, else the caller's."""
    caller = env.get("PATH", os.defpath)
    venv = Path(env.get("HOME", "")) / VENV_BIN
    if (venv / "python3").is_file() and os.access(venv / "python3", os.X_OK):
        venv_path = f"{venv}{os.pathsep}{caller}"
        if has_cryptography(venv_path, env):
            return venv_path
    return caller if has_cryptography(caller, env) else None


def find_token(env: Mapping[str, str]) -> str:
    """GITHUB_TOKEN, else GH_TOKEN, else the logged-in gh; empty when there is none."""
    for name in TOKENS:
        if env.get(name):
            return env[name]
    try:
        done = subprocess.run(["gh", "auth", "token"], env=dict(env), stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                              stderr=subprocess.DEVNULL, text=True, check=False)
    except OSError:
        return ""
    return done.stdout.strip() if done.returncode == 0 else ""


def valid_packet(text: str) -> str:
    """The one `PLAN-*/*` id the text is, else `unbound`."""
    text = text.rstrip("\n")
    return text if PACKET.fullmatch(text) else UNBOUND


def bind_packet(head: str, env: Mapping[str, str]) -> str:
    """Ask scripts.reconcile_wiring for HEAD's packet; a failing helper or a malformed answer binds `unbound`."""
    done = run(["python3", "-B", "-m", "scripts.reconcile_wiring", head], env, capture=True)
    return valid_packet(done.stdout or "") if done.returncode == 0 else UNBOUND


def git_head(env: Mapping[str, str]) -> str:
    """HEAD's commit id, or empty when it does not resolve."""
    done = run(["git", "rev-parse", "--verify", "HEAD^{commit}"], env, capture=True)
    return (done.stdout or "").strip() if done.returncode == 0 else ""


def run_gate(packet: str, head: str, token: str, env: Mapping[str, str]) -> int:
    """The reconciliation gate, with the token in this child's environment alone."""
    argv = ["python3", "-B", "scripts/base_checkers.py", "run-gate", "--checkpoint", "pre-push", "--packet", packet,
            "--candidate", head]
    return run(argv, dict(env, GH_TOKEN=token)).returncode


def make_env(env: Mapping[str, str]) -> dict:
    """The environment `make` gets: the caller's, without any token."""
    return {key: value for key, value in env.items() if key not in TOKENS}


def parse(argv: Optional[Sequence[str]]) -> argparse.Namespace:
    """Read --base, a full 40-hex commit id."""
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--base", required=True, help="the integration tip, 40 lower-case hex digits")
    options = parser.parse_args(argv)
    if not SHA.fullmatch(options.base):
        parser.error("--base must be 40 lower-case hex digits")
    return options


def main(argv: Optional[Sequence[str]] = None, env: Optional[Mapping[str, str]] = None) -> int:
    """Run the gate then the admission-commit check for HEAD; return the process exit code."""
    options = parse(argv)
    env = dict(os.environ if env is None else env)
    path = gate_path(env)
    if path is None:
        say(NO_PYTHON)
        return 1
    token = find_token(env)
    if not token:
        say(NO_TOKEN)
        return 1
    head = git_head(env)
    if not head:
        say("pre-push: HEAD does not resolve to a commit")
        return 1
    gate_env = dict(env, PATH=path)
    code = run_gate(bind_packet(head, gate_env), head, token, gate_env)
    if code != 0:
        say(f"pre-push: the reconciliation gate stopped HEAD ({head}), exit {code}; nothing was pushed")
        return code
    return run(["make", "check-admission-commits", f"BASE_SHA={options.base}", f"HEAD_SHA={head}"], make_env(gate_env)).returncode


if __name__ == "__main__":
    sys.exit(main())
