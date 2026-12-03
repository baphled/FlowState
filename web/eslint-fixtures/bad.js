// Intentionally violating fixture for `make web-lint-selftest`: exactly one no-unused-vars error.
// eslint.config.js ignores eslint-fixtures/, so `make web-lint` never lints this file; only the
// self-test does, with --no-ignore, and it fails unless ESLint reports this finding and exits 1.
const unused = 1;
