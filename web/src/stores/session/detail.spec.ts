import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Session } from '../../contract/http';
import { useSessionDetailStore, type DetailOptions } from './detail';

// The W4a.3 oracle: one Given per clause and one expectation per spec, each a value of the
// store or a request the fake recorded, never rendered text.

const FIELDS = {
  created_at_utc: 't',
  updated_at_utc: 't',
  status: 'running',
  provider: 'p',
  model_id: 'm',
  harness: 'h',
  config_sha256: 'c',
  parent_id: '',
};
/** One session's fields with `id`. */
const session = (id: string): Session => ({ id, ...FIELDS });
/** A session-inspect body: the fields of `id` plus an event log the store must never read. */
const inspect = (id: string): string =>
  JSON.stringify({ ...session(id), events: [{ seq: 0 }] });
/** An answer that fails fast if the store makes a request it should not. */
const TRIPWIRE = { reject: new TypeError('offline') };

/** One scripted answer: a response of `status` (200 unless given) with `body`; a rejection; a request pending until the store aborts it; or one pending until the test answers it. */
type Reply =
  | { status?: number; body?: string }
  | { reject: Error }
  | { hang: true }
  | { late: true };

type Recorded = {
  url: string;
  headers: Record<string, string>;
  signal: AbortSignal;
};

/** A fetch stand-in: it logs every request and answers each from the queue, leaving an unplanned one pending until aborted. `answer` finishes what a `late` reply holds back, so a stale answer can arrive after it was superseded or cleared. */
function fakeServer() {
  const requests: Recorded[] = [];
  const late = new Map<number, (response: Response) => void>();
  const queue: Reply[] = [];
  const fetch = vi.fn((input: URL | RequestInfo, init: RequestInit = {}) => {
    const headers: Record<string, string> = {};
    new Headers(init.headers).forEach((value, key) => {
      headers[key] = value;
    });
    const signal = init.signal as AbortSignal;
    requests.push({ url: String(input), headers, signal });
    const i = requests.length - 1;
    const reply: Reply = queue.shift() ?? { hang: true };
    if ('late' in reply)
      return new Promise<Response>((resolve) => {
        late.set(i, resolve);
      });
    if ('hang' in reply)
      return new Promise<Response>((_, reject) =>
        signal.addEventListener('abort', () =>
          reject(new DOMException('aborted', 'AbortError')),
        ),
      );
    if ('reject' in reply) return Promise.reject(reply.reject);
    return Promise.resolve(
      new Response(reply.body ?? null, { status: reply.status ?? 200 }),
    );
  });
  /** Answers the request `i`, held back by a `late` reply, with `status` and `body`. */
  const answer = (i: number, status: number, body: string): void => {
    late.get(i)?.(new Response(body, { status }));
  };
  return { fetch, requests, queue, answer };
}

