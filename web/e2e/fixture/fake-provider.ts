import { createServer, type IncomingMessage, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';

// TEST-ONLY. A local stand-in for the z.ai OpenAI-compatible coding endpoint. The built binary
// reaches it only through the ZAI_BASE_URL environment variable it already reads in production
// (internal/provider/zai/zai.go); nothing under internal/ or cmd/ imports or registers this file.

/** The dummy credential the launcher gives the binary; any other bearer token is a forbidden call. */
export const DUMMY_API_KEY = 'e2e-dummy-key';

/** The one path the coding route posts to under ZAI_BASE_URL. */
export const COMPLETIONS_PATH = '/chat/completions';

/** The fixed failure the provider returns in failure mode: HTTP status and error code. */
export const FAILURE = {
  status: 502,
  code: '502',
  message: 'fixture provider down',
} as const;

/**
 * The fixed, ordered reply of a successful turn: three content deltas, then a finish chunk that
 * carries usage, then the [DONE] terminator. The coding route requires both finish and [DONE].
 * The binary registers no tools under `serve`, so the fixture carries no tool call.
 */
export const REPLY_DELTAS = ['Hello', ' from', ' the fixture'] as const;
export const REPLY_TEXT = REPLY_DELTAS.join('');

export type Mode = 'success' | 'failure';

export interface FakeProvider {
  /** The value for ZAI_BASE_URL: loopback only. */
  readonly baseURL: string;
  /** Every request received, whatever it was. */
  readonly requests: () => number;
  /** Requests that were not an authorised POST of the completions path: must stay zero. */
  readonly forbiddenCalls: () => number;
  close(): Promise<void>;
}

const chunk = (
  delta: Record<string, unknown>,
  finish: string | null,
  usage?: unknown,
): string =>
  `data: ${JSON.stringify({ choices: [{ index: 0, delta, finish_reason: finish }], ...(usage ? { usage } : {}) })}\n\n`;

const drain = (req: IncomingMessage): Promise<void> =>
  new Promise((resolve) => {
    req.on('data', () => undefined);
    req.on('end', resolve);
    req.on('error', resolve);
  });

/** Starts the fake bound to 127.0.0.1 only, on an OS-chosen port. */
export async function startFakeProvider(mode: Mode): Promise<FakeProvider> {
  let total = 0;
  let forbidden = 0;
  const server: Server = createServer((req, res) => {
    total += 1;
    const authorised = req.headers.authorization === `Bearer ${DUMMY_API_KEY}`;
    if (req.method !== 'POST' || req.url !== COMPLETIONS_PATH || !authorised) {
      forbidden += 1;
      res.writeHead(403, { 'Content-Type': 'application/json' });
      res.end(
        JSON.stringify({
          error: { code: '403', message: 'forbidden fixture call' },
        }),
      );
      return;
    }
    void drain(req).then(() => {
      if (mode === 'failure') {
        res.writeHead(FAILURE.status, { 'Content-Type': 'application/json' });
        res.end(
          JSON.stringify({
            error: { code: FAILURE.code, message: FAILURE.message },
          }),
        );
        return;
      }
      res.writeHead(200, { 'Content-Type': 'text/event-stream' });
      for (const text of REPLY_DELTAS)
        res.write(chunk({ content: text }, null));
      res.write(
        chunk({}, 'stop', {
          prompt_tokens: 7,
          completion_tokens: 5,
          total_tokens: 12,
        }),
      );
      res.end('data: [DONE]\n\n');
    });
  });
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', resolve);
  });
  const { port } = server.address() as AddressInfo;
  return {
    baseURL: `http://127.0.0.1:${port}`,
    requests: () => total,
    forbiddenCalls: () => forbidden,
    close: () =>
      new Promise<void>((resolve) => {
        server.closeAllConnections();
        server.close(() => resolve());
      }),
  };
}
