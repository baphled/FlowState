// Intentionally violating fixture for `make web-lint-selftest`: exactly one jsdoc/require-jsdoc
// error, an exported function with no /** */ block (this line comment does not count).
// eslint.config.js ignores eslint-fixtures/, so `make web-lint` never lints this file; only the
// self-test does, with --no-ignore.
export function undocumented(): number {
  return 1;
}
