"""The plan commands the software factory runs: list a plan's packet ids, load a packet record, check an approval.

Usage, as the factory's signer runs it (`python -I -B scripts/reconcile_plan_commands.py <verb> ...`), bytes on stdin:

    packet-ids <prefix>              plan bytes   -> {"packet_ids": [...]}
    load-packet <ids>                packet bytes -> {"packet": {...}}
    check-approval <ids> <key hex>   receipt bytes -> {"key_id": "..."}

`<ids>` is one JSON list of strings; `<prefix>` starts the heading of the section that holds the packet headings.
Exit 0 writes one JSON object, once, at the end. Exit 1 is a refusal: one stderr line, nothing on stdout. Exit 2 is
wrong use: one `usage:` line. Any other failure exits 1 with the traceback. The grammar of `PLAN`, `PACKET` and
`unfenced` is copied from the plan validator (validate_plan.py
sha256 ee8385815020548f301d530cbe41e1a9d843e7e42312c578386193b9e7950f65)
so the answers equal the factory's embedded program; the loaders in `scripts.reconcile_records` run unchanged.
Standard input is read to at most MAX_BYTES, the factory's own read bound; more is a refusal.
Isolated mode puts neither this folder nor the working directory on `sys.path`, so `main` adds the checkout root
before it imports `scripts.*`; importing this module does no work.
"""
import json
import re
import sys
from pathlib import Path

PLAN = r"PLAN-[A-Z][A-Z0-9-]*-\d{3}"
PACKET = r"[A-Z][A-Z0-9]*\d+[a-z]?(?:\.\d+)?"
FENCE = re.compile(r"^\s*(`{3,}|~{3,})")
USAGE = "usage: reconcile_plan_commands.py packet-ids PREFIX | load-packet IDS | check-approval IDS PUBLIC_KEY_HEX"
ARGUMENTS = {"packet-ids": 1, "load-packet": 1, "check-approval": 2}
MAX_BYTES = 1024 * 1024
ROOT = Path(__file__).resolve().parents[1]


class Refusal(Exception):
    """A named input defect: the message is the one stderr line."""


def unfenced(lines):
    """The lines with every code-fenced line blanked; an unclosed fence is a defect."""
    fence, result = None, []
    for line in lines:
        found = FENCE.match(line)
        if not found:
            result.append("" if fence else line)
            continue
        token = found.group(1)
        if not fence:
            fence = token
        elif token[0] == fence[0] and len(token) >= len(fence) and re.fullmatch(r"\s*" + re.escape(token) + r"\s*", line):
            fence = None
        result.append("")
    if fence:
        raise Refusal("unclosed code fence")
    return result


def packet_ids(raw, prefix):
    """The sorted plan id and `<plan id>/<packet>` for each unfenced packet heading in the section named by prefix."""
    try:
        text = raw.decode("utf-8")
    except UnicodeError:
        raise Refusal("plan bytes are not UTF-8") from None
    found = re.search(r"^id: (" + PLAN + r")$", text, re.M)
    if not found:
        raise Refusal("plan bytes carry no id line")
    ids, inside = {found[1]}, False
    for line in unfenced(text.splitlines()):
        if line.startswith("## "):
            inside = line.startswith(prefix)
        heading = re.fullmatch(r"### (" + PACKET + r") — (\S.*)", line)
        if inside and heading:
            ids.add(found[1] + "/" + heading[1])
    return {"packet_ids": sorted(ids)}


def id_list(argument):
    """The ids argument: one JSON list of strings."""
    try:
        ids = json.loads(argument)
    except (ValueError, RecursionError):
        ids = None
    if not isinstance(ids, list) or not all(isinstance(item, str) for item in ids):
        raise Refusal("ids argument is not a JSON list of strings")
    return ids


def record_command(verb, args, raw):
    """`load-packet` or `check-approval` through the unchanged loaders; their refusals become `Refusal`."""
    sys.path.insert(0, str(ROOT))
    from scripts.admission_metadata import AdmissionError
    from scripts.reconcile_config import ReconcileError
    from scripts.reconcile_records import load_approval, load_packet
    from scripts.review_signature import verify_signature
    ids = id_list(args[0])
    try:
        if verb == "load-packet":
            return {"packet": load_packet(raw, ids)}
        receipt = load_approval(raw, ids)
        verify_signature(receipt, args[1])
        return {"key_id": receipt["attestation"]["key_id"]}
    except (ReconcileError, AdmissionError) as error:
        raise Refusal(" ".join(str(error).split()) or type(error).__name__) from None


def main(argv, stdin, stdout, stderr):
    """Run one verb; the exit code. Nothing is written to stdout unless the verb succeeded."""
    if not argv or argv[0] not in ARGUMENTS or len(argv) != ARGUMENTS[argv[0]] + 1:
        print(USAGE, file=stderr)
        return 2
    verb, args = argv[0], argv[1:]
    try:
        raw = stdin.read(MAX_BYTES + 1)
        if len(raw) > MAX_BYTES:
            raise Refusal("input is over %d bytes" % MAX_BYTES)
        result = packet_ids(raw, args[0]) if verb == "packet-ids" else record_command(verb, args, raw)
    except Refusal as error:
        print(error, file=stderr)
        return 1
    stdout.write(json.dumps(result))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:], sys.stdin.buffer, sys.stdout, sys.stderr))
