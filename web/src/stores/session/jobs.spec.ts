import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { JobsHttpError, useSessionJobsStore, type RunInput } from './jobs';

// The W4b.1 oracle, store half: one Given per clause and one expectation per spec, each a store value or a recorded request, never rendered text.

type Store = ReturnType<typeof useSessionJobsStore>;
type Action = 'load' | 'run' | 'cancel';
/** One scripted answer: a bare string is a 200 body; else a response of `status`, a rejection, or one pending until the test answers it. */
type Reply =
  | string
  | { status: number; body?: string }
  | { reject: Error }
  | { late: true };
type Recorded = RequestInit & { method: string; url: string; headers: Headers };

const ACTIONS: Action[] = ['load', 'run', 'cancel'];
const EMPTY = [undefined, ''];
const TOKENS = [
  ...ACTIONS.map((a) => [a, undefined, null] as const),
  ...ACTIONS.map((a) => [a, 'tok', 'Bearer tok'] as const),
];
const job = (id: string, state = 'accepted', session = 's1') => ({
  job_id: id,
  session_id: session,
  command_id: `${id}:cmd`,
  state,
  cursor: 1,
});
const list = (...jobs: ReturnType<typeof job>[]): string =>
  JSON.stringify(jobs);
const NONE = list();
const ACCEPTED = JSON.stringify(job('j1'));
/** A completed job then the accepted one, oldest first. */
const HELD = [job('j1', 'completed'), job('j2')];
/** The success of each action: run answers 202, the others 200. */
const OK: Record<Action, Reply> = {
  load: NONE,
  run: { status: 202, body: ACCEPTED },
  cancel: '{}',
};
/** `action` succeeding, then reloading unless it is the load itself: the replies to queue. */
const ok = (a: Action): Reply[] =>
  a === 'load' ? [OK.load] : [OK[a], OK.load];
/** A non-200/202 answer: bodyless, or the api-error shape of its code. */
const failure = (status: number, code?: string): Reply =>
  code === undefined
    ? { status }
    : { status, body: JSON.stringify({ code, message: code }) };
/** Every failure class, as the status, the class it must be given and the code it carries. */
const CODES = [
  [401, 'unauthorized', 'usage'],
  [404, 'notFound', 'job_not_found'],
  [409, 'conflict', 'session_busy'],
  [429, 'capacity', 'job_cap_reached'],
  [400, 'usage', 'usage'],
  [503, 'server', undefined],
] as const;
/** Every failure class on every action, with the message its typed error carries. */
const CLASSES = ACTIONS.flatMap((a) =>
  CODES.map(
    ([status, kind, code]) =>
      [a, status, kind, code, code ?? `HTTP ${status}`] as const,
  ),
);
/** The refusals after which run and cancel reload the jobs: the jobs held are stale. */
const STALE = (['run', 'cancel'] as Action[]).flatMap((a) =>
  [404, 409].map((status) => [a, status] as const),
);
const WRONG = [
  'not json',
  '{}',
  '[1]',
  '[{"job_id":"j1"}]',
  '[{"job_id":"j1","session_id":"s1","command_id":"c","state":"accepted"}]',
  list(job('j1', 'accepted', 's2')),
];

/** A fetch stand-in logging every request and answering each from the queue; an unplanned one stays pending. `answer` releases what a `late` reply holds back, so a stale answer can arrive after it was superseded. */
function fakeServer() {
  const requests: Recorded[] = [];
  const queue: Reply[] = [];
  const late = new Map<number, (r: Response) => void>();
  const fetch = vi.fn((input: URL | RequestInfo, init: RequestInit = {}) => {
    const headers = new Headers(init.headers);
    requests.push({
      ...init,
      method: init.method ?? 'GET',
      url: `${input}`,
      headers,
    });
    const reply = queue.shift() ?? { late: true };
    if (typeof reply === 'string' || 'status' in reply)
      return Promise.resolve(
        new Response(typeof reply === 'string' ? reply : (reply.body ?? ''), {
          status: typeof reply === 'string' ? 200 : reply.status,
        }),
      );
    if ('reject' in reply) return Promise.reject(reply.reject);
    return new Promise<Response>((r) => late.set(requests.length - 1, r));
  });
  return {
    fetch,
    requests,
    queue,
    answer: (i: number, status: number, body: string): void =>
      late.get(i)?.(new Response(body, { status })),
  };
}

