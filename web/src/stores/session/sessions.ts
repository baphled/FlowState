import { defineStore } from 'pinia';
import { computed, ref, shallowRef } from 'vue';
import type { Session, SessionList } from '../../contract/http';

/** The page requested when `limit` is not an integer within 1..MAX_LIMIT. */
export const PAGE_SIZE = 50;

/** The largest `limit` the route accepts; above it the server answers 400 usage and never clamps. */
const MAX_LIMIT = 500;

/** What `loadList` pages by: `status` and `parentId` filter the rows; `limit` bounds the page (an integer within 1..500, else PAGE_SIZE); `token` is sent as `Authorization: Bearer`. */
export interface ListOptions {
  status?: string;
  parentId?: string;
  limit?: number;
  token?: string;
}

/**
 * The list status in the StateView vocabulary: `loading` from creation and while a `loadList` is
 * in flight, `empty` for an empty first page, `error` for a failed one, `ready` once rows are held.
 */
export type SessionsStatus = 'loading' | 'empty' | 'error' | 'ready';

/**
 * A non-200 answer, typed by class: `unauthorized` (401), `server` (a 5xx) or `usage` (any other
 * 4xx); `code` and the message are the server's when its body has the api-error shape.
 */
export class SessionsHttpError extends Error {
  readonly kind: 'unauthorized' | 'usage' | 'server';

  constructor(
    readonly status: number,
    readonly code: string | undefined,
    message: string,
  ) {
    super(message);
    this.name = 'SessionsHttpError';
    this.kind =
      status === 401 ? 'unauthorized' : status >= 500 ? 'server' : 'usage';
  }
}

/** The fetch was rejected: a transport failure carrying the cause. */
export class SessionsNetworkError extends Error {
  readonly kind = 'network' as const;

  constructor(message: string, options: ErrorOptions) {
    super(message, options);
    this.name = 'SessionsNetworkError';
  }
}

/** A 200 whose body is not JSON or not an array: not the session list the contract promises. */
export class SessionsProtocolError extends Error {
  readonly kind = 'protocol' as const;

  constructor(message: string, options?: ErrorOptions) {
    super(message, options);
    this.name = 'SessionsProtocolError';
  }
}

/** Every failure the store surfaces; each class carries its `kind`. */
export type SessionsError =
  SessionsHttpError | SessionsNetworkError | SessionsProtocolError;

/** How a request failed: the `kind` of every `SessionsError`. */
export type SessionsErrorKind = SessionsError['kind'];

/** One page request: the options with the limit resolved and, for `loadMore`, the cursor. */
type PageRequest = ListOptions & { limit: number; after?: string };

const EMPTY: readonly Session[] = Object.freeze([]);

/** The limit actually requested, so no request is ever unpaged or refused. */
function bounded(limit: number | undefined): number {
  if (limit === undefined || !Number.isInteger(limit)) return PAGE_SIZE;
  return limit >= 1 && limit <= MAX_LIMIT ? limit : PAGE_SIZE;
}

/** The page's URL: `/sessions` with the explicit limit, then the filters and the cursor, each when set. */
function pageUrl(page: PageRequest): string {
  const params = new URLSearchParams({ limit: String(page.limit) });
  if (page.status !== undefined) params.set('status', page.status);
  if (page.parentId !== undefined) params.set('parent_id', page.parentId);
  if (page.after !== undefined) params.set('after', page.after);
  return `/sessions?${params}`;
}

const isAbort = (cause: unknown): boolean =>
  (cause as { name?: unknown } | null | undefined)?.name === 'AbortError';

/** The failure behind a rejection: the store's own errors pass through, a body that is not JSON is a protocol failure, anything else a transport failure carrying the cause. */
function typed(cause: unknown): SessionsError {
  if (
    cause instanceof SessionsHttpError ||
    cause instanceof SessionsProtocolError
  )
    return cause;
  if (cause instanceof SyntaxError)
    return new SessionsProtocolError('the session list answer is not JSON', {
      cause,
    });
  return new SessionsNetworkError(
    'the session list could not be requested or read',
    { cause },
  );
}

/**
 * The session list store (W4a.1): the pages of `GET /sessions` as frozen rows behind a StateView
 * status. Every request carries an explicit `limit` within 1..500 (the route has no default and
 * refuses more), the `status`/`parent_id` filters and `Authorization: Bearer` only for a
 * configured token; nothing is logged. `loadList` replaces the list; `loadMore` pages after the
 * last row's id with the same request, appending only new ids. A failed `loadList` sets the
 * `error` status; a failed `loadMore` keeps the rows and the status and sets `moreError`. Every
 * call bumps the generation and aborts the previous request, so one is in flight and a
 * superseded or aborted response is discarded: never an error, never written.
 */
