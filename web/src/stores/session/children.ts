import { defineStore } from 'pinia';
import { ref, shallowRef } from 'vue';
import { bearer } from '../../api/bearer';
import type { Session, SessionList } from '../../contract/http';
import {
  SessionsHttpError,
  SessionsNetworkError,
  SessionsProtocolError,
  type SessionsError,
} from './sessions';

/** The page size requested: every page but the last holds exactly this many children. */
export const CHILD_PAGE_SIZE = 200;

/** The most pages read for one parent (2,000 children); a full last page marks the list truncated. */
export const MAX_CHILD_PAGES = 10;

/** `idle` before any load and after `reset`; `loading` while pages are read; `ready` once the last page landed; `error` after a failure (rows already read are kept). */
export type ChildrenStatus = 'idle' | 'loading' | 'ready' | 'error';

/** What `load` takes: the bearer token, sent as `Authorization: Bearer` only when set. */
export interface ChildrenOptions {
  token?: string;
}

const EMPTY: readonly Session[] = Object.freeze([]);

const isAbort = (cause: unknown): boolean =>
  (cause as { name?: unknown } | null | undefined)?.name === 'AbortError';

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

/** The failure behind a rejection, as one of the W4a.1 error classes. */
function typed(cause: unknown): SessionsError {
  if (
    cause instanceof SessionsHttpError ||
    cause instanceof SessionsProtocolError
  )
    return cause;
  if (cause instanceof SyntaxError)
    return new SessionsProtocolError('the child list answer is not JSON', {
      cause,
    });
  return new SessionsNetworkError(
    'the child sessions could not be requested or read',
    { cause },
  );
}

/** The page's URL: the query is built with URLSearchParams, so an id holding `&` or `=` is one encoded value. */
function pageUrl(parent: string, after: string | undefined): string {
  const params = new URLSearchParams({
    parent_id: parent,
    limit: String(CHILD_PAGE_SIZE),
  });
  if (after !== undefined) params.set('after', after);
  return `/sessions?${params}`;
}

/**
 * The children store (W7a.1): every child session of one parent, read only through the
 * `parent_id` filter of `GET /sessions`, 200 per page after the last id, until a short page or
 * ten pages (then `truncated`). Rows are de-duplicated by id in server order. A blank parent id
 * is a `usage` failure with no request. A failed page keeps the rows already read and sets
 * `error`; `retry` resumes from the last cursor. A generation guard and an abort discard answers
 * for a superseded load or a reset.
 */
export const useSessionChildrenStore = defineStore('session-children', () => {
  const list = shallowRef<readonly Session[]>(EMPTY);
  const status = ref<ChildrenStatus>('idle');
  const error = shallowRef<SessionsError | undefined>(undefined);
  const truncated = ref(false);

  let parent: string | undefined;
  let token: string | undefined;
  let after: string | undefined;
  let pages = 0;
  let generation = 0;
  let controller: AbortController | undefined;

  /** Invalidates the work in flight and returns the new generation. */
  function supersede(): number {
    controller?.abort();
    controller = undefined;
    return ++generation;
  }

  /** Appends the rows of `page` whose id is new, frozen, and moves the cursor to the page's last id. */
  function absorb(page: SessionList): void {
    const seen = new Set(list.value.map((row) => row.id));
    const fresh = page.filter((row) => {
      if (seen.has(row.id)) return false;
      seen.add(row.id);
      return true;
    });
    list.value = Object.freeze([
      ...list.value,
      ...fresh.map((row) => Object.freeze(row)),
    ]);
    after = page.at(-1)?.id ?? after;
    pages += 1;
  }

  /** Reads one page; throws the typed failure. */
  async function read(signal: AbortSignal): Promise<SessionList> {
    const response = await fetch(pageUrl(parent ?? '', after), {
      signal,
      headers: bearer(token),
    });
    if (!response.ok) throw await httpError(response);
    const body: unknown = await response.json();
    if (!Array.isArray(body))
      throw new SessionsProtocolError('the child list answer is not an array');
    return body as SessionList;
  }

  /** Pages from the held cursor until a short page, the page cap or a failure; a stale generation stops silently. */
  async function walk(gen: number): Promise<void> {
    if (parent === undefined || parent.trim() === '') {
      status.value = 'error';
      error.value = new SessionsHttpError(
        400,
        'usage',
        'a parent session id is required',
      );
      return;
    }
    status.value = 'loading';
    error.value = undefined;
    const ctl = new AbortController();
    controller = ctl;
    try {
      while (pages < MAX_CHILD_PAGES) {
        const page = await read(ctl.signal);
        if (gen !== generation) return;
        absorb(page);
        if (page.length < CHILD_PAGE_SIZE) {
          status.value = 'ready';
          return;
        }
      }
      truncated.value = true;
      status.value = 'ready';
    } catch (cause) {
      if (gen !== generation || isAbort(cause)) return;
      status.value = 'error';
      error.value = typed(cause);
    }
  }

  /** Loads the children of `parentId` from the first page, replacing any held rows. Resolves once settled or discarded; never rejects. */
  function load(parentId: string, opts: ChildrenOptions = {}): Promise<void> {
    const gen = supersede();
    list.value = EMPTY;
    truncated.value = false;
    parent = parentId;
    token = opts.token;
    after = undefined;
    pages = 0;
    return walk(gen);
  }

  /** Resumes after a failure from the last cursor, keeping the rows; a no-op unless in `error`. */
  function retry(): Promise<void> {
    if (status.value !== 'error') return Promise.resolve();
    return walk(supersede());
  }

  /** Forgets the parent and the rows and discards any answer still in flight. */
  function reset(): void {
    supersede();
    list.value = EMPTY;
    truncated.value = false;
    status.value = 'idle';
    error.value = undefined;
    parent = undefined;
    token = undefined;
    after = undefined;
    pages = 0;
  }

  return { rows: list, status, error, truncated, load, retry, reset };
});
