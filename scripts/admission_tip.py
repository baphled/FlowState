"""Resolve the trusted tip of the integration branch from the remote and fetch it into a private bare repository.

`base_checkers.py run-gate` and the runner packaging share `resolve_tip`: one choice of tip, never a fallback to
the checkout or to a remote-tracking ref. Every git call runs from a fresh directory with a pinned environment, so
the caller's `GIT_*` variables, the checkout's configuration and any repository above the temporary directory take
no part. The validators copy `reconcile_config` (a file fetched from the tip); the tests hold the two equal.
"""
import ast
import importlib.util
import json
import os
import re
import subprocess
import tempfile
from pathlib import PurePosixPath

TIMEOUT = 30
PROTOCOLS = 'file:https:ssh'
CONFIG_LIMIT = 128 * 1024
SHA = re.compile(r'[0-9a-f]{40}')
URL = re.compile(r'(?:[A-Za-z][A-Za-z0-9+.-]*://\S+|[A-Za-z0-9_.-]+@[A-Za-z0-9_.-]+:\S+|/\S+)')
BRANCH = re.compile(r'[A-Za-z0-9_][A-Za-z0-9_./-]*')
REGULAR_ENTRIES = ((b'100644', b'blob'), (b'100755', b'blob'))


class TipError(Exception):
    """The trusted tip could not be resolved, fetched or read; callers must fail closed."""


def valid_url(url):
    """`reconcile_config.valid_remote_url` plus NUL, which its `\\S` admits: a real URL, never an option or `ext::`."""
    return (isinstance(url, str) and bool(URL.fullmatch(url)) and not url.startswith(('-', 'ext::'))
            and '\x00' not in url)


def valid_branch(name):
    """Equal to `reconcile_config.valid_branch`: a conservative ref name."""
    return (isinstance(name, str) and bool(BRANCH.fullmatch(name)) and '..' not in name
            and '//' not in name and not name.endswith(('/', '.', '.lock')))


def _checked(url, branch):
    if not valid_url(url) or not valid_branch(branch):
        raise TipError('remote url or integration branch is not valid')
    return url, branch


def remote(data):
    """The validated `(remote.url, integration_branch)` of a reconcile.json document given as bytes; anything else raises."""
    try:
        document = json.loads(data)
        url, branch = document['remote']['url'], document['integration_branch']
    except (KeyError, TypeError, ValueError):
        raise TipError('reconcile.json lacks a valid remote.url or integration_branch') from None
    return _checked(url, branch)


def pinned_env(ceiling):
    """The environment of every git call: no inherited `GIT_*` variable or API token, configuration files pinned to
    /dev/null, no prompt, a protocol allow-list, and discovery stopped at `ceiling`, the parent of the fresh cwd."""
    env = {k: v for k, v in os.environ.items() if not k.startswith('GIT_') and k not in ('GITHUB_TOKEN', 'GH_TOKEN')}
    env.update(GIT_CONFIG_GLOBAL='/dev/null', GIT_CONFIG_SYSTEM='/dev/null', GIT_CONFIG_NOSYSTEM='1',
               GIT_TERMINAL_PROMPT='0', GIT_ALLOW_PROTOCOL=PROTOCOLS, GIT_CEILING_DIRECTORIES=ceiling)
    return env


def git_at(args, cwd, timeout=TIMEOUT):
    """Run one git call from the fresh directory `cwd` and return stdout; a non-zero exit, a timeout or a missing binary
    raises TipError, never naming the arguments: the URL may carry credentials."""
    label = args[0] if not args[0].startswith('-') else args[1]
    try:
        done = subprocess.run(['git', *args], capture_output=True, timeout=timeout, cwd=cwd,
                              env=pinned_env(os.path.dirname(os.path.abspath(cwd))))
    except (subprocess.TimeoutExpired, OSError) as error:
        raise TipError('git ' + label + ' failed: ' + type(error).__name__) from None
    if done.returncode:
        raise TipError('git ' + label + ' exited ' + str(done.returncode))
    return done.stdout


