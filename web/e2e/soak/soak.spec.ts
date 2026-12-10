import { mkdir, writeFile } from 'node:fs/promises';
import { arch, platform, release } from 'node:os';
import { resolve } from 'node:path';
import { expect, test, type CDPSession, type Page } from '@playwright/test';
import { detachedNodes } from '../fixture/cdp';
import { launch, type Stack } from '../fixture/launcher';

// Nightly soak (PLAN-WEB-001 W6a.7): one real binary in flood mode (500 events per second, 5,000
// per job); the console is driven for SOAK_MINUTES (default 60, at least 2) by in-app navigation
// only, one fresh session per cycle. The bounds are memory and count bounds, not timings: the
// least-squares slope of the per-minute heap, the last reading against the reference reading, and
// the detached DOM nodes. No real model call is made.

const FLOOD = { count: 5_000, perSecond: 500 };
const MINUTES = Math.max(2, Number(process.env.SOAK_MINUTES ?? '60') || 60);
const MINUTE_MS = 60_000;
const LONG_RUN_MINUTES = 12;
const WARMUP_LONG = 10;
const WARMUP_SHORT = 1;
const SLOPE_LIMIT = 0.01;
const LAST_LIMIT = 0.15;
const DETACHED_LIMIT = 5;
const SEED_SESSIONS = 60;
const WARM_CYCLES = 70;
const DROP_EVERY = 10;
const JOB_TIMEOUT_MS = 60_000;
const REPORT_FILE = resolve(
  import.meta.dirname,
  '../../test-results/soak/report.json',
);

// The run is the measured minutes plus seeding and the warm-up cycles (about 12 minutes on CI);
// 20 minutes of slack keeps a full run well inside the project and workflow bounds.
test.setTimeout((MINUTES + 20) * MINUTE_MS);

let stack: Stack;

test.beforeAll(async () => {
  stack = await launch({ mode: 'flood', flood: FLOOD });
});

test.afterAll(async () => {
  await stack.stop();
});

interface Tap {
  __count: number;
  __dropStream: () => void;
}

/** The least-squares slope of y over x. */
function slope(xs: number[], ys: number[]): number {
  const n = xs.length;
  if (n < 2) return 0;
  const mx = xs.reduce((a, b) => a + b, 0) / n;
  const my = ys.reduce((a, b) => a + b, 0) / n;
  let num = 0;
  let den = 0;
  for (let i = 0; i < n; i += 1) {
    num += ((xs[i] ?? 0) - mx) * ((ys[i] ?? 0) - my);
    den += ((xs[i] ?? 0) - mx) ** 2;
  }
  return den === 0 ? 0 : num / den;
}

/** Counts the delivered event lines and keeps a handle to drop the live stream; O(1) memory. */
async function installTap(page: Page): Promise<void> {
  await page.addInitScript(() => {
    const w = window as unknown as Tap;
    w.__count = 0;
    const original = window.fetch.bind(window);
    window.fetch = async (input, init) => {
      const url = new URL(
        input instanceof Request ? input.url : String(input),
        location.href,
      );
      const response = await original(input, init);
      if (!url.pathname.endsWith('/events/stream') || !response.body)
        return response;
      const decoder = new TextDecoder();
      let carry = '';
      let ctl: TransformStreamDefaultController<Uint8Array> | undefined;
      const forApp = new TransformStream<Uint8Array, Uint8Array>({
        start(controller) {
          ctl = controller;
        },
        transform(chunk, controller) {
          const lines = (carry + decoder.decode(chunk, { stream: true })).split(
            '\n',
          );
          carry = lines.pop() ?? '';
          for (const line of lines) if (line.startsWith('id:')) w.__count += 1;
          controller.enqueue(chunk);
        },
      });
      w.__dropStream = () => ctl?.error(new TypeError('forced drop'));
      response.body.pipeTo(forApp.writable).catch(() => undefined);
      return new Response(forApp.readable, response);
    };
  });
}

/** Collects garbage twice, then reads the used JS heap over one session kept for the whole run. */
async function heapReading(cdp: CDPSession): Promise<number> {
  await cdp.send('HeapProfiler.collectGarbage');
  await cdp.send('HeapProfiler.collectGarbage');
  return (await cdp.send('Runtime.getHeapUsage')).usedSize;
}

