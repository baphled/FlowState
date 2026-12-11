import { defineStore } from 'pinia';
import { computed, ref, shallowRef } from 'vue';
import { bearer } from '../../api/bearer';
import type { SessionJob, SessionJobRequest } from '../../contract/http';
import { SessionsNetworkError, SessionsProtocolError } from './sessions';

/** What every action takes beyond the route: `token` is sent as `Authorization: Bearer` when set, never in a body or URL. */
export interface JobsOptions {
  token?: string;
}

/** What `run` posts: an optional `message`, sent only when non-empty (absent or empty is a plain run), or a `swarm` (W7b: the absolute manifest `path` and a positive `budget`), which is sent as `{command_id, swarm}` and never with a message. */
export interface RunInput {
  message?: string;
  swarm?: { path: string; budget: number };
}

/** The status of one action in the StateView vocabulary: `idle` from creation and after `reset`, `loading` while its request is in flight (for run and cancel, until the reload that follows has settled too), `error` for a failed one, `ready` once it succeeded. */
export type JobActionStatus = 'idle' | 'loading' | 'error' | 'ready';

/** A non-200/202 answer, typed by class: `unauthorized` (401), `notFound` (404, e.g. job_not_found), `conflict` (409: command_conflict or session_busy), `capacity` (429 job_cap_reached), `server` (a 5xx) or `usage` (any other 4xx); `code` and the message are the server's when its body has the api-error shape. */
export class JobsHttpError extends Error {
  readonly kind:
    'unauthorized' | 'notFound' | 'conflict' | 'capacity' | 'usage' | 'server';

  constructor(
    readonly status: number,
    readonly code: string | undefined,
    message: string,
  ) {
    super(message);
    this.name = 'JobsHttpError';
    this.kind = KIND[status] ?? (status >= 500 ? 'server' : 'usage');
  }
}

/** Every failure the store surfaces: the jobs' HTTP class and the W4a.1 network and protocol classes reused unchanged; each carries its `kind`. */
export type JobsError =
  JobsHttpError | SessionsNetworkError | SessionsProtocolError;

/** How a request settled: its body landed, it was superseded or aborted (nothing written), or the failure that landed. */
type Settled = 'ready' | 'discarded' | JobsError;
type Lane = ReturnType<typeof lane>;

const EMPTY: readonly Readonly<SessionJob>[] = Object.freeze([]);
const STRINGS = ['job_id', 'session_id', 'command_id', 'state'];
const KIND: Record<number, JobsHttpError['kind']> = {
  401: 'unauthorized',
  404: 'notFound',
  409: 'conflict',
  429: 'capacity',
};

const isAbort = (cause: unknown): boolean =>
  (cause as { name?: unknown } | null | undefined)?.name === 'AbortError';
const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value);

/** The failure behind a rejection: the store's own errors pass through, a body that is not JSON is a protocol failure, anything else a transport failure carrying the cause. */
function typed(cause: unknown): JobsError {
  if (cause instanceof JobsHttpError || cause instanceof SessionsProtocolError)
    return cause;
  return cause instanceof SyntaxError
    ? new SessionsProtocolError('the answer is not JSON', { cause })
    : new SessionsNetworkError('the jobs could not be requested or read', {
        cause,
      });
}

/** One job of the session `id`, frozen: an object whose four string fields and numeric `cursor` are present and that names `id`. Anything else is a protocol failure. */
function job(body: unknown, id: string): Readonly<SessionJob> {
  if (
    !isRecord(body) ||
    !STRINGS.every((name) => typeof body[name] === 'string') ||
    typeof body.cursor !== 'number' ||
    body.session_id !== id
  )
    throw new SessionsProtocolError('the answer holds no job of this session');
  return Object.freeze(body as unknown as SessionJob);
}
/** A jobs answer as the frozen list of `id`'s jobs in the server's order (oldest first). Not an array, or an item that is no job of `id`, is a protocol failure. */
function listed(body: unknown, id: string): readonly Readonly<SessionJob>[] {
  if (!Array.isArray(body))
    throw new SessionsProtocolError('the jobs answer is not an array');
  return Object.freeze((body as unknown[]).map((item) => job(item, id)));
}
/** A non-error answer as its typed error; a body without the api-error shape leaves `code` unset and the message `HTTP <status>`. */
async function httpError(response: Response): Promise<JobsHttpError> {
  const body = (await response.json().catch(() => undefined)) as {
    code?: unknown;
    message?: unknown;
  } | null;
  return new JobsHttpError(
    response.status,
    typeof body?.code === 'string' ? body.code : undefined,
    typeof body?.message === 'string'
      ? body.message
      : `HTTP ${response.status}`,
  );
}
/** The headers of a request: JSON content type for a body, `Authorization: Bearer` only for a configured token. */
const headers = (
  token: string | undefined,
  json = false,
): Record<string, string> => ({
  ...(json ? { 'Content-Type': 'application/json' } : {}),
  ...bearer(token),
});
/** Whether a refusal says the jobs held are stale, so run and cancel reload after it as after a success. */
const stale = (settled: Settled): boolean =>
  typeof settled === 'object' &&
  (settled.kind === 'notFound' || settled.kind === 'conflict');

