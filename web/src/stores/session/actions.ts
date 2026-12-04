import { defineStore } from 'pinia';
import { computed, ref, shallowRef } from 'vue';
import type { Session, SessionDoctor } from '../../contract/http';

/** What `doctor` and `close` take: `token` is sent as `Authorization: Bearer` when set. */
export interface ActionOptions {
  token?: string;
}

/** The status of one action in the StateView vocabulary: `idle` from creation, `loading` while a call is in flight, `error` for a failed one, `ready` once its result is held. */
export type ActionStatus = 'idle' | 'loading' | 'error' | 'ready';

/** A non-200 answer, typed by class: `unauthorized` (401), `notfound` (404), `conflict` (409: the session is in a state that forbids the action, such as a terminal one being closed), `server` (a 5xx) or `usage` (any other 4xx); `code` and the message are the server's when its body has the api-error shape. */
export class SessionActionHttpError extends Error {
  readonly kind: 'unauthorized' | 'notfound' | 'conflict' | 'usage' | 'server';
  constructor(
    readonly status: number,
    readonly code: string | undefined,
    message: string,
  ) {
    super(message);
    this.name = 'SessionActionHttpError';
    this.kind = classified(status);
  }
}

/** The fetch was rejected: a transport failure carrying the cause. */
export class SessionActionNetworkError extends Error {
  readonly kind = 'network' as const;
  constructor(message: string, options: ErrorOptions) {
    super(message, options);
    this.name = 'SessionActionNetworkError';
  }
}

/** A 200 whose body is not the answer the route promises: not JSON, not an object, short of a field, or naming another session. */
export class SessionActionProtocolError extends Error {
  readonly kind = 'protocol' as const;
  constructor(message: string, options?: ErrorOptions) {
    super(message, options);
    this.name = 'SessionActionProtocolError';
  }
}

/** An id that cannot name a session: empty, blank or dot-only. Refused before any request. */
export class SessionActionUsageError extends Error {
  readonly kind = 'usage' as const;
  constructor(message: string) {
    super(message);
    this.name = 'SessionActionUsageError';
  }
}

/** Every failure the store surfaces; each class carries its `kind`. */
export type SessionActionError =
  | SessionActionHttpError
  | SessionActionNetworkError
  | SessionActionProtocolError
  | SessionActionUsageError;

/** The class of a non-200 `status`: 401 unauthorized, 404 notfound, 409 conflict, a 5xx server, any other 4xx usage. */
function classified(status: number): SessionActionHttpError['kind'] {
  if (status === 401) return 'unauthorized';
  if (status === 404) return 'notfound';
  if (status === 409) return 'conflict';
  return status >= 500 ? 'server' : 'usage';
}

const protocol = (message: string, options?: ErrorOptions) =>
  new SessionActionProtocolError(message, options);

const isAbort = (cause: unknown): boolean =>
  (cause as { name?: unknown } | null | undefined)?.name === 'AbortError';

const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value);

/** Whether `id` can name a session: not empty or blank, and not all dots. `encodeURIComponent` leaves a dot alone and the URL parser strips `.` and `..` segments, so a dot-only id would reach another route instead. */
function usable(id: string): boolean {
  const trimmed = id.trim();
  return trimmed !== '' && !/^\.+$/.test(trimmed);
}

/** The failure behind a rejection: the store's own errors pass through, a body that is not JSON is a protocol failure, anything else a transport failure carrying the cause. */
function typed(cause: unknown): SessionActionError {
  if (cause instanceof SessionActionHttpError) return cause;
  if (cause instanceof SessionActionProtocolError) return cause;
  return cause instanceof SyntaxError
    ? protocol('the answer is not JSON', { cause })
    : new SessionActionNetworkError(
        'the session could not be requested or read',
        { cause },
      );
}

/** A shape as `has` reads it, from `name:type` fields separated by whitespace. */
const shape = (spec: string): Record<string, string> =>
  Object.fromEntries(
    spec
      .split(/\s+/)
      .filter(Boolean)
      .map((f) => f.split(':')),
  );

/** The top-level fields of a doctor answer: `|null` accepts null, a leading `?` makes the field optional (absent is fine, null is not). */
const DOCTOR = shape(`
  session_id:string status:string crashed:boolean run_activity:boolean
  pending_messages:number reserved:number budget_pool:number|null available:number|null
  finish_reason:?string truncated:?boolean hooks:?object
  context_window:object usage:object compactions:object
`);
/** The fields of a session row, the answer of close. */
const SESSION = shape(`
  id:string created_at_utc:string updated_at_utc:string status:string provider:string
  model_id:string harness:string config_sha256:string parent_id:string
`);

/** Whether `value` is of the wire `type` (a `typeof` name, never an array) that `|null` also lets be null. */
const holds = (value: unknown, type: string): boolean =>
  value === null
    ? type.endsWith('|null')
    : typeof value === type.replace(/\|null$/, '') && !Array.isArray(value);

/** Checks that `body` holds every field of `shape`, each typed as `holds` reads it; the first field short or mistyped is a protocol failure naming it under `path`. */
function has(
  body: Record<string, unknown>,
  path: string,
  shape: Record<string, string>,
): void {
  for (const [name, type] of Object.entries(shape)) {
    const value = body[name];
    if (value === undefined && type.startsWith('?')) continue;
    if (!holds(value, type.replace(/^\?/, '')))
      throw protocol(`the answer has no ${path}${name}`);
  }
}

