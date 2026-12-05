import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { SessionCreateRequest } from '../../contract/http';
import { useSessionCreateStore, type CreateOptions } from './create';

// The W4c store oracle: one Given per clause and one expectation per spec, each a value of the
// store or a request the fake recorded (method, path, body, headers), never rendered text.

/** A full create input: every field of the session-create-request body. */
const INPUT: SessionCreateRequest = {
  provider: 'z.ai',
  model: 'glm-5.3',
  task: 'greet the console',
};

/** The configured token, read back from the request headers. */
const TOKEN = 'sekrit';

/** The wire form of a well-formed session-new answer for `id`: id, status and parent_id. */
const answer = (id: string): string =>
  JSON.stringify({ id, status: `${id}:status`, parent_id: '' });

/** What the store holds after a well-formed answer for `id`: the session, `ready`, no error. */
const held = (id: string): unknown[] => [
  JSON.parse(answer(id)),
  'ready',
  undefined,
];

/** The headers of a request carrying no token. */
const JSON_ONLY = { 'content-type': 'application/json' };

/** A non-200 status, the class it must be given, the code and the message its typed error carries; a bodyless status carries no code and the message `HTTP <status>`. */
const CLASSES = [
  [400, 'usage', 'usage', 'task is required'],
  [401, 'unauthorized', 'usage', 'unauthorized'],
  [503, 'server', undefined, 'HTTP 503'],
] as const;

/** A wrong 200 on the route, by its body: not JSON, not an object, short of a field, a blank id, or a field of another type. */
const WRONG = [
  'not json',
  '[]',
  '{}',
  '{"id":"s1","status":"active"}',
  '{"id":"","status":"active","parent_id":""}',
  '{"id":7,"status":"active","parent_id":""}',
] as const;

/** One scripted answer: a response of `status` (200 unless given) with `body`; a rejection; or one pending until the test answers it. */
type Reply =
  { status?: number; body?: string } | { reject: Error } | { late: true };

type Recorded = {
  method: string | undefined;
  url: string;
  body: BodyInit | null | undefined;
  headers: Record<string, string>;
  signal: AbortSignal;
};

/** A fetch stand-in logging every request and answering each from the queue; an unplanned one stays pending until the test answers it. `answer` releases what a `late` reply holds back, so a stale answer can arrive after it was superseded. */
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
    const reply = queue.shift() ?? { late: true };
    if ('reject' in reply) return Promise.reject(reply.reject);
    if ('late' in reply)
      return new Promise<Response>((r) => late.set(requests.length - 1, r));
    return Promise.resolve(
      new Response(reply.body, { status: reply.status ?? 200 }),
    );
  });
  const answer = (i: number, status: number, body: string): void => {
    late.get(i)?.(new Response(body, { status }));
  };
  return { fetch, requests, queue, answer };
}

