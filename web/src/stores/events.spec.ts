import { createPinia, setActivePinia } from 'pinia';
import { watch } from 'vue';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { EVENT_RING_CAP, useEventsStore } from './events';

// The W3c oracle: one Given per clause and one expectation per spec, each a value of the store
// or a request the fake recorded, never rendered text. The fake answers each request from its
// queue and logs it, so the log is the proof of what the store sent and when.

const FIELDS = {
  created_at_utc: 't',
  actor: 'a',
  type: 't',
  payload: {},
  payload_sha256: 'x',
};
/** One event frame of session `sid` at `seq`. */
const ev = (seq: number, sid = 's'): string =>
  `id: ${seq}\ndata: ${JSON.stringify({ ...FIELDS, session_id: sid, seq })}\n\n`;
const TERMINAL = 'data: {"session_id":"s","status":"completed"}\n\n';
const ERROR_FRAME = 'data: {"code":"session_busy","message":"busy"}\n\n';
const UNAUTHORIZED = {
  status: 401,
  body: '{"code":"usage","message":"unauthorized"}',
};
const url = (sid: string, after: number): string =>
  `/sessions/${sid}/events/stream?after=${after}`;
/** Longer than the whole retry schedule, so one advance lets every pending reconnect fire. */
const ALL_BACKOFFS = 200_000;
/** The store's flush interval: the ring catches up this long after the first pending event. */
const FLUSH_MS = 16;

/**
 * One scripted answer: a 200 SSE body (then closed, held open or failed), a non-200, a
 * rejection or a pending request.
 */
type Reply =
  | { sse: string; open?: true; fail?: Error }
  | { status: number; body?: string }
  | { reject: Error }
  | { hang: true };

type Recorded = {
  url: string;
  headers: Record<string, string>;
  signal: AbortSignal;
};

const drop = (): Reply => ({ sse: '' });

/**
 * A fetch stand-in: it logs every request, answers each from the queue, leaves an unplanned
 * one pending and counts body cancels.
 */
function fakeServer() {
  const requests: Recorded[] = [];
  const cancel = vi.fn();
  const queue: Reply[] = [];
  const fetch = vi.fn((input: URL | RequestInfo, init: RequestInit = {}) => {
    const headers: Record<string, string> = {};
    new Headers(init.headers).forEach((value, key) => {
      headers[key] = value;
    });
    const signal = init.signal as AbortSignal;
    requests.push({ url: String(input), headers, signal });
    const reply: Reply = queue.shift() ?? { hang: true };
    if ('hang' in reply)
      return new Promise<Response>((_, reject) =>
        signal.addEventListener('abort', () =>
          reject(new DOMException('aborted', 'AbortError')),
        ),
      );
    if ('reject' in reply) return Promise.reject(reply.reject);
    if ('status' in reply)
      return Promise.resolve(
        new Response(reply.body ?? null, { status: reply.status }),
      );
    const bytes = new TextEncoder().encode(reply.sse);
    const body = new ReadableStream<Uint8Array>({
      // The text is read first; the end (close, error, or staying open) follows on the next pull.
      start: (c) => {
        if (bytes.length) c.enqueue(bytes);
      },
      pull: (c) => {
        if (reply.fail) c.error(reply.fail);
        else if (!reply.open) c.close();
      },
      cancel,
    });
    return Promise.resolve(new Response(body));
  });
  return { fetch, requests, cancel, queue };
}

/** Lets what is already queued run out: nothing real is awaited, so one macrotask is enough. */
const flush = (): Promise<void> =>
  new Promise((resolve) => setImmediate(resolve));
/** Advances the fake clock and settles whatever the timers it fires start. */
async function advance(ms: number): Promise<void> {
  await vi.advanceTimersByTimeAsync(ms);
  await flush();
}

