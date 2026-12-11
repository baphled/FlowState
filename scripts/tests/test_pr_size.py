"""Exercise actual committed diffs, including common size-count bypasses."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import pr_size  # noqa: E402

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / 'scripts/pr_size.py'
CI_ENV = ROOT / '.env.ci'
CI_MAX_LINES = int(dict(line.split('=', 1) for line in CI_ENV.read_text().splitlines()
                        if line and not line.startswith('#'))['FLOWSTATE_PR_MAX_LINES'])


class PRSize(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.git('init', '-q')
        self.git('config', 'user.name', 'Synthetic Fixture')
        self.git('config', 'user.email', 'fixture@example.invalid')
        self.git('config', 'commit.gpgsign', 'false')
        self.git('commit', '--allow-empty', '-qm', 'fixture base')
        self.base = self.git('rev-parse', 'HEAD').strip()

    def git(self, *args):
        return subprocess.check_output(['git', *args], cwd=self.root, text=True)

    def write(self, path, data):
        target = self.root / path
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(data if isinstance(data, bytes) else data.encode())

    def check(self, expected, base=None, extra=(), stage=True):
        if stage:
            self.git('add', '-A')
        self.git('commit', '--allow-empty', '-qm', 'fixture candidate')
        result = subprocess.run([sys.executable, '-B', str(SCRIPT), '--base',
                                 base or self.base, '--head', self.git('rev-parse', 'HEAD').strip(),
                                 *extra], cwd=self.root, capture_output=True, text=True,
                                env=dict(os.environ, MAX_LINES='999999', FLOWSTATE_PR_MAX_LINES=str(CI_MAX_LINES)))
        self.assertEqual(result.returncode, expected, result.stdout + result.stderr)
        return result

    def test_exact_line_boundary_passes(self):
        self.write('source.go', 'line\n' * CI_MAX_LINES)
        self.check(0)

    def test_one_extra_line_fails_even_with_environment_override(self):
        self.write('source.go', 'line\n' * (CI_MAX_LINES + 1))
        self.check(1)

    def test_exact_file_boundary_passes(self):
        for number in range(10):
            self.write(str(number), '')
        self.check(0)

    def test_empty_files_still_count(self):
        for number in range(11):
            self.write(str(number), '')
        self.check(1)

    def test_an_equal_size_replacement_counts_zero_lines(self):
        self.write('source.go', 'old\n' * (CI_MAX_LINES // 2 + 1))
        self.git('add', '-A'); self.git('commit', '-qm', 'fixture old content')
        self.base = self.git('rev-parse', 'HEAD').strip()
        self.write('source.go', 'new\n' * (CI_MAX_LINES // 2 + 1))
        self.check(0)

    def test_pure_deletion_above_the_budget_counts_zero_lines(self):
        self.write('doomed.go', 'line\n' * (CI_MAX_LINES + 1))
        self.git('add', '-A'); self.git('commit', '-qm', 'fixture doomed file')
        self.base = self.git('rev-parse', 'HEAD').strip()
        (self.root / 'doomed.go').unlink()
        self.check(0)

    def test_deletion_at_the_line_budget_counts_zero_lines(self):
        self.write('doomed.go', 'line\n' * CI_MAX_LINES)
        self.git('add', '-A'); self.git('commit', '-qm', 'fixture doomed file')
        self.base = self.git('rev-parse', 'HEAD').strip()
        (self.root / 'doomed.go').unlink()
        self.check(0)

    def commit_base(self):
        self.git('add', '-A'); self.git('commit', '-qm', 'fixture old content')
        self.base = self.git('rev-parse', 'HEAD').strip()

    def totals(self, expected_exit):
        return json.loads(self.check(expected_exit).stdout)['totals']

    def test_net_lines_in_one_file(self):
        self.write('a.go', 'old\n' * 200)
        self.commit_base()
        self.write('a.go', 'new\n' * 700)
        totals = self.totals(0)
        self.assertEqual(totals['changed_lines'], 500)
        self.assertEqual(totals['changed_bytes'], 2800)

    def test_net_lines_are_pr_wide_not_per_file(self):
        self.write('gone.go', 'old\n' * 200)
        self.commit_base()
        (self.root / 'gone.go').unlink()
        self.write('new.go', 'new\n' * 700)
        self.assertEqual(self.totals(0)['changed_lines'], 500)

    def test_net_lines_at_the_boundary_pass(self):
        self.write('a.go', 'old\n' * 200)
        self.commit_base()
        self.write('a.go', 'new\n' * 800)
        self.assertEqual(self.totals(0)['changed_lines'], 600)

    def test_net_lines_one_over_the_boundary_fail(self):
        self.write('a.go', 'old\n' * 200)
        self.commit_base()
        self.write('a.go', 'new\n' * 801)
        self.assertEqual(self.totals(1)['changed_lines'], 601)

    def test_net_lines_never_go_negative(self):
        self.write('a.go', 'old\n' * 500)
        self.commit_base()
        self.write('a.go', 'new\n' * 100)
        self.assertEqual(self.totals(0)['changed_lines'], 0)

    def test_pure_deletion_reports_zero(self):
        self.write('a.go', 'old\n' * 50)
        self.commit_base()
        (self.root / 'a.go').unlink()
        totals = self.totals(0)
        self.assertEqual((totals['changed_lines'], totals['changed_bytes']), (0, 0))

    def test_replacement_counts_zero_lines_and_the_new_bytes(self):
        self.write('a.go', 'old\n' * 300)
        self.commit_base()
        self.write('a.go', 'brand new\n' * 300)
        totals = self.totals(0)
        self.assertEqual((totals['changed_lines'], totals['changed_bytes']), (0, 3000))

    def test_rename_without_edits_reports_zero(self):
        self.write('before.go', 'line\n' * 50)
        self.commit_base()
        (self.root / 'before.go').rename(self.root / 'after.go')
        totals = self.totals(0)
        self.assertEqual((totals['changed_lines'], totals['files']), (0, 2))

    def test_byte_cap_fails_even_at_net_zero_lines(self):
        self.write('a.go', 'o' * 10 + '\n')
        self.commit_base()
        self.write('a.go', 'n' * (128 * 1024) + '\n')
        totals = self.totals(1)
        self.assertEqual(totals['changed_lines'], 0)
        self.assertGreater(totals['changed_bytes'], 128 * 1024)

    def test_binary_counts_new_bytes_only(self):
        self.write('f.bin', b'\0' * 100)
        self.commit_base()
        self.write('f.bin', b'\0' * 50)
        totals = self.totals(0)
        self.assertEqual((totals['changed_lines'], totals['changed_bytes']), (0, 50))

    def test_measure_live_matches_measure_on_the_committed_change(self):
        self.write('a.go', 'old\n' * 200)
        self.write('gone.go', 'old\n' * 30)
        self.commit_base()
        (self.root / 'gone.go').unlink()
        self.write('a.go', 'new\n' * 700)
        self.write('fresh.go', 'x\n' * 5)
        cwd = os.getcwd()
        os.chdir(self.root)
        self.addCleanup(os.chdir, cwd)
        live = pr_size.measure_live(self.base)
        self.git('add', '-A'); self.git('commit', '-qm', 'fixture candidate')
        committed = pr_size.measure(self.base, self.git('rev-parse', 'HEAD').strip())
        self.assertEqual(live, committed)
        self.assertEqual(live['changed_lines'], 475)

    def test_test_docs_lockfiles_and_attributes_cannot_hide_lines(self):
        for path in ('unit_test.go', 'guide.md', 'go.sum', 'deps.lock'):
            self.write(path, 'line\n' * (CI_MAX_LINES // 4 + 1))
        self.write('.gitattributes', '* -diff\n')
        self.check(1)

    def test_a_rename_without_edits_counts_zero_lines(self):
        self.write('before.go', 'line\n' * (CI_MAX_LINES // 2 + 1))
        self.git('add', '-A'); self.git('commit', '-qm', 'fixture before move')
        self.base = self.git('rev-parse', 'HEAD').strip()
        (self.root / 'before.go').rename(self.root / 'after.go')
        self.check(0)

    def test_deleting_a_large_binary_adds_no_bytes(self):
        self.write('fixture.bin', b'\0' * 131073)
        self.git('add', '-A'); self.git('commit', '-qm', 'fixture binary')
        self.base = self.git('rev-parse', 'HEAD').strip()
        (self.root / 'fixture.bin').unlink()
        self.check(0)

    def test_deleting_a_large_text_file_adds_no_bytes(self):
        self.write('big.go', ('x' * 99 + '\n') * 1400)
        self.git('add', '-A'); self.git('commit', '-qm', 'fixture big text')
        self.base = self.git('rev-parse', 'HEAD').strip()
        (self.root / 'big.go').unlink()
        self.check(0)

    def test_binary_boundary_passes(self):
        self.write('fixture.bin', b'\0' * 131072)
        self.check(0)

    def test_binary_overflow_fails(self):
        self.write('fixture.bin', b'\0' * 131073)
        self.check(1)

    def test_large_blob_fails_closed(self):
        self.write('one-line.txt', b'x' * 1048577)
        self.check(1)

    def test_minified_text_cannot_hide_behind_one_line(self):
        self.write('minified.js', b'x' * 131073)
        self.check(1)

    def test_divergent_target_requires_refresh(self):
        self.git('checkout', '-qb', 'other')
        self.git('commit', '--allow-empty', '-qm', 'fixture alternate target')
        other = self.git('rev-parse', 'HEAD').strip()
        self.git('checkout', '--detach', self.base)
        self.check(1, base=other)

    def test_gitlink_cannot_be_hidden_as_zero_lines(self):
        self.git('update-index', '--add', '--cacheinfo', '160000', self.base, 'submodule')
        self.check(1, stage=False)

    def test_candidate_submodule_ignore_cannot_hide_gitlink(self):
        self.write('.gitmodules', '[submodule "nested"]\n path = nested\n ignore = all\n')
        self.git('add', '.gitmodules')
        self.git('update-index', '--add', '--cacheinfo', '160000', self.base, 'nested')
        self.check(1, stage=False)

    def test_local_submodule_ignore_cannot_hide_gitlink(self):
        self.git('config', 'diff.ignoreSubmodules', 'all')
        self.git('update-index', '--add', '--cacheinfo', '160000', self.base, 'nested')
        self.check(1, stage=False)

    def test_unusual_filename_is_not_ignored(self):
        self.write('space and\nnewline.go', 'line\n' * (CI_MAX_LINES + 1))
        self.check(1)

    def test_unresolved_base_fails_closed(self):
        self.check(1, base='f' * 40)

    def test_ref_option_injection_fails_closed(self):
        self.check(2, base='--all')

    def test_no_command_line_limit_override(self):
        self.check(2, extra=('--max-lines', '999999'))

    def test_ci_constant_is_the_documented_dotenv_default(self):
        example = (ROOT / '.env.example').read_text()
        self.assertIn(f'FLOWSTATE_PR_MAX_LINES={CI_MAX_LINES}', example)
        self.assertGreater(CI_MAX_LINES, 0)

    def test_workflows_load_budget_from_immutable_target(self):
        for name in ('ci-next.yml', 'ci.yml'):
            source = (ROOT / '.github/workflows' / name).read_text()
            self.assertIn('git show "$BASE_SHA:.env.ci"', source)
            self.assertIn('export FLOWSTATE_PR_MAX_LINES', source)
            self.assertIn('export FLOWSTATE_PR_MAX_FILES', source)

    def test_build_requires_scope_gate_in_both_workflows(self):
        for name in ('ci-next.yml', 'ci.yml'):
            source = (ROOT / '.github/workflows' / name).read_text()
            build = source.split('  build:\n', 1)[1].split('\n  security:', 1)[0]
            with self.subTest(workflow=name):
                self.assertIn('scope', build.split('needs: [', 1)[1].split(']', 1)[0])


if __name__ == '__main__':
    unittest.main()
