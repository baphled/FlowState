"""Release evidence record: a staging directory with an append-only log, atomic JSON writes, a seal and a
final rename.

The release tool records every protection change and the published release under a dated attempt directory in
Dropbox Metadata. While the version is still unknown the directory is named ``YYYY-MM-DD-release-pending-<sha12>``;
on success it is renamed to ``YYYY-MM-DD-release-vX.Y.Z`` and on failure to ``YYYY-MM-DD-release-failed-<sha12>``.
``start`` creates the staging directory, ``log`` appends a UTC-stamped line to ``release.out``, ``write_json``
writes an owner-only JSON file atomically (temp file then rename), ``seal`` writes ``seal.json`` with the sha256
of every other file plus the observed SHAs and the outcome, and ``finalize`` renames the directory. The Dropbox
root comes from the ``dropbox_local_path`` setting in the private admission configuration.
"""
import hashlib
import json
import os

PENDING, FAILED = "pending", "failed"
SEAL = "seal.json"
LOG = "release.out"
PRIVATE = os.path.expanduser("~/.config/flowstate/admission.json")


class RecordError(RuntimeError):
    """A record directory that cannot be created, named or sealed as required."""


def records_root(config_path=PRIVATE):
    """The Dropbox Metadata attempts directory, from the ``dropbox_local_path`` setting."""
    try:
        with open(config_path, encoding="utf-8") as handle:
            root = json.load(handle)["dropbox_local_path"]
    except (OSError, ValueError, KeyError) as error:
        raise RecordError("dropbox_local_path unavailable in " + config_path + ": " + str(error)) from None
    return os.path.join(root, "FlowState", "Metadata", "attempts")


def _day(now):
    return now.strftime("%Y-%m-%d")


def start(attempts, sha12, now):
    """Create and return the pending staging directory; refuse one that already exists."""
    path = os.path.join(attempts, "%s-release-%s-%s" % (_day(now), PENDING, sha12))
    if os.path.exists(path):
        raise RecordError("staging directory already exists: " + path)
    os.makedirs(path)
    os.chmod(path, 0o700)
    return path


def log(staging, message, now):
    """Append one UTC ISO-8601 timestamped line to the record's append-only log."""
    line = now.strftime("%Y-%m-%dT%H:%M:%SZ") + " " + message + "\n"
    with open(os.path.join(staging, LOG), "a", encoding="utf-8") as handle:
        handle.write(line)


def write_json(staging, name, obj):
    """Write an owner-only JSON file atomically: a temp file with mode 0600, then an atomic rename."""
    path = os.path.join(staging, name)
    tmp = path + ".tmp"
    data = json.dumps(obj, indent=2, sort_keys=True).encode("utf-8")
    descriptor = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(descriptor, "wb") as handle:
        handle.write(data)
    os.replace(tmp, path)


def _digest(path):
    hasher = hashlib.sha256()
    with open(path, "rb") as handle:
        for chunk in iter(lambda: handle.read(65536), b""):
            hasher.update(chunk)
    return hasher.hexdigest()


def seal(staging, observed, outcome):
    """Write ``seal.json``: the sha256 of every other file in the record, plus the observed SHAs and outcome."""
    files = {name: _digest(os.path.join(staging, name))
             for name in sorted(os.listdir(staging)) if name != SEAL}
    write_json(staging, SEAL, {"files": files, "observed": observed, "outcome": outcome})


def finalize(staging, version, outcome, now):
    """Rename the staging directory: ``-vX.Y.Z`` on a released outcome, ``-failed-<sha12>`` otherwise."""
    if outcome == "released" and version:
        name = "%s-release-%s" % (_day(now), version)
    else:
        token = os.path.basename(staging).rsplit("-", 1)[-1]
        name = "%s-release-%s-%s" % (_day(now), FAILED, token)
    target = os.path.join(os.path.dirname(staging), name)
    if os.path.exists(target):
        raise RecordError("record target already exists: " + target)
    os.rename(staging, target)
    return target
