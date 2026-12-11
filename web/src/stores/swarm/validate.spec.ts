import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useSwarmValidateStore } from './validate';

// The W7b store oracle: one Given per clause and one expectation per spec, each a store value or a recorded request, never rendered text.

/** One scripted answer: a response of `status` with `body`, a rejection, or one pending until answered. */
type Reply =
  { status?: number; body?: string } | { reject: Error } | { late: true };

const OK = JSON.stringify({ name: 'demo', valid: true });

/** A fetch stand-in logging every request and answering each from the queue; `answer` releases a `late` one. */
function fakeServer() {
  const requests: { url: string; init: RequestInit }[] = [];
  const queue: Reply[] = [];
  const late = new Map<number, (r: Response) => void>();
  const fetch = vi.fn((input: URL | RequestInfo, init: RequestInit = {}) => {
    requests.push({ url: String(input), init });
    const reply = queue.shift() ?? { late: true };
    if ('reject' in reply) return Promise.reject(reply.reject);
    if ('late' in reply)
      return new Promise<Response>((r) => late.set(requests.length - 1, r));
    return Promise.resolve(
      new Response(reply.body, { status: reply.status ?? 200 }),
    );
  });
  return {
    fetch,
    requests,
    queue,
    answer: (i: number, body: string): void =>
      late.get(i)?.(new Response(body, { status: 200 })),
  };
}

describe('swarm validate store', () => {
  let server: ReturnType<typeof fakeServer>;
  beforeEach(() => {
    setActivePinia(createPinia());
    server = fakeServer();
    vi.stubGlobal('fetch', server.fetch);
  });
  afterEach(() => vi.unstubAllGlobals());

  describe('Given a valid manifest', () => {
    it('posts exactly {path} once to /swarm/validate', async () => {
      server.queue.push({ body: OK });
      await useSwarmValidateStore().validate('/m/a.yaml');
      expect([
        server.requests.map((r) => [r.url, r.init.method, r.init.body]),
      ]).toEqual([[['/swarm/validate', 'POST', '{"path":"/m/a.yaml"}']]]);
    });
    it('holds the path and the manifest name, ready', async () => {
      server.queue.push({ body: OK });
      const s = useSwarmValidateStore();
      await s.validate('/m/a.yaml');
      expect([s.validatedPath, s.name, s.status]).toEqual([
        '/m/a.yaml',
        'demo',
        'ready',
      ]);
    });
    it('sends the bearer token only in the header', async () => {
      server.queue.push({ body: OK });
      await useSwarmValidateStore().validate('/m/a.yaml', { token: 'tok' });
      expect(
        new Headers(server.requests[0]?.init.headers).get('authorization'),
      ).toBe('Bearer tok');
    });
  });

  describe('Given an invalid manifest', () => {
    it('holds a typed usage error and no path', async () => {
      server.queue.push({
        status: 400,
        body: JSON.stringify({ code: 'usage', message: 'bad packet' }),
      });
      const s = useSwarmValidateStore();
      await s.validate('/m/a.yaml');
      expect([
        s.status,
        s.error?.kind,
        s.error?.message,
        s.validatedPath,
      ]).toEqual(['error', 'usage', 'bad packet', null]);
    });
  });

  describe('Given a failure that is not an answer', () => {
    it.each([
      ['a rejected fetch', { reject: new TypeError('down') }, 'network'],
      ['a 200 that is not JSON', { body: 'not json' }, 'protocol'],
      ['a 200 that is no verdict', { body: '{"name":"x"}' }, 'protocol'],
      ['a 503', { status: 503 }, 'server'],
    ] as [string, Reply, string][])(
      'is typed for %s',
      async (_n, reply, kind) => {
        server.queue.push(reply);
        const s = useSwarmValidateStore();
        await s.validate('/m/a.yaml');
        expect(s.error?.kind).toBe(kind);
      },
    );
  });

  describe('Given a path superseded while its answer is in flight', () => {
    it('drops the late answer for the earlier path', async () => {
      const s = useSwarmValidateStore();
      server.queue.push({ late: true }, { body: OK });
      const first = s.validate('/m/a.yaml');
      await s.validate('/m/b.yaml');
      server.answer(0, JSON.stringify({ name: 'old', valid: true }));
      await first;
      expect([s.validatedPath, s.name]).toEqual(['/m/b.yaml', 'demo']);
    });
  });

  describe('Given reset', () => {
    it('clears the verdict and returns to idle', async () => {
      server.queue.push({ body: OK });
      const s = useSwarmValidateStore();
      await s.validate('/m/a.yaml');
      s.reset();
      expect([s.validatedPath, s.name, s.status, s.error]).toEqual([
        null,
        null,
        'idle',
        undefined,
      ]);
    });
    it('drops a call in flight, whose answer never lands', async () => {
      const s = useSwarmValidateStore();
      server.queue.push({ late: true });
      const first = s.validate('/m/a.yaml');
      s.reset();
      server.answer(0, OK);
      await first;
      expect([s.validatedPath, s.status]).toEqual([null, 'idle']);
    });
  });
});
