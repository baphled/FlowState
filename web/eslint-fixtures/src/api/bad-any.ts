// Intentionally violating fixture for `make web-lint-selftest`: exactly one
// @typescript-eslint/no-explicit-any error. eslint.config.js ignores eslint-fixtures/, so
// `make web-lint` never lints this file; only the self-test does, with --no-ignore. The export
// keeps the declaration used, so the any type is the only finding.
export const x: any = 1;
