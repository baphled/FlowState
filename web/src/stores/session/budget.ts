import { defineStore } from 'pinia';
import { computed, ref, shallowRef } from 'vue';
import { bearer } from '../../api/bearer';
import type { SessionBudget, SessionBudgetRequest } from '../../contract/http';
import {
  SessionActionHttpError,
  SessionActionNetworkError,
  SessionActionProtocolError,
  SessionActionUsageError,
  type ActionOptions,
  type ActionStatus,
  type SessionActionError,
} from './actions';

const protocol = (message: string, options?: ErrorOptions) =>
  new SessionActionProtocolError(message, options);

const isAbort = (cause: unknown): boolean =>
  (cause as { name?: unknown } | null | undefined)?.name === 'AbortError';

/** Whether `id` can name a session: not empty or blank, and not all dots (the URL parser would strip such a segment and reach another route). */
const usable = (id: string): boolean =>
  id.trim() !== '' && !/^\.+$/.test(id.trim());

/** Whether `pool` may be sent: a positive safe integer, the only pool the server accepts. */
const sendable = (pool: number): boolean =>
  Number.isSafeInteger(pool) && pool > 0;

/** `body` as the budget of `id`, frozen; a body that is not that shape, or names another session, is a protocol failure. */
function budgetOf(body: unknown, id: string): Readonly<SessionBudget> {
  if (typeof body !== 'object' || body === null || Array.isArray(body))
    throw protocol('the budget answer is not an object');
  const b = body as Record<string, unknown>;
  const count = (v: unknown) => typeof v === 'number';
  const nullable = (v: unknown) => v === null || typeof v === 'number';
  if (typeof b.session_id !== 'string' || !count(b.reserved))
    throw protocol('the budget answer is short of a field');
  if (!nullable(b.budget_pool) || !nullable(b.available))
    throw protocol('the budget answer has a mistyped pool or availability');
  if (b.session_id !== id) throw protocol('another session answered');
  return Object.freeze(body as unknown as SessionBudget);
}

/** A non-200 answer as its typed error; a body without the api-error shape leaves `code` unset and the message `HTTP <status>`. */
async function httpError(response: Response): Promise<SessionActionHttpError> {
  const body = (await response.json().catch(() => ({}))) as {
    code?: unknown;
    message?: unknown;
  };
  const text = (v: unknown) => (typeof v === 'string' ? v : undefined);
  return new SessionActionHttpError(
    response.status,
    text(body?.code),
    text(body?.message) ?? `HTTP ${response.status}`,
  );
}

/** The failure behind a rejection: the store's own errors pass through, a body that is not JSON is a protocol failure, anything else a transport failure. */
function typed(cause: unknown): SessionActionError {
  if (cause instanceof SessionActionHttpError) return cause;
  if (cause instanceof SessionActionProtocolError) return cause;
  return cause instanceof SyntaxError
    ? protocol('the answer is not JSON', { cause })
    : new SessionActionNetworkError(
        'the budget could not be requested or read',
        {
          cause,
        },
      );
}

/**
 * The session budget store (W4d): `load(id)` reads `GET /sessions/{id}/budget` and
 * `setPool(id, pool)` posts exactly `{"pool": N}` to `POST /sessions/{id}/budget`, holding the
 * answer (`session-budget`). Each has its own status and typed error. A later call of the same
 * kind, a call for another session and `clear()` supersede an earlier one: its answer is never
 * written and an abort is never an error. A set also supersedes a load begun before it, so a
 * stale read never overwrites the pool just set. A failure leaves the held budget as it was,
 * and a held budget is dropped when another session is asked for. The id is percent-encoded and
 * an empty, blank or dot-only one is a `usage` failure before any request, as is a pool that is
 * not a positive integer. `response.ok` is checked first, a non-200 body is read only as an
 * error, and `Authorization: Bearer` is sent only for a configured token.
 */