/** One action's state and request: the held controller is dropped right after each abort and when its call settles, because an aborted controller's reason captures the unmount stack and would keep the unmounted page reachable. `begin` starts a call (aborting the one in flight, whose answer is dropped) and returns its generation; `clear` returns to `idle`, dropping the call in flight. */
function lane() {
  const status = ref<JobActionStatus>('idle');
  const error = shallowRef<JobsError | undefined>(undefined);
  let generation = 0;
  let controller: AbortController | undefined;
  return {
    status,
    error,
    begin(): number {
      const gen = ++generation;
      controller?.abort();
      controller = undefined;
      error.value = undefined;
      status.value = 'loading';
      return gen;
    },
    clear(): void {
      ++generation;
      controller?.abort();
      controller = undefined;
      error.value = undefined;
      status.value = 'idle';
    },
    /** Records the call `gen` ready, if it is still the lane's own. */
    ready(gen: number): void {
      if (gen === generation) status.value = 'ready';
    },
    /** Only `want` is read as a body (through `land`, which may refuse it as a protocol failure); any other status is read only as its error, a success status that is not `want` being a protocol failure. A superseded or aborted outcome is discarded before anything is written. */
    async send(
      gen: number,
      path: string,
      init: RequestInit,
      want: number,
      land: (body: unknown) => void,
    ): Promise<Settled> {
      const ctl = new AbortController();
      controller = ctl;
      try {
        const response = await fetch(path, { ...init, signal: ctl.signal });
        if (response.status !== want)
          throw response.ok
            ? new SessionsProtocolError(`the answer is not ${want}`)
            : await httpError(response);
        const body: unknown = await response.json();
        if (gen !== generation) return 'discarded';
        land(body);
        return 'ready';
      } catch (cause) {
        if (gen !== generation || isAbort(cause)) return 'discarded';
        status.value = 'error';
        return (error.value = typed(cause));
      } finally {
        if (controller === ctl) controller = undefined;
      }
    },
  };
}

/**
 * The session jobs store (W4b.1): the durable jobs of one session behind the run and cancel
 * controls. `load(id)` reads `GET /sessions/{id}/jobs` (session-jobs, a bare array oldest first)
 * and clears the list when the id changes; a failed load keeps the jobs held. `run(id, {message})`
 * posts to `POST /sessions/{id}/jobs` EXACTLY `{command_id}` or `{command_id, message}`, with a
 * `crypto.randomUUID()` idempotency key and the message only when non-empty;
 * `cancel(id, jobId)` posts `{job_id}` as application/json to `POST /sessions/{id}/cancel`. Run
 * succeeds ONLY on 202 and the others on 200: any other status is read only as its error, a
 * success status that is not the pinned one being a protocol failure. Run and cancel end with one
 * reload of the jobs (also after a `notFound` or `conflict` refusal, which leaves the jobs held
 * stale) and stay `loading` until it settled. Each action has its own status and typed error; the
 * token goes only in the Bearer header; nothing is logged.
 *
 * Retry (W4b.2): the store keeps ONE pending command `{sessionId, message, command_id}` while a
 * run's outcome is unknown: a network failure, any 5xx, a 202 whose body is not JSON or not a valid
 * job of this session, or any other 2xx. The next run of the same session AND message (or swarm) reuses that
 * `command_id`, so the server returns the first job instead of starting a second. A definitive
 * answer (a valid 202, any 4xx, so a 409 `command_conflict` on a reuse surfaces as the typed
 * conflict), a different message, swarm (path or budget) or session, or `reset()` clears it; a superseded or reset call
 * keeps nothing. Two different runs never share a `command_id`. Every call supersedes the previous one
 * of its action, a load for another id (and `reset()`) drops every call in flight for the
 * previous one, and a superseded or aborted outcome is discarded: never an error, never written.
 */
