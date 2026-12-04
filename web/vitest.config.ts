import { defineConfig, mergeConfig } from 'vitest/config';
import viteConfig from './vite.config';

// The test config merges the build config, so the specs run under the build's base and plugin-vue.
// Only src/**/*.spec.ts is collected: nothing outside src/ is ever run (the test-contract fixtures
// that live under web/ stay out without an exclusion list) and a tree without a spec fails the run,
// because --passWithNoTests is never set. Vitest transforms without typechecking, so the type gate
// stays `make web-typecheck`.
export default mergeConfig(
  viteConfig,
  defineConfig({
    test: {
      environment: 'jsdom',
      include: ['src/**/*.spec.ts'],
      // Vitest backs import.meta.env with process.env and never reads the Vite `base`, so a spec
      // would see BASE_URL as "/". Carrying the merged base over keeps the router on /ui/ in the
      // specs, as in the built console.
      env: { BASE_URL: viteConfig.base ?? '/' },
      // Shuffled like Ginkgo's --randomize-all: no spec may depend on another's order. Vitest
      // prints the seed of every run, so a failure replays with --sequence.seed=<seed>.
      sequence: { shuffle: true },
      // make web-coverage: v8 coverage with a per-file floor, text reporter only so no report
      // directory is written. Excluded: specs, the generated contract, the e2e perf harness, the
      // type-only env.d.ts and the mount-only main.ts. The thresholds are literals measured at
      // W2b.4 (lowest per-file value rounded down to 5%); lowering one is a reviewer-gated diff.
      coverage: {
        provider: 'v8',
        reporter: ['text'],
        include: ['src/**'],
        exclude: [
          '**/*.spec.ts',
          'src/contract/**',
          'src/perf/budget.e2e.ts',
          'src/env.d.ts',
          'src/main.ts',
        ],
        thresholds: {
          perFile: true,
          lines: 90,
          statements: 90,
          functions: 80,
          branches: 85,
        },
      },
    },
  }),
);