export const useSessionsStore = defineStore('sessions', () => {
  const list = shallowRef<readonly Session[]>(EMPTY);
  const status = ref<SessionsStatus>('loading');
  const error = shallowRef<SessionsError | undefined>(undefined);
  const hasMore = ref(false);
  const moreError = shallowRef<SessionsError | undefined>(undefined);

  /** The request to continue from, ending at the last row's id; unset while no row is held. */
  let cursor: PageRequest | undefined;
  let generation = 0;
  let controller: AbortController | undefined;

  /** Aborts the in-flight request, if any: the store keeps one at a time. */
  function abort(): void {
    controller?.abort();
    controller = undefined;
  }

  /** The rows to hold once `page` arrived: the current ones plus each page row whose id is new, frozen. */
  function merged(page: SessionList): readonly Session[] {
    const seen = new Set(list.value.map((row) => row.id));
    return Object.freeze(
      [...list.value, ...page.filter((row) => !seen.has(row.id))].map((row) =>
        Object.freeze(row),
      ),
    );
  }

  /** A non-200 answer as its typed error; a body without the api-error shape leaves `code` unset. */
  async function httpError(response: Response): Promise<SessionsHttpError> {
    const body = (await response.json().catch(() => undefined)) as {
      code?: unknown;
      message?: unknown;
    } | null;
    return new SessionsHttpError(
      response.status,
      typeof body?.code === 'string' ? body.code : undefined,
      typeof body?.message === 'string'
        ? body.message
        : `HTTP ${response.status}`,
    );
  }

  /** Records a settled page: `hasMore` by whether it filled the limit; a first page sets the status, a later one keeps `ready`; the cursor follows the last row. */
  function settle(request: PageRequest, page: SessionList): void {
    hasMore.value = page.length === request.limit;
    if (request.after === undefined)
      status.value = page.length === 0 ? 'empty' : 'ready';
    list.value = merged(page);
    const last = list.value.at(-1);
    cursor = last === undefined ? undefined : { ...request, after: last.id };
  }

  /** Records a failure where it happened: a paging one keeps the rows and the status and sets `moreError`; a list one sets `error` and the `error` status. */
  function fail(cause: unknown, paging: boolean): void {
    const failure = typed(cause);
    if (paging) moreError.value = failure;
    else {
      status.value = 'error';
      error.value = failure;
    }
  }

  /**
   * One request. It never throws: `response.ok` is checked before anything is parsed and a
   * non-200 body is read only as an error, never as rows. A stale or aborted outcome is discarded.
   */
  async function run(gen: number, request: PageRequest): Promise<void> {
    const ctl = new AbortController();
    controller = ctl;
    try {
      const response = await fetch(pageUrl(request), {
        signal: ctl.signal,
        headers:
          request.token === undefined
            ? undefined
            : { Authorization: `Bearer ${request.token}` },
      });
      if (!response.ok) {
        const failure = await httpError(response);
        throw failure;
      }
      const body: unknown = await response.json();
      if (!Array.isArray(body))
        throw new SessionsProtocolError(
          'the session list answer is not an array',
        );
      if (gen !== generation) return;
      settle(request, body as SessionList);
    } catch (cause) {
      if (gen !== generation || isAbort(cause)) return;
      fail(cause, request.after !== undefined);
    }
  }

  /** Loads the first page with `opts`, replacing the list and aborting any request in flight. Resolves once this request has settled or been discarded; it never rejects. */
  function loadList(opts: ListOptions = {}): Promise<void> {
    const gen = ++generation;
    abort();
    cursor = undefined;
    list.value = EMPTY;
    status.value = 'loading';
    error.value = undefined;
    moreError.value = undefined;
    hasMore.value = false;
    return run(gen, {
      limit: bounded(opts.limit),
      status: opts.status,
      parentId: opts.parentId,
      token: opts.token,
    });
  }

  /**
   * Loads the page after the last row's id with the same filters, limit and token, appending
   * only rows whose id is new; a no-op while no row is held (before any `loadList`, during one,
   * after an empty or failed one). The rows and the status are kept; a failure sets `moreError`.
   */
  function loadMore(): Promise<void> {
    if (cursor === undefined) return Promise.resolve();
    const gen = ++generation;
    const request = cursor;
    abort();
    moreError.value = undefined;
    return run(gen, request);
  }

  return {
    rows: computed(() => list.value),
    status,
    error,
    hasMore,
    moreError,
    loadList,
    loadMore,
  };
});