describe('session detail store', () => {
  let server: ReturnType<typeof fakeServer>;
  /** The request `i` as the fake recorded it. */
  const request = (i: number): Recorded => server.requests[i] as Recorded;
  /** Whether the store aborted the request `i`. */
  const aborted = (i: number): boolean => request(i).signal.aborted;
  type Store = ReturnType<typeof useSessionDetailStore>;
  /** The world as the spec sees it: the detail, the status and the error class. */
  const state = (s: Store): unknown[] => [s.detail, s.status, s.error?.kind];
  /** The status and the error surfaced for it. */
  const failure = (s: Store): unknown[] => [s.status, s.error];
  /** Scripts `reply` as the next answer, loads `id` with `opts` and returns the store. */
  async function loaded(reply: Reply, id = 's1', opts?: DetailOptions) {
    server.queue.push(reply);
    const store = useSessionDetailStore();
    await store.loadDetail(id, opts);
    return store;
  }

  beforeEach(() => {
    setActivePinia(createPinia());
    server = fakeServer();
    vi.stubGlobal('fetch', server.fetch);
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  describe('Given no loadDetail yet', () => {
    it('holds no detail, is idle and has no error', () => {
      expect(state(useSessionDetailStore())).toEqual([null, 'idle', undefined]);
    });
  });

  describe('Given a session answer', () => {
    it('is ready with the session fields by value', async () => {
      const store = await loaded({ body: inspect('s1') });
      expect([store.status, store.detail]).toEqual(['ready', session('s1')]);
    });

    it('requests the id under /sessions', async () => {
      await loaded({ body: inspect('s1') });
      expect(request(0).url).toBe('/sessions/s1');
    });

    it('never exposes the event log on the detail', async () => {
      const store = await loaded({ body: inspect('s1') });
      expect([store.detail?.id, 'events' in (store.detail ?? {})]).toEqual([
        's1',
        false,
      ]);
    });
  });

  describe('Given a 404 answer', () => {
    it('is an error of the notfound class holding no detail', async () => {
      const store = await loaded({
        status: 404,
        body: '{"code":"session_not_found","message":"no such session"}',
      });
      expect([failure(store), store.detail]).toMatchObject([
        ['error', { kind: 'notfound', status: 404, code: 'session_not_found' }],
        null,
      ]);
    });
  });

  describe('Given a 401 answer', () => {
    it('is an error of the unauthorized class', async () => {
      const store = await loaded({
        status: 401,
        body: '{"code":"usage","message":"unauthorized"}',
      });
      expect(failure(store)).toMatchObject(['error', { kind: 'unauthorized' }]);
    });
  });

  describe('Given a 400 usage answer', () => {
    it('is an error of the usage class carrying the server message', async () => {
      const store = await loaded({
        status: 400,
        body: '{"code":"usage","message":"bad id"}',
      });
      const { status, error } = store;
      expect([status, error?.kind, error?.message]).toEqual([
        'error',
        'usage',
        'bad id',
      ]);
    });
  });

  describe('Given a 500 answer with no body', () => {
    it('is an error of the server class', async () => {
      const store = await loaded({ status: 500 });
      expect(failure(store)).toMatchObject([
        'error',
        { kind: 'server', status: 500, message: 'HTTP 500' },
      ]);
    });
  });

  describe('Given a rejected fetch', () => {
    it('is an error of the network class', async () => {
      const store = await loaded({ reject: new TypeError('offline') });
      expect(failure(store)).toMatchObject(['error', { kind: 'network' }]);
    });
  });

  describe('Given a 200 that is not a session', () => {
    it.each([
      ['not JSON', 'not json'],
      ['an array', '[]'],
      ['null', 'null'],
      ['short of a field', '{"id":"s1","status":"running"}'],
    ])(
      'is an error of the protocol class when the body is %s',
      async (_, body) => {
        const store = await loaded({ body });
        expect(failure(store)).toMatchObject(['error', { kind: 'protocol' }]);
      },
    );

    it('is an error of the protocol class when the id is another session', async () => {
      const store = await loaded({ body: inspect('s2') });
      expect(state(store)).toEqual([null, 'error', 'protocol']);
    });
  });

  describe('Given an id that needs encoding', () => {
    it('requests it percent-encoded as one path segment', async () => {
      await loaded({ body: inspect('a/b?c') }, 'a/b?c');
      expect(request(0).url).toBe('/sessions/a%2Fb%3Fc');
    });
  });

  describe('Given an unusable id', () => {
    it.each(['', '  ', '.', '..', '...'])(
      'refuses %j as usage without a request',
      async (id) => {
        const store = await loaded(TRIPWIRE, id);
        expect([state(store), server.requests.length]).toEqual([
          [null, 'error', 'usage'],
          0,
        ]);
      },
    );
  });

  describe('Given a refused id while a request is in flight', () => {
    it('aborts that request so its late answer cannot replace the usage error', async () => {
      const store = useSessionDetailStore();
      server.queue.push({ late: true });
      const stale = store.loadDetail('s1');
      await store.loadDetail('.');
      server.answer(0, 200, inspect('s1'));
      await stale;
      expect([state(store), aborted(0)]).toEqual([
        [null, 'error', 'usage'],
        true,
      ]);
    });
  });

  describe('Given a second loadDetail before the first resolves', () => {
    it('aborts the first and holds the second session without an error', async () => {
      const store = useSessionDetailStore();
      server.queue.push({ late: true }, { body: inspect('s2') });
      const stale = store.loadDetail('s1');
      await store.loadDetail('s2');
      server.answer(0, 200, inspect('s1'));
      await stale;
      expect([state(store), aborted(0)]).toEqual([
        [session('s2'), 'ready', undefined],
        true,
      ]);
    });
  });

  describe('Given a loadDetail in flight when clear() runs', () => {
    it('stays idle with no detail once the late answer arrives', async () => {
      const store = useSessionDetailStore();
      server.queue.push({ late: true });
      const pending = store.loadDetail('s1');
      store.clear();
      server.answer(0, 200, inspect('s1'));
      await pending;
      expect([state(store), aborted(0)]).toEqual([
        [null, 'idle', undefined],
        true,
      ]);
    });
  });

  describe('Given a superseded request that fails or aborts', () => {
    it('never becomes an error when the stale answer is a 500', async () => {
      const store = useSessionDetailStore();
      server.queue.push({ late: true }, { body: inspect('s2') });
      const stale = store.loadDetail('s1');
      await store.loadDetail('s2');
      server.answer(0, 500, '');
      await stale;
      expect(state(store)).toEqual([session('s2'), 'ready', undefined]);
    });

    it('never becomes an error when the store aborts it', async () => {
      const store = useSessionDetailStore();
      server.queue.push({ hang: true }, { body: inspect('s2') });
      const stale = store.loadDetail('s1');
      await store.loadDetail('s2');
      await stale;
      expect(state(store)).toEqual([session('s2'), 'ready', undefined]);
    });
  });

  describe('Given an AbortError the store did not cause', () => {
    it('discards it: the detail is never in error', async () => {
      const store = await loaded({
        reject: new DOMException('aborted', 'AbortError'),
      });
      expect(state(store)).toEqual([null, 'loading', undefined]);
    });
  });

  describe('Given a loaded detail', () => {
    it('freezes the fields', async () => {
      const store = await loaded({ body: inspect('s1') });
      expect(Object.isFrozen(store.detail)).toBe(true);
    });

    it('nulls the detail while another id loads', async () => {
      const store = await loaded({ body: inspect('s1') });
      server.queue.push({ late: true });
      void store.loadDetail('s2');
      expect([store.detail, store.status]).toEqual([null, 'loading']);
    });

    it('clear() returns it to idle with no detail and no error', async () => {
      const store = await loaded({ body: inspect('s1') });
      store.clear();
      expect(state(store)).toEqual([null, 'idle', undefined]);
    });
  });

  describe('Given the token opt', () => {
    it('sends a configured token as a Bearer Authorization', async () => {
      await loaded({ body: inspect('s1') }, 's1', { token: 'sekrit' });
      expect(request(0).headers.authorization).toBe('Bearer sekrit');
    });

    it('sends no Authorization header when none is set', async () => {
      await loaded({ body: inspect('s1') });
      expect(request(0).headers).toEqual({});
    });
  });
});