describe('events store', () => {
  let server: ReturnType<typeof fakeServer>;
  /** The request `i` as the fake recorded it. */
  const request = (i: number): Recorded => server.requests[i] as Recorded;
  const seqs = (store: ReturnType<typeof useEventsStore>): number[] =>
    store.events.map((e) => e.seq);
  /** Opens session `sid` and lets the first scripted connection run out. */
  async function opened(opts?: { token?: string }, sid = 's') {
    const store = useEventsStore();
    store.open(sid, opts);
    await flush();
    return store;
  }
  /** Scripts `replies`, opens, and returns the request count at 499 ms and at 500 ms. */
  async function reconnectLog(...replies: Reply[]): Promise<number[]> {
    server.queue.push(...replies);
    await opened();
    const counts: number[] = [];
    await advance(499);
    counts.push(server.requests.length);
    await advance(1);
    counts.push(server.requests.length);
    return counts;
  }
  /** Scripts `replies`, opens, and lets every reconnect the policy schedules fire. */
  async function ran(...replies: Reply[]): Promise<void> {
    server.queue.push(...replies);
    await opened();
    await advance(ALL_BACKOFFS);
  }

  beforeEach(() => {
    setActivePinia(createPinia());
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    server = fakeServer();
    vi.stubGlobal('fetch', server.fetch);
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  describe('Given the store has not been opened', () => {
    it('is idle over an empty ring', () => {
      const store = useEventsStore();
      expect([store.status, store.events]).toEqual(['idle', []]);
    });
  });

  describe('Given a stream longer than the ring cap', () => {
    const over = Array.from({ length: EVENT_RING_CAP + 2 }, (_, i) =>
      ev(i),
    ).join('');

    beforeEach(async () => {
      await ran({ sse: over + TERMINAL });
    });

    it('holds exactly the last EVENT_RING_CAP events in order, the earlier dropped', () => {
      const { events } = useEventsStore();
      const inOrder = events.every((e, i) => e.seq === i + 2);
      expect([events.length, inOrder]).toEqual([EVENT_RING_CAP, true]);
    });

    it('freezes every stored event', () => {
      const { events } = useEventsStore();
      expect(events.every((e) => Object.isFrozen(e))).toBe(true);
    });
  });

  describe('Given a stream that repeats and rewinds the seq', () => {
    it('keeps each seq once and exposes the highest as the last id', async () => {
      await ran({ sse: ev(0) + ev(1) + ev(1) + ev(0) + ev(2) + TERMINAL });
      const store = useEventsStore();
      expect([seqs(store), store.lastId]).toEqual([[0, 1, 2], 2]);
    });
  });

  describe('Given a first open', () => {
    it('requests after=-1 with no Last-Event-ID and is open on the 200', async () => {
      server.queue.push({ sse: ev(0) + ': keep-alive\n\n', open: true });
      const store = await opened();
      await advance(FLUSH_MS); // the ring catches up at the flush, not at the append
      const first = request(0);
      const sent = [first.url, first.headers['last-event-id']];
      expect([sent, store.status, seqs(store)]).toEqual([
        [url('s', -1), undefined],
        'open',
        [0],
      ]);
    });
  });

  describe('Given a request still pending', () => {
    it('shows connecting', async () => {
      server.queue.push({ hang: true });
      expect((await opened()).status).toBe('connecting');
    });
  });

  describe('Given a drop after seq 2', () => {
    beforeEach(async () => {
      server.queue.push(
        { sse: ev(0) + ev(1) + ev(2) },
        { sse: ev(3) + ev(4) + TERMINAL },
      );
      await opened();
      await advance(500);
    });

    it('reconnects from after=2 with no Last-Event-ID and resumes without a gap or a duplicate', () => {
      const next = request(1);
      expect([
        next.url,
        next.headers['last-event-id'],
        seqs(useEventsStore()),
      ]).toEqual([url('s', 2), undefined, [0, 1, 2, 3, 4]]);
    });
  });

  describe('Given a drop before the first event', () => {
    it('reconnects with after=-1 again and then delivers seq 0', async () => {
      server.queue.push(drop(), { sse: ev(0) + TERMINAL });
      await opened();
      await advance(500);
      expect([request(1).url, seqs(useEventsStore())]).toEqual([
        url('s', -1),
        [0],
      ]);
    });
  });

  describe('Given the terminal frame', () => {
    it('closes the store with no error and makes no further request', async () => {
      await ran({ sse: ev(0) + TERMINAL, open: true });
      const store = useEventsStore();
      expect([store.status, store.error, server.requests.length]).toEqual([
        'closed',
        undefined,
        1,
      ]);
    });
  });

  describe('Given a drop with no terminal frame', () => {
    it('reconnects only after the 500 ms base delay', async () => {
      expect(await reconnectLog({ sse: ev(0) })).toEqual([1, 2]);
    });

    it('shows reconnecting while it waits', async () => {
      server.queue.push({ sse: ev(0) });
      expect((await opened()).status).toBe('reconnecting');
    });
  });

  describe('Given a 5xx answer', () => {
    it('reconnects only after the base delay', async () => {
      expect(await reconnectLog({ status: 503 })).toEqual([1, 2]);
    });
  });

  describe('Given a 200 with no body', () => {
    it('treats the empty stream as a drop and reconnects', async () => {
      expect(await reconnectLog({ status: 200 })).toEqual([1, 2]);
    });
  });

  describe('Given a network error before any response', () => {
    it('reconnects only after the base delay', async () => {
      expect(await reconnectLog({ reject: new TypeError('offline') })).toEqual([
        1, 2,
      ]);
    });
  });

  describe('Given the stream failing after an event', () => {
    it('reconnects from the last delivered event', async () => {
      server.queue.push(
        { sse: ev(0), fail: new Error('reset') },
        { sse: ev(1) + TERMINAL },
      );
      await opened();
      await advance(500);
      expect([request(1).url, seqs(useEventsStore())]).toEqual([
        url('s', 0),
        [0, 1],
      ]);
    });
  });

  describe('Given ten consecutive drops', () => {
    it('stops with a terminal error after the tenth and makes no further request', async () => {
      await ran(...Array.from({ length: 10 }, drop));
      const store = useEventsStore();
      expect([store.status, server.requests.length, store.error]).toMatchObject(
        [
          'error',
          10,
          {
            name: 'EventsRetryExhaustedError',
            failures: 10,
            cause: { name: 'EventsDropError' },
          },
        ],
      );
    });
  });

  describe('Given a 401 answer', () => {
    it('surfaces the unauthorized class and does not reconnect', async () => {
      await ran(UNAUTHORIZED);
      const store = useEventsStore();
      expect([store.status, server.requests.length, store.error]).toMatchObject(
        [
          'error',
          1,
          {
            name: 'EventsHttpError',
            kind: 'unauthorized',
            status: 401,
            code: 'usage',
          },
        ],
      );
    });
  });

  describe('Given a 400 usage answer', () => {
    it('surfaces the usage class with the server message and does not reconnect', async () => {
      await ran({
        status: 400,
        body: '{"code":"usage","message":"conflicting cursors"}',
      });
      const store = useEventsStore();
      expect([store.status, server.requests.length, store.error]).toMatchObject(
        [
          'error',
          1,
          {
            kind: 'usage',
            status: 400,
            code: 'usage',
            message: 'conflicting cursors',
          },
        ],
      );
    });
  });

  describe('Given an error frame on the stream', () => {
    it('surfaces the server error by class and does not reconnect', async () => {
      await ran({ sse: ev(0) + ERROR_FRAME });
      const store = useEventsStore();
      expect([store.status, server.requests.length, store.error]).toMatchObject(
        ['error', 1, { name: 'SseServerError', code: 'session_busy' }],
      );
    });
  });

  describe('Given a stream that breaks the framing', () => {
    it('surfaces the protocol error and does not reconnect', async () => {
      await ran({ sse: 'id: 0\ndata: nope\n\n' });
      const store = useEventsStore();
      expect([store.status, server.requests.length, store.error]).toMatchObject(
        ['error', 1, { name: 'SseProtocolError' }],
      );
    });
  });

  describe('Given a connection that delivers between two failures', () => {
    it('starts the backoff over after the success', async () => {
      server.queue.push(
        { sse: ev(0) + ev(1) },
        drop(),
        { sse: ev(2) },
        { sse: ev(3) + TERMINAL },
      );
      await opened();
      const seen: number[] = [];
      for (const ms of [500, 999, 1, 499, 1]) {
        await advance(ms);
        seen.push(server.requests.length);
      }
      expect(seen).toEqual([2, 2, 3, 3, 4]);
    });
  });

  describe('Given close() while the request is pending', () => {
    beforeEach(async () => {
      server.queue.push({ hang: true });
      const store = await opened();
      store.close();
      await advance(ALL_BACKOFFS);
    });

    it('ends closed with no error and does not retry the AbortError', () => {
      const store = useEventsStore();
      expect([store.status, store.error, server.requests.length]).toEqual([
        'closed',
        undefined,
        1,
      ]);
    });

    it('aborts the in-flight fetch', () => {
      expect(request(0).signal.aborted).toBe(true);
    });
  });

  describe('Given close() while the stream is open', () => {
    beforeEach(async () => {
      server.queue.push({ sse: ev(0), open: true });
      const store = await opened();
      store.close();
      await advance(ALL_BACKOFFS);
    });

    it('cancels the reader and aborts the fetch', () => {
      expect([
        server.cancel.mock.calls.length,
        request(0).signal.aborted,
      ]).toEqual([1, true]);
    });

    it('keeps the delivered events and does not reconnect', () => {
      expect([seqs(useEventsStore()), server.requests.length]).toEqual([
        [0],
        1,
      ]);
    });
  });

  describe('Given close() during a backoff wait', () => {
    it('fires no later reconnect', async () => {
      server.queue.push(drop());
      const store = await opened();
      store.close();
      await advance(ALL_BACKOFFS);
      expect([store.status, server.requests.length]).toEqual(['closed', 1]);
    });
  });

  describe('Given an AbortError the store did not cause', () => {
    it('ends closed, not in error, and is not retried', async () => {
      await ran({ reject: new DOMException('aborted', 'AbortError') });
      const store = useEventsStore();
      expect([store.status, store.error, server.requests.length]).toEqual([
        'closed',
        undefined,
        1,
      ]);
    });
  });

  describe('Given a switch to another session', () => {
    beforeEach(async () => {
      server.queue.push(
        { sse: ev(0, 'a') + ev(1, 'a'), open: true },
        { sse: ev(0, 'b') + TERMINAL },
      );
      await opened(undefined, 'a');
      useEventsStore().open('b');
      await advance(ALL_BACKOFFS);
    });

    it('aborts the old connection and lets its loop reconnect for neither session', () => {
      const urls = server.requests.map((r) => r.url);
      expect([request(0).signal.aborted, urls]).toEqual([
        true,
        [url('a', -1), url('b', -1)],
      ]);
    });

    it('resets the cursor and the ring so only the new session is held', () => {
      const { events } = useEventsStore();
      expect([
        request(1).url,
        events.map((e) => [e.session_id, e.seq]),
      ]).toEqual([url('b', -1), [['b', 0]]]);
    });
  });

  describe('Given a switch to another session after an error', () => {
    it('clears the error', async () => {
      server.queue.push(UNAUTHORIZED, { sse: ev(0, 'b') + TERMINAL });
      const store = await opened(undefined, 'a');
      store.open('b');
      await flush();
      expect([store.status, store.error]).toEqual(['closed', undefined]);
    });
  });

  describe('Given a second open of the same session', () => {
    it('aborts the first connection so only one runs', async () => {
      server.queue.push({ hang: true }, { sse: ev(0) + TERMINAL });
      const store = await opened();
      store.open('s');
      await advance(ALL_BACKOFFS);
      expect([
        request(0).signal.aborted,
        server.requests.length,
        seqs(store),
      ]).toEqual([true, 2, [0]]);
    });
  });

  describe('Given a configured token', () => {
    it('sends it as a Bearer Authorization header', async () => {
      server.queue.push({ sse: TERMINAL });
      await opened({ token: 'sekrit' });
      expect(request(0).headers.authorization).toBe('Bearer sekrit');
    });
  });

  describe('Given no token', () => {
    it('sends no Authorization header', async () => {
      server.queue.push({ sse: TERMINAL });
      await opened();
      expect(request(0).headers).toEqual({});
    });
  });
  describe('Given events arriving faster than the flush interval', () => {
    let assignments: number;
    let store: ReturnType<typeof useEventsStore>;
    const burst = (from: number, to: number, sid = 's'): string =>
      Array.from({ length: to - from }, (_, i) => ev(from + i, sid)).join('');

    beforeEach(() => {
      assignments = 0;
      store = useEventsStore();
      watch(
        () => store.events,
        () => {
          assignments += 1;
        },
        { flush: 'sync' },
      );
    });

    it('leaves the ring unchanged and moves lastId to the fifth seq before the timer fires', async () => {
      server.queue.push({ sse: burst(0, 5), open: true });
      store.open('s');
      await flush();
      expect([seqs(store), store.lastId, assignments]).toEqual([[], 4, 0]);
    });

    it('appends the five events in one ring assignment once the timer fires', async () => {
      server.queue.push({ sse: burst(0, 5), open: true });
      store.open('s');
      await flush();
      await advance(FLUSH_MS);
      expect([seqs(store), assignments]).toEqual([[0, 1, 2, 3, 4], 1]);
    });

    it('holds exactly the last cap of a 25,000 burst, frozen, in one assignment', async () => {
      server.queue.push({ sse: burst(0, 25_000), open: true });
      store.open('s');
      await flush();
      await advance(FLUSH_MS);
      const { events } = store;
      expect([
        events.length,
        events[0]?.seq,
        events[events.length - 1]?.seq,
        Object.isFrozen(events),
        events.every((e) => Object.isFrozen(e)),
        assignments,
      ]).toEqual([EVENT_RING_CAP, 15_000, 24_999, true, true, 1]);
    });

    it('drops a duplicate seq inside one batch', async () => {
      server.queue.push({
        sse: ev(0) + ev(1) + ev(1) + ev(0) + ev(2),
        open: true,
      });
      store.open('s');
      await flush();
      await advance(FLUSH_MS);
      expect([seqs(store), assignments]).toEqual([[0, 1, 2], 1]);
    });

    it('flushes the pending events at the terminal frame with no timer left', async () => {
      server.queue.push({ sse: burst(0, 3) + TERMINAL, open: true });
      store.open('s');
      await flush();
      expect([seqs(store), assignments, vi.getTimerCount()]).toEqual([
        [0, 1, 2],
        1,
        0,
      ]);
    });

    it('flushes the pending events at close() and leaves no timer', async () => {
      server.queue.push({ sse: burst(0, 3), open: true });
      store.open('s');
      await flush();
      store.close();
      expect([seqs(store), assignments, vi.getTimerCount()]).toEqual([
        [0, 1, 2],
        1,
        0,
      ]);
    });

    it('flushes the pending events at an error frame', async () => {
      server.queue.push({ sse: burst(0, 3) + ERROR_FRAME });
      store.open('s');
      await flush();
      expect([seqs(store), store.status, vi.getTimerCount()]).toEqual([
        [0, 1, 2],
        'error',
        0,
      ]);
    });

    it('flushes the pending events when the retries are exhausted', async () => {
      await ran({ sse: burst(0, 3) }, ...Array.from({ length: 9 }, drop));
      expect([seqs(store), store.status, vi.getTimerCount()]).toEqual([
        [0, 1, 2],
        'error',
        0,
      ]);
    });

    it('flushes the pending events at a drop, before the backoff wait', async () => {
      server.queue.push({ sse: burst(0, 3) });
      store.open('s');
      await flush();
      expect([seqs(store), store.status]).toEqual([[0, 1, 2], 'reconnecting']);
    });

    it('requests after=<lastId of the last pending event> when it reconnects after a drop', async () => {
      server.queue.push({ sse: burst(0, 5) }, { hang: true });
      store.open('s');
      await flush();
      await advance(500);
      expect(request(1).url).toBe(url('s', 4));
    });

    it('discards the old session pending events on a session change', async () => {
      server.queue.push({ sse: burst(0, 3, 'a'), open: true }, { hang: true });
      store.open('a');
      await flush();
      store.open('b');
      await advance(FLUSH_MS);
      expect([seqs(store), store.lastId, vi.getTimerCount()]).toEqual([
        [],
        undefined,
        0,
      ]);
    });

    it('flushes the pending events when the same session is opened again', async () => {
      server.queue.push({ sse: burst(0, 3), open: true }, { hang: true });
      store.open('s');
      await flush();
      store.open('s');
      expect(seqs(store)).toEqual([0, 1, 2]);
    });
  });

  describe('Given 100,000 events through the frame path', () => {
    it('holds the last cap ending at the last seq; the elapsed time is informational', async () => {
      const total = 100_000;
      server.queue.push({
        sse: Array.from({ length: total }, (_, i) => ev(i)).join('') + TERMINAL,
      });
      const start = performance.now();
      const store = await opened();
      const elapsed = performance.now() - start;
      console.log(
        `events-ring-benchmark ${total} events in ${elapsed.toFixed(0)} ms`,
      );
      const { events } = store;
      expect([events.length, events[events.length - 1]?.seq]).toEqual([
        EVENT_RING_CAP,
        total - 1,
      ]);
    });
  });
});
