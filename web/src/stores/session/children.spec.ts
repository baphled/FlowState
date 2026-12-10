import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Session } from '../../contract/http';
import { CHILD_PAGE_SIZE, useSessionChildrenStore } from './children';

// The W7a.1 oracle: one Given per clause and one expectation per spec, each a request the fake
// recorded or a value of the store, never rendered text.

/** One child row with `id`. */
const row = (id: string): Session => ({
  id,
  created_at_utc: 't',
  updated_at_utc: 't',
  status: 'running',
  provider: 'p',
  model_id: 'm',
  harness: 'h',
  config_sha256: 'c',
  parent_id: 'p',
});

/** The ids `c000`.. from `from`, `count` of them, in server order. */
const ids = (from: number, count: number): string[] =>
  Array.from(
    { length: count },
    (_, i) => `c${String(from + i).padStart(4, '0')}`,
  );

/** A session-list body holding the rows `names`. */
const body = (names: string[]): string => JSON.stringify(names.map(row));

/** One scripted answer: a response, a rejection, a request pending until aborted, or held until `answer`. */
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

/** A fetch stand-in logging every request and answering each from the queue. */
function fakeServer() {
  const requests: Recorded[] = [];
  const probes: Recorded[] = [];
  /** Answers a command probe; by default it hangs until aborted. */
  let probe = (_url: string, signal: AbortSignal): Promise<Response> =>
    new Promise<Response>((_, reject) =>
      signal.addEventListener('abort', () =>
        reject(new DOMException('aborted', 'AbortError')),
      ),
    );
  const late = new Map<number, (response: Response) => void>();
  const queue: Reply[] = [];
  const fetch = vi.fn((input: URL | RequestInfo, init: RequestInit = {}) => {
    const headers: Record<string, string> = {};
    new Headers(init.headers).forEach((value, key) => {
      headers[key] = value;
    });
    const signal = init.signal as AbortSignal;
    if (String(input).includes('/events?')) {
      probes.push({ url: String(input), headers, signal });
      return probe(String(input), signal);
    }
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
  /** Answers the request `i`, held back by a `late` reply. */
  const answer = (i: number, status: number, text: string): void => {
    late.get(i)?.(new Response(text, { status }));
  };
  /** Replaces the probe answerer. */
  const onProbe = (fn: typeof probe): void => {
    probe = fn;
  };
  return { fetch, requests, probes, queue, answer, onProbe };
}

describe('session children store', () => {
  let server: ReturnType<typeof fakeServer>;
  const url = (i: number): URL =>
    new URL((server.requests[i] as Recorded).url, 'http://localhost');
  const query = (i: number): Record<string, string> =>
    Object.fromEntries(url(i).searchParams);
  const rowIds = (s: ReturnType<typeof useSessionChildrenStore>): string[] =>
    s.rows.map((r) => r.id);
  /** Scripts `pages` full pages of 200 distinct children. */
  const full = (pages: number): void => {
    for (let p = 0; p < pages; p++)
      server.queue.push({ body: body(ids(p * 200, 200)) });
  };

  beforeEach(() => {
    setActivePinia(createPinia());
    server = fakeServer();
    vi.stubGlobal('fetch', server.fetch);
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  describe('Given a parent p with a first page', () => {
    it('requests GET /sessions with the parent filter and the page size', async () => {
      server.queue.push({ body: body(['a']) });
      await useSessionChildrenStore().load('p');
      expect([url(0).pathname, query(0)]).toEqual([
        '/sessions',
        { parent_id: 'p', limit: '200' },
      ]);
    });

    it('is ready with the row after a short page and requests no more', async () => {
      server.queue.push({ body: body(['a']) });
      const store = useSessionChildrenStore();
      await store.load('p');
      expect([store.status, rowIds(store), server.requests.length]).toEqual([
        'ready',
        ['a'],
        1,
      ]);
    });

    it('is not truncated after a short page', async () => {
      server.queue.push({ body: body(['a']) });
      const store = useSessionChildrenStore();
      await store.load('p');
      expect(store.truncated).toBe(false);
    });
  });

  describe('Given a parent whose children span two pages (200 + 3)', () => {
    beforeEach(() => {
      full(1);
      server.queue.push({ body: body(ids(200, 3)) });
    });

    it('requests the second page after the last id of the first', async () => {
      await useSessionChildrenStore().load('p');
      expect(query(1)).toEqual({
        parent_id: 'p',
        limit: '200',
        after: ids(199, 1)[0],
      });
    });

    it('yields 203 rows', async () => {
      const store = useSessionChildrenStore();
      await store.load('p');
      expect(store.rows).toHaveLength(203);
    });

    it('holds every id once', async () => {
      const store = useSessionChildrenStore();
      await store.load('p');
      expect(new Set(rowIds(store)).size).toBe(203);
    });
  });

  describe('Given a server that repeats a child on the next page', () => {
    it('lists the repeated id once, in server order', async () => {
      server.queue.push({ body: body(ids(0, 200)) });
      server.queue.push({ body: body(['c0199', 'c0200']) });
      const store = useSessionChildrenStore();
      await store.load('p');
      expect(rowIds(store).slice(198)).toEqual(['c0198', 'c0199', 'c0200']);
    });
  });

  describe('Given one page that repeats an id within itself', () => {
    it('lists each id once', async () => {
      server.queue.push({ body: body(['a', 'a', 'b']) });
      const store = useSessionChildrenStore();
      await store.load('p');
      expect(rowIds(store)).toEqual(['a', 'b']);
    });
  });

  describe('Given ten full pages', () => {
    it('never requests an eleventh page', async () => {
      full(11);
      await useSessionChildrenStore().load('p');
      expect(server.requests).toHaveLength(10);
    });

    it('is truncated', async () => {
      full(11);
      const store = useSessionChildrenStore();
      await store.load('p');
      expect(store.truncated).toBe(true);
    });

    it('holds the 2000 children read', async () => {
      full(11);
      const store = useSessionChildrenStore();
      await store.load('p');
      expect(store.rows).toHaveLength(CHILD_PAGE_SIZE * 10);
    });
  });

  describe('Given a later page that fails', () => {
    beforeEach(() => {
      full(1);
      server.queue.push({
        status: 500,
        body: '{"code":"internal","message":"x"}',
      });
    });

    it('keeps the 200 rows of page 1', async () => {
      const store = useSessionChildrenStore();
      await store.load('p');
      expect(store.rows).toHaveLength(200);
    });

    it('sets the server error', async () => {
      const store = useSessionChildrenStore();
      await store.load('p');
      expect([store.status, store.error?.kind]).toEqual(['error', 'server']);
    });

    it('retry requests after the last id of page 1', async () => {
      const store = useSessionChildrenStore();
      await store.load('p');
      server.queue.push({ body: body(ids(200, 3)) });
      await store.retry();
      expect(query(2)).toEqual({
        parent_id: 'p',
        limit: '200',
        after: 'c0199',
      });
    });

    it('ends with every child once', async () => {
      const store = useSessionChildrenStore();
      await store.load('p');
      server.queue.push({ body: body(['c0199', ...ids(200, 3)]) });
      await store.retry();
      expect([
        store.status,
        new Set(rowIds(store)).size,
        store.rows.length,
      ]).toEqual(['ready', 203, 203]);
    });
  });

  describe('Given a first page that fails', () => {
    it('is in error with no rows', async () => {
      server.queue.push({
        status: 401,
        body: '{"code":"usage","message":"u"}',
      });
      const store = useSessionChildrenStore();
      await store.load('p');
      expect([store.status, store.error?.kind, store.rows.length]).toEqual([
        'error',
        'unauthorized',
        0,
      ]);
    });

    it('retry requests the first page again', async () => {
      server.queue.push({ status: 500 });
      const store = useSessionChildrenStore();
      await store.load('p');
      server.queue.push({ body: body(['a']) });
      await store.retry();
      expect([query(1).after, rowIds(store)]).toEqual([undefined, ['a']]);
    });

    it('reports a transport failure as a network error', async () => {
      server.queue.push({ reject: new TypeError('down') });
      const store = useSessionChildrenStore();
      await store.load('p');
      expect(store.error?.kind).toBe('network');
    });

    it('reports a body that is not an array as a protocol error', async () => {
      server.queue.push({ body: '{}' });
      const store = useSessionChildrenStore();
      await store.load('p');
      expect(store.error?.kind).toBe('protocol');
    });

    it('reports a body that is not JSON as a protocol error', async () => {
      server.queue.push({ body: 'nope' });
      const store = useSessionChildrenStore();
      await store.load('p');
      expect(store.error?.kind).toBe('protocol');
    });
  });

  describe('Given a blank parent id', () => {
    it('sends no request for a space', async () => {
      await useSessionChildrenStore().load(' ');
      expect(server.requests).toHaveLength(0);
    });

    it('errors as usage for a space', async () => {
      const store = useSessionChildrenStore();
      await store.load(' ');
      expect([store.status, store.error?.kind]).toEqual(['error', 'usage']);
    });

    it('sends no request for an empty id', async () => {
      await useSessionChildrenStore().load('');
      expect(server.requests).toHaveLength(0);
    });
  });

  describe('Given a parent id a&b=c', () => {
    it('arrives as one encoded parent_id value', async () => {
      server.queue.push({ body: body([]) });
      await useSessionChildrenStore().load('a&b=c');
      expect(url(0).search).toBe('?parent_id=a%26b%3Dc&limit=200');
    });
  });

  describe('Given a changed parent', () => {
    it('aborts the request for the old parent', async () => {
      const store = useSessionChildrenStore();
      void store.load('old');
      void store.load('new');
      expect((server.requests[0] as Recorded).signal.aborted).toBe(true);
    });

    it('discards a late answer for the old parent', async () => {
      server.queue.push({ late: true });
      server.queue.push({ body: body(['new1']) });
      const store = useSessionChildrenStore();
      const old = store.load('old');
      await store.load('new');
      server.answer(0, 200, body(['old1']));
      await old;
      expect(rowIds(store)).toEqual(['new1']);
    });
  });

  describe('Given reset', () => {
    it('returns to idle with no rows and aborts the request in flight', async () => {
      const store = useSessionChildrenStore();
      void store.load('p');
      store.reset();
      expect([
        store.status,
        store.rows.length,
        (server.requests[0] as Recorded).signal.aborted,
      ]).toEqual(['idle', 0, true]);
    });

    it('discards an answer that arrives after it', async () => {
      server.queue.push({ late: true });
      const store = useSessionChildrenStore();
      const pending = store.load('p');
      store.reset();
      server.answer(0, 200, body(['a']));
      await pending;
      expect(store.rows).toHaveLength(0);
    });
  });

  describe('Given a token', () => {
    it('sends it as the bearer header', async () => {
      server.queue.push({ body: body([]) });
      await useSessionChildrenStore().load('p', { token: 'tok' });
      expect((server.requests[0] as Recorded).headers.authorization).toBe(
        'Bearer tok',
      );
    });

    it('sends no authorization header without one', async () => {
      server.queue.push({ body: body([]) });
      await useSessionChildrenStore().load('p');
      expect((server.requests[0] as Recorded).headers.authorization).toBe(
        undefined,
      );
    });
  });

  /** A tool.call tail answer for a tool and arguments. */
  const call = (tool: string, args: unknown = {}): Response =>
    new Response(
      JSON.stringify([{ type: 'tool.call', payload: { tool, args } }]),
    );
  const probedId = (i: number): string =>
    (server.probes[i]?.url ?? '').split('/')[2] ?? '';
  const settle = (): Promise<void> => new Promise((r) => setTimeout(r, 0));

  describe('Given a parent with 60 children', () => {
    let inFlight = 0;
    let peak = 0;
    let release: (() => void)[] = [];
    beforeEach(async () => {
      inFlight = 0;
      peak = 0;
      release = [];
      server.queue.push({ body: body(ids(0, 60)) });
      server.onProbe(
        () =>
          new Promise<Response>((resolve) => {
            inFlight += 1;
            peak = Math.max(peak, inFlight);
            release.push(() => {
              inFlight -= 1;
              resolve(call('t'));
            });
          }),
      );
      await useSessionChildrenStore().load('p', { token: 'tok' });
      for (let n = 0; n < 80; n++) {
        await settle();
        release.splice(0).forEach((fn) => fn());
      }
    });

    it('probes exactly the first 50 children', () => {
      expect(server.probes.map((_, i) => probedId(i))).toEqual(ids(0, 50));
    });

    it('asks for the latest tool call only', () => {
      expect(
        new Set(server.probes.map((r) => new URL(r.url, 'http://x').search)),
      ).toEqual(new Set(['?tail=1&type=tool.call']));
    });

    it('never has more than 4 probes in flight', () => {
      expect(peak).toBe(4);
    });

    it('sends the token through the bearer header', () => {
      expect(server.probes[0]?.headers.authorization).toBe('Bearer tok');
    });
  });

  describe('Given probe answers', () => {
    const load = async (): Promise<
      ReturnType<typeof useSessionChildrenStore>
    > => {
      server.queue.push({ body: body(['a', 'b', 'c']) });
      const store = useSessionChildrenStore();
      await store.load('p');
      await settle();
      await settle();
      return store;
    };

    it('records the tool of an answered event', async () => {
      server.onProbe(() => Promise.resolve(call('shell')));
      expect((await load()).commands.get('a')).toBe('shell');
    });

    it('cuts a tool name to 80 characters', async () => {
      server.onProbe(() => Promise.resolve(call(` ${'x'.repeat(100)} `)));
      expect((await load()).commands.get('a')).toBe('x'.repeat(80));
    });

    it('records null for a child with no tool call', async () => {
      server.onProbe(() => Promise.resolve(new Response('[]')));
      expect((await load()).commands.get('a')).toBe(null);
    });

    it('records unknown (a present undefined) for a 500 and keeps the others', async () => {
      server.onProbe((u) =>
        Promise.resolve(
          u.includes('/b/') ? new Response('x', { status: 500 }) : call('t'),
        ),
      );
      const store = await load();
      expect([
        store.commands.has('b'),
        store.commands.get('b'),
        store.commands.get('c'),
      ]).toEqual([true, undefined, 't']);
    });

    it('records unknown for a body that is not JSON', async () => {
      server.onProbe(() => Promise.resolve(new Response('nope')));
      expect((await load()).commands.has('a')).toBe(true);
    });

    it('leaves the panel status ready after a failed probe', async () => {
      server.onProbe(() => Promise.reject(new TypeError('down')));
      expect((await load()).status).toBe('ready');
    });

    it('never stores the arguments', async () => {
      server.onProbe(() =>
        Promise.resolve(call('shell', { key: 'SECRET-ARG' })),
      );
      expect(JSON.stringify([...(await load()).commands])).not.toContain(
        'SECRET-ARG',
      );
    });
  });

  describe('Given a late probe answer for a previous parent', () => {
    it('leaves the map untouched', async () => {
      server.queue.push({ body: body(['a']) });
      let resolveProbe: (r: Response) => void = () => undefined;
      server.onProbe(
        () =>
          new Promise<Response>((resolve) => {
            resolveProbe = resolve;
          }),
      );
      const store = useSessionChildrenStore();
      await store.load('p');
      await settle();
      server.queue.push({ body: body([]) });
      await store.load('q');
      resolveProbe(call('stale'));
      await settle();
      expect(store.commands.size).toBe(0);
    });
  });

  describe('Given a reset after answers', () => {
    it('clears the commands', async () => {
      server.queue.push({ body: body(['a']) });
      server.onProbe(() => Promise.resolve(call('t')));
      const store = useSessionChildrenStore();
      await store.load('p');
      await settle();
      store.reset();
      expect(store.commands.size).toBe(0);
    });
  });
});
