import { defineStore } from 'pinia';
import { computed, ref, shallowRef } from 'vue';
import { bearer } from '../api/bearer';
import { parseSseStream, SseProtocolError, SseServerError } from '../api/sse';
import type { SessionEvent } from '../api/sse';

/** The most events the ring holds; provisional until W3e calibrates it. */
export const EVENT_RING_CAP = 10_000;

/** The ring is replaced at most once per this many milliseconds, however fast events arrive. */
const FLUSH_MS = 16;

// The retry policy: the first delay, its doubling factor, its ceiling, and the consecutive
// failures (the first connection counts as one) after which the store gives up.
const RETRY_BASE_MS = 500;
const RETRY_FACTOR = 2;
const RETRY_MAX_DELAY_MS = 30_000;
const RETRY_MAX_FAILURES = 10;

type Status =
  'idle' | 'connecting' | 'open' | 'reconnecting' | 'closed' | 'error';

/** How one connection ended; `delivered` is true once an event frame arrived on it. */
type Outcome =
  | { kind: 'terminal' | 'aborted' | 'superseded'; delivered: boolean }
  | { kind: 'failed'; delivered: boolean; cause: Error };

const EMPTY: readonly SessionEvent[] = Object.freeze([]);

/**
 * A non-200 answer from the stream route, typed by class: `kind` is `unauthorized` (401),
 * `server` (a 5xx) or `usage` (any other 4xx). `code` and the message are the server's when
 * its body has the api-error shape.
 */
export class EventsHttpError extends Error {
  readonly kind: 'unauthorized' | 'server' | 'usage';

  constructor(
    readonly status: number,
    readonly code: string | undefined,
    message: string,
  ) {
    super(message);
    this.name = 'EventsHttpError';
    this.kind =
      status === 401 ? 'unauthorized' : status >= 500 ? 'server' : 'usage';
  }
}

/** The fetch or the stream read failed for a reason that is not an abort. Retried. */
export class EventsNetworkError extends Error {
  constructor(message: string, options: ErrorOptions) {
    super(message, options);
    this.name = 'EventsNetworkError';
  }
}

/** The stream ended without its terminal frame: a drop. Retried. */
export class EventsDropError extends Error {
  constructor(sessionId: string) {
    super(`the stream of session ${sessionId} ended before its terminal frame`);
    this.name = 'EventsDropError';
  }
}

/** The consecutive failures reached the retry limit; `cause` is the last of them. */
export class EventsRetryExhaustedError extends Error {
  constructor(
    readonly failures: number,
    options: ErrorOptions,
  ) {
    super(`the event stream failed ${failures} times in a row`, options);
    this.name = 'EventsRetryExhaustedError';
  }
}

const isAbort = (cause: unknown): boolean =>
  (cause as { name?: unknown } | null | undefined)?.name === 'AbortError';

/** Only a drop, a network failure and a 5xx are retried; every other failure is surfaced at once. */
const isRetryable = (cause: Error): boolean =>
  cause instanceof EventsNetworkError ||
  cause instanceof EventsDropError ||
  (cause instanceof EventsHttpError && cause.kind === 'server');

/**
 * The failure behind a rejection: the parser's own errors pass through, anything else is a
 * network failure carrying the cause.
 */
function typed(cause: unknown): Error {
  return cause instanceof SseServerError || cause instanceof SseProtocolError
    ? cause
    : new EventsNetworkError(
        'the event stream could not be connected or read',
        {
          cause,
        },
      );
}

/**
 * The session event store (W3c): one stream connection per session feeding a bounded ring of
 * frozen events. The cursor travels only in the `after` query (`after=-1` until the first
 * event, then the last delivered id), never in Last-Event-ID, so the server's
 * conflicting-cursor 400 cannot be provoked. The server's terminal frame stops the store; a
 * drop, a 5xx or a network failure is retried under the backoff; a 401, a 4xx usage answer and
 * the error frame are surfaced by class at once. Every teardown (close, a session switch, a new
 * open) aborts the controller and clears the backoff timer, and the generation counter it bumps
 * makes the superseded loop exit before it reconnects or writes the ring. The Authorization
 * header is sent only for a configured token, and nothing here is ever logged.
 */
