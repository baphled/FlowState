import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Session } from '../../contract/http';
import { PAGE_SIZE, useSessionsStore, type ListOptions } from './sessions';

// The W4a.1 oracle: one Given per clause and one expectation per spec, each a value of the store
// or a request the fake recorded, never rendered text.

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
/** One session row with `id`. */
const row = (id: string): Session => ({ id, ...FIELDS });
/** A session-list body holding the rows `ids`. */
const page = (...ids: string[]): string => JSON.stringify(ids.map(row));
const UNAUTHORIZED = {
  status: 401,
  body: '{"code":"usage","message":"unauthorized"}',
};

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

/** A fetch stand-in: it logs every request and answers each from the queue, leaving an unplanned one pending until aborted. `answer` finishes what a `late` reply holds back, so a stale response can arrive after a newer one. */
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

describe('sessions store', () => {
  let server: ReturnType<typeof fakeServer>;
  /** The request `i` as the fake recorded it. */
  const request = (i: number): Recorded => server.requests[i] as Recorded;
  /** The URL of the request `i`, as the fake recorded it. */
  const url = (i: number): URL => new URL(request(i).url, 'http://localhost');
  /** The query the request `i` carried, as a plain object. */
  const query = (i: number): Record<string, string> =>
    Object.fromEntries(url(i).searchParams);
  /** Whether the store aborted the request `i`. */
  const aborted = (i: number): boolean => request(i).signal.aborted;
  type Store = ReturnType<typeof useSessionsStore>;
  /** The world as the spec sees it: the requests made so far, the store's status, row ids (joined, so a subset match cannot pass), hasMore and error. */
  const state = (s: Store): unknown[] => [
    server.requests.length,
    s.status,
    s.rows.map((r) => r.id).join(),
    s.hasMore,
    s.error,
  ];
  /** The list status and the error surfaced for it. */
  const failure = (s: Store): unknown[] => [s.status, s.error];
  /** Scripts `reply` as the next answer, loads the list with `opts` and returns the store. */
  async function loaded(reply: Reply, opts?: ListOptions) {
    server.queue.push(reply);
    const store = useSessionsStore();
    await store.loadList(opts);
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

  describe('Given no loadList yet', () => {
    it('is loading over no rows and loadMore makes no request', async () => {
      const store = useSessionsStore();
      await store.loadMore();
      expect(state(store)).toEqual([0, 'loading', '', false, undefined]);
    });
  });

  describe('Given three rows on a full first page', () => {
    it('is ready with the rows by id after one request carrying the explicit limit', async () => {
      const store = await loaded({ body: page('a', 'b', 'c') }, { limit: 3 });
      expect([state(store), url(0).pathname, query(0).limit]).toEqual([
        [1, 'ready', 'a,b,c', true, undefined],
        '/sessions',
        '3',
      ]);
    });
  });

  describe('Given an empty first page', () => {
    it('is empty with no more pages', async () => {
      const store = await loaded({ body: page() }, { limit: 3 });
      expect(state(store)).toEqual([1, 'empty', '', false, undefined]);
    });
  });

  describe('Given no usable limit opt', () => {
    it('requests PAGE_SIZE, within 1..500, when it is absent', async () => {
      await loaded({ body: page() });
      const inRange = PAGE_SIZE >= 1 && PAGE_SIZE <= 500;
      expect([query(0).limit, inRange]).toEqual([String(PAGE_SIZE), true]);
    });

    it('falls back to PAGE_SIZE above 500, which the route refuses', async () => {
      await loaded({ body: page() }, { limit: 501 });
      expect(query(0).limit).toBe(String(PAGE_SIZE));
    });
  });

  describe('Given status and parentId filters', () => {
    it('puts both on the recorded request query', async () => {
      await loaded({ body: page() }, { status: 'running', parentId: 'p1' });
      expect([query(0).status, query(0).parent_id]).toEqual(['running', 'p1']);
    });
  });

  describe('Given a 401 answer', () => {
    it('is an error of the unauthorized class holding no rows', async () => {
      const store = await loaded(UNAUTHORIZED);
      expect([failure(store), store.rows.length]).toMatchObject([
        ['error', { kind: 'unauthorized', status: 401 }],
        0,
      ]);
    });
  });

  describe('Given a 400 usage answer', () => {
    it('is an error of the usage class carrying the server message', async () => {
      const store = await loaded({
        status: 400,
        body: '{"code":"usage","message":"bad limit"}',
      });
      const { status, error } = store;
      expect([status, error?.kind, error?.message]).toEqual([
        'error',
        'usage',
        'bad limit',
      ]);
    });
  });

  describe('Given a 500 answer with no body', () => {
    it('is an error of the server class', async () => {
      const store = await loaded({ status: 500 });
      const { status, error } = store;
      expect([status, error?.kind, error?.message]).toEqual([
        'error',
        'server',
        'HTTP 500',
      ]);
    });
  });

  describe('Given a rejected fetch', () => {
    it('is an error of the network class', async () => {
      const { status, error } = await loaded({
        reject: new TypeError('offline'),
      });
      expect([status, error?.kind]).toEqual(['error', 'network']);
    });
  });

  describe('Given a 200 that is not a session list', () => {
    it('is an error of the protocol class when the body is not JSON', async () => {
      const store = await loaded({ body: 'not json' });
      expect(failure(store)).toMatchObject(['error', { kind: 'protocol' }]);
    });

    it('is an error of the protocol class when the JSON is not an array', async () => {
      const store = await loaded({ body: JSON.stringify(row('a')) });
      expect(failure(store)).toMatchObject(['error', { kind: 'protocol' }]);
    });
  });

  describe('Given loadMore after a full first page', () => {
    it('requests after the last id with the same filters and limit, and appends', async () => {
      const store = await loaded(
        { body: page('a', 'b', 'c') },
        { limit: 3, status: 'running', parentId: 'p1' },
      );
      server.queue.push({ body: page('d', 'e') });
      await store.loadMore();
      expect([query(1), state(store)]).toEqual([
        { limit: '3', status: 'running', parent_id: 'p1', after: 'c' },
        [2, 'ready', 'a,b,c,d,e', false, undefined],
      ]);
    });
  });

  describe('Given a second loadMore before the first resolves', () => {
    it('aborts the first and appends the page once', async () => {
      const store = await loaded({ body: page('a', 'b', 'c') }, { limit: 3 });
      server.queue.push({ hang: true }, { body: page('d', 'e') });
      void store.loadMore();
      await store.loadMore();
      expect([state(store), aborted(1)]).toEqual([
        [3, 'ready', 'a,b,c,d,e', false, undefined],
        true,
      ]);
    });
  });

  describe('Given loadMore returns ids already loaded', () => {
    it('appends only the new rows', async () => {
      const store = await loaded({ body: page('a', 'b', 'c') }, { limit: 3 });
      server.queue.push({ body: page('c', 'd') });
      await store.loadMore();
      expect(state(store)).toEqual([2, 'ready', 'a,b,c,d', false, undefined]);
    });
  });

  describe('Given a trailing empty page', () => {
    it('has no more pages and stays ready with its rows', async () => {
      const store = await loaded({ body: page('a', 'b', 'c') }, { limit: 3 });
      server.queue.push({ body: page() });
      await store.loadMore();
      expect(state(store)).toEqual([2, 'ready', 'a,b,c', false, undefined]);
    });
  });

  describe('Given a loadMore failure', () => {
    it('keeps the rows and the ready status and sets moreError by class', async () => {
      const store = await loaded({ body: page('a', 'b', 'c') }, { limit: 3 });
      server.queue.push({ status: 500 });
      await store.loadMore();
      expect([state(store), store.moreError?.kind]).toEqual([
        [2, 'ready', 'a,b,c', true, undefined],
        'server',
      ]);
    });
  });

  describe('Given a second loadList before the first resolves', () => {
    it('holds the second page and discards the late first without an error', async () => {
      const store = useSessionsStore();
      server.queue.push({ late: true }, { body: page('x', 'y') });
      const stale = store.loadList();
      await store.loadList({ status: 'running' });
      server.answer(0, 200, page('a', 'b', 'c'));
      await stale;
      expect([state(store), aborted(0)]).toEqual([
        [2, 'ready', 'x,y', false, undefined],
        true,
      ]);
    });
  });

  describe('Given a loadMore in flight when a loadList with a changed filter is issued', () => {
    it('discards the stale page so it does not append to the new list', async () => {
      const store = await loaded({ body: page('a', 'b', 'c') }, { limit: 3 });
      server.queue.push({ late: true }, { body: page('x', 'y') });
      const stale = store.loadMore();
      await store.loadList({ status: 'running', limit: 3 });
      server.answer(1, 200, page('d', 'e'));
      await stale;
      expect(state(store)).toEqual([3, 'ready', 'x,y', false, undefined]);
    });
  });

  describe('Given an AbortError the store did not cause', () => {
    it('discards it: the list is never in error', async () => {
      const store = await loaded({
        reject: new DOMException('aborted', 'AbortError'),
      });
      expect(state(store)).toEqual([1, 'loading', '', false, undefined]);
    });
  });

  describe('Given a loaded list', () => {
    it('freezes the rows array and every row', async () => {
      const { rows } = await loaded({ body: page('a', 'b') }, { limit: 2 });
      expect(Object.isFrozen(rows) && rows.every(Object.isFrozen)).toBe(true);
    });
  });

  describe('Given the token opt', () => {
    it('sends a configured token as a Bearer Authorization on the list and the next page', async () => {
      const store = await loaded(
        { body: page('a', 'b') },
        { limit: 2, token: 'sekrit' },
      );
      server.queue.push({ body: page('c') });
      await store.loadMore();
      const sent = server.requests.map((r) => r.headers.authorization);
      expect(sent.join()).toBe('Bearer sekrit,Bearer sekrit');
    });

    it('sends no Authorization header when none is set', async () => {
      await loaded({ body: page('a') });
      expect(request(0).headers).toEqual({});
    });
  });
});