def resolve_tip(url, branch, timeout=TIMEOUT):
    """The one choice of tip: `git ls-remote` for `refs/heads/<branch>` at `url`, which must answer exactly one row for
    that ref with a 40-hex SHA; an unreachable remote, a failed or timed-out call and a malformed answer raise."""
    _checked(url, branch)
    ref = 'refs/heads/' + branch
    with tempfile.TemporaryDirectory(prefix='admission-tip-') as empty:
        out = git_at(['ls-remote', '--', url, ref], empty, timeout)
    sha, _, tail = out.partition(b'\t')
    if tail != ref.encode() + b'\n' or not SHA.fullmatch(sha.decode('ascii', 'replace')):
        raise TipError('ls-remote did not answer exactly the requested ref at a full SHA')
    return sha.decode()


def fetch_tip(url, branch, tip, root, timeout=TIMEOUT):
    """Fetch `refs/heads/<branch>` at `url` into the private bare repository under `root` and return its path; the
    fetched commit must equal `tip`, so a tip that moved between resolution and fetch raises."""
    _checked(url, branch)
    empty, bare = tempfile.mkdtemp(dir=os.path.abspath(root)), os.path.abspath(os.path.join(root, 'tip.git'))
    git_at(['init', '--bare', '--quiet', bare], empty, timeout)
    git_at(['--git-dir=' + bare, 'fetch', '--quiet', '--no-tags', '--', url, 'refs/heads/' + branch], empty, timeout)
    fetched = git_at(['--git-dir=' + bare, 'rev-parse', '--verify', 'FETCH_HEAD'], empty, timeout).strip()
    if fetched != tip.encode():
        raise TipError('the fetched commit is not the resolved tip')
    return bare


def tip_blobs(bare, root, tip, paths, timeout=TIMEOUT):
    """Map each path in `paths` to its bytes at `tip`: each must be a regular blob of at most CONFIG_LIMIT bytes."""
    empty, blobs = tempfile.mkdtemp(dir=os.path.abspath(root)), {}  # git runs from here, so root must be absolute
    for row in filter(None, git_at(['--git-dir=' + bare, 'ls-tree', '-rzl', tip, '--', *paths], empty, timeout).split(b'\0')):
        attrs, name = row.split(b'\t', 1)
        mode, kind, oid, size = attrs.split()
        if (mode, kind) not in REGULAR_ENTRIES or int(size) > CONFIG_LIMIT:
            raise TipError('tip entry is not a regular bounded blob: ' + name.decode('utf-8', 'replace'))
        blobs[name.decode()] = git_at(['--git-dir=' + bare, 'cat-file', 'blob', oid.decode()], empty, timeout)
    if set(paths) - set(blobs):
        raise TipError('the tip lacks gate files: ' + ', '.join(sorted(set(paths) - set(blobs))))
    return blobs


def closure_failures(sources, listed):
    """Gate modules that import a `scripts` module outside `listed` (paths) or use `importlib` or `__import__`."""
    failures = []
    for name, source in sources.items():
        try:
            tree = ast.parse(source)
        except (SyntaxError, ValueError):
            failures.append(name + ': invalid Python')
            continue
        for node in ast.walk(tree):
            failures += [name + ': ' + m for m in _imports(name, node) if m.split('.')[0] in ('scripts', 'importlib', '__import__')
                         and m.replace('.', '/') + '.py' not in listed]
    return failures


def _imports(name, node):
    """Absolute module names one import statement binds or reads (`__import__` for a call to it or to import_module,
    nothing for other nodes); relative imports resolve against the directory the module sits in."""
    func = getattr(node, 'func', None)  # only an ast.Call has `func`
    if {getattr(func, 'id', ''), getattr(func, 'attr', '')} & {'__import__', 'import_module'}:
        return ['__import__']
    if not isinstance(node, (ast.Import, ast.ImportFrom)):
        return []
    if isinstance(node, ast.Import):
        return [alias.name for alias in node.names]
    try:
        base = importlib.util.resolve_name('.' * node.level + (node.module or ''), '.'.join(PurePosixPath(name).parent.parts))
    except (ImportError, ValueError):
        return ['scripts.beyond-the-package']
    return ['scripts.' + alias.name for alias in node.names] if base == 'scripts' else [base]
