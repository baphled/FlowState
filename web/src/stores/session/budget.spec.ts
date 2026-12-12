import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { SessionActionHttpError } from './actions';
import { useSessionBudgetStore } from './budget';

// The W4d oracle: one Given per clause and one expectation per spec, each a store value or a
// request the fake recorded (method, path, headers, body), never rendered text.

/** The wire form of a budget answer for `id` with `reserved`, `pool` and `available`. */
const wire = (id: string, reserved = 1, pool: number | null = 10) =>
  JSON.stringify({
    session_id: id,
    reserved,
    budget_pool: pool,
    available: pool === null ? null : pool - reserved,
  });

/** One scripted answer: a response; a rejection; or one the test answers later. */
type Reply =
  { status?: number; body?: string } | { reject: Error } | { late: true };

interface Recorded {
  method: string | undefined;
  url: string;
  body: BodyInit | null | undefined;
  headers: Record<string, string>;
  signal: AbortSignal;
}

/** A fetch stand-in logging each request and answering from the queue; `answer` releases a `late` one. */
function fakeServer() {
  const requests: Recorded[] = [];
  const queue: Reply[] = [];
  const late = new Map<number, (r: Response) => void>();
  const fetch = vi.fn((input: URL | RequestInfo, init: RequestInit = {}) => {
    requests.push({
      method: init.method,
      url: String(input),
      body: init.body,
      headers: Object.fromEntries(new Headers(init.headers)),
      signal: init.signal as AbortSignal,
    });
    const reply = queue.shift() ?? { status: 500 };
    if ('late' in reply)
      return new Promise<Response>((r) => late.set(requests.length - 1, r));
    if ('reject' in reply) return Promise.reject(reply.reject);
    return Promise.resolve(
      new Response(reply.body, { status: reply.status ?? 200 }),
    );
  });
  const answer = (i: number, body: string): void => {
    late.get(i)?.(new Response(body));
  };
  return { fetch, requests, queue, answer };
}

