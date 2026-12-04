import { describe, expect, it, vi } from 'vitest';

import {
  parseSseStream,
  SseProtocolError,
  SseServerError,
  type SseFrame,
} from './sse';

const ev = (seq: number): string =>
  `id: ${seq}\ndata: ${JSON.stringify({
    session_id: 's',
    seq,
    created_at_utc: '2026-01-01T00:00:00Z',
    actor: 'a',
    type: 't',
    payload: {},
    payload_sha256: 'x',
  })}\n\n`;
const terminal = 'data: {"session_id":"s","status":"completed"}\n\n';
const errorFrame = 'data: {"code":"session_busy","message":"busy"}\n\n';

const bytes = (s: string): Uint8Array => new TextEncoder().encode(s);

/** A stream that emits the byte slices, then stays open (or errors) so cancel is observable. */
function fixture(
  chunks: Uint8Array[],
  tail: 'close' | 'open' | Error = 'close',
) {
  const cancel = vi.fn();
  const body = new ReadableStream<Uint8Array>({
    start(c) {
      chunks.forEach((x) => c.enqueue(x));
      if (tail === 'close') c.close();
      else if (tail instanceof Error) c.error(tail);
    },
    cancel,
  });
  return { body, cancel };
}

/** Splits the text's bytes at the given offsets. */
function splitAt(text: string, cuts: number[]): Uint8Array[] {
  const all = bytes(text);
  const edges = [0, ...cuts, all.length];
  return edges.slice(0, -1).map((s, i) => all.slice(s, edges[i + 1]));
}

async function collect(frames: AsyncIterable<SseFrame>): Promise<SseFrame[]> {
  const out: SseFrame[] = [];
  for await (const f of frames) out.push(f);
  return out;
}

/** A reader whose read() rejects, to observe cancel on a failed read. */
function rejectingBody() {
  const cancel = vi.fn().mockResolvedValue(undefined);
  const releaseLock = vi.fn();
  const body = {
    getReader: () => ({
      read: () => Promise.reject(new Error('network drop')),
      cancel,
      releaseLock,
    }),
  } as unknown as ReadableStream<Uint8Array>;
  return { body, cancel, releaseLock };
}

