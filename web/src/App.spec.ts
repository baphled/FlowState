import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { defineComponent, h } from 'vue';
import {
  createMemoryHistory,
  createRouter,
  type RouteRecordRaw,
  type Router,
} from 'vue-router';
import SignInView from './features/auth/SignInView.vue';
import NewSessionView from './features/sessions/NewSessionView.vue';
import SessionPage from './features/sessions/SessionPage.vue';
import SessionsList from './features/sessions/SessionsList.vue';
import { routes } from './router';
import { TOKEN_KEY } from './stores/auth';
import { axeViolations } from './testing/axe';
import App from './App.vue';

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

// W1g.1: the shell's header and the token hand-off, over the console's real route table whose
// three token routes render probes declaring a `token` prop, so what the shell passes is read
// from the props and the DOM, never from rendered text.
const TOKEN = 'shell-token-value';

/** A routed probe that declares the `token` prop the three session pages declare. */
const probe = defineComponent({
  props: { token: { type: String, default: undefined } },
  render: () => h('div', { 'data-probe': '' }),
});

describe('App shell', () => {
  let router: Router;
  let wrapper: VueWrapper | undefined;

  /** Mounts the shell on `path` with the token pre-stored when given. */
  async function shell(path: string, stored?: string): Promise<VueWrapper> {
    sessionStorage.clear();
    if (stored !== undefined) sessionStorage.setItem(TOKEN_KEY, stored);
    const pinia = createPinia();
    setActivePinia(pinia);
    router = createRouter({
      history: createMemoryHistory(),
      routes: routes.map((r): RouteRecordRaw =>
        r.meta?.token
          ? { path: r.path, name: r.name, meta: r.meta, component: probe }
          : r,
      ),
    });
    await router.push(path);
    wrapper = mount(App, {
      attachTo: document.body,
      global: { plugins: [pinia, router] },
    });
    await flushPromises();
    return wrapper;
  }

  afterEach(() => {
    wrapper?.unmount();
    document.body.replaceChildren();
    vi.unstubAllGlobals();
  });

  describe('Given a held token', () => {
    it.each(['/sessions', '/sessions/new', '/sessions/abc'])(
      'hands it to the routed component at %s',
      async (path) => {
        const view = await shell(path, TOKEN);
        expect(view.findComponent(probe).props('token')).toBe(TOKEN);
      },
    );

    it('marks the header signed in', async () => {
      const view = await shell('/sessions', TOKEN);
      expect(view.find('nav').attributes('data-signed-in')).toBe('true');
    });

    it('puts no attribute equal to the token anywhere in the document', async () => {
      await shell('/sign-in', TOKEN);
      const values = Array.from(document.body.querySelectorAll('*')).flatMap(
        (el) => Array.from(el.attributes, (a) => a.value),
      );
      expect(values).not.toContain(TOKEN);
    });

    it('passes no token to a route without meta.token', async () => {
      const view = await shell('/nope', TOKEN);
      expect(view.findComponent({ name: 'HomeView' }).attributes()).toEqual({});
    });
  });

  describe('Given no token', () => {
    it.each(['/sessions', '/sessions/new', '/sessions/abc'])(
      'hands undefined to the routed component at %s',
      async (path) => {
        const view = await shell(path);
        expect(view.findComponent(probe).props('token')).toBeUndefined();
      },
    );

    it('marks the header signed out', async () => {
      const view = await shell('/sessions');
      expect(view.find('nav').attributes('data-signed-in')).toBe('false');
    });
  });

  describe('Given the header', () => {
    it('links the sessions list and the sign-in page', async () => {
      const view = await shell('/nope');
      expect(
        view
          .findAll('nav a')
          .map((a) => router.resolve(a.attributes('href') ?? '').name),
      ).toEqual(['sessions', 'sign-in']);
    });

    it('follows the store when a token is set', async () => {
      const view = await shell('/sign-in');
      const { useAuthStore } = await import('./stores/auth');
      useAuthStore().setToken('later');
      await flushPromises();
      expect(view.find('nav').attributes('data-signed-in')).toBe('true');
    });

    it('follows the store when the token is cleared', async () => {
      const view = await shell('/sign-in', TOKEN);
      const { useAuthStore } = await import('./stores/auth');
      useAuthStore().clear();
      await flushPromises();
      expect(view.find('nav').attributes('data-signed-in')).toBe('false');
    });
  });

  describe('Given throwing storage', () => {
    it('still renders the shell', async () => {
      vi.spyOn(window, 'sessionStorage', 'get').mockImplementation(() => {
        throw new DOMException('denied', 'SecurityError');
      });
      const pinia = createPinia();
      setActivePinia(pinia);
      router = createRouter({ history: createMemoryHistory(), routes });
      await router.push('/sign-in');
      wrapper = mount(App, {
        attachTo: document.body,
        global: { plugins: [pinia, router] },
      });
      await flushPromises();
      vi.restoreAllMocks();
      expect(wrapper.find('nav').attributes('data-signed-in')).toBe('false');
    });
  });

  describe('Given the real routed components', () => {
    /** The Authorization header of every fetch the shell's components made. */
    const sent = (fetcher: ReturnType<typeof vi.fn>): (string | undefined)[] =>
      fetcher.mock.calls.map(
        ([, init]) =>
          (init as { headers?: Record<string, string> } | undefined)?.headers
            ?.Authorization,
      );

    /** Stubs fetch with an empty list answer and mounts the real routes at /sessions. */
    async function real(stored?: string): Promise<ReturnType<typeof vi.fn>> {
      const fetcher = vi.fn(() => Promise.resolve(Response.json([])));
      vi.stubGlobal('fetch', fetcher);
      sessionStorage.clear();
      if (stored !== undefined) sessionStorage.setItem(TOKEN_KEY, stored);
      const pinia = createPinia();
      setActivePinia(pinia);
      router = createRouter({ history: createMemoryHistory(), routes });
      await router.push('/sessions');
      wrapper = mount(App, {
        attachTo: document.body,
        global: { plugins: [pinia, router] },
      });
      await flushPromises();
      return fetcher;
    }

    it('sends the held token as a Bearer header on the list load', async () => {
      expect(sent(await real(TOKEN))).toEqual([`Bearer ${TOKEN}`]);
    });

    it('sends no Authorization header on the list load without a token', async () => {
      expect(sent(await real())).toEqual([undefined]);
    });

    it('gives SessionsList the token prop', async () => {
      await real(TOKEN);
      expect(wrapper?.findComponent(SessionsList).props('token')).toBe(TOKEN);
    });

    it('declares the token prop on the other two routed pages', () => {
      expect(
        [NewSessionView, SessionPage].map((c) => 'token' in (c.props ?? {})),
      ).toEqual([true, true]);
    });

    it('yields no axe violation over the shell', async () => {
      await real(TOKEN);
      expect(await axeViolations(document.body)).toEqual([]);
    });
  });

  describe('Given the sign-in page in the shell', () => {
    beforeEach(() => {
      vi.stubGlobal('fetch', vi.fn());
    });

    it('yields no axe violation', async () => {
      await shell('/sign-in');
      expect(await axeViolations(document.body)).toEqual([]);
    });
  });

  describe('Given an API 401 flagged in the store', () => {
    /** The shell mounted on `path`, with the real routes, and its auth store. */
    async function flagged(path: string) {
      vi.stubGlobal(
        'fetch',
        vi.fn(() => Promise.resolve(Response.json([]))),
      );
      sessionStorage.clear();
      const pinia = createPinia();
      setActivePinia(pinia);
      router = createRouter({ history: createMemoryHistory(), routes });
      await router.push(path);
      wrapper = mount(App, {
        attachTo: document.body,
        global: { plugins: [pinia, router] },
      });
      await flushPromises();
      const { useAuthStore } = await import('./stores/auth');
      return useAuthStore();
    }

    it('replaces the route with sign-in carrying the current route as redirect', async () => {
      const auth = await flagged('/sessions/abc');
      auth.markUnauthorized();
      await flushPromises();
      expect(router.currentRoute.value.fullPath).toBe(
        '/sign-in?redirect=/sessions/abc',
      );
    });

    it('resolves the redirect to SignInView', async () => {
      const auth = await flagged('/sessions/abc');
      auth.markUnauthorized();
      await flushPromises();
      expect(router.currentRoute.value.matched[0]?.components?.default).toBe(
        SignInView,
      );
    });

    it('consumes the flag with the redirect', async () => {
      const auth = await flagged('/sessions/abc');
      auth.markUnauthorized();
      await flushPromises();
      expect(auth.unauthorized).toBe(false);
    });

    it('redirects again on a second 401 later', async () => {
      const auth = await flagged('/sessions/abc');
      auth.markUnauthorized();
      await flushPromises();
      await router.push('/sessions/def');
      auth.markUnauthorized();
      await flushPromises();
      expect(router.currentRoute.value.fullPath).toBe(
        '/sign-in?redirect=/sessions/def',
      );
    });

    it('does not navigate when already on sign-in', async () => {
      const auth = await flagged('/sign-in');
      const replace = vi.spyOn(router, 'replace');
      auth.markUnauthorized();
      await flushPromises();
      expect(replace).not.toHaveBeenCalled();
    });

    it('does not navigate on a trailing-slash sign-in path', async () => {
      const auth = await flagged('/sign-in/');
      const replace = vi.spyOn(router, 'replace');
      auth.markUnauthorized();
      await flushPromises();
      expect(replace).not.toHaveBeenCalled();
    });

    it('keeps the flag while on sign-in', async () => {
      const auth = await flagged('/sign-in');
      auth.markUnauthorized();
      await flushPromises();
      expect(auth.unauthorized).toBe(true);
    });

    it('redirects back to sign-in when the user leaves it with the flag set', async () => {
      const auth = await flagged('/sign-in');
      auth.markUnauthorized();
      await flushPromises();
      await router.push('/sessions');
      await flushPromises();
      expect(router.currentRoute.value.fullPath).toBe(
        '/sign-in?redirect=/sessions',
      );
    });

    it('yields no axe violation over the shell', async () => {
      const auth = await flagged('/sessions/abc');
      auth.markUnauthorized();
      await flushPromises();
      expect(await axeViolations(document.body)).toEqual([]);
    });
  });
});
