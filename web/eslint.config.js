import js from '@eslint/js';
import pluginVue from 'eslint-plugin-vue';
import tseslint from 'typescript-eslint';

// `no-restricted-imports` for one group of files. Every group repeats the ban on Go source
// because a config object replaces the whole rule for the files it matches. `forbidden` are the
// directories under src/ that the group may not import, one pattern group per directory.
const layerRule = (layer, forbidden) => [
  'error',
  {
    patterns: [
      {
        group: ['**/internal/**'],
        message: 'The web console never imports Go source.',
      },
      ...forbidden.map((directory) => ({
        group: [`**/${directory}/**`],
        message: `The ${layer} layer never imports ${directory}: the direction is features → stores → api → contract.`,
      })),
    ],
  },
];

// The recommended rule sets of ESLint core, typescript-eslint and eslint-plugin-vue over the web
// console's JavaScript, TypeScript and single-file components. typescript-eslint scopes its
// base-rule overrides to *.ts, so every files-scoped entry is widened to the components, whose
// `lang="ts"` script blocks also take the TypeScript parser.
// `make web-build` writes dist/, and the files under eslint-fixtures/ are intentionally
// violating: web-lint excludes both and web-lint-selftest lints the fixtures with --no-ignore.
export default [
  js.configs.recommended,
  ...tseslint.configs.recommended.map((config) =>
    config.files ? { ...config, files: ['**/*.vue', ...config.files] } : config,
  ),
  ...pluginVue.configs['flat/recommended'],
  {
    files: ['**/*.vue'],
    languageOptions: { parserOptions: { parser: tseslint.parser } },
  },
  {
    ignores: ['dist/**', 'node_modules/**', 'eslint-fixtures/**'],
  },
  // The layer direction, features → stores → api → contract, as static import patterns keyed on
  // the importing file's own directory under src/, so it holds before those directories exist.
  { rules: { 'no-restricted-imports': layerRule('web console', []) } },
  {
    files: ['**/src/api/**'],
    rules: {
      'no-restricted-imports': layerRule('api', [
        'stores',
        'features',
        'components',
      ]),
    },
  },
  {
    files: ['**/src/stores/**'],
    rules: { 'no-restricted-imports': layerRule('stores', ['features']) },
  },
  {
    files: ['**/src/contract/**'],
    rules: {
      'no-restricted-imports': layerRule('contract', [
        'api',
        'stores',
        'features',
      ]),
    },
  },
];
