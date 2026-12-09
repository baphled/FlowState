import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { installAuthObserver } from '../api/authFetch';
import { TOKEN_KEY, useAuthStore } from './auth';

// The W1g.1 token store oracle: storage contents and store state, never rendered text. A fresh
// Pinia per spec makes "a fresh store" a store created after the storage was arranged.

/** A storage whose every access throws, as a SecurityError or a full quota does. */
const failing = (): Storage =>
  ({
    getItem: () => {
      throw new Error('denied');
    },
    setItem: () => {
      throw new Error('quota');
    },
    removeItem: () => {
      throw new Error('denied');
    },
  }) as unknown as Storage;

/** A store created after the arrangement, on a fresh Pinia. */
function fresh(): ReturnType<typeof useAuthStore> {
  setActivePinia(createPinia());
  return useAuthStore();
}

describe('auth store', () => {
  beforeEach(() => {
    sessionStorage.clear();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  describe('Given nothing stored', () => {
    it('holds no token', () => {
      expect(fresh().token).toBeNull();
    });
  });

  describe('Given a token stored under the key', () => {
    it('reads it once at creation', () => {
      sessionStorage.setItem(TOKEN_KEY, 'held');
      expect(fresh().token).toBe('held');
    });
  });

  describe('Given setToken with padding', () => {
    it('stores the trimmed value under flowstate.serveToken', () => {
      fresh().setToken(' t ');
      expect(sessionStorage.getItem('flowstate.serveToken')).toBe('t');
    });

    it('holds the trimmed value', () => {
      const auth = fresh();
      auth.setToken(' t ');
      expect(auth.token).toBe('t');
    });

    it('is read by a fresh store', () => {
      fresh().setToken(' t ');
      expect(fresh().token).toBe('t');
    });

    it('writes nowhere but that key', () => {
      fresh().setToken('t');
      expect(Object.keys(sessionStorage)).toEqual([TOKEN_KEY]);
    });

    it('leaves localStorage empty', () => {
      fresh().setToken('t');
      expect(localStorage.length).toBe(0);
    });
  });

  describe.each([
    [
      'a blank setToken',
      (auth: ReturnType<typeof useAuthStore>) => auth.setToken('  '),
    ],
    ['clear', (auth: ReturnType<typeof useAuthStore>) => auth.clear()],
  ])('Given %s over a held token', (_name, act) => {
    it('removes the key', () => {
      const auth = fresh();
      auth.setToken('t');
      act(auth);
      expect(sessionStorage.getItem(TOKEN_KEY)).toBeNull();
    });

    it('holds no token', () => {
      const auth = fresh();
      auth.setToken('t');
      act(auth);
      expect(auth.token).toBeNull();
    });
  });

  describe('Given a storage whose every access throws', () => {
    beforeEach(() => {
      vi.stubGlobal('sessionStorage', failing());
    });

    it('constructs with no token', () => {
      expect(fresh().token).toBeNull();
    });

    it('holds a set token in memory', () => {
      const auth = fresh();
      auth.setToken('t');
      expect(auth.token).toBe('t');
    });

    it('clears in memory', () => {
      const auth = fresh();
      auth.setToken('t');
      auth.clear();
      expect(auth.token).toBeNull();
    });
  });

  describe('Given a storage that cannot even be reached', () => {
    it('constructs and holds a set token in memory', () => {
      vi.spyOn(window, 'sessionStorage', 'get').mockImplementation(() => {
        throw new DOMException('denied', 'SecurityError');
      });
      const auth = fresh();
      auth.setToken('t');
      expect(auth.token).toBe('t');
    });
  });

  describe('Given the unauthorized flag', () => {
    it('starts false', () => {
      expect(fresh().unauthorized).toBe(false);
    });

    it('is set by markUnauthorized', () => {
      const auth = fresh();
      auth.markUnauthorized();
      expect(auth.unauthorized).toBe(true);
    });

    it('is reset by setToken', () => {
      const auth = fresh();
      auth.markUnauthorized();
      auth.setToken('t');
      expect(auth.unauthorized).toBe(false);
    });

    it('is reset by clear', () => {
      const auth = fresh();
      auth.markUnauthorized();
      auth.clear();
      expect(auth.unauthorized).toBe(false);
    });

    it('is reset by acknowledgeUnauthorized', () => {
      const auth = fresh();
      auth.markUnauthorized();
      auth.acknowledgeUnauthorized();
      expect(auth.unauthorized).toBe(false);
    });
  });

  describe('Given a 401 for the token a request carried', () => {
    it('ignores a stale token', () => {
      const auth = fresh();
      auth.setToken('new');
      auth.markUnauthorizedFor('old');
      expect(auth.unauthorized).toBe(false);
    });

    it('marks unauthorized for the held token', () => {
      const auth = fresh();
      auth.setToken('new');
      auth.markUnauthorizedFor('new');
      expect(auth.unauthorized).toBe(true);
    });

    it('marks unauthorized for no token when none is held', () => {
      const auth = fresh();
      auth.markUnauthorizedFor(undefined);
      expect(auth.unauthorized).toBe(true);
    });
  });

  describe('Given a request in flight with the previous token', () => {
    /** A target whose answer is released by the returned function. */
    function delayed() {
      let release = () => {};
      const original = vi.fn(
        () =>
          new Promise<Response>((resolve) => {
            release = () => resolve(new Response(null, { status: 401 }));
          }),
      );
      return {
        t: { fetch: original as unknown as typeof fetch },
        release: () => release(),
      };
    }

    it('does not mark unauthorized when a new token was saved before the 401', async () => {
      setActivePinia(createPinia());
      const auth = useAuthStore();
      auth.setToken('old');
      const { t, release } = delayed();
      installAuthObserver(t, (sent) => auth.markUnauthorizedFor(sent));
      const pending = t.fetch('/sessions', {
        headers: { Authorization: 'Bearer old' },
      });
      auth.setToken('new');
      release();
      await pending;
      expect(auth.unauthorized).toBe(false);
    });

    it('marks unauthorized when the 401 arrives before the change', async () => {
      setActivePinia(createPinia());
      const auth = useAuthStore();
      auth.setToken('old');
      const { t, release } = delayed();
      installAuthObserver(t, (sent) => auth.markUnauthorizedFor(sent));
      const pending = t.fetch('/sessions', {
        headers: { Authorization: 'Bearer old' },
      });
      release();
      await pending;
      expect(auth.unauthorized).toBe(true);
    });
  });

  describe('Given any use', () => {
    it('never logs the token', () => {
      const spies = (['log', 'info', 'warn', 'error', 'debug'] as const).map(
        (level) => vi.spyOn(console, level).mockImplementation(() => {}),
      );
      const auth = fresh();
      auth.setToken('secret');
      auth.clear();
      expect(spies.map((spy) => spy.mock.calls.length)).toEqual([
        0, 0, 0, 0, 0,
      ]);
    });
  });
});
