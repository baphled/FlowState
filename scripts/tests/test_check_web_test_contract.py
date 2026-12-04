"""The web test-contract checker against inline specs: every finding id, the lexing rules and the fixtures."""
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
CHECKER = ROOT / 'scripts/check_web_test_contract.py'
SPEC = 'src/views/HomeView.spec.ts'
BODY = 'expect([0].length).toBe(1);'
COMPLIANT = """import { describe, expect, it } from 'vitest';

describe('HomeView', () => {
  describe('Given the placeholder view', () => {
    it('renders the heading', () => {
      expect([0].length).toBe(1);
    });
  });
});
"""
# The offending call of each fixture and the line it sits on in web/test-contract-fixtures/<name>.spec.ts.
FIXTURES = {'focused': (7, 'it-only'), 'skipped': (7, 'it-skip'), 'empty': (7, 'empty-test'),
            'multi-expectation': (7, 'multi-expectation'), 'unstructured': (6, 'no-given-context'),
            'rendered-text-literal': (11, 'rendered-text-literal'), 'tautology': (8, 'tautology')}


class WebTestContract(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)

    def run_checker(self, root):
        """(exit, stdout, stderr) of the checker on one root."""
        result = subprocess.run(['python3', '-B', str(CHECKER), str(root)], capture_output=True, text=True)
        return result.returncode, result.stdout, result.stderr

    def scan(self, sources):
        """Write {relative path: text or bytes} into an empty scratch root; (exit, stdout), stderr never set."""
        shutil.rmtree(self.root, ignore_errors=True)
        (self.root / 'src/views').mkdir(parents=True)
        for name, source in sources.items():
            path = self.root / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(source if isinstance(source, bytes) else source.encode())
        exit_code, stdout, stderr = self.run_checker(self.root)
        self.assertEqual(stderr, '')  # a crash is never a rejection
        return exit_code, stdout

    def lines(self, *findings):
        """The expected stdout: one FAIL line per (relative path, line, finding id), in sorted order."""
        return ''.join(f'FAIL {self.root / path}:{line} {finding}\n' for path, line, finding in findings)

    def assert_rejected(self, source, finding, line=5, path=SPEC):
        self.assertEqual(self.scan({path: source}), (1, self.lines((path, line, finding))))

    def test_compliant_spec_passes(self):
        self.assertEqual(self.scan({SPEC: COMPLIANT}), (0, ''))

    def test_playwright_e2e_spec_is_not_reported(self):
        flow = "test('a flow', async () => {\n  expect(1).toBe(1);\n  expect([0, 0].length).toBe(2);\n});\n"
        self.assertEqual(self.scan({'e2e/turn.spec.ts': flow}), (0, ''))

    def test_it_only(self):
        self.assert_rejected(COMPLIANT.replace("it('renders", "it.only('renders"), 'it-only')

    def test_test_alias_only_is_it_only(self):
        self.assert_rejected(COMPLIANT.replace("it('renders", "test.only('renders"), 'it-only')

    def test_describe_only(self):
        self.assert_rejected(COMPLIANT.replace("describe('Given", "describe.only('Given"), 'describe-only', 4)

    def test_it_skip(self):
        self.assert_rejected(COMPLIANT.replace("it('renders", "it.skip('renders"), 'it-skip')

    def test_conditional_skip_is_it_skip(self):
        for form in ('skipIf(true)', 'runIf(false)'):
            with self.subTest(form):
                self.assert_rejected(COMPLIANT.replace("it('renders", f"it.{form}('renders"), 'it-skip')

    def test_describe_skip(self):
        self.assert_rejected(COMPLIANT.replace("describe('Given", "describe.skip('Given"), 'describe-skip', 4)

    def test_conditional_describe_skip_is_describe_skip(self):
        self.assert_rejected(COMPLIANT.replace("describe('Given", "describe.skipIf(true)('Given"), 'describe-skip', 4)

    def test_xit(self):
        self.assert_rejected(COMPLIANT.replace("it('renders", "xit('renders"), 'xit')

    def test_xdescribe(self):
        self.assert_rejected(COMPLIANT.replace("describe('Given", "xdescribe('Given"), 'xdescribe', 4)

    def test_it_todo(self):
        source = COMPLIANT.replace(f"it('renders the heading', () => {{\n      {BODY}\n    }});", "it.todo('renders the heading');")
        self.assert_rejected(source, 'it-todo')

    def test_empty_test(self):
        forms = {'comment-only body': COMPLIANT.replace(BODY, '// nothing to assert'),
                 'empty function body': COMPLIANT.replace('() => {\n      ' + BODY + '\n    }', 'function () {}'),
                 'no function at all': COMPLIANT.replace(f"it('renders the heading', () => {{\n      {BODY}\n    }});", "it('renders the heading');")}
        for form, source in forms.items():
            with self.subTest(form):
                self.assert_rejected(source, 'empty-test')

    def test_empty_context(self):
        self.assert_rejected(COMPLIANT.replace('  });\n});', "    describe('Given nothing', () => {});\n  });\n});"),
                             'empty-context', 8)

    def test_multi_expectation(self):
        self.assert_rejected(COMPLIANT.replace(BODY, f'{BODY}\n      expect([0, 0].length).toBe(2);'), 'multi-expectation')

    def test_no_expectation(self):
        self.assert_rejected(COMPLIANT.replace(BODY, 'const one = 1;'), 'no-expectation')

    def test_no_given_context(self):
        self.assert_rejected(COMPLIANT.replace("'Given the placeholder view'", "'the placeholder view'"), 'no-given-context')
        self.assert_rejected(COMPLIANT.replace("describe('HomeView', () => {\n  describe('Given the placeholder view', () => {\n", '')
                                               .replace('  });\n});\n', ''), 'no-given-context', 3)

    def test_wrong_file_name(self):
        for path in ('src/views/HomeView.test.ts', 'elsewhere/HomeView.spec.ts'):
            with self.subTest(path):
                self.assert_rejected(COMPLIANT, 'wrong-file-name', 1, path)

    def test_unreadable(self):
        self.assertEqual(self.scan({SPEC: b'// line one\n\xff\xfe not utf-8\n'}), (1, self.lines((SPEC, 2, 'unreadable'))))

    def test_unreadable_directory(self):
        private = self.root / 'src/private'
        private.mkdir(parents=True)
        private.chmod(0)
        try:
            os.listdir(private)
        except OSError:
            pass
        else:  # root, or a filesystem without permission bits: the walk would read it after all
            private.chmod(0o755)
            self.skipTest('directory permissions are not enforced here')
        self.addCleanup(private.chmod, 0o755)
        exit_code, stdout, stderr = self.run_checker(self.root)
        self.assertEqual(stderr, '')
        self.assertEqual((exit_code, stdout), (1, self.lines(('src/private', 1, 'unreadable'))))

    def test_symlink(self):
        self.outside = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.outside, ignore_errors=True)
        violating = COMPLIANT.replace("it('renders", "it.only('renders")
        (self.outside / 'hidden').mkdir()
        (self.outside / 'target.ts').write_text(violating)
        (self.outside / 'hidden' / 'x.spec.ts').write_text(violating)
        (self.root / 'src').mkdir()
        links = [(self.outside / 'target.ts', self.root / 'src/link.spec.ts'), (self.outside / 'hidden', self.root / 'src/linked')]
        try:
            for target, link in links:
                os.symlink(target, link)
        except (AttributeError, NotImplementedError, OSError) as error:
            self.skipTest(f'this platform cannot create symlinks: {error}')
        exit_code, stdout, stderr = self.run_checker(self.root)
        self.assertEqual(stderr, '')
        self.assertEqual((exit_code, stdout), (1, self.lines(('src/link.spec.ts', 1, 'symlink'), ('src/linked', 1, 'symlink'))))

    def test_every_finding_is_reported(self):
        self.assertEqual(self.scan({'src/a.spec.ts': COMPLIANT.replace("it('renders", "it.only('renders"),
                                 'src/b.spec.ts': COMPLIANT.replace(BODY, f'{BODY}\n      expect([0, 0].length).toBe(2);')}),
                         (1, self.lines(('src/a.spec.ts', 5, 'it-only'), ('src/b.spec.ts', 5, 'multi-expectation'))))
        source = COMPLIANT.replace("it('renders", "it.only('renders").replace(BODY, 'const one = 1;')
        self.assertEqual(self.scan({SPEC: source}), (1, self.lines((SPEC, 5, 'it-only'), (SPEC, 5, 'no-expectation'))))

    def test_commented_expectation_is_no_expectation(self):
        self.assert_rejected(COMPLIANT.replace(BODY, "// expect(1).toBe(1);\n      const note = 'expect(1).toBe(1)';"),
                             'no-expectation')

    def test_commented_focus_is_not_a_finding(self):
        source = COMPLIANT.replace("describe('HomeView', () => {", 'describe(\'HomeView\', () => { // it.only( is a comment')
        source = source.replace(BODY, '/* describe.only( it.skip( */ ' + BODY)
        self.assertEqual(self.scan({SPEC: source}), (0, ''))

    def test_literals_are_blanked_before_counting(self):
        sources = {
            '// inside a string title': COMPLIANT.replace("'Given the placeholder view'", "'Given a // literal'"),
            'template literal title': COMPLIANT.replace("'Given the placeholder view'", '`Given the ${n} view`'),
            'regex literal with // and quotes': COMPLIANT.replace(BODY, r"expect(url).toMatch(/^https?:\/\//);" + '\n      return /[\'"]/.test(s);'),
            'expect.any inside the one expectation': COMPLIANT.replace(BODY, 'expect({ n: 1 }).toEqual({ n: expect.any(Number) });'),
            'it.each table': COMPLIANT.replace(f"it('renders the heading', () => {{\n      {BODY}\n    }});", "it.each([1, 2])('renders %i', (n) => {\n      expect(n).toBe(1);\n    });"),
            'expression-bodied arrow': COMPLIANT.replace(f"it('renders the heading', () => {{\n      {BODY}\n    }});", 'it(\'renders the heading\', () => expect([0].length).toBe(1));'),
        }
        for name, source in sources.items():
            with self.subTest(name):
                self.assertEqual(self.scan({SPEC: source}), (0, ''))

    def test_rendered_text_literal_receivers_and_matchers(self):
        receivers = ["wrapper.find('h1').text()", 'el.textContent', 'el?.textContent', 'wrapper.html()',
                     "document.querySelector('h1')?.textContent", 'el.textContent!']
        matchers = ["toBe('FlowState')", "toEqual('FlowState')", "toContain('Flow')", "toMatch('Flow')",
                    'toMatch(/Flow/)', 'toBe(3)', 'not.toBe("x")']
        for receiver in receivers:
            for matcher in matchers:
                with self.subTest(receiver=receiver, matcher=matcher):
                    self.assert_rejected(COMPLIANT.replace(BODY, f'expect({receiver}).{matcher};'),
                                         'rendered-text-literal', 6)

    def test_rendered_text_against_a_non_literal_is_allowed(self):
        for body in ("expect(w.text()).toBe(someVar);", 'expect(el?.textContent).toBe(label.title);',
                     "expect(w.html()).toContain(`<b>${name}</b>`);", "expect(w.text()).toBe(expected());",
                     "expect(err.code).toBe('session_busy');", "expect(w.find('h1').exists()).toBe(true);"):
            with self.subTest(body):
                self.assertEqual(self.scan({SPEC: COMPLIANT.replace(BODY, body)}), (0, ''))

    def test_tautology(self):
        for body in ('expect(true).toBe(true);', 'expect(false).toEqual(false);', 'expect(1).toBe(1);',
                     "expect('a').toBe('a');", "expect('a').toContain('a');", 'expect(2).toEqual(3);'):
            with self.subTest(body):
                self.assert_rejected(COMPLIANT.replace(BODY, body), 'tautology', 6)

    def test_literal_receiver_with_a_non_literal_matcher_is_allowed(self):
        self.assertEqual(self.scan({SPEC: COMPLIANT.replace(BODY, "expect(1).toBe(one);")}), (0, ''))

    def test_substance_findings_are_not_silenced_by_comments(self):
        self.assert_rejected(COMPLIANT.replace(BODY, "// eslint-disable-next-line\n      expect(true).toBe(true); // ok"),
                             'tautology', 7)

    def test_each_fixture_breaks_exactly_one_row(self):
        for fixture, (line, finding) in FIXTURES.items():
            with self.subTest(fixture):
                source = (ROOT / f'web/test-contract-fixtures/{fixture}.spec.ts').read_text()
                path = f'src/views/{fixture}.spec.ts'
                self.assertEqual(self.scan({path: source}), (1, self.lines((path, line, finding))))

    def test_real_scan_passes_and_skips_the_fixture_directory(self):
        self.assertEqual(self.run_checker(ROOT / 'web'), (0, '', ''))

    def test_missing_root_is_a_usage_error_never_a_pass(self):
        exit_code, stdout, stderr = self.run_checker(self.root / 'absent')
        self.assertEqual((exit_code, stdout), (2, ''))
        self.assertIn('is not a directory', stderr)


if __name__ == '__main__':
    unittest.main()
