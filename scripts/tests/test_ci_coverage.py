"""Every scripts/tests suite must be run by a workflow that has no path filter."""
from pathlib import Path
import tempfile
import unittest

from scripts import ci_coverage

# Suites deliberately not run in CI: {file name: reason}. Starts empty.
ALLOWLIST = {}
MAKEFILE = "check-x: dep ## doc\n\tpython3 -B -m unittest discover -s scripts/tests -p 'test_x_*.py'\n\t$(MAKE) inner\n" \
           "dep:\n\tpython3 -m unittest scripts.tests.test_dep -v\ninner:\n\tpython3 -m unittest discover -p test_inner.py\n" \
           "unused:\n\tpython3 -m unittest discover -p test_unused.py\n"
ON = "on:\n  push:\n    branches: [next]\n  pull_request:\n    branches: [next]\n"


def wf(steps, job_if="", on=ON):
    """A workflow with one job whose steps are the given text (6-space indented)."""
    return f"name: t\n{on}jobs:\n  j:\n{job_if}    steps:\n{steps}"


NEXT = wf("      - name: Run make check-x\n        run: make check-x\n"
          "      - run: python3 -B -m unittest discover -s scripts/tests -p \"test_direct.py\" -v\n")
MAKE_STEP = "      - run: make check-x\n"
def build(root, names, makefile=MAKEFILE, nxt=NEXT, pr="name: p\n"):
    (root / ".github/workflows").mkdir(parents=True)
    (root / "scripts/tests").mkdir(parents=True)
    for name in names:
        (root / "scripts/tests" / name).write_text("")
    (root / ".github/workflows/ci-next.yml").write_text(nxt)
    (root / ".github/workflows/pr-validation.yml").write_text(pr)
    (root / "Makefile").write_text(makefile)


class FixtureTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)

    def test_covered_suites_are_not_reported(self):
        build(self.root, ["test_x_a.py", "test_dep.py", "test_inner.py", "test_direct.py"])
        self.assertEqual(ci_coverage.uncovered(self.root), [])

    def test_suite_only_reachable_from_unused_target_is_reported(self):
        build(self.root, ["test_unused.py", "test_zz_probe.py"])
        self.assertEqual(ci_coverage.uncovered(self.root), ["test_unused.py", "test_zz_probe.py"])

    def test_allowlisted_suite_is_not_reported(self):
        build(self.root, ["test_zz_probe.py"])
        self.assertEqual(ci_coverage.uncovered(self.root, {"test_zz_probe.py": "why"}), [])

    def test_missing_workflow_raises(self):
        build(self.root, [])
        (self.root / ".github/workflows/pr-validation.yml").unlink()
        with self.assertRaises(OSError):
            ci_coverage.uncovered(self.root)

    def test_missing_makefile_raises(self):
        build(self.root, [])
        (self.root / "Makefile").unlink()
        with self.assertRaises(OSError):
            ci_coverage.uncovered(self.root)

    def test_pr_validation_workflow_counts(self):
        pr = wf("      - run: python3 -m unittest scripts.tests.test_pv\n")
        build(self.root, ["test_pv.py"], pr=pr)
        self.assertEqual(ci_coverage.uncovered(self.root), [])

    def uncovered_with(self, nxt, makefile=MAKEFILE):
        build(self.root, ["test_x_a.py"], makefile=makefile, nxt=nxt)
        return ci_coverage.uncovered(self.root)

    def test_block_run_credits_suite(self):
        step = "      - run: |\n          echo hi\n          make check-x\n"
        self.assertEqual(self.uncovered_with(wf(step)), [])

    def test_pull_request_if_credits_suite(self):
        step = "      - if: github.event_name == 'pull_request'\n        run: make check-x\n"
        self.assertEqual(self.uncovered_with(wf(step)), [])

    def test_job_always_if_credits_suite(self):
        self.assertEqual(self.uncovered_with(wf(MAKE_STEP, "    if: ${{ always() }}\n")), [])

    def test_commented_out_runner_is_uncovered(self):
        step = "      - run: |\n          # make check-x\n          echo hi\n"
        self.assertEqual(self.uncovered_with(wf(step)), ["test_x_a.py"])

    def test_commented_out_recipe_line_is_uncovered(self):
        makefile = "check-x:\n\t# python3 -m unittest scripts.tests.test_x_a\n\techo hi\n"
        self.assertEqual(self.uncovered_with(wf(MAKE_STEP), makefile), ["test_x_a.py"])

    def test_step_name_with_make_command_is_uncovered(self):
        step = "      - name: make check-x\n        run: echo hi\n"
        self.assertEqual(self.uncovered_with(wf(step)), ["test_x_a.py"])

    def test_non_unittest_dash_p_is_uncovered(self):
        step = "      - run: mkdir -p test_x_a.py\n"
        self.assertEqual(self.uncovered_with(wf(step)), ["test_x_a.py"])

    def test_step_if_push_only_is_uncovered(self):
        step = "      - if: github.event_name == 'push'\n        run: make check-x\n"
        self.assertEqual(self.uncovered_with(wf(step)), ["test_x_a.py"])

    def test_job_if_push_only_is_uncovered(self):
        job_if = "    if: github.event_name == 'push'\n"
        self.assertEqual(self.uncovered_with(wf(MAKE_STEP, job_if)), ["test_x_a.py"])

    def test_multiline_if_is_uncovered(self):
        step = "      - if: >-\n          always()\n        run: make check-x\n"
        self.assertEqual(self.uncovered_with(wf(step)), ["test_x_a.py"])

    def test_pull_request_trigger_with_paths_is_uncovered(self):
        on = "on:\n  pull_request:\n    paths:\n      - 'docs/**'\n"
        self.assertEqual(self.uncovered_with(wf(MAKE_STEP, on=on)), ["test_x_a.py"])

    def test_push_only_trigger_is_uncovered(self):
        self.assertEqual(self.uncovered_with(wf(MAKE_STEP, on="on:\n  push:\n")), ["test_x_a.py"])


class RepositoryTest(unittest.TestCase):
    def test_every_suite_is_run_by_an_unfiltered_workflow(self):
        missing = ci_coverage.uncovered(ci_coverage.ROOT, ALLOWLIST)
        self.assertEqual(missing, [], "suites no CI step runs: " + ", ".join(missing))

    def test_allowlist_entries_name_a_reason(self):
        self.assertTrue(all(reason.strip() for reason in ALLOWLIST.values()))


if __name__ == "__main__":
    unittest.main()