export const useSessionBudgetStore = defineStore('session-budget', () => {
  const held = shallowRef<Readonly<SessionBudget> | null>(null);
  const loadStatus = ref<ActionStatus>('idle');
  const loadError = shallowRef<SessionActionError | undefined>(undefined);
  const setStatus = ref<ActionStatus>('idle');
  const setError = shallowRef<SessionActionError | undefined>(undefined);
  let current: string | undefined;
  let loadGen = 0;
  let setGen = 0;
  let loadCtl: AbortController | undefined;
  let setCtl: AbortController | undefined;

  /** Switches to session `id`: another session drops the held budget, both lanes and their requests. */
  function enter(id: string): void {
    if (id === current) return;
    current = id;
    held.value = null;
    loadGen += 1;
    setGen += 1;
    loadCtl?.abort();
    loadCtl = undefined;
    setCtl?.abort();
    setCtl = undefined;
    loadStatus.value = 'idle';
    setStatus.value = 'idle';
    loadError.value = undefined;
    setError.value = undefined;
  }

  /** One request for `id`; resolves to the budget, or throws the typed failure. */
  async function request(
    id: string,
    token: string | undefined,
    signal: AbortSignal,
    pool?: number,
  ): Promise<Readonly<SessionBudget>> {
    const post = pool !== undefined;
    const body: SessionBudgetRequest | undefined = post ? { pool } : undefined;
    const response = await fetch(`/sessions/${encodeURIComponent(id)}/budget`, {
      method: post ? 'POST' : 'GET',
      signal,
      headers: {
        ...(post ? { 'Content-Type': 'application/json' } : {}),
        ...bearer(token),
      },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    if (!response.ok) throw await httpError(response);
    return budgetOf(await response.json(), id);
  }

  /** Reads the budget of session `id`; a set begun meanwhile makes this answer stale. Never rejects. */
  async function load(id: string, opts: ActionOptions = {}): Promise<void> {
    enter(id);
    const gen = ++loadGen;
    const mark = setGen;
    loadCtl?.abort();
    loadCtl = undefined;
    loadError.value = undefined;
    if (!usable(id)) {
      loadStatus.value = 'error';
      loadError.value = new SessionActionUsageError(
        'empty, blank or dot-only id',
      );
      return;
    }
    loadStatus.value = 'loading';
    const ctl = new AbortController();
    loadCtl = ctl;
    try {
      const value = await request(id, opts.token, ctl.signal);
      if (loadCtl === ctl) loadCtl = undefined;
      if (gen !== loadGen) return;
      loadStatus.value = 'ready';
      if (mark === setGen) held.value = value;
    } catch (cause) {
      if (loadCtl === ctl) loadCtl = undefined;
      if (gen !== loadGen || isAbort(cause)) return;
      loadStatus.value = 'error';
      loadError.value = typed(cause);
    }
  }

  /** Anchors the pool of session `id` at `pool` and holds the answer. An unusable id or a pool that is not a positive integer is a `usage` failure and makes no request. Never rejects. */
  async function setPool(
    id: string,
    pool: number,
    opts: ActionOptions = {},
  ): Promise<void> {
    enter(id);
    const gen = ++setGen;
    setCtl?.abort();
    setCtl = undefined;
    setError.value = undefined;
    if (!usable(id) || !sendable(pool)) {
      setStatus.value = 'error';
      setError.value = new SessionActionUsageError(
        'the id or the pool cannot be sent',
      );
      return;
    }
    setStatus.value = 'loading';
    const ctl = new AbortController();
    setCtl = ctl;
    try {
      const value = await request(id, opts.token, ctl.signal, pool);
      if (setCtl === ctl) setCtl = undefined;
      if (gen !== setGen) return;
      held.value = value;
      setStatus.value = 'ready';
    } catch (cause) {
      if (setCtl === ctl) setCtl = undefined;
      if (gen !== setGen || isAbort(cause)) return;
      setStatus.value = 'error';
      setError.value = typed(cause);
    }
  }

  /** Drops the held budget, both statuses and any request in flight. */
  function clear(): void {
    current = undefined;
    enter('');
    current = undefined;
  }

  return {
    budget: computed(() => held.value),
    loadStatus,
    loadError,
    setStatus,
    setError,
    load,
    setPool,
    clear,
  };
});
