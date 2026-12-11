import { defineStore } from 'pinia';
import { computed, ref, shallowRef } from 'vue';
import { bearer } from '../../api/bearer';
import type { SwarmValidate } from '../../contract/http';
import {
  SessionsHttpError,
  SessionsNetworkError,
  SessionsProtocolError,
  type SessionsError,
} from '../session/sessions';

/** What `validate` takes beyond the path: `token` is sent as `Authorization: Bearer` when set. */
export interface ValidateOptions {
  token?: string;
}

/** The status of the validation in the StateView vocabulary: `idle` from creation and after `reset`, `loading` while a request is in flight, `error` for a failed one, `ready` once a manifest is validated. */
export type ValidateStatus = 'idle' | 'loading' | 'error' | 'ready';

/** Every failure the store surfaces: the W4a.1 classes reused unchanged (a 400 usage is the invalid manifest); each carries its `kind`. */
export type ValidateError = SessionsError;

const isAbort = (cause: unknown): boolean =>
  (cause as { name?: unknown } | null | undefined)?.name === 'AbortError';

/** The failure behind a rejection: the store's own errors pass through, a body that is not JSON is a protocol failure, anything else a transport failure carrying the cause. */
function typed(cause: unknown): ValidateError {
  if (
    cause instanceof SessionsHttpError ||
    cause instanceof SessionsProtocolError
  )
    return cause;
  return cause instanceof SyntaxError
    ? new SessionsProtocolError('the validate answer is not JSON', { cause })
    : new SessionsNetworkError('the manifest could not be validated', {
        cause,
      });
}

/** A 200 body as the verdict, frozen: `valid` true and a string `name`. Anything else is a protocol failure. */
function verdict(body: unknown): Readonly<SwarmValidate> {
  const value = body as Partial<SwarmValidate> | null;
  if (
    typeof value !== 'object' ||
    value === null ||
    value.valid !== true ||
    typeof value.name !== 'string'
  )
    throw new SessionsProtocolError('the answer is not a manifest verdict');
  return Object.freeze({ name: value.name, valid: true });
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
 * The swarm validate store (W7b): `POST /swarm/validate {path}` as one call behind a status and a
 * typed error. `validate(path)` sends exactly `{path}`; a 200 is held as the validated `path` and
 * the manifest `name`, any other status only as its typed error (a 400 usage names an invalid
 * manifest). Each call supersedes the previous one: a superseded or aborted answer is discarded,
 * never an error, never written, so an answer for an earlier path cannot validate a later one.
 * `reset()` forgets the path and name, aborts the call in flight and returns to `idle`. The token
 * goes only in the Bearer header; nothing is logged. It never starts anything: validation only.
 */
export const useSwarmValidateStore = defineStore('swarm-validate', () => {
  const held = shallowRef<{ path: string; name: string } | null>(null);
  const status = ref<ValidateStatus>('idle');
  const error = shallowRef<ValidateError | undefined>(undefined);
  let generation = 0;
  let controller: AbortController | undefined;

  /** Returns the store to `idle`: nothing held, no error, a call in flight aborted so its answer is discarded. */
  function reset(): void {
    ++generation;
    controller?.abort();
    controller = undefined;
    held.value = null;
    error.value = undefined;
    status.value = 'idle';
  }

  /** Validates the manifest at `path` and holds the verdict. Resolves once this call has settled or been discarded; it never rejects. */
  async function validate(
    path: string,
    opts: ValidateOptions = {},
  ): Promise<void> {
    const gen = ++generation;
    controller?.abort();
    held.value = null;
    error.value = undefined;
    const ctl = new AbortController();
    controller = ctl;
    status.value = 'loading';
    try {
      const response = await fetch('/swarm/validate', {
        method: 'POST',
        signal: ctl.signal,
        headers: { 'Content-Type': 'application/json', ...bearer(opts.token) },
        body: JSON.stringify({ path }),
      });
      if (!response.ok) throw await httpError(response);
      const value = verdict(await response.json());
      if (gen !== generation) return;
      held.value = { path, name: value.name };
      status.value = 'ready';
    } catch (cause) {
      if (gen !== generation || isAbort(cause)) return;
      status.value = 'error';
      error.value = typed(cause);
    } finally {
      if (controller === ctl) controller = undefined;
    }
  }

  return {
    validatedPath: computed(() => held.value?.path ?? null),
    name: computed(() => held.value?.name ?? null),
    status,
    error,
    validate,
    reset,
  };
});
