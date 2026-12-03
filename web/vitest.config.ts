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
    },
  }),
);
