import js from '@eslint/js';

// ESLint core only: the recommended rules over the web console's JavaScript. ESLint's default
// file patterns are `**/*.js`, `**/*.mjs` and `**/*.cjs`, so no `.ts` or `.vue` file is matched
// or parsed until typescript-eslint and eslint-plugin-vue extend this config (W2a.5).
// `make web-build` writes dist/, and the files under eslint-fixtures/ are intentionally
// violating: web-lint excludes both and web-lint-selftest lints a fixture with --no-ignore.
export default [
  js.configs.recommended,
  {
    ignores: ['dist/**', 'node_modules/**', 'eslint-fixtures/**'],
  },
];
