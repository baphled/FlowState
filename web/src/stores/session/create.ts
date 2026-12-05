import { defineStore } from 'pinia';
import { computed, ref, shallowRef } from 'vue';
import type { SessionCreateRequest, SessionNew } from '../../contract/http';
import {
  SessionsHttpError,
  SessionsNetworkError,
  SessionsProtocolError,
  type SessionsError,
} from './sessions';

/** What `create` takes beyond the body: `token` is sent as `Authorization: Bearer` when set. */
export interface CreateOptions {
  token?: string;
}

/** The status of a create in the StateView vocabulary: `idle` from creation and after `reset`, `loading` while the request is in flight, `error` for a failed one, `ready` once the created session is held. */
export type CreateStatus = 'idle' | 'loading' | 'error' | 'ready';

/** Every failure the store surfaces: the W4a.1 classes (unauthorized/usage/server, network and protocol) reused unchanged; each carries its `kind`. */
export type CreateError = SessionsError;

const isAbort = (cause: unknown): boolean =>
  (cause as { name?: unknown } | null | undefined)?.name === 'AbortError';

const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value);

const protocol = (message: string, options?: ErrorOptions) =>
  new SessionsProtocolError(message, options);

/** The failure behind a rejection: the store's own errors pass through, a body that is not JSON is a protocol failure, anything else a transport failure carrying the cause. */
function typed(cause: unknown): CreateError {
  if (cause instanceof SessionsHttpError) return cause;
  if (cause instanceof SessionsProtocolError) return cause;
  return cause instanceof SyntaxError
    ? protocol('the create answer is not JSON', { cause })
    : new SessionsNetworkError('the create request could not be sent or read', {
        cause,
      });
}

/** A create answer as the new session, frozen: an object holding `id`, `status` and `parent_id` as strings (the session-new shape) with an id that can name a session. Anything else is a protocol failure: the form navigates on `id`, so a body that names no session is never held. */
function created(body: unknown): Readonly<SessionNew> {
  if (!isRecord(body)) throw protocol('the create answer is not a session');
  for (const name of ['id', 'status', 'parent_id']) {
    if (typeof body[name] !== 'string')
      throw protocol(`the create answer has no ${name}`);
  }
  if ((body.id as string).trim() === '')
    throw protocol('the create answer names no session');
  return Object.freeze(body as unknown as SessionNew);
}

/** A non-200 answer as its typed error; a body without the api-error shape leaves `code` unset and the message `HTTP <status>`. */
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

/**
 * The session create store (W4c): `POST /sessions` as one call behind a status and a typed
 * error. `create(input)` sends EXACTLY the session-create-request body: the input's `provider`,
 * `model` and `task` and nothing else, in the schema's order (an unset provider or model is left
 * out, which the server takes as its serve-config default), so a stray property never reaches a
 * server that refuses unknown fields. The task is validated by the form, before any call.
 * `response.ok` is checked before anything is parsed, a non-200 body is read only as its error
 * (the server's `{code,message}`, a 400 usage for every body problem), and a 200 is held only as
 * the session-new shape. `Authorization: Bearer` is sent only for a configured token, never in
 * the body; nothing is logged. One request is in flight at a time: every call supersedes the
 * previous one, and a superseded or aborted outcome is discarded: never an error, never written.
 * `reset` returns the store to `idle`, aborting a request in flight; the form calls it on
 * unmount, so a revisit starts idle and a late answer never lands.
 */
export const useSessionCreateStore = defineStore('session-create', () => {
  const held = shallowRef<Readonly<SessionNew> | null>(null);
  const status = ref<CreateStatus>('idle');
  const error = shallowRef<CreateError | undefined>(undefined);
  let generation = 0;
  let controller: AbortController | undefined;

  /** Returns the store to `idle`: nothing held, no error, and a request in flight aborted so its answer is discarded. */
  function reset(): void {
    ++generation;
    controller?.abort();
    controller = undefined;
    held.value = null;
    status.value = 'idle';
    error.value = undefined;
  }

  /**
   * Creates a session from `input` and holds the answer. Resolves once this request has settled
   * or been discarded; it never rejects.
   */
  async function create(
    input: SessionCreateRequest,
    opts: CreateOptions = {},
  ): Promise<void> {
    const gen = ++generation;
    controller?.abort();
    held.value = null;
    error.value = undefined;
    const ctl = new AbortController();
    controller = ctl;
    status.value = 'loading';
    const json = { 'Content-Type': 'application/json' };
    try {
      const response = await fetch('/sessions', {
        method: 'POST',
        signal: ctl.signal,
        headers:
          opts.token === undefined
            ? json
            : { ...json, Authorization: `Bearer ${opts.token}` },
        body: JSON.stringify({
          provider: input.provider,
          model: input.model,
          task: input.task,
        }),
      });
      if (!response.ok) throw await httpError(response);
      const value = created(await response.json());
      if (gen !== generation) return;
      held.value = value;
      status.value = 'ready';
    } catch (cause) {
      if (gen !== generation || isAbort(cause)) return;
      status.value = 'error';
      error.value = typed(cause);
    }
  }

  return {
    created: computed(() => held.value),
    status,
    error,
    create,
    reset,
  };
});
