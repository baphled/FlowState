import { defineStore } from 'pinia';
import { computed, ref, shallowRef } from 'vue';
import type { Session } from '../../contract/http';

/** What `loadDetail` takes: `token` is sent as `Authorization: Bearer` when set. */
export interface DetailOptions {
  token?: string;
}

/**
 * The detail status in the StateView vocabulary: `idle` from creation and after `clear`,
 * `loading` while a `loadDetail` is in flight, `error` for a failed one, `ready` once the
 * fields are held.
 */
export type DetailStatus = 'idle' | 'loading' | 'error' | 'ready';

/**
 * A non-200 answer, typed by class: `unauthorized` (401), `notfound` (404), `server` (a 5xx)
 * or `usage` (any other 4xx); `code` and the message are the server's when its body has the
 * api-error shape.
 */
export class DetailHttpError extends Error {
  readonly kind: 'unauthorized' | 'notfound' | 'usage' | 'server';

  constructor(
    readonly status: number,
    readonly code: string | undefined,
    message: string,
  ) {
    super(message);
    this.name = 'DetailHttpError';
    this.kind = classified(status);
  }
}

/** The fetch was rejected: a transport failure carrying the cause. */
export class DetailNetworkError extends Error {
  readonly kind = 'network' as const;

  constructor(message: string, options: ErrorOptions) {
    super(message, options);
    this.name = 'DetailNetworkError';
  }
}

/**
 * A 200 whose body is not the session asked for: not JSON, not an object, short of a field,
 * or another session's id.
 */
export class DetailProtocolError extends Error {
  readonly kind = 'protocol' as const;

  constructor(message: string, options?: ErrorOptions) {
    super(message, options);
    this.name = 'DetailProtocolError';
  }
}

/** An id that cannot name a session: empty, blank or dot-only. Refused before any request. */
export class DetailUsageError extends Error {
  readonly kind = 'usage' as const;

  constructor(message: string) {
    super(message);
    this.name = 'DetailUsageError';
  }
}

/** Every failure the store surfaces; each class carries its `kind`. */
export type DetailError =
  DetailHttpError | DetailNetworkError | DetailProtocolError | DetailUsageError;

/** How a load failed: the `kind` of every `DetailError`. */
export type DetailErrorKind = DetailError['kind'];

/** The class of a non-200 `status`: 401 unauthorized, 404 notfound, a 5xx server, any other 4xx usage. */
function classified(status: number): DetailHttpError['kind'] {
  if (status === 401) return 'unauthorized';
  if (status === 404) return 'notfound';
  return status >= 500 ? 'server' : 'usage';
}

const isAbort = (cause: unknown): boolean =>
  (cause as { name?: unknown } | null | undefined)?.name === 'AbortError';

const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value);

/**
 * Whether `id` can name a session: not empty or blank, and not all dots. `encodeURIComponent`
 * leaves a dot alone and the URL parser strips `.` and `..` segments, so a dot-only id would
 * reach the list route or the root instead; refusing it is what keeps the route fixed.
 */
function usable(id: string): boolean {
  const trimmed = id.trim();
  return trimmed !== '' && !/^\.+$/.test(trimmed);
}

/** The failure behind a rejection: the store's own errors pass through, a body that is not JSON is a protocol failure, anything else a transport failure carrying the cause. */
function typed(cause: unknown): DetailError {
  if (cause instanceof DetailHttpError || cause instanceof DetailProtocolError)
    return cause;
  if (cause instanceof SyntaxError)
    return new DetailProtocolError('the session answer is not JSON', {
      cause,
    });
  return new DetailNetworkError('the session could not be requested or read', {
    cause,
  });
}

/** `name`'s value on the answer when it is a string, else a protocol failure. */
function field(answer: Record<string, unknown>, name: string): string {
  const value = answer[name];
  if (typeof value !== 'string')
    throw new DetailProtocolError(`the session answer has no ${name}`);
  return value;
}

/**
 * The session's fields, picked from a `session-inspect` body and frozen; the event log is left
 * behind unread. A body that is not an object holding every field as a string, or that names
 * another session than `id`, is a protocol failure.
 */