describe('session create store', () => {
  let server: ReturnType<typeof fakeServer>;
  /** The request `i` as the fake recorded it. */
  const request = (i: number): Recorded => server.requests[i] as Recorded;
  type Store = ReturnType<typeof useSessionCreateStore>;
  /** The store as the spec sees it: the held session, the status and the error class. */
  const seen = (s: Store): unknown[] => [s.created, s.status, s.error?.kind];
  /** The class, HTTP status, code and message of the HTTP error a failure surfaced. */
  const http = (s: Store): unknown[] => {
    const e = s.error as
      | { kind?: string; status?: number; code?: string; message?: string }
      | undefined;
    return [e?.kind, e?.status, e?.code, e?.message];
  };
  /** Scripts `reply`, runs `create` on `input` with `opts` and returns the store. */
  async function ran(reply: Reply, input = INPUT, opts?: CreateOptions) {
    server.queue.push(reply);
    const store = useSessionCreateStore();
    await store.create(input, opts);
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

  describe('Given a well-formed answer', () => {
    it('holds the frozen created session, ready', async () => {
      const store = await ran({ body: answer('s1') });
      expect([seen(store), Object.isFrozen(store.created)]).toEqual([
        held('s1'),
        true,
      ]);
    });

    it('records a POST to /sessions with exactly the provider, model and task body', async () => {
      await ran({ body: answer('s1') });
      const { method, url, body } = request(0);
      expect([method, url, body]).toEqual([
        'POST',
        '/sessions',
        JSON.stringify(INPUT),
      ]);
    });
  });

  describe('Given only a task', () => {
    it('leaves an unset provider and model out of the body', async () => {
      await ran({ body: answer('s1') }, { task: INPUT.task });
      expect(request(0).body).toBe(JSON.stringify({ task: INPUT.task }));
    });
  });

  describe('Given a failed answer', () => {
    it.each(CLASSES)('%i is %s', async (status, kind, code, msg) => {
      const body = code === undefined ? undefined : { code, message: msg };
      const store = await ran({
        status,
        body: body === undefined ? '' : JSON.stringify(body),
      });
      expect([seen(store), http(store)]).toEqual([
        [null, 'error', kind],
        [kind, status, code, msg],
      ]);
    });

    it('classes a rejected fetch as network', async () => {
      const store = await ran({ reject: new TypeError('offline') });
      expect(seen(store)).toEqual([null, 'error', 'network']);
    });

    it.each(WRONG)('is protocol on a 200 body of %j', async (body) => {
      const store = await ran({ body });
      expect(seen(store)).toEqual([null, 'error', 'protocol']);
    });
  });

  describe('Given a second create while one is in flight', () => {
    /** Supersedes a held call with a second one, then ends the stale one with `status` and `body`. */
    async function superseded(status: number, body: string) {
      server.queue.push({ late: true }, { body: answer('s2') });
      const store = useSessionCreateStore();
      const stale = store.create(INPUT);
      await store.create({ ...INPUT, task: 'again' });
      server.answer(0, status, body);
      await stale;
      return store;
    }

    it('aborts the first and holds the second', async () => {
      const store = await superseded(200, answer('s1'));
      expect([seen(store), request(0).signal.aborted]).toEqual([
        held('s2'),
        true,
      ]);
    });

    it('never shows the stale failure as an error', async () => {
      const store = await superseded(500, '');
      expect(seen(store)).toEqual(held('s2'));
    });
  });

  describe('Given an AbortError the store did not cause', () => {
    it('is discarded, leaving the request loading', async () => {
      const store = await ran({
        reject: new DOMException('aborted', 'AbortError'),
      });
      expect(seen(store)).toEqual([null, 'loading', undefined]);
    });
  });

  describe('Given a reset', () => {
    it.each([
      ['ready', { body: answer('s1') }],
      ['error', { status: 500 }],
    ] as const)('returns a %s store to idle', async (_, reply) => {
      const store = await ran(reply);
      store.reset();
      expect(seen(store)).toEqual([null, 'idle', undefined]);
    });

    it('aborts the request in flight and never holds its late answer', async () => {
      server.queue.push({ late: true });
      const store = useSessionCreateStore();
      const pending = store.create(INPUT);
      store.reset();
      server.answer(0, 200, answer('s1'));
      await pending;
      expect([seen(store), request(0).signal.aborted]).toEqual([
        [null, 'idle', undefined],
        true,
      ]);
    });
  });

  describe('Given a configured token', () => {
    it('sends it as a Bearer Authorization and never in the body', async () => {
      await ran({ body: answer('s1') }, INPUT, { token: TOKEN });
      const { headers, body } = request(0);
      expect([headers.authorization, body]).toEqual([
        `Bearer ${TOKEN}`,
        JSON.stringify(INPUT),
      ]);
    });
  });

  describe('Given no token configured', () => {
    it('sends only the JSON content type', async () => {
      await ran({ body: answer('s1') });
      expect(request(0).headers).toEqual(JSON_ONLY);
    });
  });
});
