#!/usr/bin/env python3
"""Check the web console's spec files against the test contract (PLAN-WEB-001, the W2b decisions table).

Lexical and static: every comment, string, template and regex literal is blanked before a call is
counted, so nothing here parses TypeScript, runs Node or needs an npm install. Every *.spec.ts and
*.test.ts under each root (default: web/, so run from the repository root) is checked outside
node_modules, dist, eslint-fixtures and test-contract-fixtures, the checker's own fixtures. One
`FAIL <path>:<line> <finding-id>` line is printed per finding, every finding, and the exit status
is 1 when any was printed and 0 otherwise. A file that cannot be read or decoded is the `unreadable`
finding and a symlink is the `symlink` finding, never followed: neither is ever a traceback. The
finding ids are fixed and no allowlist, comment or marker silences one:

  wrong-file-name      a *.test.ts file, or a spec outside src/
  no-given-context     an it/test outside every describe whose title starts with `Given `
  it-only describe-only it-skip describe-skip it-todo
                       .only, .skip, .skipIf, .runIf and .todo on it, test and describe
  xit xdescribe        the Jest-style aliases
  empty-test           an it/test without a function body, or with one that is blank once its
                       comments and literals are blanked
  empty-context        a describe with no it beneath it
  multi-expectation    more than one expect( in an it body (expect.any( and its kind do not count)
  no-expectation       a non-empty it body without expect(
  rendered-text-literal
                       expect(<chain ending .text(), .textContent, ?.textContent or .html()>) with a
                       toBe/toEqual/toContain/toMatch argument that is a string, number or regex literal
  tautology            expect(<string, number or boolean literal>) with a literal matcher argument
  unreadable symlink

The last two are substance rules and catch the DIRECT literal form only: a literal first bound to a
variable, or an assertion on a computed value, is allowed (a reviewer catches the former).
"""
import argparse
from itertools import chain
import os
import re

SKIP = {'node_modules', 'dist', 'eslint-fixtures', 'test-contract-fixtures', 'e2e'}
SPEC = ('.spec.ts', '.test.ts')
ITS = {'it', 'test', 'xit'}
DESCRIBES = {'describe', 'xdescribe'}
ALIASES = {'xit', 'xdescribe'}
FOCUS = {('it', 'only'): 'it-only', ('describe', 'only'): 'describe-only',
         ('it', 'skip'): 'it-skip', ('describe', 'skip'): 'describe-skip',
         ('it', 'skipIf'): 'it-skip', ('describe', 'skipIf'): 'describe-skip',
         ('it', 'runIf'): 'it-skip', ('describe', 'runIf'): 'describe-skip',
         ('it', 'todo'): 'it-todo'}
DEPTH = {'(': 1, '[': 1, '{': 1, ')': -1, ']': -1, '}': -1}
# A regex literal starts after an operator, an opening bracket, a newline or a keyword that takes an
# expression; anywhere else a `/` divides. Blanking one keeps its `//` and quotes out of the comment
# and string scan, so a pattern such as /^https?:\/\// cannot blank the rest of its line.
TOKEN = re.compile(r"""
   (?P<comment>//[^\n]*|/\*(?:[^*]|\*(?!/))*\*/)
  |(?P<regex>(?:(?<=\n)[ \t]*|\b(?:return|typeof|case|in|of|instanceof|new|delete|void|do|else|yield|await)[ \t]*|(?<=[\[(,{;:!&|?+=<>^~*%-]))/(?![*?])(?:\\.|\[(?:\\.|[^\]\\])*\]|[^/\\\n\[])+/[a-zuy]*)
  |(?P<string>'(?:\\.|[^'\\\n])*'|"(?:\\.|[^"\\\n])*"|`(?:\\.|[^`\\])*`)""", re.S | re.X)
NON_NEWLINE = re.compile(r'[^\n]')
# A test-defining call, with its modifier chain (`.only`, `.each`, ...) and its first argument group;
# a preceding word, `$` or `.` makes it a member or another identifier (vitest.describe, exit).
CALL = re.compile(r"(?<![\w$.])(describe|it|test|xit|xdescribe)((?:\s*\.[\w$]+)*)\s*\(")
MODIFIER = re.compile(r'\.([\w$]+)')
# The title: the first argument, a string or template literal; anything else reads as no title.
TITLE = re.compile(r"""\s*(?P<q>['"`])(?P<title>(?:\\.|(?!(?P=q))[^\\])*)(?P=q)""")
EXPECT = re.compile(r'(?<![\w$.])expect\s*\(')
BRACKET = re.compile(r'[(){}\[\]]')
STRING = r"""'(?:\\.|[^'\\\n])*'|"(?:\\.|[^"\\\n])*"|`(?:\\.|[^`\\$])*`"""
NUMBER = r'[-+]?(?:\d[\d_]*\.?[\d_]*(?:[eE][-+]?\d+)?|\.\d+)n?'
REGEX = r'/(?:\\.|\[(?:\\.|[^\]\\])*\]|[^/\\\n\[])+/[a-z]*'
TEXT_LITERAL = re.compile(rf'(?:{STRING}|{NUMBER}|{REGEX})\Z')
ANY_LITERAL = re.compile(rf'(?:{STRING}|{NUMBER}|{REGEX}|true|false)\Z')
# The receiver chain of a rendered-text read: .text(), .html(), .textContent or ?.textContent, each
# optionally followed by a non-null `!`; the matcher that follows the expect( call.
RENDERED = re.compile(r'\.\s*(?:(?:text|html)\s*\(\s*\)|textContent)\s*!?\Z')
MATCHER = re.compile(r'\s*\.\s*(?:not\s*\.\s*)?(?:toBe|toEqual|toContain|toMatch)\s*\(')