function fields(body: unknown, id: string): Readonly<Session> {
  if (!isRecord(body))
    throw new DetailProtocolError('the session answer is not an object');
  const session: Session = {
    id: field(body, 'id'),
    created_at_utc: field(body, 'created_at_utc'),
    updated_at_utc: field(body, 'updated_at_utc'),
    status: field(body, 'status'),
    provider: field(body, 'provider'),
    model_id: field(body, 'model_id'),
    harness: field(body, 'harness'),
    config_sha256: field(body, 'config_sha256'),
    parent_id: field(body, 'parent_id'),
  };
  if (session.id !== id)
    throw new DetailProtocolError('the session answer names another session');
  return Object.freeze(session);
}

/**
 * The session detail store (W4a.3): the fields of one session, read from
 * `GET /sessions/{id}` (`session-inspect`) and held frozen behind a StateView status. The
 * event log in that answer is never read: the timeline is the events store's, paged through
 * the events route. The id is untrusted input: it is percent-encoded, and an empty, blank or
 * dot-only id is refused as a `usage` failure before any request. `response.ok` is checked
 * before anything is parsed, a non-200 body is read only as an error, and the
 * `Authorization: Bearer` header is sent only for a configured token; nothing is logged.
 * Every `loadDetail` and `clear()` bumps the generation and aborts the request in flight, so
 * one is in flight at a time and a superseded or aborted outcome is discarded: never an error,
 * never written, so a late answer cannot overwrite a newer detail or bring back a cleared one.
 */
export const useSessionDetailStore = defineStore('session-detail', () => {
  const session = shallowRef<Readonly<Session> | null>(null);
  const status = ref<DetailStatus>('idle');
  const error = shallowRef<DetailError | undefined>(undefined);

  let generation = 0;
  let controller: AbortController | undefined;

  /** Aborts the in-flight request, if any: the store keeps one at a time. */
  function abort(): void {
    controller?.abort();
    controller = undefined;
  }

  /** A non-200 answer as its typed error; a body without the api-error shape leaves `code` unset. */
  async function httpError(response: Response): Promise<DetailHttpError> {
    const body = (await response.json().catch(() => undefined)) as {
      code?: unknown;
      message?: unknown;
    } | null;
    return new DetailHttpError(
      response.status,
      typeof body?.code === 'string' ? body.code : undefined,
      typeof body?.message === 'string'
        ? body.message
        : `HTTP ${response.status}`,
    );
  }

  /**
   * One request. It never throws: a non-200 answer is read only as its error, never as the
   * detail. A superseded or aborted outcome is discarded before anything is written; the
   * generation is checked again at the write, so a late answer never lands.
   */
  async function run(
    gen: number,
    id: string,
    token: string | undefined,
  ): Promise<void> {
    const ctl = new AbortController();
    controller = ctl;
    try {
      const response = await fetch(`/sessions/${encodeURIComponent(id)}`, {
        signal: ctl.signal,
        headers:
          token === undefined
            ? undefined
            : { Authorization: `Bearer ${token}` },
      });
      if (!response.ok) throw await httpError(response);
      const detail = fields(await response.json(), id);
      if (gen !== generation) return;
      session.value = detail;
      status.value = 'ready';
    } catch (cause) {
      if (gen !== generation || isAbort(cause)) return;
      status.value = 'error';
      error.value = typed(cause);
    }
  }

  /**
   * Loads the session `id`, replacing any detail and aborting any request in flight. An id
   * that is empty, blank or dot-only is a `usage` failure and makes no request. Resolves once
   * this request has settled or been discarded; it never rejects.
   */
  function loadDetail(id: string, opts: DetailOptions = {}): Promise<void> {
    const gen = ++generation;
    abort();
    session.value = null;
    error.value = undefined;
    if (!usable(id)) {
      status.value = 'error';
      error.value = new DetailUsageError(
        'the session id is empty, blank or dot-only',
      );
      return Promise.resolve();
    }
    status.value = 'loading';
    return run(gen, id, opts.token);
  }

  /** Forgets the session: aborts any request in flight and returns to `idle`, so a late answer cannot bring the detail back. */
  function clear(): void {
    generation++;
    abort();
    session.value = null;
    status.value = 'idle';
    error.value = undefined;
  }

  return {
    detail: computed(() => session.value),
    status,
    error,
    loadDetail,
    clear,
  };
});