describe('session jobs store', () => {
  let server: ReturnType<typeof fakeServer>;
  const req = (i: number): Recorded => server.requests[i] as Recorded;
  const sent = (i: number): Record<string, unknown> =>
    JSON.parse(String(req(i).body)) as Record<string, unknown>;
  /** The `action` lane as the spec sees it: its status and error class. */
  const lane = (s: Store, a: Action): unknown[] => [
    s[`${a}Status`],
    s[`${a}Error`]?.kind,
  ];
  /** The class, status, code and message of the error a failure surfaced on a lane. */
  const cls = (s: Store, a: Action): unknown[] => {
    const e = s[`${a}Error`];
    return e instanceof JobsHttpError
      ? [e.kind, e.status, e.code, e.message]
      : [];
  };
  const call = (
    s: Store,
    a: Action,
    id = 's1',
    opts = {},
    input: RunInput = {},
  ): Promise<void> =>
    a === 'load'
      ? s.load(id, opts)
      : a === 'run'
        ? s.run(id, input, opts)
        : s.cancel(id, 'j1', opts);
  /** Scripts `replies`, runs `action` on `id` with `input` and returns the store. */
  async function ran(
    replies: Reply[],
    a: Action,
    id = 's1',
    opts = {},
    input: RunInput = {},
  ): Promise<Store> {
    server.queue.push(...replies);
    const s = useSessionJobsStore();
    await call(s, a, id, opts, input);
    return s;
  }
  const methods = (): string[] => server.requests.map((r) => r.method);

  beforeEach(() => {
    setActivePinia(createPinia());
    server = fakeServer();
    vi.stubGlobal('fetch', server.fetch);
  });
  afterEach(() => vi.unstubAllGlobals());

  describe('Given a well-formed list', () => {
    it('records a GET of /sessions/s1/jobs, ready', async () => {
      const s = await ran([list(...HELD)], 'load');
      const { method, url } = req(0);
      expect([method, url, s.loadStatus]).toEqual([
        'GET',
        '/sessions/s1/jobs',
        'ready',
      ]);
    });
    it.each([
      [list(...HELD), job('j2')],
      [list(job('j1', 'completed')), null],
      [NONE, null],
    ])(
      'derives the active job from list %#: the accepted one or null',
      async (body, active) => {
        const s = await ran([body], 'load');
        expect(s.active).toEqual(active);
      },
    );
  });

  describe('Given a failed load', () => {
    it('is network when the fetch is rejected', async () => {
      const s = await ran([{ reject: new TypeError('offline') }], 'load');
      expect(lane(s, 'load')).toEqual(['error', 'network']);
    });
    it.each(WRONG)('is protocol on %j', async (body) => {
      const s = await ran([body], 'load');
      expect(lane(s, 'load')).toEqual(['error', 'protocol']);
    });
    it('keeps the jobs held', async () => {
      const s = await ran([list(...HELD), failure(500)], 'load');
      await s.load('s1');
      expect([s.jobs, s.active, s.loadStatus]).toEqual([
        HELD,
        job('j2'),
        'error',
      ]);
    });
  });

  describe('Given a non-200/202 answer', () => {
    it.each(CLASSES)('%s answers %i: %s', async (a, n, kind, code, msg) => {
      const s = await ran([failure(n, code), NONE], a);
      expect(cls(s, a)).toEqual([kind, n, code, msg]);
    });
    it('is protocol on a 200 for run, with no reload', async () => {
      const s = await ran([ACCEPTED], 'run');
      expect([lane(s, 'run'), server.requests.length]).toEqual([
        ['error', 'protocol'],
        1,
      ]);
    });
  });

  describe('Given the session id changing or the store reset', () => {
    it('clears the jobs and loads the new id', async () => {
      const s = await ran([list(...HELD), NONE], 'load');
      await s.load('s2');
      expect([s.jobs, req(1).url]).toEqual([[], '/sessions/s2/jobs']);
    });
    it('leaves the current jobs untouched by a late answer for the earlier one', async () => {
      const s = useSessionJobsStore();
      server.queue.push({ late: true }, NONE);
      const stale = s.load('s1');
      await s.load('s2');
      server.answer(0, 200, list(...HELD));
      await stale;
      expect([s.jobs, s.active, req(0).signal?.aborted]).toEqual([
        [],
        null,
        true,
      ]);
    });
    it('returns every lane to idle with no jobs, aborting the load in flight, whose answer never lands', async () => {
      const s = useSessionJobsStore();
      server.queue.push({ late: true });
      const pending = s.load('s1');
      s.reset();
      server.answer(0, 200, list(...HELD));
      await pending;
      expect([
        s.jobs,
        s.active,
        ...ACTIONS.map((a) => lane(s, a)[0]),
        req(0).signal?.aborted,
      ]).toEqual([[], null, 'idle', 'idle', 'idle', true]);
    });
  });

  describe('Given a run or cancel', () => {
    it.each([
      ['run', 'jobs', '{"command_id":'],
      ['cancel', 'cancel', '{"job_id":"j1"}'],
    ] as const)(
      '%s posts to /sessions/s1/%s as JSON, ready, with one reload',
      async (a, route, prefix) => {
        const s = await ran(ok(a), a);
        const { method, url, headers, body } = req(0);
        expect([
          method,
          url,
          headers.get('content-type'),
          String(body).startsWith(prefix),
          lane(s, a),
          methods(),
        ]).toEqual([
          'POST',
          `/sessions/s1/${route}`,
          'application/json',
          true,
          ['ready', undefined],
          ['POST', 'GET'],
        ]);
      },
    );
    it('holds the accepted job when the reload after a 202 fails', async () => {
      const s = await ran([OK.run, { reject: new TypeError('down') }], 'run');
      expect([s.active?.job_id, s.runStatus, s.loadStatus]).toEqual([
        'j1',
        'ready',
        'error',
      ]);
    });
    it.each(STALE)('%s reloads after a %i refusal', async (a, status) => {
      await ran([failure(status), NONE], a);
      expect(methods()).toEqual(['POST', 'GET']);
    });
  });

  describe('Given a run', () => {
    it('sends command_id as the only key, schema-valid', async () => {
      await ran(ok('run'), 'run');
      expect([
        Object.keys(sent(0)),
        String(sent(0).command_id).match(/^[A-Za-z0-9._:-]{1,128}$/) !== null,
      ]).toEqual([['command_id'], true]);
    });
    it('sends the typed message and nothing else', async () => {
      await ran(ok('run'), 'run', 's1', {}, { message: 'hello' });
      expect(sent(0)).toEqual({
        command_id: expect.any(String),
        message: 'hello',
      });
    });
    it.each(EMPTY)('leaves an empty message out (%j)', async (msg) => {
      await ran(ok('run'), 'run', 's1', {}, { message: msg });
      expect(Object.keys(sent(0))).toEqual(['command_id']);
    });
    it('sends two runs with different command_ids', async () => {
      await ran([...ok('run'), ...ok('run')], 'run');
      await useSessionJobsStore().run('s1');
      expect(sent(0).command_id).not.toBe(sent(2).command_id);
    });
  });

  describe('Given a swarm run (W7b)', () => {
    const SWARM = { path: '/m/a.yaml', budget: 7 };
    const cmd = (i: number): unknown =>
      JSON.parse(
        String(server.requests.filter((r) => r.method === 'POST')[i]?.body),
      ).command_id;
    it('sends only command_id and swarm with the path and budget', async () => {
      await ran(ok('run'), 'run', 's1', {}, { swarm: SWARM });
      expect(sent(0)).toEqual({
        command_id: expect.any(String),
        swarm: SWARM,
      });
    });
    it('never sends a message with the swarm', async () => {
      await ran(ok('run'), 'run', 's1', {}, { message: 'hi', swarm: SWARM });
      expect(Object.keys(sent(0)).sort()).toEqual(['command_id', 'swarm']);
    });
    it('retries the same swarm after a network failure with the same command_id', async () => {
      await ran(
        [{ reject: new TypeError('down') }],
        'run',
        's1',
        {},
        {
          swarm: SWARM,
        },
      );
      server.queue.push(...ok('run'));
      await useSessionJobsStore().run('s1', { swarm: SWARM });
      expect(cmd(1)).toBe(cmd(0));
    });
    it.each([
      ['path', { path: '/m/b.yaml', budget: 7 }],
      ['budget', { path: '/m/a.yaml', budget: 8 }],
    ])('mints a new command_id for a changed %s', async (_n, changed) => {
      await ran([failure(503)], 'run', 's1', {}, { swarm: SWARM });
      server.queue.push(...ok('run'));
      await useSessionJobsStore().run('s1', { swarm: changed });
      expect(cmd(1)).not.toBe(cmd(0));
    });
  });

  describe('Given a run whose outcome is unknown', () => {
    /** The command_id of the i-th POST (the reloads between them are skipped). */
    const cmd = (i: number): unknown =>
      JSON.parse(
        String(server.requests.filter((r) => r.method === 'POST')[i]?.body),
      ).command_id;
    const UNKNOWN: [string, Reply][] = [
      ['a network failure', { reject: new TypeError('down') }],
      ['a 503', failure(503)],
      ['a 202 that is not JSON', { status: 202, body: 'not json' }],
      [
        'a 202 of another session',
        { status: 202, body: JSON.stringify(job('j1', 'accepted', 's2')) },
      ],
      ['a 200', { status: 200, body: ACCEPTED }],
    ];
    it.each(UNKNOWN)(
      'retries with the same command_id after %s',
      async (_n, reply) => {
        await ran([reply], 'run');
        server.queue.push(...ok('run'));
        await useSessionJobsStore().run('s1');
        expect(cmd(1)).toBe(cmd(0));
      },
    );
    it('retries with the same message after a failure', async () => {
      await ran([failure(503)], 'run', 's1', {}, { message: 'hi' });
      server.queue.push(...ok('run'));
      await useSessionJobsStore().run('s1', { message: 'hi' });
      expect(cmd(1)).toBe(cmd(0));
    });
    it.each([
      ['a 202', ok('run')],
      ['a 409', [failure(409, 'command_conflict'), NONE]],
      ['a 404', [failure(404), NONE]],
      ['a 400', [failure(400)]],
    ] as [string, Reply[]][])(
      'posts a new command_id after %s',
      async (_n, first) => {
        await ran([failure(503)], 'run');
        server.queue.push(...first);
        const s = useSessionJobsStore();
        await s.run('s1');
        server.queue.push(...ok('run'));
        await s.run('s1');
        expect(cmd(2)).not.toBe(cmd(1));
      },
    );
    it('uses the first command_id on a reuse answered by a 409', async () => {
      await ran([failure(503)], 'run');
      server.queue.push(failure(409, 'command_conflict'), NONE);
      const s = useSessionJobsStore();
      await s.run('s1');
      expect([cmd(1), s.runError?.kind]).toEqual([cmd(0), 'conflict']);
    });
    it('posts a new command_id for a different message', async () => {
      await ran([failure(503)], 'run', 's1', {}, { message: 'a' });
      server.queue.push(...ok('run'));
      await useSessionJobsStore().run('s1', { message: 'b' });
      expect(cmd(1)).not.toBe(cmd(0));
    });
    it('posts a new command_id for a different session', async () => {
      await ran([failure(503)], 'run');
      server.queue.push(
        { status: 202, body: JSON.stringify(job('j9', 'accepted', 's2')) },
        list(),
      );
      await useSessionJobsStore().run('s2');
      expect(cmd(1)).not.toBe(cmd(0));
    });
    it('drops the pending command on reset', async () => {
      const s = await ran([failure(503)], 'run');
      s.reset();
      server.queue.push(...ok('run'));
      await s.run('s1');
      expect(cmd(1)).not.toBe(cmd(0));
    });
    it('keeps nothing from a superseded call', async () => {
      const s = useSessionJobsStore();
      server.queue.push({ late: true });
      const first = s.run('s1');
      server.queue.push(failure(503));
      await s.run('s1');
      server.answer(0, 503, '');
      await first;
      // The second (kept) 503 is the pending one; the superseded first changed nothing.
      server.queue.push(...ok('run'));
      await s.run('s1');
      expect(cmd(2)).toBe(cmd(1));
    });
    it('keeps nothing from a call reset in flight', async () => {
      const s = useSessionJobsStore();
      server.queue.push({ late: true });
      const first = s.run('s1');
      s.reset();
      server.answer(0, 503, '');
      await first;
      server.queue.push(...ok('run'));
      await s.run('s1');
      expect(cmd(1)).not.toBe(cmd(0));
    });
  });

  describe('Given a token', () => {
    it.each(TOKENS)('%s: %j only as Authorization', async (a, token, auth) => {
      await ran(ok(a), a, 's1', { token });
      const { headers, url, body } = req(0);
      expect([
        headers.get('authorization'),
        `${url}${body}`.includes('tok'),
      ]).toEqual([auth, false]);
    });
  });
});