/** One cycle: list, New session, create form, session page, Run, watch the job end, back to the list. */
async function cycle(page: Page, n: number): Promise<void> {
  await page
    .getByRole('link', { name: 'New session', exact: true })
    .first()
    .click();
  await page.getByLabel('Provider', { exact: true }).fill('z.ai');
  await page.getByLabel('Model', { exact: true }).fill('glm-5.3');
  await page.getByLabel('Task', { exact: true }).fill('soak');
  await page.getByRole('button', { name: 'Create session' }).click();
  await page.waitForURL(/\/ui\/sessions\/(?!new$)[^/]+$/);
  const id = decodeURIComponent(
    new URL(page.url()).pathname.split('/').pop() ?? '',
  );
  await expect(
    page.getByRole('list', { name: 'Session events' }),
  ).toBeVisible();
  await page.getByRole('button', { name: 'Run', exact: true }).click();
  if (n % DROP_EVERY === 0) {
    await page.waitForTimeout(2_000);
    await page.evaluate(() => (window as unknown as Tap).__dropStream());
  }
  const jobsURL = `${stack.serverURL}/sessions/${encodeURIComponent(id)}/jobs`;
  await expect
    .poll(
      async () => {
        const jobs = (await (await fetch(jobsURL)).json()) as {
          state: string;
        }[];
        return jobs.length > 0 && jobs.every((j) => j.state !== 'accepted');
      },
      { timeout: JOB_TIMEOUT_MS, intervals: [500] },
    )
    .toBe(true);
  await page.getByRole('link', { name: 'Sessions', exact: true }).click();
  await expect(
    page.getByRole('link', { name: 'New session', exact: true }).first(),
  ).toBeVisible();
}

test(`the console stays bounded over a ${MINUTES}-minute soak`, async ({
  page,
}) => {
  // Seed past one list page (50 rows) so every cycle sees the same full first page; otherwise the
  // list grows by a row per cycle and the heap rises for reasons that are not leaks.
  for (let i = 0; i < SEED_SESSIONS; i += 1) {
    const seeded = await fetch(`${stack.serverURL}/sessions`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        provider: 'z.ai',
        model: 'glm-5.3',
        task: 'seed',
      }),
    });
    expect(seeded.status).toBe(200);
  }
  await installTap(page);
  await page.goto(`${stack.serverURL}/ui/sessions`);
  await expect(
    page.getByRole('link', { name: 'New session', exact: true }).first(),
  ).toBeVisible();

  // Warm-up cycles outside the measured series: JIT, caches and the router settle first.
  for (let i = 1; i <= WARM_CYCLES; i += 1) await cycle(page, i);
  const cdp = await page.context().newCDPSession(page);
  await cdp.send('HeapProfiler.enable');
  const heap: number[] = [];
  const startedAt = Date.now();
  let cycles = 0;
  while (heap.length < MINUTES) {
    cycles += 1;
    await cycle(page, cycles);
    if (Date.now() - startedAt >= (heap.length + 1) * MINUTE_MS)
      heap.push(await heapReading(cdp));
  }
  const events = await page.evaluate(() => (window as unknown as Tap).__count);
  const detached = await detachedNodes(page);

  const long = MINUTES >= LONG_RUN_MINUTES;
  const warmup = long ? WARMUP_LONG : WARMUP_SHORT;
  const first = heap[0] ?? NaN;
  const tail = heap.slice(warmup);
  const perMinute = slope(
    tail.map((_, i) => warmup + i + 1),
    tail,
  );
  const growthPer10Min = (perMinute * 10) / first;
  const reference = heap[warmup - 1] ?? NaN;
  const last = heap[heap.length - 1] ?? NaN;
  const lastDrift = Math.abs(last - reference) / reference;

  const report = {
    series: heap,
    minutes: MINUTES,
    slopeBytesPerMinute: perMinute,
    growthPer10MinFraction: growthPer10Min,
    slopeLimit: SLOPE_LIMIT,
    reference,
    last,
    lastDrift,
    lastLimit: LAST_LIMIT,
    cycles,
    events,
    detached: detached.count,
    detachedTop: Object.entries(detached.byName)
      .sort((a, b) => b[1] - a[1])
      .slice(0, 10),
    detachedLimit: DETACHED_LIMIT,
    environment: {
      node: process.version,
      os: `${platform()} ${release()} ${arch()}`,
      flood: FLOOD,
      browser: page.context().browser()?.version() ?? 'unknown',
    },
  };
  await mkdir(resolve(REPORT_FILE, '..'), { recursive: true });
  await writeFile(REPORT_FILE, `${JSON.stringify(report, null, 2)}\n`);

  expect(heap).toHaveLength(MINUTES);
  expect(growthPer10Min).toBeLessThanOrEqual(SLOPE_LIMIT);
  expect(lastDrift).toBeLessThanOrEqual(LAST_LIMIT);
  expect(
    detached.count,
    JSON.stringify(Object.entries(detached.byName).slice(0, 10)),
  ).toBeLessThanOrEqual(DETACHED_LIMIT);
  expect(stack.provider.forbiddenCalls()).toBe(0);
});
