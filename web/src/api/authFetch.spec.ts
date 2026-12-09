import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { installAuthObserver } from './authFetch';

// The W1g.3 observer oracle: calls, returned objects and rejections, never rendered text. The
// page origin is the jsdom location; a fake fetch answers with a fixed status.

/** A target whose fetch answers `status`, and the spy standing for the original. */
function target(status: number) {
  const response = new Response(null, { status: status === 401 ? 401 : 200 });
  const original = vi.fn(() => Promise.resolve(response));
  return {
    t: { fetch: original as unknown as typeof fetch },
    original,
    response,
  };
}

describe('installAuthObserver', () => {
  const onUnauthorized = vi.fn();

  beforeEach(() => {
    onUnauthorized.mockReset();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  describe('Given a fetch that answers', () => {
    it('returns the very response object', async () => {
      const { t, response } = target(401);
      installAuthObserver(t, onUnauthorized);
      expect(await t.fetch('/sessions')).toBe(response);
    });

    it('passes the arguments through', async () => {
      const { t, original } = target(200);
      installAuthObserver(t, onUnauthorized);
      const init = { method: 'POST' };
      await t.fetch('/sessions', init);
      expect(original.mock.calls[0]).toEqual(['/sessions', init]);
    });

    it('calls the observer once for a same-origin 401 on /sessions', async () => {
      const { t } = target(401);
      installAuthObserver(t, onUnauthorized);
      await t.fetch('/sessions');
      expect(onUnauthorized).toHaveBeenCalledTimes(1);
    });

    it('calls the observer once for a same-origin absolute URL object', async () => {
      const { t } = target(401);
      installAuthObserver(t, onUnauthorized);
      await t.fetch(new URL('/sessions', window.location.href));
      expect(onUnauthorized).toHaveBeenCalledTimes(1);
    });

    it('calls the observer once for a same-origin Request', async () => {
      const { t } = target(401);
      installAuthObserver(t, onUnauthorized);
      await t.fetch(new Request(new URL('/sessions', window.location.href)));
      expect(onUnauthorized).toHaveBeenCalledTimes(1);
    });

    it('does not call the observer for a 200', async () => {
      const { t } = target(200);
      installAuthObserver(t, onUnauthorized);
      await t.fetch('/sessions');
      expect(onUnauthorized).toHaveBeenCalledTimes(0);
    });

    it('does not call the observer for a 403', async () => {
      const original = vi.fn(() =>
        Promise.resolve(new Response(null, { status: 403 })),
      );
      const t = { fetch: original as unknown as typeof fetch };
      installAuthObserver(t, onUnauthorized);
      await t.fetch('/sessions');
      expect(onUnauthorized).toHaveBeenCalledTimes(0);
    });

    it('does not call the observer for a 401 under /ui/', async () => {
      const { t } = target(401);
      installAuthObserver(t, onUnauthorized);
      await t.fetch('/ui/x');
      expect(onUnauthorized).toHaveBeenCalledTimes(0);
    });

    it('does not call the observer for a 401 on another origin', async () => {
      const { t } = target(401);
      installAuthObserver(t, onUnauthorized);
      await t.fetch('https://other.example/sessions');
      expect(onUnauthorized).toHaveBeenCalledTimes(0);
    });

    it('still returns the response when the observer throws', async () => {
      const { t, response } = target(401);
      installAuthObserver(t, () => {
        throw new Error('boom');
      });
      expect(await t.fetch('/sessions')).toBe(response);
    });
  });

  describe('Given a same-origin 401 for a request carrying a token', () => {
    it('passes the carried token to the observer', async () => {
      const { t } = target(401);
      installAuthObserver(t, onUnauthorized);
      await t.fetch('/sessions', { headers: { Authorization: 'Bearer old' } });
      expect(onUnauthorized).toHaveBeenCalledWith('old');
    });

    it('reports the token sent even when the caller changes its headers while pending', async () => {
      let answer: (r: Response) => void = () => {};
      const original = vi.fn(
        () => new Promise<Response>((resolve) => (answer = resolve)),
      );
      const t = { fetch: original as unknown as typeof fetch };
      installAuthObserver(t, onUnauthorized);
      const headers = new Headers({ Authorization: 'Bearer old' });
      const pending = t.fetch('/sessions', { headers });
      headers.set('Authorization', 'Bearer new');
      answer(new Response(null, { status: 401 }));
      await pending;
      expect(onUnauthorized).toHaveBeenCalledWith('old');
    });
  });

  describe('Given a fetch that rejects', () => {
    it('rejects with the very error', async () => {
      const error = new TypeError('network');
      const t = {
        fetch: vi.fn(() => Promise.reject(error)) as unknown as typeof fetch,
      };
      installAuthObserver(t, onUnauthorized);
      await expect(t.fetch('/sessions')).rejects.toBe(error);
    });

    it('does not call the observer', async () => {
      const t = {
        fetch: vi.fn(() =>
          Promise.reject(new Error('x')),
        ) as unknown as typeof fetch,
      };
      installAuthObserver(t, onUnauthorized);
      await t.fetch('/sessions').catch(() => undefined);
      expect(onUnauthorized).toHaveBeenCalledTimes(0);
    });
  });

  describe('Given two installs', () => {
    it('wraps once', async () => {
      const { t, original } = target(401);
      installAuthObserver(t, onUnauthorized);
      installAuthObserver(t, onUnauthorized);
      await t.fetch('/sessions');
      expect([
        original.mock.calls.length,
        onUnauthorized.mock.calls.length,
      ]).toEqual([1, 1]);
    });
  });

  describe('Given an uninstall', () => {
    it('restores the original function', () => {
      const { t, original } = target(401);
      const uninstall = installAuthObserver(t, onUnauthorized);
      uninstall();
      expect(t.fetch).toBe(original);
    });

    it('allows a later install to wrap again', async () => {
      const { t } = target(401);
      installAuthObserver(t, onUnauthorized)();
      installAuthObserver(t, onUnauthorized);
      await t.fetch('/sessions');
      expect(onUnauthorized).toHaveBeenCalledTimes(1);
    });
  });
});
