import { afterEach, describe, expect, it } from 'vitest';
import SignInView from '../features/auth/SignInView.vue';
import NewSessionView from '../features/sessions/NewSessionView.vue';
import SessionsList from '../features/sessions/SessionsList.vue';
import SessionPage from '../features/sessions/SessionPage.vue';
import HomeView from '../views/HomeView.vue';
import { router, routes } from './index';

// The history-base proof W2a.3 deferred to W2b.3. The spec reads the real router under the
// merged config, so import.meta.env.BASE_URL here is the Vite `base` of vite.config.ts. The
// route specs (W4a.8) read the same router's matcher through resolve: a path is judged by the
// record it resolves to (its component, its name and its params), never by what a view renders.

/** The default component of every record `path` resolves to, outermost first. */
const components = (path: string): unknown[] =>
  router.resolve(path).matched.map((record) => record.components?.default);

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

    it('writes a push of /sessions/abc under the base into the location', async () => {
      // resolve is the matcher a push goes through. It leaves no navigation behind, so the
      // location spec pushes for real in whichever order the shuffle runs it: vue-router drops
      // a repeated navigation to the route it is already on.
      await router.push('/sessions/abc');
      expect(window.location.pathname).toBe('/ui/sessions/abc');
    });
  });

  describe('Given the sessions routes', () => {
    it('resolves /sessions to the SessionsList record alone', () => {
      expect(components('/sessions')).toEqual([SessionsList]);
    });

    it('names the list route', () => {
      expect(router.resolve('/sessions').name).toBe('sessions');
    });

    it('resolves /sessions/abc to the SessionPage record alone', () => {
      expect(components('/sessions/abc')).toEqual([SessionPage]);
    });

    it('takes the session id from the path', () => {
      expect(router.resolve('/sessions/abc').params).toEqual({ id: 'abc' });
    });

    it('names the session route', () => {
      expect(router.resolve('/sessions/abc').name).toBe('session');
    });
  });

  // W4c: the create route, a static path beside the param route it must outrank.
  describe('Given the session create route', () => {
    it('resolves /sessions/new to the NewSessionView record alone', () => {
      expect(components('/sessions/new')).toEqual([NewSessionView]);
    });

    it('names the create route', () => {
      expect(router.resolve('/sessions/new').name).toBe('session-new');
    });

    it('takes no param from the create path', () => {
      expect(router.resolve('/sessions/new').params).toEqual({});
    });

    it('stands in the table before the session param route', () => {
      const at = (path: string): number =>
        routes.findIndex((record) => record.path === path);
      expect(at('/sessions/new')).toBeLessThan(at('/sessions/:id'));
    });
  });

  // W1g.1: the sign-in route and the token marker the shell reads.
  describe('Given the sign-in route', () => {
    it('resolves /sign-in to the SignInView record alone', () => {
      expect(components('/sign-in')).toEqual([SignInView]);
    });

    it('names the sign-in route', () => {
      expect(router.resolve('/sign-in').name).toBe('sign-in');
    });

    it('stands in the table before the catch-all', () => {
      const at = (path: string): number =>
        routes.findIndex((record) => record.path === path);
      expect(at('/sign-in')).toBeLessThan(at('/:pathMatch(.*)*'));
    });

    it('carries no token marker', () => {
      expect(router.resolve('/sign-in').meta.token).toBeUndefined();
    });
  });

  describe.each(['/sessions', '/sessions/new', '/sessions/abc'])(
    'Given the token route %s',
    (path) => {
      it('carries meta.token === true', () => {
        expect(router.resolve(path).meta.token).toBe(true);
      });
    },
  );

  describe('Given a path with no route of its own', () => {
    it('resolves /nope to the catch-all HomeView record alone', () => {
      expect(components('/nope')).toEqual([HomeView]);
    });

    it('resolves a path under the sessions prefix with two segments to the catch-all', () => {
      // The session record takes ONE segment: nothing beneath a session is a session.
      expect(components('/sessions/abc/timeline')).toEqual([HomeView]);
    });
  });
});
