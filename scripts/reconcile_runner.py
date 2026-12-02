"""The trusted runner's reconcile gate: the `extra_checks` that `admission_runner.process` hands to `execute()`.

The runner has no worktree, so `gate()` reads the installed pair: `root/reconcile.json` must still hash to the
`RECONCILE_SHA256` inside `root/runner.pyz` (the check LOAD1.2 runs at install, repeated at every evaluation) and
`root` is the directory of the running package. The tip is resolved twice through the runner's own GitHub reader
(`resolve_modes.runner` is api only; never the pull request's reported base), the candidate is bound to its packet
with `reconcile_wiring.packet_id` over the runner's Dropbox reader, `reconcile_gate.decide` runs at `pre-merge` over
`ApiSource` facts and the head's read evidence is checked against the live files. One resolution serves the
evaluation: every check and the success description name the tip the gate resolved. The adapter publishes nothing;
every status goes through the caller's publisher. A blocked record is an `AdmissionError` naming the outcome; any
other exception (`ReconcileError`, `KeyError` and timeouts included) becomes an `AdmissionError` naming only its
type, so no record, path or token reaches a description; an interrupt passes through. `packet_id` (from `reconcile_wiring`,
the package's one binding function) and `verify_live` (whose module reads the wiring) are imported when an evaluation
runs them, so a package built without the wiring module still starts and fails every head closed naming
`ModuleNotFoundError`: nothing falls back to a checkout copy or a second binding function.
"""
import sys
from datetime import datetime, timezone
from pathlib import Path
from urllib.parse import quote

from scripts.admission_metadata import AdmissionError, metadata_reference
from scripts.admission_service import paired
from scripts.admission_transport import strict_json
from scripts.reconcile_changes import ApiSource
from scripts.reconcile_config import load_config
from scripts.reconcile_gate import ALLOWED, CACHE, World, decide

CHECKPOINT = "pre-merge"
UNPAIRED = "the installed reconcile.json and runner.pyz are not a pair"
API_ONLY = "resolve_modes.runner must be api only"
NO_ROOT = "the reconcile gate needs the dropbox_local_path setting in the private configuration"


def install_root():
    """The directory of the running package: under systemd `sys.argv[0]` is `root/runner.pyz`, so `reconcile.json`
    sits beside it. From any other entry point nothing pairs and every candidate fails."""
    return Path(sys.argv[0]).resolve().parent


class ReaderTransport:
    """Resolution through the runner's reader alone (no `ls_remote`: the runner has no git); `sha` is the tip it
    last answered, which every check and the success description then name."""

    def __init__(self, reader):
        self.reader, self.sha = reader, None

    def api(self, repo, branch):
        identity = self.reader.request("GET", "")["full_name"]
        self.sha = self.reader.request("GET", "/branches/" + quote(branch, safe=""))["commit"]["sha"]
        return identity, self.sha


def evaluate(head, github, reader, root, cache):
    """Run every check for one candidate and return the reconciled tip; a refusal raises, never a partial answer."""
    if not paired(root):
        raise AdmissionError(UNPAIRED)
    config = load_config(root / "reconcile.json")
    if config.resolve_modes["runner"] != ("api",):
        raise AdmissionError(API_ONLY)
    if not callable(getattr(reader, "read_bytes", None)):
        raise AdmissionError(NO_ROOT)
    from scripts.reconcile_wiring import packet_id  # the package's one binding function, imported per evaluation (see the module)
    from scripts.admission_preflight import verify_live  # its module reads the wiring: imported here for the same reason
    source, transport = ApiSource(lambda path: github.request("GET", path)), ReaderTransport(github)
    read = lambda reference: reader.read_bytes(reference.removeprefix("dropbox:"))
    message = source.commit_message(head)
    world = World(config, CHECKPOINT, packet_id(message, read), head, source, read, cache,
                  lambda: datetime.now(timezone.utc), transport)
    record, _ = decide(world)
    if record is not None and record["outcome"] not in ALLOWED:
        raise AdmissionError("reconcile " + record["outcome"] + ": " + ", ".join(record["reasons"]))
    verify_live(strict_json(read(metadata_reference(message))), reader.root)
    return transport.sha


def gate(root=None, cache=None):
    """`execute()`'s `extra_checks` over the installed pair (`root`, the running package's directory by default)
    and the gate's evidence cache. It publishes nothing; it returns the tip `execute()` names in the success."""

    root, cache = install_root() if root is None else Path(root), CACHE if cache is None else cache

    def extra_checks(head, github, dropbox):
        try:
            return evaluate(head, github, dropbox, root, cache)
        except AdmissionError:
            raise
        except Exception as error:  # ReconcileError, KeyError, a timeout, a missing module: the type alone is safe to publish
            raise AdmissionError("reconcile refused: " + type(error).__name__) from None
    return extra_checks
