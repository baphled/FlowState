import { defineConfig } from '@playwright/test';

// Browser flows drive the real built binary (web/e2e/fixture/launcher.ts), one stack per test.
// forbidOnly fails a focused test at run time; the web-e2e Makefile target greps for .skip,
// .fixme and .todo first, which Playwright never fails on.
export default defineConfig({
  testDir: './e2e',
  testMatch: '**/*.spec.ts',
  forbidOnly: true,
  fullyParallel: true,
  retries: 0,
  timeout: 30_000,
  expect: { timeout: 5_000 },
  reporter: [['list']],
  use: { baseURL: 'http://127.0.0.1', trace: 'off' },
  projects: [
    {
      name: 'chromium',
      testIgnore: 'perf/**',
      use: { browserName: 'chromium' },
    },
    // The real-browser qualification harness (make web-perf): serial, never part of make web-e2e.
    // workers is a top-level setting in Playwright, so make web-perf passes --workers=1; the
    // project itself is not fully parallel and the spec is one serial group.
    {
      name: 'perf',
      testMatch: 'perf/**/*.spec.ts',
      fullyParallel: false,
      retries: 0,
      timeout: 300_000,
      use: { browserName: 'chromium' },
    },
  ],
});
