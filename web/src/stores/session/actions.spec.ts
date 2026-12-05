import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  SessionActionHttpError,
  useSessionActionsStore,
  type ActionOptions,
} from './actions';

// The W4a.6 oracle: one Given per clause and one expectation per spec, each a value of the
// store or a request the fake recorded (method, path, body), never rendered text.

const ACTIONS = ['doctor', 'close'] as const;
type Action = (typeof ACTIONS)[number];
/** Every unusable id on each action. */
const REFUSED = ['', '.', '..', '...'].flatMap((id) =>
  ACTIONS.map((action) => [id, action] as const),
);
/** An action, a non-200 status, the class it must be given, the code and the message its typed error carries; a bodyless status carries no code and the message `HTTP <status>`. */
const CLASSES = [
  ['doctor', 404, 'notfound', 'session_not_found', 'session_not_found'],
  ['close', 409, 'conflict', 'session_terminal', 'session_terminal'],
  ['close', 401, 'unauthorized', 'usage', 'usage'],
  ['close', 400, 'usage', 'usage', 'usage'],
  ['doctor', 503, 'server', undefined, 'HTTP 503'],
] as const;
/** Each action failing after the other succeeded. */
const CROSSED = [
  ['doctor', 'close'],
  ['close', 'doctor'],
] as const;
/** A wrong 200 on an action, by its body. */
const WRONG = [
  ['doctor', 'not json'],
  ['doctor', '[]'],
  ['close', 'null'],
  ['doctor', answer('doctor', 's2')],
  ['close', answer('close', 's2')],
] as const;

/** The wire form of a well-formed 200 answer to `action` on `id`: the session-doctor shape for doctor (every required field and two optional ones), the closed session row for close. */
function answer(action: Action, id: string): string {
  return action === 'doctor'
    ? `{"session_id":${JSON.stringify(id)},"status":"running","crashed":false,"run_activity":true,
        "pending_messages":0,"reserved":1,"budget_pool":null,"available":null,
        "finish_reason":"stop","truncated":false,
        "context_window":{"tokens":null,"source":"unknown"},
        "usage":{"input_tokens":null,"output_tokens":null,"cache_read_tokens":null,"cache_write_tokens":null,
          "turns_reported":0,"turns_total":0,"last_context_tokens":null},
        "compactions":{"count":0,"invalid":0,"last_tokens_after":null,"summaries_reported":0,
          "summary_input_tokens":null,"summary_output_tokens":null}}`
    : `{"id":${JSON.stringify(id)},"status":"closed","created_at_utc":"t","updated_at_utc":"t",
        "provider":"p","model_id":"m","harness":"h","config_sha256":"c","parent_id":""}`;
}
/** What a lane holding `id` after a well-formed answer reads as. */
const held = (action: Action, id: string): unknown[] => [
  JSON.parse(answer(action, id)),
  'ready',
  undefined,
];
/** An answer with the api-error shape. */
const error = (status: number, code: string): Reply => ({
  status,
  body: JSON.stringify({ code, message: code }),
});

/** One scripted answer: a response of `status` (200 unless given) with `body`; a rejection; a request pending until the store aborts it; or one pending until the test answers it. */
type Reply =
  | { status?: number; body?: string }
  | { reject: Error }
  | { hang: true }
  | { late: true };

type Recorded = {
  method: string | undefined;
  url: string;
  body: BodyInit | null | undefined;
  headers: Record<string, string>;
  signal: AbortSignal;
};