describe('sse parser', () => {
  describe('Given event frames chunked at arbitrary byte boundaries', () => {
    const text = ev(0) + ev(1) + ev(2);
    const cuts = [3, 10, 25, 60, 61, 130, text.length - 2];

    it('yields the events in seq order exactly once', async () => {
      const { frames } = parseSseStream(fixture(splitAt(text, cuts)).body);
      const got = (await collect(frames)).map((f) =>
        f.kind === 'event' ? f.id : -1,
      );
      expect(got).toEqual([0, 1, 2]);
    });

    it('yields the same events when every byte is its own chunk', async () => {
      const { frames } = parseSseStream(
        fixture(splitAt(text, [...Array(text.length).keys()].slice(1))).body,
      );
      expect((await collect(frames)).length).toBe(3);
    });
  });

  describe('Given a multi-line data field', () => {
    it('joins the data lines before parsing', async () => {
      const json =
        '{"session_id":"s","seq":0,"created_at_utc":"t","actor":"a","type":"t",\n"payload":{},"payload_sha256":"x"}';
      const text = `id: 0\ndata: ${json.split('\n')[0]}\ndata: ${json.split('\n')[1]}\n\n`;
      const frames = await collect(
        parseSseStream(fixture([bytes(text)]).body).frames,
      );
      expect(frames[0]).toMatchObject({ kind: 'event', id: 0 });
    });
  });

  describe('Given a keep-alive comment', () => {
    it('yields one keepalive tick and no event', async () => {
      const frames = await collect(
        parseSseStream(fixture([bytes(': keep-alive\n\n')]).body).frames,
      );
      expect(frames).toEqual([{ kind: 'keepalive' }]);
    });
  });

  describe('Given a terminal frame followed by more bytes', () => {
    it('yields the terminal frame carrying its status', async () => {
      const frames = await collect(
        parseSseStream(fixture([bytes(terminal + ev(1))]).body).frames,
      );
      expect(frames).toEqual([{ kind: 'terminal', status: 'completed' }]);
    });

    it('ends iteration after it with no further yields', async () => {
      const frames = await collect(
        parseSseStream(fixture([bytes(ev(0) + terminal + ev(1))]).body).frames,
      );
      expect(frames.map((f) => f.kind)).toEqual(['event', 'terminal']);
    });
  });

  describe('Given a terminal frame whose status is not a string', () => {
    it('throws a protocol error instead of yielding it', async () => {
      const { frames } = parseSseStream(
        fixture([bytes('data: {"session_id":"s","status":5}\n\n')]).body,
      );
      await expect(collect(frames)).rejects.toBeInstanceOf(SseProtocolError);
    });
  });

  describe('Given an error frame', () => {
    it('throws a typed error carrying the fixture code', async () => {
      const { frames } = parseSseStream(fixture([bytes(errorFrame)]).body);
      await expect(collect(frames)).rejects.toMatchObject({
        name: 'SseServerError',
        code: 'session_busy',
      });
    });

    it('throws an SseServerError instance', async () => {
      const { frames } = parseSseStream(fixture([bytes(errorFrame)]).body);
      await expect(collect(frames)).rejects.toBeInstanceOf(SseServerError);
    });
  });

  describe('Given a stream truncated mid-frame', () => {
    it('throws an EOF-mid-frame error', async () => {
      const { frames } = parseSseStream(
        fixture([bytes(ev(0).slice(0, -2))]).body,
      );
      await expect(collect(frames)).rejects.toThrow('stream ended mid-frame');
    });
  });

  describe('Given an event frame with non-JSON data', () => {
    it('throws rather than skipping it', async () => {
      const { frames } = parseSseStream(
        fixture([bytes('id: 0\ndata: nope\n\n')]).body,
      );
      await expect(collect(frames)).rejects.toBeInstanceOf(SseProtocolError);
    });
  });

  describe('Given an event frame whose JSON lacks the event shape', () => {
    it('throws rather than yielding it', async () => {
      const { frames } = parseSseStream(
        fixture([bytes('id: 0\ndata: {"seq":0}\n\n')]).body,
      );
      await expect(collect(frames)).rejects.toThrow('event shape');
    });
  });

  describe('Given delivered events', () => {
    it('exposes the highest delivered seq as the last id', async () => {
      const s = parseSseStream(
        fixture([bytes(ev(0) + ev(1) + ev(2) + terminal)]).body,
      );
      await collect(s.frames);
      expect(s.lastId()).toBe(2);
    });

    it('has no last id before any event', () => {
      expect(parseSseStream(fixture([]).body).lastId()).toBeUndefined();
    });
  });

  describe('Given a read that rejects mid-stream', () => {
    it('propagates the rejection', async () => {
      const { frames } = parseSseStream(rejectingBody().body);
      await expect(collect(frames)).rejects.toThrow('network drop');
    });

    it('cancels the reader', async () => {
      const f = rejectingBody();
      await collect(parseSseStream(f.body).frames).catch(() => undefined);
      expect(f.cancel).toHaveBeenCalledTimes(1);
    });

    it('releases the lock', async () => {
      const f = rejectingBody();
      await collect(parseSseStream(f.body).frames).catch(() => undefined);
      expect(f.releaseLock).toHaveBeenCalledTimes(1);
    });
  });

  describe('Given the caller aborts mid-stream', () => {
    it('cancels the underlying stream and ends quietly', async () => {
      const f = fixture([bytes(ev(0))], 'open');
      const ctl = new AbortController();
      const got: SseFrame[] = [];
      for await (const fr of parseSseStream(f.body, ctl.signal).frames) {
        got.push(fr);
        ctl.abort();
      }
      expect(f.cancel).toHaveBeenCalled();
    });

    it('yields nothing further after the abort', async () => {
      const f = fixture([bytes(ev(0) + ev(1))], 'open');
      const ctl = new AbortController();
      const got: SseFrame[] = [];
      for await (const fr of parseSseStream(f.body, ctl.signal).frames) {
        got.push(fr);
        ctl.abort();
      }
      expect(got.length).toBe(1);
    });

    it('resolves quietly when an error frame is buffered after the abort', async () => {
      const f = fixture([bytes(ev(0) + errorFrame)], 'open');
      const ctl = new AbortController();
      const run = async (): Promise<void> => {
        for await (const fr of parseSseStream(f.body, ctl.signal).frames) {
          void fr;
          ctl.abort();
        }
      };
      await expect(run()).resolves.toBeUndefined();
    });
  });

  describe('Given a stream that is already aborted', () => {
    it('cancels the stream without reading', async () => {
      const f = fixture([bytes(ev(0))], 'open');
      await collect(parseSseStream(f.body, AbortSignal.abort()).frames);
      expect(f.cancel).toHaveBeenCalled();
    });
  });

  describe('Given the stream is still open at a terminal frame', () => {
    it('cancels the underlying stream', async () => {
      const f = fixture([bytes(ev(0) + terminal)], 'open');
      await collect(parseSseStream(f.body).frames);
      expect(f.cancel).toHaveBeenCalled();
    });
  });

  describe('Given the stream is still open at an error frame', () => {
    it('cancels the underlying stream', async () => {
      const f = fixture([bytes(errorFrame)], 'open');
      await collect(parseSseStream(f.body).frames).catch(() => undefined);
      expect(f.cancel).toHaveBeenCalled();
    });
  });

  describe('Given the stream is still open at a protocol error', () => {
    it('cancels the underlying stream', async () => {
      const f = fixture([bytes('id: 0\ndata: nope\n\n')], 'open');
      await collect(parseSseStream(f.body).frames).catch(() => undefined);
      expect(f.cancel).toHaveBeenCalled();
    });
  });

  describe('Given the consumer stops early', () => {
    it('cancels the underlying stream', async () => {
      const f = fixture([bytes(ev(0) + ev(1))], 'open');
      for await (const fr of parseSseStream(f.body).frames) {
        void fr;
        break;
      }
      expect(f.cancel).toHaveBeenCalled();
    });
  });

  describe('Given a finished parse', () => {
    it('releases the reader lock so the body can be re-locked', async () => {
      const f = fixture([bytes(terminal)], 'open');
      await collect(parseSseStream(f.body).frames);
      expect(f.body.locked).toBe(false);
    });
  });
});
