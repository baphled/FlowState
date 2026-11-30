"""Behavioural specs for scripts/release_transport: the exact gh calls, JSON parsing and the stdin PUT body.

A fake runner records every gh argument list and the stdin it was given, and replays canned JSON. The specs pin
the endpoints the release tool uses and prove the protection PUT sends its body on stdin, never on the command
line, so a secret or a large body never reaches the process arguments.
"""
import json
import unittest

from scripts.release_transport import Transport, TransportError


class FakeRun:
    """Records (args, stdin) calls and replays canned stdout keyed by a substring of the path argument."""

    def __init__(self, replies, fail=None):
        self.replies = replies
        self.fail = fail or set()
        self.calls = []

    def __call__(self, args, stdin=None):
        self.calls.append((args, stdin))
        path = args[-1] if args else ""
        for needle in self.fail:
            if needle in " ".join(args):
                raise TransportError("gh failed on " + needle)
        for needle, body in self.replies.items():
            if needle in " ".join(args):
                return body
        return "{}"


class ApiSpec(unittest.TestCase):
    def test_api_returns_the_full_name_and_branch_sha(self):
        run = FakeRun({"repos/o/r/branches/next": json.dumps({"commit": {"sha": "deadbeef"}}),
                       "repos/o/r": json.dumps({"full_name": "o/r"})})
        self.assertEqual(Transport(run).api("o/r", "next"), ("o/r", "deadbeef"))

    def test_release_assets_lists_the_asset_names(self):
        run = FakeRun({"releases/tags/v1.2.3": json.dumps({"assets": [{"name": "a"}, {"name": "b"}]})})
        self.assertEqual(Transport(run).release_assets("o/r", "v1.2.3"), ["a", "b"])

    def test_release_without_assets_is_an_empty_list(self):
        run = FakeRun({"releases/tags/v1.2.3": json.dumps({})})
        self.assertEqual(Transport(run).release_assets("o/r", "v1.2.3"), [])


class ProtectionSpec(unittest.TestCase):
    def test_get_protection_hits_the_protection_endpoint(self):
        run = FakeRun({"protection": json.dumps({"enforce_admins": {"enabled": True}})})
        body = Transport(run).get_protection("o/r", "main")
        self.assertEqual(body, {"enforce_admins": {"enabled": True}})
        self.assertEqual(run.calls[0][0], ["api", "repos/o/r/branches/main/protection"])

    def test_put_protection_sends_the_body_on_stdin_not_argv(self):
        run = FakeRun({})
        Transport(run).put_protection("o/r", "main", {"enforce_admins": False})
        args, stdin = run.calls[0]
        self.assertEqual(args, ["api", "--method", "PUT", "repos/o/r/branches/main/protection", "--input", "-"])
        self.assertEqual(json.loads(stdin), {"enforce_admins": False})
        self.assertNotIn("enforce_admins", " ".join(args))


class StatusAndRunsSpec(unittest.TestCase):
    def test_combined_status_is_returned(self):
        run = FakeRun({"commits/sha1/status": json.dumps({"state": "success", "statuses": []})})
        self.assertEqual(Transport(run).combined_status("o/r", "sha1")["state"], "success")

    def test_check_runs_are_unwrapped(self):
        run = FakeRun({"check-runs": json.dumps({"check_runs": [{"name": "Build", "conclusion": "success"}]})})
        self.assertEqual(Transport(run).check_runs("o/r", "sha1"), [{"name": "Build", "conclusion": "success"}])

    def test_release_runs_are_filtered_from_workflow_runs(self):
        run = FakeRun({"actions/runs": json.dumps({"workflow_runs": [{"name": "Release", "status": "completed"}]})})
        self.assertEqual(Transport(run).release_runs("o/r", "sha1"), [{"name": "Release", "status": "completed"}])

    def test_tag_sha_reads_the_tag_ref_object(self):
        run = FakeRun({"git/ref/tags/v1.2.3": json.dumps({"object": {"sha": "tagsha"}})})
        self.assertEqual(Transport(run).tag_sha("o/r", "v1.2.3"), "tagsha")


class FailureSpec(unittest.TestCase):
    def test_a_gh_failure_is_raised(self):
        run = FakeRun({}, fail={"repos/o/r"})
        with self.assertRaises(TransportError):
            Transport(run).api("o/r", "next")

    def test_non_json_output_is_raised(self):
        run = FakeRun({"repos/o/r": "not json"})
        with self.assertRaises(TransportError):
            Transport(run).api("o/r", "next")


if __name__ == "__main__":
    unittest.main()