/** A doctor answer as the diagnostic of `id`, frozen: every required top-level field is checked and each nested count must be an object (what is inside them is passed through as sent). A body that is not that shape, or names another session, is a protocol failure. */
function diagnosis(body: unknown, id: string): Readonly<SessionDoctor> {
  if (!isRecord(body)) throw protocol('the doctor answer is not an object');
  has(body, '', DOCTOR);
  if (body.session_id !== id) throw protocol('another session answered');
  return Object.freeze(body as unknown as SessionDoctor);
}

/** A close answer as the updated session `id`, frozen. A body that is not an object holding every session field as a string, or that names another session, is a protocol failure. */
function session(body: unknown, id: string): Readonly<Session> {
  if (!isRecord(body)) throw protocol('the session answer is not an object');
  has(body, '', SESSION);
  if (body.id !== id) throw protocol('another session answered');
  return Object.freeze(body as unknown as Session);
}

/** The `Authorization: Bearer` header for `token`, or none without one. */
const bearer = (token: string | undefined) =>
  token === undefined ? undefined : { Authorization: `Bearer ${token}` };

/** A non-200 answer as its typed error; a body without the api-error shape leaves `code` unset and the message `HTTP <status>`. */
async function httpError(response: Response): Promise<SessionActionHttpError> {
  const body = (await response.json().catch(() => ({}))) as {
    code?: unknown;
    message?: unknown;
  };
  const text = (value: unknown) =>
    typeof value === 'string' ? value : undefined;
  return new SessionActionHttpError(
    response.status,
    text(body?.code),
    text(body?.message) ?? `HTTP ${response.status}`,
  );
}

/**
 * One action's own state: its result, status, error, generation and the request in flight. Each
 * action holds one lane, so a call never touches the other action's status, error or request.
 */
function lane<T>(route: 'doctor' | 'close', method: 'GET' | 'POST') {
  const held = shallowRef<Readonly<T> | null>(null);
  const status = ref<ActionStatus>('idle');
  const error = shallowRef<SessionActionError | undefined>(undefined);
  let generation = 0;
  let controller: AbortController | undefined;

  return {
    result: computed(() => held.value),
    status,
    error,
    /** Begins a call for `id`, superseding any in flight (its result and error dropped): an unusable id is a `usage` failure returning `undefined` for no request, else the status is `loading` and the call's generation is returned. */
    begin(id: string): number | undefined {
      const gen = ++generation;
      controller?.abort();
      controller = undefined;
      held.value = null;
      error.value = undefined;
      if (!usable(id)) {
        status.value = 'error';
        error.value = new SessionActionUsageError(
          'empty, blank or dot-only id',
        );
        return undefined;
      }
      status.value = 'loading';
      return gen;
    },
    /** One request to the lane's route; it never throws, and a non-200 answer is read only as its error. A superseded or aborted outcome is discarded before anything is written; the generation is checked again at the write, so a late answer never lands. */
    async run(
      gen: number,
      id: string,
      token: string | undefined,
      parse: (body: unknown, id: string) => Readonly<T>,
    ): Promise<void> {
      const ctl = new AbortController();
      controller = ctl;
      try {
        const response = await fetch(
          `/sessions/${encodeURIComponent(id)}/${route}`,
          { method, signal: ctl.signal, headers: bearer(token) },
        );
        if (!response.ok) throw await httpError(response);
        const value = parse(await response.json(), id);
        if (gen !== generation) return;
        held.value = value;
        status.value = 'ready';
      } catch (cause) {
        if (gen !== generation || isAbort(cause)) return;
        status.value = 'error';
        error.value = typed(cause);
      }
    },
  };
}

/**
 * The session actions store (W4a.6): the doctor diagnostic and the lifecycle close of one
 * session, each behind its own status and typed error. `doctor(id)` reads
 * `GET /sessions/{id}/doctor` (session-doctor) and `close(id)` posts to
 * `POST /sessions/{id}/close` with an empty body for the updated session. The two actions are
 * independent: each keeps its own status, error, generation and request, so one call is in flight
 * at a time per action, a failure of one never touches the other, and a superseded or aborted
 * call is discarded: never an error, never written. The id is untrusted input: it is
 * percent-encoded, and an empty, blank or dot-only id is refused as a `usage` failure before any
 * request. `response.ok` is checked before anything is parsed, a non-200 body is read only as an
 * error, and `Authorization: Bearer` is sent only for a configured token; nothing is logged.
 * Close is the lifecycle close, NOT a run cancel: the store has no cancel action
 * (`POST /sessions/{id}/cancel` is a run control for W4b), and closing a terminal session is a
 * 409 `conflict`, never an idempotent success.
 */
export const useSessionActionsStore = defineStore('session-actions', () => {
  const doctorLane = lane<SessionDoctor>('doctor', 'GET');
  const closeLane = lane<Session>('close', 'POST');

  /** Runs the doctor diagnostic of the session `id`; the close lane is never touched. An unusable id is a `usage` failure and makes no request. Resolves once this call has settled or been discarded; never rejects. */
  function doctor(id: string, opts: ActionOptions = {}): Promise<void> {
    const gen = doctorLane.begin(id);
    if (gen === undefined) return Promise.resolve();
    return doctorLane.run(gen, id, opts.token, diagnosis);
  }

  /** Closes the session `id` and holds the updated row; the doctor lane is never touched. An unusable id is a `usage` failure and makes no request. Resolves once this call has settled or been discarded; never rejects. */
  function close(id: string, opts: ActionOptions = {}): Promise<void> {
    const gen = closeLane.begin(id);
    if (gen === undefined) return Promise.resolve();
    return closeLane.run(gen, id, opts.token, session);
  }

  return {
    diagnosis: doctorLane.result,
    doctorStatus: doctorLane.status,
    doctorError: doctorLane.error,
    closed: closeLane.result,
    closeStatus: closeLane.status,
    closeError: closeLane.error,
    doctor,
    close,
  };
});
