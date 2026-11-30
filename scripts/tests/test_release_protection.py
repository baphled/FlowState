"""Behavioural specs for scripts/release_protection: GET->PUT payload, lift, restore and the restore comparison.

One behaviour per test with explicit setup. The GET fixture mirrors the shape GitHub returns for a protected
branch (flags wrapped as {"enabled": bool}, contexts under both "contexts" and "checks", url fields present),
so the conversion to a PUT body is exercised against the real shape the release tool reads back.
"""
import unittest

from scripts.release_protection import (FIELDS, PUT_KEYS, ProtectionError, get_to_put, lift_payload,
                                        require_restorable, restore_payload, restored_matches)


def _get_body():
    """A realistic branch-protection GET body for a protected main."""
    return {
        "url": "https://api.github.com/repos/o/r/branches/main/protection",
        "required_status_checks": {
            "url": "https://api.github.com/...",
            "strict": True,
            "contexts": ["Build", "Lint & Format"],
            "checks": [{"context": "Build", "app_id": 1}, {"context": "Lint & Format", "app_id": 1}],
        },
        "required_pull_request_reviews": {
            "url": "https://api.github.com/...",
            "dismiss_stale_reviews": True,
            "require_code_owner_reviews": False,
            "require_last_push_approval": False,
            "required_approving_review_count": 1,
        },
        "enforce_admins": {"url": "https://api.github.com/...", "enabled": True},
        "required_linear_history": {"enabled": False},
        "allow_force_pushes": {"enabled": False},
        "allow_deletions": {"enabled": False},
        "required_conversation_resolution": {"enabled": True},
    }


class GetToPutSpec(unittest.TestCase):
    def test_put_body_has_exactly_the_eight_put_keys(self):
        self.assertEqual(tuple(get_to_put(_get_body())), PUT_KEYS)

    def test_flags_are_unwrapped_to_plain_booleans(self):
        put = get_to_put(_get_body())
        self.assertIs(put["enforce_admins"], True)
        self.assertIs(put["allow_force_pushes"], False)
        self.assertIs(put["required_conversation_resolution"], True)

    def test_url_fields_are_dropped_from_status_checks(self):
        put = get_to_put(_get_body())
        self.assertEqual(set(put["required_status_checks"]), {"strict", "contexts"})

    def test_contexts_merge_contexts_and_checks_lists(self):
        put = get_to_put(_get_body())
        self.assertEqual(put["required_status_checks"]["contexts"], ["Build", "Lint & Format"])

    def test_restrictions_is_always_an_explicit_null(self):
        self.assertIsNone(get_to_put(_get_body())["restrictions"])

    def test_pull_request_reviews_keeps_only_the_put_review_keys(self):
        reviews = get_to_put(_get_body())["required_pull_request_reviews"]
        self.assertEqual(set(reviews), {"dismiss_stale_reviews", "require_code_owner_reviews",
                                        "require_last_push_approval", "required_approving_review_count"})
        self.assertEqual(reviews["required_approving_review_count"], 1)


class LiftAndRestoreSpec(unittest.TestCase):
    def test_lift_differs_from_restore_only_in_admin_and_review(self):
        backup = _get_body()
        lift, restore = lift_payload(backup), restore_payload(backup)
        changed = {k for k in PUT_KEYS if lift[k] != restore[k]}
        self.assertEqual(changed, {"enforce_admins", "required_pull_request_reviews"})

    def test_lift_turns_enforce_admins_off_and_reviews_null(self):
        lift = lift_payload(_get_body())
        self.assertIs(lift["enforce_admins"], False)
        self.assertIsNone(lift["required_pull_request_reviews"])

    def test_restore_reproduces_the_backup_protection(self):
        self.assertEqual(restore_payload(_get_body()), get_to_put(_get_body()))


class RestoredMatchesSpec(unittest.TestCase):
    def test_identical_bodies_match(self):
        self.assertEqual(restored_matches(_get_body(), _get_body()), (True, ""))

    def test_a_dropped_required_context_is_named(self):
        after = _get_body()
        after["required_status_checks"]["contexts"] = ["Build"]
        after["required_status_checks"]["checks"] = [{"context": "Build", "app_id": 1}]
        self.assertEqual(restored_matches(_get_body(), after), (False, "required_contexts"))

    def test_a_changed_conversation_resolution_is_named(self):
        after = _get_body()
        after["required_conversation_resolution"] = {"enabled": False}
        self.assertEqual(restored_matches(_get_body(), after), (False, "required_conversation_resolution"))

    def test_a_still_lifted_protection_is_reported_as_differing(self):
        self.assertEqual(restored_matches(_get_body(), lift_payload(_get_body())), (False, "enforce_admins"))

    def test_linear_history_difference_is_detected(self):
        after = _get_body()
        after["required_linear_history"] = {"enabled": True}
        self.assertEqual(restored_matches(_get_body(), after), (False, "required_linear_history"))

    def test_a_get_body_matches_its_own_put_form(self):
        self.assertEqual(restored_matches(_get_body(), get_to_put(_get_body())), (True, ""))

    def test_an_omitted_flag_counts_as_false(self):
        after = _get_body()
        del after["allow_deletions"]
        self.assertEqual(restored_matches(_get_body(), after), (True, ""))


class RequireRestorableSpec(unittest.TestCase):
    def test_a_valid_backup_returns_its_restore_payload(self):
        self.assertEqual(require_restorable(_get_body()), restore_payload(_get_body()))

    def test_a_list_is_refused(self):
        with self.assertRaises(ProtectionError):
            require_restorable([])

    def test_an_empty_body_is_refused(self):
        with self.assertRaises(ProtectionError):
            require_restorable({})

    def test_a_missing_required_field_is_refused(self):
        backup = _get_body()
        del backup["enforce_admins"]
        with self.assertRaises(ProtectionError):
            require_restorable(backup)

    def test_an_already_lifted_backup_is_refused(self):
        backup = _get_body()
        backup["enforce_admins"] = {"enabled": False}
        with self.assertRaises(ProtectionError):
            require_restorable(backup)

    def test_a_backup_missing_the_review_rule_is_refused(self):
        backup = _get_body()
        del backup["required_pull_request_reviews"]
        with self.assertRaises(ProtectionError):
            require_restorable(backup)

    def test_a_backup_with_non_null_restrictions_is_refused(self):
        backup = _get_body()
        backup["restrictions"] = {"users": ["someone"]}
        with self.assertRaises(ProtectionError):
            require_restorable(backup)

    def test_the_compared_fields_are_fixed_and_ordered(self):
        self.assertEqual(FIELDS[4], "required_contexts")
        self.assertEqual(FIELDS[-1], "required_linear_history")


if __name__ == "__main__":
    unittest.main()
