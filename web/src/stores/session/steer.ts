import { defineStore } from 'pinia';
import { computed, ref, shallowRef } from 'vue';
import { bearer } from '../../api/bearer';
import type {
  SessionMessage,
  SessionMessageRequest,
} from '../../contract/http';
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

/** `body` as the directive recorded for `id`, frozen; a body that is not that shape, or names another session, is a protocol failure. */
function recordedOf(body: unknown, id: string): Readonly<SessionMessage> {
  if (typeof body !== 'object' || body === null || Array.isArray(body))
    throw protocol('the steering answer is not an object');
  const b = body as Record<string, unknown>;
  if (
    typeof b.id !== 'string' ||
    typeof b.session_id !== 'string' ||
    typeof b.sender !== 'string'
  )
    throw protocol('the steering answer is short of a field');
  if (b.session_id !== id) throw protocol('another session answered');
  return Object.freeze(body as unknown as SessionMessage);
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
        'the steering message could not be sent or read',
        { cause },
      );
}

/**
 * The steering store (W4e): `send(id, {from, body})` posts exactly `{"from": ..., "body": ...}`
 * to `POST /sessions/{id}/message` and holds the recorded directive `{id, session_id, sender}`
 * (`recorded`). A later send, a send for another session and `clear()` supersede an earlier one:
 * its answer is never written, its request is aborted and an abort is never an error. A held
 * directive is dropped when another session is asked for. The id is percent-encoded; an empty,
 * blank or dot-only id, an empty or blank sender and a blank body are a `usage` failure before
 * any request. `response.ok` is checked first, a non-200 body is read only as an error, and
 * `Authorization: Bearer` is sent only for a configured token. The held controller is dropped
 * once aborted and once its call settles, so the store keeps no reference to a finished request.
 */
export const useSessionSteerStore = defineStore('session-steer', () => {
  const held = shallowRef<Readonly<SessionMessage> | null>(null);
  const status = ref<ActionStatus>('idle');
  const error = shallowRef<SessionActionError | undefined>(undefined);
  let current: string | undefined;
  let gen = 0;
  let ctl: AbortController | undefined;

  /** Switches to session `id`: another session drops the held directive and any request in flight. */
  function enter(id: string): void {
    if (id === current) return;
    current = id;
    held.value = null;
    gen += 1;
    ctl?.abort();
    ctl = undefined;
    status.value = 'idle';
    error.value = undefined;
  }

  /** One request for `id`; resolves to the recorded directive, or throws the typed failure. */
  async function request(
    id: string,
    payload: SessionMessageRequest,
    token: string | undefined,
    signal: AbortSignal,
  ): Promise<Readonly<SessionMessage>> {
    const response = await fetch(
      `/sessions/${encodeURIComponent(id)}/message`,
      {
        method: 'POST',
        signal,
        headers: { 'Content-Type': 'application/json', ...bearer(token) },
        body: JSON.stringify(payload),
      },
    );
    if (!response.ok) throw await httpError(response);
    return recordedOf(await response.json(), id);
  }

  /** Records a steering directive for session `id` from `message.from`. An unusable id, a blank sender or a blank body is a `usage` failure and makes no request. Never rejects. */
  async function send(
    id: string,
    message: SessionMessageRequest,
    opts: ActionOptions = {},
  ): Promise<void> {
    enter(id);
    const mine = ++gen;
    ctl?.abort();
    ctl = undefined;
    error.value = undefined;
    if (
      !usable(id) ||
      message.from.trim() === '' ||
      message.body.trim() === ''
    ) {
      status.value = 'error';
      error.value = new SessionActionUsageError(
        'the id, the sender or the body cannot be sent',
      );
      return;
    }
    status.value = 'loading';
    const own = new AbortController();
    ctl = own;
    try {
      const value = await request(
        id,
        { from: message.from, body: message.body },
        opts.token,
        own.signal,
      );
      if (ctl === own) ctl = undefined;
      if (mine !== gen) return;
      held.value = value;
      status.value = 'ready';
    } catch (cause) {
      if (ctl === own) ctl = undefined;
      if (mine !== gen || isAbort(cause)) return;
      status.value = 'error';
      error.value = typed(cause);
    }
  }

  /** Drops the held directive, the status and any request in flight. */
  function clear(): void {
    current = undefined;
    enter('');
    current = undefined;
  }

  return {
    recorded: computed(() => held.value),
    status,
    error,
    send,
    clear,
  };
});
