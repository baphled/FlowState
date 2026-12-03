// Intentionally violating fixture for `make web-lint-selftest`: two no-restricted-imports errors.
// eslint.config.js ignores eslint-fixtures/, so `make web-lint` never lints this file; only the
// self-test does, with --no-ignore. Under src/api/, `../stores/x` reverses the layer direction
// (api may not import stores) and `../../internal/x` would be Go source, which no web file may
// import. The self-test asserts each finding by its import path, so dropping either pattern
// group from eslint.config.js fails it.
import '../../internal/x';
import '../stores/x';
