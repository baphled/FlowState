import { afterEach, describe, expect, it } from 'vitest';
import { router } from './index';

// The history-base proof W2a.3 deferred to W2b.3. The spec reads the real router under the
// merged config, so import.meta.env.BASE_URL here is the Vite `base` of vite.config.ts.
describe('router', () => {
  describe('Given the router the shell installs', () => {
    afterEach(() => {
      window.history.replaceState(null, '', '/');
    });

    it('bases its history on the Vite base', () => {
      // createWebHistory strips the trailing slash from the base it is given.
      const viteBase = import.meta.env.BASE_URL.replace(/\/$/, '');
      expect(router.options.history.base).toBe(viteBase);
    });

    it('matches /sessions/abc to the catch-all route', () => {
      // resolve is the matcher a push goes through. It leaves no navigation behind, so the
      // location spec pushes for real in whichever order the shuffle runs it: vue-router drops
      // a repeated navigation to the route it is already on.
      const matched = router.resolve('/sessions/abc').matched;
      expect(matched.map((record) => record.path)).toEqual([
        '/:pathMatch(.*)*',
      ]);
    });

    it('writes a push of /sessions/abc under the base into the location', async () => {
      await router.push('/sessions/abc');
      expect(window.location.pathname).toBe('/ui/sessions/abc');
    });
  });
});