def blanked(source):
    """The source with every comment, string, template and regex literal replaced by spaces.

    Offsets and line numbers are unchanged, so a finding can be reported on the original line.
    """
    return TOKEN.sub(lambda match: NON_NEWLINE.sub(' ', match.group()), source)


def matching(stripped, open_):
    """Offset of the bracket closing the one at open_; the end of the source when none does."""
    depth = 1
    for bracket in BRACKET.finditer(stripped, open_ + 1):
        depth += DEPTH[bracket.group()]
        if depth == 0:
            return bracket.start()
    return len(stripped)


def body_span(stripped, open_, close):
    """The function argument's body: its brace block, else the expression after `=>`.

    (0, 0) when the call has neither: `it('title')` has no body at all.
    """
    depth = 1
    for bracket in BRACKET.finditer(stripped, open_ + 1, close):
        if all((depth == 1, bracket.group() == '{')):
            return bracket.end(), matching(stripped, bracket.start())
        depth += DEPTH[bracket.group()]
    arrow = stripped.find('=>', open_, close)
    return (arrow + 2, close) if arrow >= 0 else (0, 0)


def calls(stripped, source):
    """Every test-defining call as (head offset, head, modifiers, title, body span, argument span)."""
    out = []
    for match in CALL.finditer(stripped):
        open_, close = match.end() - 1, matching(stripped, match.end() - 1)
        while stripped[close + 1:close + 2] == '(':  # it.each(table)(title, fn): the last group is the arguments
            open_, close = close + 1, matching(stripped, close + 1)
        title = TITLE.match(source, open_ + 1)
        out.append((match.start(), {'test': 'it'}.get(match[1], match[1]), MODIFIER.findall(match[2]),
                    title['title'] if title else '', body_span(stripped, open_, close), (open_, close)))
    return out


def contract(path, source, stripped):
    """The table applied to every test-defining call of one spec."""
    found, items = [], calls(stripped, source)
    for offset, head, mods, title, span, args in items:
        line = source.count('\n', 0, offset) + 1
        found += [(path, line, FOCUS[(head, m)]) for m in mods if (head, m) in FOCUS]
        if head in DESCRIBES:
            checks = [(not any(args[0] < o < args[1] for o, h, *_ in items if h in ITS), 'empty-context')]
        else:
            given = [a0 < offset < a1 for o, h, _, t, _, (a0, a1) in items
                     if h in DESCRIBES and t.startswith('Given ')]
            blank = not stripped[span[0]:span[1]].strip()
            count = min(len(EXPECT.findall(stripped, *span)), 2)
            checks = [(not any(given), 'no-given-context')] + ([] if 'todo' in mods else [  # a todo has no body by design
                (blank, 'empty-test'), (count == 2, 'multi-expectation'), (count == 0 and not blank, 'no-expectation')])
        found += [(path, line, finding) for holds, finding in [(head in ALIASES, head)] + checks if holds]
    return found


def substance(path, source, stripped):
    """The two substance rules over every expect( of one spec, on the direct literal form only."""
    found = []
    for match in EXPECT.finditer(stripped):
        open_ = match.end() - 1
        close = matching(stripped, open_)
        matcher = MATCHER.match(stripped, close + 1)
        if not matcher:
            continue
        end = matching(stripped, matcher.end() - 1)
        actual, expected = source[open_ + 1:close].strip(), source[matcher.end():end].strip()
        line = source.count('\n', 0, match.start()) + 1
        if all((RENDERED.search(stripped[open_ + 1:close].rstrip()), TEXT_LITERAL.match(expected))):
            found.append((path, line, 'rendered-text-literal'))
        elif all((ANY_LITERAL.match(actual), ANY_LITERAL.match(expected))):
            found.append((path, line, 'tautology'))
    return found


def file_findings(path, root):
    """Every finding in one spec: a symlink (never followed), unreadable bytes, its calls, its name."""
    if os.path.islink(path):
        return [(path, 1, 'symlink')]
    try:
        with open(path, 'rb') as handle:
            source = handle.read().decode('utf-8')
    except OSError:
        return [(path, 1, 'unreadable')]
    except UnicodeDecodeError as error:
        return [(path, error.object[:error.start].count(b'\n') + 1, 'unreadable')]
    rel = os.path.relpath(path, root).replace(os.sep, '/')
    stripped = blanked(source)
    return contract(path, source, stripped) + substance(path, source, stripped) + [(path, 1, 'wrong-file-name')] * (
        any((not rel.startswith('src/'), rel.endswith('.test.ts'))))


def check(root):
    """Every finding under one web root, sorted; the skipped directories are never entered."""
    found = []
    for directory, dirs, files in os.walk(root, onerror=lambda error: found.append((error.filename, 1, 'unreadable'))):
        found += [(os.path.join(directory, name), 1, 'symlink')
                  for name in dirs if os.path.islink(os.path.join(directory, name))]
        dirs[:] = [name for name in dirs if name not in SKIP]
        found += [finding for name in sorted(files) if name.endswith(SPEC)
                  for finding in file_findings(os.path.join(directory, name), root)]
    return sorted(found)


def main(argv=None):
    """Check each root and print one FAIL line per finding; exit 1 on any finding, else 0."""
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument('roots', nargs='*', help='a web console directory holding src/ (default: web/)')
    args = parser.parse_args(argv)
    roots = args.roots or ['web']
    for root in roots:  # a missing tree is a usage error, never a silent pass
        os.path.isdir(root) or parser.error(f'{root} is not a directory (run from the repository root)')
    found = sorted(chain.from_iterable(map(check, roots)))
    for path, line, finding in found:
        print(f'FAIL {path}:{line} {finding}')
    return int(bool(found))


if __name__ == '__main__':
    raise SystemExit(main())