describe('session budget store', () => {
  let server: ReturnType<typeof fakeServer>;
  const request = (i: number): Recorded => server.requests[i] as Recorded;
  const store = () => useSessionBudgetStore();

  beforeEach(() => {
    setActivePinia(createPinia());
    server = fakeServer();
    vi.stubGlobal('fetch', server.fetch);
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  describe('Given a well-formed answer to a load', () => {
    it('holds the frozen budget, ready', async () => {
      server.queue.push({ body: wire('s1') });
      const s = store();
      await s.load('s1');
      expect([s.budget, Object.isFrozen(s.budget), s.loadStatus]).toEqual([
        JSON.parse(wire('s1')),
        true,
        'ready',
      ]);
    });

    it('records a GET of /sessions/s1/budget with no body', async () => {
      server.queue.push({ body: wire('s1') });
      await store().load('s1');
      const { method, url, body } = request(0);
      expect([method, url, body]).toEqual([
        'GET',
        '/sessions/s1/budget',
        undefined,
      ]);
    });

    it('holds a null pool as null', async () => {
      server.queue.push({ body: wire('s1', 0, null) });
      const s = store();
      await s.load('s1');
      expect([s.budget?.budget_pool, s.budget?.available]).toEqual([
        null,
        null,
      ]);
    });
  });

  describe('Given a pool to set', () => {
    it('posts exactly {"pool": 7} as JSON', async () => {
      server.queue.push({ body: wire('s1', 1, 7) });
      await store().setPool('s1', 7);
      const { method, url, body, headers } = request(0);
      expect([method, url, body, headers['content-type']]).toEqual([
        'POST',
        '/sessions/s1/budget',
        '{"pool":7}',
        'application/json',
      ]);
    });

    it('holds the answer, ready', async () => {
      server.queue.push({ body: wire('s1', 1, 7) });
      const s = store();
      await s.setPool('s1', 7);
      expect([s.budget, s.setStatus]).toEqual([
        JSON.parse(wire('s1', 1, 7)),
        'ready',
      ]);
    });

    it.each([0, -1, 1.5, Number.NaN, Infinity])(
      'sends nothing for %s',
      async (pool) => {
        const s = store();
        await s.setPool('s1', pool);
        expect([server.requests.length, s.setError?.kind]).toEqual([
          0,
          'usage',
        ]);
      },
    );
  });

  describe('Given an id', () => {
    it('encodes it as one path segment', async () => {
      server.queue.push({ body: wire('a/b?c') });
      await store().load('a/b?c');
      expect(request(0).url).toBe('/sessions/a%2Fb%3Fc/budget');
    });

    it.each(['', ' ', '.', '..'])('refuses %j: no request', async (id) => {
      const s = store();
      await s.load(id);
      expect([server.requests.length, s.loadError?.kind]).toEqual([0, 'usage']);
    });
  });

  describe('Given a token', () => {
    it('sends it only in the Bearer header', async () => {
      server.queue.push({ body: wire('s1', 1, 7) });
      await store().setPool('s1', 7, { token: 'secret' });
      const { url, body, headers } = request(0);
      expect([headers.authorization, url.includes('secret'), body]).toEqual([
        'Bearer secret',
        false,
        '{"pool":7}',
      ]);
    });

    it('sends no Authorization header without one', async () => {
      server.queue.push({ body: wire('s1') });
      await store().load('s1');
      expect(request(0).headers.authorization).toBeUndefined();
    });
  });

  describe('Given a 400 on a set after a held budget', () => {
    it('keeps the previous values and types the refusal', async () => {
      server.queue.push(
        { body: wire('s1', 1, 10) },
        {
          status: 400,
          body: '{"code":"usage","message":"pool must be positive"}',
        },
      );
      const s = store();
      await s.load('s1');
      await s.setPool('s1', 5);
      const e = s.setError;
      expect([
        s.budget,
        s.setStatus,
        e instanceof SessionActionHttpError && [e.kind, e.code, e.message],
      ]).toEqual([
        JSON.parse(wire('s1', 1, 10)),
        'error',
        ['usage', 'usage', 'pool must be positive'],
      ]);
    });
  });

  describe('Given a non-200 answer to a load', () => {
    it.each([
      [404, 'notfound'],
      [401, 'unauthorized'],
      [503, 'server'],
    ])('classes %s as %s', async (status, kind) => {
      server.queue.push({ status });
      const s = store();
      await s.load('s1');
      expect([s.loadStatus, s.loadError?.kind]).toEqual(['error', kind]);
    });

    it('reads a bodyless one as HTTP <status>', async () => {
      server.queue.push({ status: 404 });
      const s = store();
      await s.load('s1');
      expect(s.loadError?.message).toBe('HTTP 404');
    });
  });

  describe('Given a transport failure or a wrong 200', () => {
    it('is a network failure for a rejection', async () => {
      server.queue.push({ reject: new TypeError('down') });
      const s = store();
      await s.load('s1');
      expect(s.loadError?.kind).toBe('network');
    });

    it.each([
      ['not json'],
      ['[]'],
      [
        '{"session_id":"s1","reserved":"1","budget_pool":null,"available":null}',
      ],
      [wire('s2')],
    ])('is a protocol failure for %s', async (body) => {
      server.queue.push({ body });
      const s = store();
      await s.load('s1');
      expect([s.budget, s.loadError?.kind]).toEqual([null, 'protocol']);
    });
  });

  describe('Given a call superseded', () => {
    it('drops the answer of an earlier load once a later one began', async () => {
      server.queue.push({ late: true }, { body: wire('s1', 2) });
      const s = store();
      const stale = s.load('s1');
      await s.load('s1');
      server.answer(0, wire('s1', 9));
      await stale;
      expect(s.budget?.reserved).toBe(2);
    });

    it('aborts the earlier request', async () => {
      server.queue.push({ late: true }, { body: wire('s1') });
      const s = store();
      void s.load('s1');
      await s.load('s1');
      expect(request(0).signal.aborted).toBe(true);
    });

    it('drops the answer for another session once the session changed', async () => {
      server.queue.push({ late: true }, { body: wire('s2') });
      const s = store();
      const stale = s.load('s1');
      await s.load('s2');
      server.answer(0, wire('s1'));
      await stale;
      expect(s.budget?.session_id).toBe('s2');
    });

    it('drops the held budget of another session on a session change', async () => {
      server.queue.push({ body: wire('s1') }, { late: true });
      const s = store();
      await s.load('s1');
      void s.load('s2');
      expect(s.budget).toBeNull();
    });

    it('keeps the pool just set over a load that began before it', async () => {
      server.queue.push({ late: true }, { body: wire('s1', 1, 7) });
      const s = store();
      const stale = s.load('s1');
      await s.setPool('s1', 7);
      server.answer(0, wire('s1', 1, 99));
      await stale;
      expect(s.budget?.budget_pool).toBe(7);
    });

    it('lets a load begun during a set run beside it', async () => {
      server.queue.push({ late: true }, { body: wire('s1', 3, 10) });
      const s = store();
      const set = s.setPool('s1', 10);
      await s.load('s1');
      server.answer(0, wire('s1', 1, 10));
      await set;
      expect([s.setStatus, s.loadStatus]).toEqual(['ready', 'ready']);
    });
  });

  describe('Given clear', () => {
    it('drops the held budget and the request in flight', async () => {
      server.queue.push({ late: true });
      const s = store();
      const pending = s.load('s1');
      s.clear();
      server.answer(0, wire('s1'));
      await pending;
      expect([s.budget, s.loadStatus, request(0).signal.aborted]).toEqual([
        null,
        'idle',
        true,
      ]);
    });
  });
});
