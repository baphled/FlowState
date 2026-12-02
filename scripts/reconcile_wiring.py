"""Bind a commit to its packet id through its single `Project-Metadata` trailer, or answer `unbound`.

`packet_id` is the one binding function the pre-push hook and the preflight (WIRING1.2) and the runner adapter
(WIRING2.1) call; this module adds no enforcement, the gate does. It resolves the trailer with
`admission_metadata.metadata_reference`, makes one bounded read of the admission record through the injected Dropbox
reader and returns the record's `packet_id` only when it is a string of at most 64 characters in the
`reconcile_records.DEPENDENCY_ID` grammar (`<plan id>/<heading id>`, what `reconcile_gate.packet_ids` yields and `_bound`
compares, never a bare heading). Any other outcome, any reader exception included, is `unbound`, the literal no approval
matches, so only a valid activation exemption can allow the head. Nothing raises, and nothing of the record, of any token
or of an error message is printed. The command line reads the message through `reconcile_changes.GitSource` and the record
through the gate's `_sync_root`, prints exactly one line and exits 2 on a malformed argument before any git call; the module
holds no state and the reader closes its own file handles.
"""
import os
import sys
from scripts.admission_metadata import metadata_reference
from scripts.admission_transport import strict_json
from scripts.reconcile_changes import GitSource
from scripts.reconcile_config import ReconcileError
from scripts.reconcile_gate import MAX_BYTES, PRIVATE, _sync_root
from scripts.reconcile_records import DEPENDENCY_ID
from scripts.reconcile_target import SHA

UNBOUND, MAX_ID, USAGE = "unbound", 64, "usage: python3 -B -m scripts.reconcile_wiring <40-character lowercase commit SHA>"


def _admission_record(reference, read):
    """The admission record at `reference` as the gate's `_bound` reads it: bytes of at most 128 KiB, strict JSON, an object."""
    content = read(reference)
    if not isinstance(content, bytes) or len(content) > MAX_BYTES:
        raise ReconcileError("the admission record must be at most 128 KiB of bytes")
    record = strict_json(content)
    if not isinstance(record, dict):
        raise ReconcileError("the admission record must be a JSON object")
    return record


def _bindable(value):
    """True for a packet id the gate's `_bound` can compare: a string of at most 64 characters matching `reconcile_records.DEPENDENCY_ID`
    whole, so it starts with `PLAN-`, holds no whitespace, newline or NUL, never a leading dash, and no parser reads it as an option."""
    return isinstance(value, str) and len(value) <= MAX_ID and DEPENDENCY_ID.fullmatch(value) is not None


def packet_id(message, read):
    """The packet id bound to a commit message through its single `Project-Metadata` trailer, or `UNBOUND`.
    `read` is a Dropbox reader of `dropbox:` references (the gate's `_sync_root`); it is called at most once, with the
    trailer, and nothing it raises escapes: an evidence problem is `unbound`, never an exception."""
    try:
        record = _admission_record(metadata_reference(message), read)
    except Exception:  # any reader or decoding failure fails closed, and neither the record nor the error is echoed
        return UNBOUND
    value = record.get("packet_id")
    return value if _bindable(value) else UNBOUND


def main(argv=None):
    """The command line: `python3 -B -m scripts.reconcile_wiring <40-hex commit>` prints exactly one line, the id or `unbound`, and exits 0;
    an argument that is not a 40-character lowercase SHA is usage on stderr, exit 2, before any git call. The message comes from the
    working directory's repository and the record from the private configuration; when either cannot be read the head is `unbound`."""
    args = sys.argv[1:] if argv is None else argv
    if len(args) != 1 or not SHA.fullmatch(args[0]):
        print(USAGE, file=sys.stderr)
        return 2
    try:
        read, message = _sync_root(PRIVATE), GitSource(os.getcwd()).commit_message(args[0])
    except Exception:  # no private setting or no such commit: nothing to bind
        answer = UNBOUND
    else:
        answer = packet_id(message, read)
    print(answer)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
