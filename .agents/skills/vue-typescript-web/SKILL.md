---
name: vue-typescript-web
description: "Build, test or change the FlowState web console (web/: Vue, TypeScript, Vite, Vitest, Playwright) with
  official Vue, TypeScript, ESLint, MDN and Playwright guidance and the web test contract. Use before editing anything
  under web/."
---

# Vue + TypeScript web console

Authority: `scripts/check_web_test_contract.py` (spec contract) and `web/eslint.config.js` (lint rules). No file under
`rules/` covers the web console yet.

Stack (see `web/package.json`): Vue, TypeScript 6, Vite, Vitest, Playwright, ESLint with `typescript-eslint`,
`eslint-plugin-vue` and `eslint-plugin-jsdoc`. The console is embedded in the Go binary (`make web-embed`).

## Code

- `strict` TypeScript. No `any`, no non-null `!` to silence the compiler; narrow with guards. Type API payloads at the
  boundary (`web/src/api`).
- Vue SFCs: `<script setup lang="ts">`, typed `defineProps`/`defineEmits`, composables for shared logic, Pinia-style
  stores in `src/stores`.
- Follow the Vue style guide's "essential" and "strongly recommended" rules: multi-word component names, keyed `v-for`,
  no `v-if` with `v-for` on one element, prop-driven one-way data flow.
- Never render untrusted input with `v-html`; never build URLs or HTML from unchecked strings. Do not put secrets in
  client code.
- Accessibility: semantic elements, labels, keyboard operation, visible focus, sufficient contrast (MDN accessibility guides).
- Respect the size budget (`make web-size`) and avoid heavy dependencies.

## Tests (contract: `scripts/check_web_test_contract.py`)

- Spec files are `*.spec.ts` under `src/`; no `*.test.ts`.
- Every `it` sits inside a `describe` whose title starts with "Given ". One `expect(` per `it`. No `.only`, `.skip`,
  `.todo`, `xit`, empty tests.
- Do not assert rendered text with string literals directly; assert behaviour, roles and state.
- Playwright (`web/e2e`): locate by role/label/test id (`getByRole`), rely on web-first auto-retrying assertions,
  isolate tests,
  never `waitForTimeout`, mock external services only.
- Vitest: fake timers over real sleeps; reset mocks between tests.

## Verify

```sh
make web-install web-typecheck web-lint web-test web-test-contract web-build web-size
make web-e2e                 # when behaviour in the browser changes
```

## Sources (official)

- Vue style guide: <https://vuejs.org/style-guide/>
- Vue security: <https://vuejs.org/guide/best-practices/security.html>
- Vue performance: <https://vuejs.org/guide/best-practices/performance.html>
- TypeScript handbook: <https://www.typescriptlang.org/docs/handbook/intro.html>
- `strict` option: <https://www.typescriptlang.org/tsconfig/#strict>
- typescript-eslint: <https://typescript-eslint.io/>
- ESLint: <https://eslint.org/docs/latest/>
- Vitest: <https://vitest.dev/guide/>
- Playwright best practices: <https://playwright.dev/docs/best-practices>
- Playwright locators: <https://playwright.dev/docs/locators>
- MDN web security: <https://developer.mozilla.org/en-US/docs/Web/Security>
