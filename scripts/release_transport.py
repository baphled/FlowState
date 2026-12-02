"""GitHub transport for the release tool, over the ``gh`` CLI.

The release tool needs more of the GitHub API than the reconcile gate's read-only transport: it reads and writes
branch protection, reads a commit's combined status and check runs, finds the Release workflow run on a pushed
commit, and resolves a tag. ``Transport`` provides those, plus the ``api`` and ``release_assets`` methods the
``reconcile_release`` checks already expect. Every call goes through an injected ``run(args, stdin=None)`` that
shells ``gh`` and returns its stdout, so the command construction is testable with a fake. ``gh`` holds the token
itself; this module never reads, passes or prints it, and a protection PUT sends its body on stdin, never on the
command line. ``gh_runner`` binds the real ``gh``.
"""
import json
import subprocess


class TransportError(RuntimeError):
    """A ``gh`` call that failed or returned something that could not be parsed."""


def gh_runner():
    """A ``run(args, stdin=None)`` that executes ``gh <args>`` and returns stdout, raising on a non-zero exit."""
    def run(args, stdin=None):
        done = subprocess.run(["gh", *args], input=stdin, capture_output=True, text=True, check=False)
        if done.returncode != 0:
            raise TransportError("gh " + " ".join(args) + ": " + done.stderr.strip())
        return done.stdout
    return run


class Transport:
    """GitHub operations the release tool needs, over an injected ``gh`` runner."""

    def __init__(self, run):
        self.run = run

    def _json(self, args, stdin=None):
        try:
            return json.loads(self.run(args, stdin=stdin))
        except ValueError as error:
            raise TransportError("gh returned no JSON for " + " ".join(args) + ": " + str(error)) from None

    def api(self, repo, branch):
        """Return (repository full_name, branch commit sha) — the reconcile_release candidate check contract."""
        full_name = self._json(["api", "repos/" + repo])["full_name"]
        sha = self._json(["api", "repos/%s/branches/%s" % (repo, branch)])["commit"]["sha"]
        return full_name, sha

    def release_assets(self, repo, tag):
        """The asset names of the published release for a tag; an empty list when it has none."""
        release = self._json(["api", "repos/%s/releases/tags/%s" % (repo, tag)])
        return [asset["name"] for asset in release.get("assets", [])]

    def get_protection(self, repo, branch):
        """The live branch-protection body (the GET shape)."""
        return self._json(["api", "repos/%s/branches/%s/protection" % (repo, branch)])

    def put_protection(self, repo, branch, body):
        """Replace the branch protection; the PUT body is sent on stdin, never on the command line."""
        self.run(["api", "--method", "PUT", "repos/%s/branches/%s/protection" % (repo, branch), "--input", "-"],
                 stdin=json.dumps(body))

    def combined_status(self, repo, sha):
        """The combined commit status: ``{"state": ..., "statuses": [...]}``."""
        return self._json(["api", "repos/%s/commits/%s/status" % (repo, sha)])

    def check_runs(self, repo, sha):
        """The check runs for a commit."""
        return self._json(["api", "repos/%s/commits/%s/check-runs" % (repo, sha)]).get("check_runs", [])

    def release_runs(self, repo, head_sha):
        """The workflow runs whose head is ``head_sha`` (the release tool filters these for the Release run)."""
        return self._json(["api", "repos/%s/actions/runs?head_sha=%s" % (repo, head_sha)]).get("workflow_runs", [])

    def tag_sha(self, repo, tag):
        """The commit SHA a tag points at."""
        return self._json(["api", "repos/%s/git/ref/tags/%s" % (repo, tag)])["object"]["sha"]
