"""Branch-protection payloads for the release tool: build the PUT body from a GET backup, derive the
lift and restore payloads, and compare a restored protection against its backup.

GitHub's branch-protection GET body and PUT body differ in shape. The GET body wraps flags as
``{"enabled": bool}``, carries ``url`` fields, and lists required contexts under both ``contexts`` and a
``checks`` array; the PUT body takes plain booleans, a single ``contexts`` list, and an explicit
``restrictions`` key. ``get_to_put`` converts one to the other. ``lift_payload`` relaxes only the two
fields the release lift changes (``enforce_admins`` off, ``required_pull_request_reviews`` null);
``restore_payload`` reproduces the backup unchanged. ``restored_matches`` reduces both bodies to the
compared fields and names the first that differs. ``require_restorable`` refuses, before any protection is
lifted, a backup that could not be safely restored.

The comparison fields are ported from ``pipeline/protection_compare.py`` with ``required_linear_history``
appended, so a change to linear history between lift and restore is detected.
"""

# The nine fields the restore check compares, in a fixed order so "first differing field" is well defined.
FIELDS = ("enforce_admins", "required_approving_review_count", "dismiss_stale_reviews", "strict",
          "required_contexts", "allow_force_pushes", "allow_deletions", "required_conversation_resolution",
          "required_linear_history")

# The exact keys a branch-protection PUT body carries, in order.
PUT_KEYS = ("required_status_checks", "enforce_admins", "required_pull_request_reviews", "restrictions",
            "allow_force_pushes", "allow_deletions", "required_conversation_resolution",
            "required_linear_history")

# The review sub-flags a PUT body keeps; the count is carried through, the rest are booleans.
REVIEW_KEYS = ("dismiss_stale_reviews", "require_code_owner_reviews", "require_last_push_approval",
               "required_approving_review_count")

REQUIRED_BACKUP_FIELDS = ("required_status_checks", "enforce_admins", "required_pull_request_reviews")


class ProtectionError(ValueError):
    """A backup that cannot be turned into a safe restore payload."""


def _flag(value):
    """Reduce a protection flag to a plain boolean, unwrapping the GET body's ``{"enabled": bool}``."""
    if isinstance(value, dict):
        value = value.get("enabled")
    return bool(value)


def _contexts(checks):
    """The sorted union of the ``contexts`` list and the contexts named in the ``checks`` array."""
    contexts = set(checks.get("contexts") or [])
    contexts |= {c.get("context") for c in checks.get("checks") or [] if isinstance(c, dict) and c.get("context")}
    return sorted(contexts)


def _reviews_put(reviews):
    """The PUT ``required_pull_request_reviews`` object, or None; booleans are unwrapped, the count kept."""
    if not isinstance(reviews, dict):
        return None
    body = {key: reviews[key] for key in REVIEW_KEYS if key in reviews}
    for key in ("dismiss_stale_reviews", "require_code_owner_reviews", "require_last_push_approval"):
        if key in body:
            body[key] = _flag(body[key])
    return body


def get_to_put(backup):
    """Build a branch-protection PUT body from a GET backup: plain booleans, explicit restrictions, no urls."""
    checks = backup.get("required_status_checks") or {}
    return {
        "required_status_checks": {"strict": _flag(checks.get("strict")), "contexts": _contexts(checks)},
        "enforce_admins": _flag(backup.get("enforce_admins")),
        "required_pull_request_reviews": _reviews_put(backup.get("required_pull_request_reviews")),
        "restrictions": None,
        "allow_force_pushes": _flag(backup.get("allow_force_pushes")),
        "allow_deletions": _flag(backup.get("allow_deletions")),
        "required_conversation_resolution": _flag(backup.get("required_conversation_resolution")),
        "required_linear_history": _flag(backup.get("required_linear_history")),
    }


def lift_payload(backup):
    """The PUT body that relaxes main for a release: the restore body with admin and PR review dropped."""
    payload = get_to_put(backup)
    payload["enforce_admins"] = False
    payload["required_pull_request_reviews"] = None
    return payload


def restore_payload(backup):
    """The PUT body that restores main to its backed-up protection, unchanged from the backup."""
    return get_to_put(backup)


def _reduce(body):
    """Reduce either protection shape to the compared fields."""
    checks = body.get("required_status_checks") or {}
    reviews = body.get("required_pull_request_reviews") or {}
    return {
        "enforce_admins": _flag(body.get("enforce_admins")),
        "required_approving_review_count": reviews.get("required_approving_review_count"),
        "dismiss_stale_reviews": _flag(reviews.get("dismiss_stale_reviews")),
        "strict": _flag(checks.get("strict")),
        "required_contexts": _contexts(checks),
        "allow_force_pushes": _flag(body.get("allow_force_pushes")),
        "allow_deletions": _flag(body.get("allow_deletions")),
        "required_conversation_resolution": _flag(body.get("required_conversation_resolution")),
        "required_linear_history": _flag(body.get("required_linear_history")),
    }


def restored_matches(backup, after):
    """Compare the restored protection with its backup; return (True, '') or (False, first differing field)."""
    want, got = _reduce(backup), _reduce(after)
    for field in FIELDS:
        if want[field] != got[field]:
            return (False, field)
    return (True, "")


def require_restorable(backup):
    """Refuse, before any protection is lifted, a backup that could not be safely restored; else its payload."""
    if not isinstance(backup, dict):
        raise ProtectionError("backup is not an object")
    if not backup:
        raise ProtectionError("backup is empty")
    for field in REQUIRED_BACKUP_FIELDS:
        if field not in backup:
            raise ProtectionError("backup is missing " + field)
    if not _flag(backup.get("enforce_admins")):
        raise ProtectionError("backup is already lifted (enforce_admins off)")
    if backup.get("restrictions") is not None:
        raise ProtectionError("backup carries non-null restrictions")
    return restore_payload(backup)