/** A fetch stand-in logging every request and answering each from the queue; an unplanned one hangs until aborted. `answer` releases what a `late` reply holds back, so a stale answer can arrive after it was superseded. */
function fakeServer() {
  const requests: Recorded[] = [];
  const queue: Reply[] = [];
  const late = new Map<number, (r: Response) => void>();
  const fetch = vi.fn((input: URL | RequestInfo, init: RequestInit = {}) => {
    const url = String(input);
    const signal = init.signal as AbortSignal;
    requests.push({
      method: init.method,
      url,
      body: init.body,
      headers: Object.fromEntries(new Headers(init.headers)),
      signal,
    });
    const reply = queue.shift() ?? { hang: true };
    if ('late' in reply)
      return new Promise<Response>((r) => late.set(requests.length - 1, r));
    if ('hang' in reply)
      return new Promise<Response>((_, rej) =>
        signal.addEventListener('abort', () =>
          rej(new DOMException('aborted', 'AbortError')),
        ),
      );
    if ('reject' in reply) return Promise.reject(reply.reject);
    return Promise.resolve(
      new Response(reply.body, { status: reply.status ?? 200 }),
    );
  });
  const answer = (i: number, status: number, body: string): void => {
    late.get(i)?.(new Response(body, { status }));
  };
  return { fetch, requests, queue, answer };
}