export const useEventsStore = defineStore('events', () => {
  const ring = shallowRef<readonly SessionEvent[]>(EMPTY);
  const status = ref<Status>('idle');
  const lastId = ref<number | undefined>(undefined);
  const error = shallowRef<Error | undefined>(undefined);

  let session: string | undefined;
  let token: string | undefined;
  let generation = 0;
  let controller: AbortController | undefined;
  let backoff: ReturnType<typeof setTimeout> | undefined;
  let failures = 0;
  // Arrived events not yet in the ring. Logically the last EVENT_RING_CAP of `pending` from
  // `head`: older ones are skipped by moving `head` and compacted once the slack passes the cap,
  // so a burst costs constant work per event.
  let pending: SessionEvent[] = [];
  let head = 0;
  let flushTimer: ReturnType<typeof setTimeout> | undefined;

  /** Drops the pending events and the flush timer without touching the ring. */
  function discard(): void {
    clearTimeout(flushTimer);
    flushTimer = undefined;
    pending = [];
    head = 0;
  }

  /** Moves the pending events into the ring in one assignment; a no-op with nothing pending. */
  function flush(): void {
    clearTimeout(flushTimer);
    flushTimer = undefined;
    const held = head === 0 ? pending : pending.slice(head);
    pending = [];
    head = 0;
    if (held.length === 0) return;
    ring.value = Object.freeze(
      held.length >= EVENT_RING_CAP
        ? held.slice(-EVENT_RING_CAP)
        : [...ring.value, ...held].slice(-EVENT_RING_CAP),
    );
  }

  /** The whole of every teardown: abort the connection and clear the backoff timer. */
  function abort(): void {
    clearTimeout(backoff);
    backoff = undefined;
    controller?.abort();
    controller = undefined;
  }

  /**
   * Takes one event unless its id repeats or rewinds the cursor. The cursor moves at once; the
   * ring catches up at the next flush, at most FLUSH_MS later, and at the cap the oldest goes.
   */
  function append(id: number, event: SessionEvent): void {
    if (id <= (lastId.value ?? -1)) return;
    lastId.value = id;
    pending.push(Object.freeze(event));
    if (pending.length - head > EVENT_RING_CAP) {
      head += 1;
      if (head >= EVENT_RING_CAP) {
        pending = pending.slice(head);
        head = 0;
      }
    }
    flushTimer ??= setTimeout(flush, FLUSH_MS);
  }

  /**
   * A non-200 answer as its typed error; a body that is not the api-error shape leaves `code`
   * unset.
   */
  async function httpError(response: Response): Promise<EventsHttpError> {
    const body = (await response.json().catch(() => undefined)) as {
      code?: unknown;
      message?: unknown;
    } | null;
    return new EventsHttpError(
      response.status,
      typeof body?.code === 'string' ? body.code : undefined,
      typeof body?.message === 'string'
        ? body.message
        : `HTTP ${response.status}`,
    );
  }

  /**
   * One connection attempt. It never throws: it reports how the connection ended and `run`
   * classifies that.
   */
  async function connect(gen: number, id: string): Promise<Outcome> {
    flush(); // a reconnect reads lastId: the ring must hold everything up to it
    const ctl = new AbortController();
    controller = ctl;
    status.value = failures === 0 ? 'connecting' : 'reconnecting';
    let delivered = false;
    try {
      const response = await fetch(
        `/sessions/${encodeURIComponent(id)}/events/stream?after=${lastId.value ?? -1}`,
        {
          signal: ctl.signal,
          headers: bearer(token),
        },
      );
      if (gen !== generation) return { kind: 'superseded', delivered };
      if (!response.ok)
        return { kind: 'failed', delivered, cause: await httpError(response) };
      status.value = 'open';
      if (!response.body)
        return { kind: 'failed', delivered, cause: new EventsDropError(id) };
      for await (const frame of parseSseStream(response.body, ctl.signal)
        .frames) {
        if (gen !== generation) return { kind: 'superseded', delivered };
        if (frame.kind === 'event') {
          delivered = true;
          append(frame.id, frame.event);
        } else if (frame.kind === 'terminal')
          return { kind: 'terminal', delivered };
      }
      return { kind: 'failed', delivered, cause: new EventsDropError(id) };
    } catch (cause) {
      return isAbort(cause)
        ? { kind: 'aborted', delivered }
        : { kind: 'failed', delivered, cause: typed(cause) };
    }
  }

  /**
   * Classifies one ended connection: stop, or count the failure and schedule the reconnect. A
   * superseded generation has already been torn down, so it does neither.
   */
  async function run(gen: number, id: string): Promise<void> {
    if (gen !== generation) return;
    const out = await connect(gen, id);
    if (gen !== generation) return;
    flush(); // terminal, error, retry or drop: whatever arrived is in the ring before the state moves
    if (out.kind !== 'failed') {
      if (out.kind === 'terminal') status.value = 'closed';
      else if (out.kind === 'aborted') close();
      return;
    }
    if (out.delivered) failures = 0; // the connection was a success: the backoff starts over
    if (!isRetryable(out.cause)) {
      status.value = 'error';
      error.value = out.cause;
      return;
    }
    failures += 1;
    if (failures >= RETRY_MAX_FAILURES) {
      status.value = 'error';
      error.value = new EventsRetryExhaustedError(failures, {
        cause: out.cause,
      });
      return;
    }
    status.value = 'reconnecting';
    backoff = setTimeout(
      () => {
        backoff = undefined;
        void run(gen, id);
      },
      Math.min(
        RETRY_BASE_MS * RETRY_FACTOR ** (failures - 1),
        RETRY_MAX_DELAY_MS,
      ),
    );
  }

  /**
   * Opens the stream of `sessionId`, tearing down any connection first. Another session starts
   * an empty ring; the same one keeps its events and resumes from its last id. `opts.token`,
   * when set, is sent as `Authorization: Bearer`.
   */
  function open(sessionId: string, opts?: { token?: string }): void {
    abort();
    if (session === sessionId) flush();
    else {
      discard();
      ring.value = EMPTY;
      lastId.value = undefined;
    }
    session = sessionId;
    token = opts?.token;
    failures = 0;
    error.value = undefined;
    void run(++generation, sessionId);
  }

  /** Closes the connection: nothing reconnects and the ring is kept. */
  function close(): void {
    generation++;
    abort();
    flush();
    status.value = 'closed';
  }

  return {
    events: computed(() => ring.value),
    status,
    lastId,
    error,
    open,
    close,
  };
});