export const useSessionJobsStore = defineStore('session-jobs', () => {
  const held = shallowRef<readonly Readonly<SessionJob>[]>(EMPTY);
  const loadLane = lane();
  const runLane = lane();
  const cancelLane = lane();
  let session: string | undefined;
  /** The run whose outcome is unknown, kept so a retry of the same message reuses its command id. */
  let pending:
    { sessionId: string; key: string; commandId: string } | undefined;

  /** Ends a run or cancel: the jobs are reloaded once it succeeded or was refused as stale, and the action is `ready` only once that reload settled. */
  async function finish(
    own: Lane,
    gen: number,
    settled: Settled,
    id: string,
    opts: JobsOptions,
  ): Promise<void> {
    if (settled === 'ready' || stale(settled)) await load(id, opts);
    if (settled === 'ready') own.ready(gen);
  }

  /** Posts `body` as application/json to the session's `route`, pinned to `want`, and ends through `finish`. */
  function post(
    own: Lane,
    id: string,
    route: string,
    body: object,
    want: number,
    opts: JobsOptions,
    land: (body: unknown) => void = () => {},
    settle: (settled: Settled) => void = () => {},
  ): Promise<void> {
    const gen = own.begin();
    return own
      .send(
        gen,
        `/sessions/${encodeURIComponent(id)}/${route}`,
        {
          method: 'POST',
          headers: headers(opts.token, true),
          body: JSON.stringify(body),
        },
        want,
        land,
      )
      .then((settled) => {
        settle(settled);
        return finish(own, gen, settled, id, opts);
      });
  }

  /** Loads the jobs of the session `id`, replacing them; the list is cleared when the id changes, which also drops every call in flight for the previous one. Resolves once this request has settled or been discarded; it never rejects. */
  function load(id: string, opts: JobsOptions = {}): Promise<void> {
    if (id !== session) {
      // A previous session's run or cancel in flight must not reload it back: only a session
      // change drops those lanes, never the first load a run or cancel itself triggers.
      if (session !== undefined) {
        runLane.clear();
        cancelLane.clear();
      }
      session = id;
      held.value = EMPTY;
    }
    const gen = loadLane.begin();
    return loadLane
      .send(
        gen,
        `/sessions/${encodeURIComponent(id)}/jobs`,
        { headers: headers(opts.token) },
        200,
        (body) => {
          held.value = listed(body, id);
        },
      )
      .then((settled) => {
        if (settled === 'ready') loadLane.ready(gen);
      });
  }

  /** Starts a durable run of the session `id` with an optional `message`, then reloads its jobs. Resolves once the run and that reload have settled or been discarded; it never rejects. */
  function run(
    id: string,
    { message, swarm }: RunInput = {},
    opts: JobsOptions = {},
  ): Promise<void> {
    const text = swarm ? '' : (message ?? '');
    // What identifies the command's payload: a retry of the same one reuses its command id.
    const key = swarm
      ? JSON.stringify([swarm.path, swarm.budget])
      : `m:${text}`;
    const retry =
      pending?.sessionId === id && pending.key === key ? pending : undefined;
    // A different session or message is a definitive change: the old command is forgotten.
    if (retry === undefined) pending = undefined;
    const commandId = retry?.commandId ?? crypto.randomUUID();
    const body: SessionJobRequest = { command_id: commandId };
    if (swarm) body.swarm = { path: swarm.path, budget: swarm.budget };
    else if (text) body.message = text;
    return post(
      runLane,
      id,
      'jobs',
      body,
      202,
      opts,
      (accepted) => {
        const next = job(accepted, id);
        // Held before the reload, so a failed reload still shows the accepted job (no duplicate run).
        if (session !== undefined && session !== id) return;
        session = id;
        held.value = Object.freeze([
          ...held.value.filter((item) => item.job_id !== next.job_id),
          next,
        ]);
      },
      (settled) => {
        // A superseded or reset call keeps nothing; a definitive answer (a valid 202 or a 4xx) clears.
        if (settled === 'discarded') return;
        const unknown =
          typeof settled === 'object' &&
          (settled.kind === 'network' ||
            settled.kind === 'protocol' ||
            settled.kind === 'server');
        pending = unknown ? { sessionId: id, key, commandId } : undefined;
      },
    );
  }

  /** Cancels the job `jobId` of the session `id`, then reloads its jobs. The session row cancel answers is not read: the reload is what the controls show. Resolves once the cancel and that reload have settled or been discarded; it never rejects. */
  function cancel(
    id: string,
    jobId: string,
    opts: JobsOptions = {},
  ): Promise<void> {
    return post(cancelLane, id, 'cancel', { job_id: jobId }, 200, opts);
  }

  /** Forgets the session: every call in flight is aborted and can no longer land, the jobs are dropped and each action returns to `idle`, so a revisit starts with no jobs. */
  function reset(): void {
    session = undefined;
    pending = undefined;
    held.value = EMPTY;
    loadLane.clear();
    runLane.clear();
    cancelLane.clear();
  }

  return {
    jobs: computed(() => held.value),
    active: computed(
      () => held.value.find((item) => item.state === 'accepted') ?? null,
    ),
    loadStatus: loadLane.status,
    loadError: loadLane.error,
    runStatus: runLane.status,
    runError: runLane.error,
    cancelStatus: cancelLane.status,
    cancelError: cancelLane.error,
    load,
    run,
    cancel,
    reset,
  };
});
