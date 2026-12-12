import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { SessionActionHttpError } from './actions';
import { useSessionSteerStore } from './steer';

// The W4e oracle: one Given per clause and one expectation per spec, each a store value or a
// request the fake recorded (method, path, headers, body), never rendered text.

/** The wire form of a recorded directive for `id` from `sender`. */
const wire = (id: string, sender = 'p1') =>
  JSON.stringify({ id: 'm1', session_id: id, sender });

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

const MSG = { from: 'p1', body: 'turn left' };

describe('session steer store', () => {
  let server: ReturnType<typeof fakeServer>;
  const request = (i: number): Recorded => server.requests[i] as Recorded;
  const store = () => useSessionSteerStore();

  beforeEach(() => {
    setActivePinia(createPinia());
    server = fakeServer();
    vi.stubGlobal('fetch', server.fetch);
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  describe('Given a message to send', () => {
    it('posts exactly {from, body} as JSON to the message route', async () => {
      server.queue.push({ body: wire('s1') });
      await store().send('s1', { ...MSG });
      const { method, url, body, headers } = request(0);
      expect([method, url, body, headers['content-type']]).toEqual([
        'POST',
        '/sessions/s1/message',
        '{"from":"p1","body":"turn left"}',
        'application/json',
      ]);
    });

    it('sends only the from and body keys even when given more', async () => {
      server.queue.push({ body: wire('s1') });
      await store().send('s1', { ...MSG, extra: 1 } as typeof MSG);
      expect(Object.keys(JSON.parse(String(request(0).body)))).toEqual([
        'from',
        'body',
      ]);
    });

    it('holds the frozen recorded directive, ready', async () => {
      server.queue.push({ body: wire('s1') });
      const s = store();
      await s.send('s1', MSG);
      expect([s.recorded, Object.isFrozen(s.recorded), s.status]).toEqual([
        JSON.parse(wire('s1')),
        true,
        'ready',
      ]);
    });
  });

  describe('Given a message that cannot be sent', () => {
    it.each([
      ['a blank body', 's1', { from: 'p1', body: '   ' }],
      ['an empty body', 's1', { from: 'p1', body: '' }],
      ['an empty sender', 's1', { from: '', body: 'x' }],
      ['a blank sender', 's1', { from: ' ', body: 'x' }],
      ['a blank id', ' ', MSG],
      ['a dot-only id', '..', MSG],
    ])('sends nothing for %s', async (_name, id, message) => {
      const s = store();
      await s.send(id, message);
      expect([server.requests.length, s.error?.kind, s.status]).toEqual([
        0,
        'usage',
        'error',
      ]);
    });
  });

  describe('Given an id', () => {
    it('encodes it as one path segment', async () => {
      server.queue.push({ body: wire('a/b') });
      await store().send('a/b', MSG);
      expect(request(0).url).toBe('/sessions/a%2Fb/message');
    });
  });

  describe('Given a token', () => {
    it('sends it only in the Bearer header', async () => {
      server.queue.push({ body: wire('s1') });
      await store().send('s1', MSG, { token: 'sekret' });
      const { headers, url, body } = request(0);
      expect([
        headers.authorization,
        url.includes('sekret'),
        String(body).includes('sekret'),
      ]).toEqual(['Bearer sekret', false, false]);
    });

    it('sends no Authorization header without one', async () => {
      server.queue.push({ body: wire('s1') });
      await store().send('s1', MSG);
      expect(request(0).headers.authorization).toBeUndefined();
    });
  });

  describe('Given a 400 answer', () => {
    it('types the refusal and holds nothing', async () => {
      server.queue.push({
        status: 400,
        body: JSON.stringify({ code: 'usage', message: 'not an ancestor' }),
      });
      const s = store();
      await s.send('s1', MSG);
      const e = s.error as SessionActionHttpError;
      expect([e.kind, e.code, e.message, s.recorded, s.status]).toEqual([
        'usage',
        'usage',
        'not an ancestor',
        null,
        'error',
      ]);
    });

    it('reads a bodyless one as HTTP <status>', async () => {
      server.queue.push({ status: 500 });
      const s = store();
      await s.send('s1', MSG);
      expect([s.error?.kind, s.error?.message]).toEqual(['server', 'HTTP 500']);
    });
  });

  describe('Given a transport failure or a wrong 200', () => {
    it('is a network failure for a rejection', async () => {
      server.queue.push({ reject: new TypeError('offline') });
      const s = store();
      await s.send('s1', MSG);
      expect(s.error?.kind).toBe('network');
    });

    it('is a protocol failure for a body that is not JSON', async () => {
      server.queue.push({ body: 'nope' });
      const s = store();
      await s.send('s1', MSG);
      expect(s.error?.kind).toBe('protocol');
    });

    it('is a protocol failure for another session answering', async () => {
      server.queue.push({ body: wire('s2') });
      const s = store();
      await s.send('s1', MSG);
      expect([s.error?.kind, s.recorded]).toEqual(['protocol', null]);
    });

    it('is a protocol failure for an answer short of a field', async () => {
      server.queue.push({ body: JSON.stringify({ session_id: 's1' }) });
      const s = store();
      await s.send('s1', MSG);
      expect(s.error?.kind).toBe('protocol');
    });
  });

  describe('Given a call superseded', () => {
    it('drops the answer of an earlier send once a later one began', async () => {
      server.queue.push({ late: true }, { body: wire('s1', 'p2') });
      const s = store();
      const stale = s.send('s1', MSG);
      await s.send('s1', { from: 'p2', body: 'later' });
      server.answer(0, wire('s1', 'p1'));
      await stale;
      expect(s.recorded?.sender).toBe('p2');
    });

    it('aborts the earlier request', async () => {
      server.queue.push({ late: true }, { body: wire('s1') });
      const s = store();
      void s.send('s1', MSG);
      await s.send('s1', MSG);
      expect(request(0).signal.aborted).toBe(true);
    });

    it('drops the answer for another session once the session changed', async () => {
      server.queue.push({ late: true }, { body: wire('s2') });
      const s = store();
      const stale = s.send('s1', MSG);
      await s.send('s2', MSG);
      server.answer(0, wire('s1'));
      await stale;
      expect(s.recorded?.session_id).toBe('s2');
    });

    it('drops the held directive of another session on a session change', async () => {
      server.queue.push({ body: wire('s1') }, { late: true });
      const s = store();
      await s.send('s1', MSG);
      void s.send('s2', MSG);
      expect(s.recorded).toBeNull();
    });
  });

  describe('Given clear', () => {
    it('drops the held directive and the request in flight', async () => {
      server.queue.push({ late: true });
      const s = store();
      const pending = s.send('s1', MSG);
      s.clear();
      server.answer(0, wire('s1'));
      await pending;
      expect([s.recorded, s.status, request(0).signal.aborted]).toEqual([
        null,
        'idle',
        true,
      ]);
    });
  });
});
