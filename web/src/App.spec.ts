import { flushPromises } from '@vue/test-utils';
import { afterEach, describe, expect, it } from 'vitest';

// The shell's runtime proof, deferred from W2a.3: main.ts is the real entry point, so the router
// is proved installed rather than assumed. The module mounts on evaluation, so it is imported
// inside the spec, after the arrangement. The router's first navigation resolves in microtasks,
// which the one macrotask boundary of flushPromises lets finish before the heading is read.
describe('App', () => {
  describe('Given a deep link under the reserved prefix', () => {
    afterEach(() => {
      document.body.innerHTML = '';
      window.history.replaceState(null, '', '/');
    });

    it('mounts the routed shell with exactly one page heading at /ui/sessions/abc', async () => {
      document.body.innerHTML = '<div id="app"></div>';
      window.history.replaceState(null, '', '/ui/sessions/abc');
      await import('./main');
      await flushPromises();
      expect(document.querySelectorAll('#app h1').length).toBe(1);
    });
  });
});
