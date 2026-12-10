import { spawn, type ChildProcess } from 'node:child_process';
import { existsSync } from 'node:fs';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import {
  DUMMY_API_KEY,
  startFakeProvider,
  type FakeProvider,
  type FloodOptions,
  type Mode,
} from './fake-provider';

// TEST-ONLY. Starts the REAL built `flowstate serve` per test against the fake provider, with a
// fresh temporary database and working directory, and kills the binary and removes them on teardown.

/** The binary `make web-e2e` builds; FLOWSTATE_E2E_BIN overrides it. */
export const defaultBinary = resolve(
  import.meta.dirname,
  '../../../build/flowstate',
);

export interface Stack {
  /** http://127.0.0.1:<port> of the running binary. */
  readonly serverURL: string;
  readonly provider: FakeProvider;
  readonly dbPath: string;
  readonly pid: number;
  stop(): Promise<void>;
}

export interface LaunchOptions {
  mode: Mode;
  /** Defaults to FLOWSTATE_E2E_BIN or the make-built binary. A missing file fails the launch. */
  binary?: string;
  /** Sets FLOWSTATE_SERVE_TOKEN for the binary, so every API route but GET /ui/ wants `Authorization: Bearer <token>`. Unset leaves the API open. */
  serveToken?: string;
  /** In `flood` mode: how many single-character chunks one completion streams and how fast. */
  flood?: FloodOptions;
}

/** The ambient environment minus provider/FlowState/Anthropic settings (as e2eEnv in cmd/flowstate/cli_test.go). */
function isolatedEnv(
  baseURL: string,
  home: string,
  serveToken?: string,
): NodeJS.ProcessEnv {
  const env: NodeJS.ProcessEnv = {};
  for (const [k, v] of Object.entries(process.env)) {
    if (
      !/^(ZAI_|FLOWSTATE_|ANTHROPIC_)/.test(k) &&
      !/^(HTTPS?|ALL)_PROXY$/i.test(k)
    )
      env[k] = v;
  }
  return {
    ...env,
    HOME: home,
    ZAI_API_KEY: DUMMY_API_KEY,
    ZAI_BASE_URL: baseURL,
    ZAI_PLAN: 'coding',
    ZAI_CODING_ROUTE: 'openai',
    // Set after the FLOWSTATE_ strip above, so only an explicit option reaches the child.
    ...(serveToken === undefined ? {} : { FLOWSTATE_SERVE_TOKEN: serveToken }),
  };
}

const alive = (pid: number): boolean => {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
};

/** Waits for the `{"listen":"host:port"}` line the binary prints once it is serving. */
function listening(child: ChildProcess, timeoutMs: number): Promise<string> {
  return new Promise((resolveAddr, reject) => {
    let out = '';
    let err = '';
    const timer = setTimeout(
      () => done(new Error(`serve not listening after ${timeoutMs}ms: ${err}`)),
      timeoutMs,
    );
    const done = (e: Error | null, addr = ''): void => {
      clearTimeout(timer);
      if (e) reject(e);
      else resolveAddr(addr);
    };
    child.stderr?.on('data', (d: Buffer) => (err += d.toString()));
    child.stdout?.on('data', (d: Buffer) => {
      out += d.toString();
      const m = /"listen":"([^"]+)"/.exec(out);
      if (m?.[1]) done(null, m[1]);
    });
    child.once('exit', (code) =>
      done(new Error(`serve exited ${code} before listening: ${err}`)),
    );
    child.once('error', (e) => done(e));
  });
}

/** Launches the fake provider and the binary; any failure part-way tears down what was started. */
export async function launch(opts: LaunchOptions): Promise<Stack> {
  const binary = opts.binary ?? process.env.FLOWSTATE_E2E_BIN ?? defaultBinary;
  if (!existsSync(binary))
    throw new Error(
      `fixture config: flowstate binary not found at ${binary}; run make web-e2e`,
    );
  const provider = await startFakeProvider(opts.mode, opts.flood);
  const dir = await mkdtemp(join(tmpdir(), 'flowstate-web-e2e-'));
  const dbPath = join(dir, 'e2e.db');
  let child: ChildProcess | undefined;
  const stop = async (): Promise<void> => {
    if (child?.pid && alive(child.pid)) {
      const exited = new Promise<void>((r) => child?.once('exit', () => r()));
      child.kill('SIGKILL');
      await exited;
    }
    await provider.close();
    await rm(dir, { recursive: true, force: true });
  };
  try {
    child = spawn(binary, ['serve', '--addr', '127.0.0.1:0', '--db', dbPath], {
      cwd: dir,
      env: isolatedEnv(provider.baseURL, dir, opts.serveToken),
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    const addr = await listening(child, 20_000);
    const pid = child.pid;
    if (pid === undefined) throw new Error('serve has no pid');
    return { serverURL: `http://${addr}`, provider, dbPath, pid, stop };
  } catch (e) {
    await stop();
    throw e;
  }
}

/** Runs body against a fresh stack of the given mode (and optional serve token) and always stops it, pass or fail. */
export async function withStack<T>(
  mode: Mode,
  body: (stack: Stack) => Promise<T>,
  options: Omit<LaunchOptions, 'mode'> = {},
): Promise<T> {
  const stack = await launch({ ...options, mode });
  try {
    return await body(stack);
  } finally {
    await stack.stop();
  }
}

export { alive };