describe('session actions store', () => {
  let server: ReturnType<typeof fakeServer>;
  /** The request `i` as the fake recorded it. */
  const request = (i: number): Recorded => server.requests[i] as Recorded;
  /** Whether the store aborted the request `i`. */
  const aborted = (i: number): boolean => request(i).signal.aborted;
  type Store = ReturnType<typeof useSessionActionsStore>;
  /** One lane as the spec sees it: its result, status and error class. */
  const lane = (s: Store, a: Action): unknown[] =>
    a === 'doctor'
      ? [s.diagnosis, s.doctorStatus, s.doctorError?.kind]
      : [s.closed, s.closeStatus, s.closeError?.kind];
  /** The class, status, code and message of the error a failure surfaced on a lane. */
  const classified = (s: Store, a: Action): unknown[] => {
    const e = a === 'doctor' ? s.doctorError : s.closeError;
    return e instanceof SessionActionHttpError
      ? [e.kind, e.status, e.code, e.message]
      : [];
  };
  /** Scripts `reply`, runs `action` on `id` with `opts` and returns the store. */
  async function ran(
    reply: Reply,
    action: Action,
    id = 's1',
    opts?: ActionOptions,
  ) {
    server.queue.push(reply);
    const store = useSessionActionsStore();
    await store[action](id, opts);
    return store;
  }
  /** Supersedes a held call on 's1' with one on 's2' on `action`, then ends the stale one with `status` and `body` (0: the store's own abort ends it). Returns the store. */
  async function superseded(action: Action, status: number, body = '') {
    const store = useSessionActionsStore();
    server.queue.push(status ? { late: true } : { hang: true }, {
      body: answer(action, 's2'),
    });
    const stale = store[action]('s1');
    await store[action]('s2');
    if (status) server.answer(0, status, body);
    await stale;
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
    it.each(ACTIONS)('holds the frozen %s result, ready', async (action) => {
      const store = await ran({ body: answer(action, 's1') }, action);
      const { diagnosis, closed } = store;
      const frozen = Object.isFrozen(diagnosis ?? closed);
      expect([lane(store, action), frozen]).toEqual([held(action, 's1'), true]);
    });

    it('records a GET of /sessions/s1/doctor', async () => {
      await ran({ body: answer('doctor', 's1') }, 'doctor');
      const { method, url } = request(0);
      expect([method, url]).toEqual(['GET', '/sessions/s1/doctor']);
    });

    it('records a POST to /sessions/s1/close, no body', async () => {
      await ran({ body: answer('close', 's1') }, 'close');
      const { method, url, body } = request(0);
      expect([method, url, body]).toEqual([
        'POST',
        '/sessions/s1/close',
        undefined,
      ]);
    });
  });

  describe('Given an id', () => {
    it.each(ACTIONS)('encodes %s as one path segment', async (action) => {
      await ran({ body: answer(action, 'a/b?c') }, action, 'a/b?c');
      expect(request(0).url).toBe(`/sessions/a%2Fb%3Fc/${action}`);
    });

    it.each(REFUSED)('refuses %j on %s: no request', async (id, action) => {
      const store = await ran({ reject: new TypeError('offline') }, action, id);
      expect([lane(store, action), server.requests.length]).toEqual([
        [null, 'error', 'usage'],
        0,
      ]);
    });
  });

  describe('Given a failed answer', () => {
    it.each(CLASSES)(
      '%i is %s on %s',
      async (action, status, kind, code, msg) => {
        const reply = code === undefined ? { status } : error(status, code);
        const store = await ran(reply, action);
        expect(classified(store, action)).toEqual([kind, status, code, msg]);
      },
    );

    it('is still server when the body of a 500 is null', async () => {
      const store = await ran({ status: 500, body: 'null' }, 'close');
      expect(lane(store, 'close')).toEqual([null, 'error', 'server']);
    });

    it('classes a rejected fetch as network', async () => {
      const store = await ran({ reject: new TypeError('offline') }, 'doctor');
      expect(lane(store, 'doctor')).toEqual([null, 'error', 'network']);
    });

    it.each(WRONG)('is protocol on %s: %j', async (action, body) => {
      const store = await ran({ body }, action);
      expect(lane(store, action)).toEqual([null, 'error', 'protocol']);
    });

    it.each(ACTIONS)(
      'is protocol on %s when a field is missing',
      async (action) => {
        const full = JSON.parse(answer(action, 's1')) as Record<
          string,
          unknown
        >;
        delete full.status;
        const store = await ran({ body: JSON.stringify(full) }, action);
        expect(lane(store, action)).toEqual([null, 'error', 'protocol']);
      },
    );

    it('is protocol on doctor when a nested count is not an object', async () => {
      const full = JSON.parse(answer('doctor', 's1')) as Record<
        string,
        unknown
      >;
      full.usage = 3;
      const store = await ran({ body: JSON.stringify(full) }, 'doctor');
      expect(store.doctorError?.kind).toBe('protocol');
    });
  });

  describe('Given a failure of one action after the other succeeded', () => {
    it.each(CROSSED)('a %s failure leaves %s untouched', async (bad, ok) => {
      const store = await ran({ body: answer(ok, 's1') }, ok);
      await ran({ status: 500 }, bad);
      expect(lane(store, ok)).toEqual(held(ok, 's1'));
    });
  });

  describe('Given calls in flight', () => {
    it('aborts neither of a doctor and a close: one request per lane', async () => {
      const store = useSessionActionsStore();
      server.queue.push({ late: true }, { late: true });
      const pending = [store.doctor('s1'), store.close('s1')];
      server.answer(0, 200, answer('doctor', 's1'));
      server.answer(1, 200, answer('close', 's1'));
      await Promise.all(pending);
      expect([aborted(0), aborted(1)]).toEqual([false, false]);
    });

    it.each(ACTIONS)('superseded %s holds the second', async (action) => {
      const s = await superseded(action, 200, answer(action, 's1'));
      expect([lane(s, action), aborted(0)]).toEqual([held(action, 's2'), true]);
    });

    it.each(ACTIONS)('a stale %s failure is never an error', async (action) => {
      const store = await superseded(action, 500);
      expect(lane(store, action)).toEqual(held(action, 's2'));
    });

    it.each(ACTIONS)('a stale aborted %s is no error', async (action) => {
      const store = await superseded(action, 0);
      expect(lane(store, action)).toEqual(held(action, 's2'));
    });

    it('an AbortError the store did not cause is discarded', async () => {
      const store = await ran(
        { reject: new DOMException('aborted', 'AbortError') },
        'doctor',
      );
      expect(lane(store, 'doctor')).toEqual([null, 'loading', undefined]);
    });
  });

  describe('Given the store surface', () => {
    it('exposes no cancel action', () => {
      expect('cancel' in useSessionActionsStore()).toBe(false);
    });

    it('sends a configured token as a Bearer Authorization', async () => {
      const token = { token: 'sekrit' };
      await ran({ body: answer('doctor', 's1') }, 'doctor', 's1', token);
      expect(request(0).headers.authorization).toBe('Bearer sekrit');
    });

    it('sends no Authorization header when none is set', async () => {
      await ran({ body: answer('close', 's1') }, 'close');
      expect(request(0).headers).toEqual({});
    });
  });
});
