import type { ApiError, SessionEvents } from '../contract/http';

/** One session event as the server writes it in an `id:`-bearing frame. */
export type SessionEvent = SessionEvents[number];

/** The terminal frame `data: {session_id,status}`; the schema has no key for it. */
export type TerminalFrame = { session_id: string; status: string };

/** What the parser yields. The terminal frame is yielded, then ends iteration; the error frame throws. */
export type SseFrame =
  | { kind: 'event'; id: number; event: SessionEvent }
  | { kind: 'keepalive' }
  | { kind: 'terminal'; status: string };

/** The server's final error frame `{code,message}`, thrown with its code intact. */
export class SseServerError extends Error {
  readonly code: ApiError['code'];

  constructor(frame: ApiError) {
    super(frame.message);
    this.name = 'SseServerError';
    this.code = frame.code;
  }
}

/** The stream broke the framing contract: EOF mid-frame, bad JSON or an unknown frame shape. */
export class SseProtocolError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'SseProtocolError';
  }
}

/** One parsed connection: `frames` is single-use; `lastId()` is the resume cursor (undefined before any event). */
export type SseStream = {
  frames: AsyncGenerator<SseFrame, void, undefined>;
  lastId: () => number | undefined;
};

type Raw = {
  id: string | undefined;
  data: string | undefined;
  comment: boolean;
};

function readFrame(text: string): Raw {
  const raw: Raw = { id: undefined, data: undefined, comment: false };
  const data: string[] = [];
  for (const line of text.split('\n')) {
    if (line.startsWith(':')) raw.comment = true;
    else if (line.startsWith('id:')) raw.id = line.slice(3).trim();
    else if (line.startsWith('data:'))
      data.push(line.slice(5).replace(/^ /, ''));
  }
  if (data.length > 0) raw.data = data.join('\n');
  return raw;
}

function parseJson(text: string, what: string): Record<string, unknown> {
  let value: unknown;
  try {
    value = JSON.parse(text);
  } catch {
    throw new SseProtocolError(`${what}: data is not valid JSON`);
  }
  if (typeof value !== 'object' || value === null || Array.isArray(value)) {
    throw new SseProtocolError(`${what}: data is not a JSON object`);
  }
  return value as Record<string, unknown>;
}

function toEvent(raw: Raw): { id: number; event: SessionEvent } {
  const id = Number(raw.id);
  if (!Number.isInteger(id) || id < 0)
    throw new SseProtocolError(`event frame: bad id "${raw.id}"`);
  if (raw.data === undefined)
    throw new SseProtocolError('event frame: no data');
  const e = parseJson(raw.data, 'event frame');
  const shaped =
    typeof e.session_id === 'string' &&
    typeof e.seq === 'number' &&
    typeof e.created_at_utc === 'string' &&
    typeof e.actor === 'string' &&
    typeof e.type === 'string' &&
    typeof e.payload_sha256 === 'string' &&
    typeof e.payload === 'object' &&
    e.payload !== null;
  if (!shaped)
    throw new SseProtocolError('event frame: data is not the event shape');
  return { id, event: e as unknown as SessionEvent };
}

/**
 * Parses one already-opened SSE body (the caller fetched it and checked response.ok).
 * It never fetches, reconnects or authenticates. The reader is cancelled and its lock
 * released in a finally on every exit: terminal frame, thrown error, read rejection,
 * abort and early consumer return. An abort ends the iteration quietly.
 */
export function parseSseStream(
  body: ReadableStream<Uint8Array>,
  signal?: AbortSignal,
): SseStream {
  let last: number | undefined;
  async function* run(): AsyncGenerator<SseFrame, void, undefined> {
    const reader = body.getReader();
    const onAbort = (): void => {
      reader.cancel().catch(() => undefined);
    };
    signal?.addEventListener('abort', onAbort);
    try {
      if (signal?.aborted) return;
      const decoder = new TextDecoder();
      let buffer = '';
      for (;;) {
        const { done, value } = await reader.read();
        if (signal?.aborted) return;
        buffer += done
          ? decoder.decode()
          : decoder.decode(value, { stream: true });
        buffer = buffer.replace(/\r\n/g, '\n');
        for (
          let at = buffer.indexOf('\n\n');
          at >= 0;
          at = buffer.indexOf('\n\n')
        ) {
          if (signal?.aborted) return;
          const raw = readFrame(buffer.slice(0, at));
          buffer = buffer.slice(at + 2);
          if (raw.id !== undefined) {
            const { id, event } = toEvent(raw);
            last = id;
            yield { kind: 'event', id, event };
          } else if (raw.data === undefined) {
            if (raw.comment) yield { kind: 'keepalive' };
          } else {
            const frame = parseJson(raw.data, 'frame');
            if ('code' in frame)
              throw new SseServerError(frame as unknown as ApiError);
            if ('status' in frame) {
              const { status } = frame as unknown as TerminalFrame;
              if (typeof status !== 'string')
                throw new SseProtocolError(
                  'terminal frame: status is not a string',
                );
              yield { kind: 'terminal', status };
              return;
            }
            throw new SseProtocolError(
              'frame: neither event, terminal nor error',
            );
          }
        }
        if (done) {
          if (buffer.trim() !== '')
            throw new SseProtocolError('stream ended mid-frame');
          return;
        }
      }
    } finally {
      signal?.removeEventListener('abort', onAbort);
      await reader.cancel().catch(() => undefined);
      reader.releaseLock();
    }
  }
  return { frames: run(), lastId: () => last };
}
