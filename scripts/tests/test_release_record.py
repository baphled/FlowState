"""Behavioural specs for scripts/release_record: the staging directory, append-only log, atomic JSON, seal and rename.

Each test works in its own temporary attempts directory with a fixed clock, so the names and timestamps are
deterministic. The record primitives are what the release tool uses to leave an auditable trail of every
protection change and the published release.
"""
import hashlib
import json
import os
import shutil
import stat
import tempfile
import unittest
from datetime import datetime, timezone

from scripts.release_record import (FAILED, LOG, SEAL, RecordError, finalize, log, records_root, seal, start,
                                    write_json)

CLOCK = datetime(2026, 11, 30, 14, 5, 9, tzinfo=timezone.utc)
SHA12 = "9f327ee0ae01"


def _new_attempts(case):
    """A fresh temporary attempts directory, removed when the test ends."""
    tmp = tempfile.mkdtemp()
    case.addCleanup(shutil.rmtree, tmp, ignore_errors=True)
    attempts = os.path.join(tmp, "attempts")
    os.makedirs(attempts)
    return tmp, attempts


class RecordsRootSpec(unittest.TestCase):
    def setUp(self):
        self.tmp, self.attempts = _new_attempts(self)

    def test_root_is_read_from_the_dropbox_local_path_setting(self):
        config = os.path.join(self.tmp, "admission.json")
        with open(config, "w", encoding="utf-8") as handle:
            json.dump({"dropbox_local_path": "/home/x/Dropbox"}, handle)
        self.assertEqual(records_root(config), "/home/x/Dropbox/FlowState/Metadata/attempts")

    def test_a_config_without_the_setting_is_refused(self):
        config = os.path.join(self.tmp, "admission.json")
        with open(config, "w", encoding="utf-8") as handle:
            json.dump({}, handle)
        with self.assertRaises(RecordError):
            records_root(config)


class StartSpec(unittest.TestCase):
    def setUp(self):
        self.tmp, self.attempts = _new_attempts(self)

    def test_start_creates_a_pending_staging_dir_named_for_the_day_and_sha(self):
        path = start(self.attempts, SHA12, CLOCK)
        self.assertEqual(os.path.basename(path), "2026-11-30-release-pending-" + SHA12)
        self.assertTrue(os.path.isdir(path))

    def test_start_refuses_an_existing_staging_dir(self):
        start(self.attempts, SHA12, CLOCK)
        with self.assertRaises(RecordError):
            start(self.attempts, SHA12, CLOCK)


class LogSpec(unittest.TestCase):
    def setUp(self):
        self.tmp, self.attempts = _new_attempts(self)

    def test_log_appends_a_utc_timestamped_line(self):
        path = start(self.attempts, SHA12, CLOCK)
        log(path, "lifting protection", CLOCK)
        log(path, "pushing to main", CLOCK)
        lines = open(os.path.join(path, LOG), encoding="utf-8").read().splitlines()
        self.assertEqual(lines, ["2026-11-30T14:05:09Z lifting protection",
                                 "2026-11-30T14:05:09Z pushing to main"])


class WriteJsonSpec(unittest.TestCase):
    def setUp(self):
        self.tmp, self.attempts = _new_attempts(self)

    def test_json_is_written_and_readable(self):
        path = start(self.attempts, SHA12, CLOCK)
        write_json(path, "main-protection-backup.json", {"enforce_admins": True})
        self.assertEqual(json.load(open(os.path.join(path, "main-protection-backup.json"))),
                         {"enforce_admins": True})

    def test_json_file_is_owner_only(self):
        path = start(self.attempts, SHA12, CLOCK)
        write_json(path, "restore-put.json", {"a": 1})
        mode = stat.S_IMODE(os.stat(os.path.join(path, "restore-put.json")).st_mode)
        self.assertEqual(mode, 0o600)

    def test_no_temporary_file_is_left_behind(self):
        path = start(self.attempts, SHA12, CLOCK)
        write_json(path, "restore-put.json", {"a": 1})
        self.assertEqual([n for n in os.listdir(path) if n.endswith(".tmp")], [])


class SealSpec(unittest.TestCase):
    def setUp(self):
        self.tmp, self.attempts = _new_attempts(self)

    def test_seal_lists_a_sha256_for_every_file_except_itself(self):
        path = start(self.attempts, SHA12, CLOCK)
        log(path, "started", CLOCK)
        write_json(path, "main-protection-after.json", {"enforce_admins": True})
        seal(path, {"merge_sha": "c42f0ec3"}, "released")
        record = json.load(open(os.path.join(path, SEAL)))
        self.assertEqual(set(record["files"]), {LOG, "main-protection-after.json"})
        self.assertEqual(record["observed"], {"merge_sha": "c42f0ec3"})
        self.assertEqual(record["outcome"], "released")
        self.assertNotIn(SEAL, record["files"])

    def test_seal_digests_match_the_file_bytes(self):
        path = start(self.attempts, SHA12, CLOCK)
        write_json(path, "restore-put.json", {"a": 1})
        seal(path, {}, "released")
        record = json.load(open(os.path.join(path, SEAL)))
        raw = open(os.path.join(path, "restore-put.json"), "rb").read()
        self.assertEqual(record["files"]["restore-put.json"], hashlib.sha256(raw).hexdigest())


class FinalizeSpec(unittest.TestCase):
    def setUp(self):
        self.tmp, self.attempts = _new_attempts(self)

    def test_a_released_record_is_renamed_to_the_version(self):
        path = start(self.attempts, SHA12, CLOCK)
        final = finalize(path, "v1.16.0", "released", CLOCK)
        self.assertEqual(os.path.basename(final), "2026-11-30-release-v1.16.0")
        self.assertTrue(os.path.isdir(final))
        self.assertFalse(os.path.exists(path))

    def test_a_failed_record_is_renamed_with_the_sha(self):
        path = start(self.attempts, SHA12, CLOCK)
        final = finalize(path, None, FAILED, CLOCK)
        self.assertEqual(os.path.basename(final), "2026-11-30-release-failed-" + SHA12)

    def test_finalize_refuses_an_existing_target(self):
        path = start(self.attempts, SHA12, CLOCK)
        os.makedirs(os.path.join(self.attempts, "2026-11-30-release-v1.16.0"))
        with self.assertRaises(RecordError):
            finalize(path, "v1.16.0", "released", CLOCK)


if __name__ == "__main__":
    unittest.main()
