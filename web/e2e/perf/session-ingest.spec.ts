import { readFile, mkdir, writeFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { expect, test } from '@playwright/test';
import { frameSampler, heapUsed } from '../fixture/cdp';
import { launch, type Stack } from '../fixture/launcher';

// Live ingest qualification (PLAN-WEB-001 W6a.2): one durable job against a fake provider that
// floods 100,000 single-character chunks at about 2,000 per second, each persisted by the engine as
// one `assistant.delta` event and followed live by the session page. HARD gates: the rendered
// timeline never exceeds LISTITEM_CAP rows, the heap grows under 10% between 10,000 delivered
// events and the end, the delivered seqs are strictly contiguous across one forced reconnect, and
// the last delivered seq equals the highest rendered `data-seq` and the API's last seq. Frame
// times and the rest are only REPORTED (D7). No real model call is made.

const FLOOD = { count: 100_000, perSecond: 2_000 };
const RECONNECT_AT = 50_000;
const HEAP_FIRST_AT = 10_000;
const SAMPLES = 20;
const FRAME_P95_MAX_MS = 29.2;
const FRAME_OVER50_MAX = 0;
const LISTITEM_CAP = 1_500;
const HEAP_GROWTH_LIMIT = 0.1;
const INGEST_TIMEOUT_MS = 240_000;
const REPORT_FILE = resolve(
  import.meta.dirname,
  '../../test-results/perf/report.json',
);

test.describe.configure({ mode: 'serial' });
test.setTimeout(300_000);

let stack: Stack;

test.beforeAll(async () => {
  stack = await launch({ mode: 'flood', flood: FLOOD });
});

test.afterAll(async () => {
  await stack.stop();
});

interface Tap {
  __count: number;
  __last: number;
  __first: number;
  __gaps: string[];
  __streamRequests: number;
  __dropStream: () => void;
}

/** The nearest-rank percentile of the values. */
function percentile(values: number[], p: number): number {
  const sorted = [...values].sort((a, b) => a - b);
  return sorted[Math.max(0, Math.ceil((p / 100) * sorted.length) - 1)] ?? NaN;
}

test('a 100k-event live ingest stays bounded, contiguous and exact', async ({
  page,
}) => {
  // The delivered-seq tap and the deterministic stream drop. It runs before any console script.
  // The tap keeps O(1) memory (count, first, last and the gap list), so it adds nothing to the heap
  // gate; storing every seq grew the heap by about 0.5 MB over 100,000 events.
  await page.addInitScript(() => {
    const w = window as unknown as Tap;
    w.__count = 0;
    w.__last = -1;
    w.__first = -1;
    w.__gaps = [];
    w.__streamRequests = 0;
    const original = window.fetch.bind(window);
    window.fetch = async (input, init) => {
      const url = new URL(
        input instanceof Request ? input.url : String(input),
        location.href,
      );
      const response = await original(input, init);
      if (!url.pathname.endsWith('/events/stream') || !response.body)
        return response;
      w.__streamRequests += 1;
      // The app reads the transform's readable side; the seqs are recorded here, before each chunk
      // is enqueued, so they are exactly what the app was given. `__dropStream` errors that side
      // with a TypeError, which the store classifies as a network failure and retries.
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
          for (const line of lines)
            if (line.startsWith('id:')) {
              const n = Number(line.slice(3).trim());
              if (w.__count === 0) w.__first = n;
              else if (n !== w.__last + 1) w.__gaps.push(`${w.__last}->${n}`);
              w.__last = n;
              w.__count += 1;
            }
          controller.enqueue(chunk);
        },
      });
      w.__dropStream = () => ctl?.error(new TypeError('forced drop'));
      response.body.pipeTo(forApp.writable).catch(() => undefined);
      return new Response(forApp.readable, response);
    };
  });
  const created = await fetch(`${stack.serverURL}/sessions`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ provider: 'z.ai', model: 'glm-5.3', task: 'flood' }),
  });
  expect(created.status).toBe(200);
  const sessionId = ((await created.json()) as { id: string }).id;
  const base = `${stack.serverURL}/sessions/${encodeURIComponent(sessionId)}`;

  await page.goto(`${stack.serverURL}/ui/sessions/${sessionId}`);
  await expect(
    page.getByRole('list', { name: 'Session events' }),
  ).toBeVisible();
  await expect
    .poll(() =>
      page.evaluate(() => (window as unknown as Tap).__streamRequests),
    )
    .toBeGreaterThanOrEqual(1);

  const delivered = (): Promise<number> =>
    page.evaluate(() => (window as unknown as Tap).__count);
  const rendered = (): Promise<number> =>
    page.locator('[role="listitem"][data-seq]').count();

  const frames = frameSampler(page);
  await frames.start();
  const startedAt = Date.now();
  const started = await fetch(`${base}/jobs`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ command_id: crypto.randomUUID() }),
  });
  expect(started.status).toBe(202);

  // One loop: the 20 DOM samples, the first heap reading, and the forced reconnect.
  const sampled: number[] = [];
  let heapAt10k = -1;
  const series: Record<number, number> = {};
  let reconnected = false;
  const deadline = startedAt + INGEST_TIMEOUT_MS;
  let count = 0;
  while (sampled.length < SAMPLES || heapAt10k < 0 || !reconnected) {
    if (Date.now() > deadline)
      throw new Error(
        `ingest stalled at ${count} delivered events after ${INGEST_TIMEOUT_MS} ms`,
      );
    count = await delivered();
    if (heapAt10k < 0 && count >= HEAP_FIRST_AT)
      heapAt10k = await heapUsed(page);
    for (const t of [25_000, 50_000, 75_000, 100_000])
      if (count >= t && !(t in series)) series[t] = await heapUsed(page);
    if (!reconnected && count >= RECONNECT_AT) {
      await page.evaluate(() => (window as unknown as Tap).__dropStream());
      reconnected = true;
    }
    if (sampled.length < SAMPLES && count >= (sampled.length + 1) * 4_500)
      sampled.push(await rendered());
    await page.waitForTimeout(50);
  }

  // The job is over once no job of the session is accepted any more.
  await expect
    .poll(
      async () => {
        const jobs = (await (await fetch(`${base}/jobs`)).json()) as {
          state: string;
        }[];
        return jobs.length > 0 && jobs.every((j) => j.state !== 'accepted');
      },
      { timeout: Math.max(1_000, deadline - Date.now()), intervals: [500] },
    )
    .toBe(true);
  const durationMs = Date.now() - startedAt;

  // Let the stream deliver the log's tail, then idle 2 s before the final heap reading.
  const apiLast = await (async (): Promise<number> => {
    const items = (await (await fetch(`${base}/events?after=-1`)).json()) as {
      seq: number;
    }[];
    return Math.max(...items.map((e) => e.seq));
  })();
  await expect
    .poll(() => page.evaluate(() => (window as unknown as Tap).__last), {
      timeout: 30_000,
    })
    .toBe(apiLast);
  await page.waitForTimeout(2_000);
  const frameDeltas = await frames.stop();
  const heapAtEnd = await heapUsed(page);

  const tap = await page.evaluate(() => {
    const w = window as unknown as Tap;
    return { count: w.__count, last: w.__last, gaps: w.__gaps };
  });
  const streamRequests = await page.evaluate(
    () => (window as unknown as Tap).__streamRequests,
  );
  const topRendered = await page.$$eval('[role="listitem"][data-seq]', (rows) =>
    Math.max(...rows.map((r) => Number(r.getAttribute('data-seq')))),
  );

  const events = tap.count;
  const frameP95 = percentile(frameDeltas, 95);
  const framesOver50ms = frameDeltas.filter((d) => d > 50).length;
  const report = JSON.parse(
    await readFile(REPORT_FILE, 'utf8').catch(() => '{}'),
  ) as Record<string, unknown>;
  report.ingest = {
    events,
    durationMs,
    rate: events / (durationMs / 1000),
    frame: {
      p50: percentile(frameDeltas, 50),
      p95: frameP95,
      max: Math.max(...frameDeltas),
    },
    framesOver50ms,
    heapAt10k,
    series,
    heapAtEnd,
    streamRequests,
  };
  report.gates = {
    ...(report.gates as Record<string, unknown> | undefined),
    frame: {
      p95_threshold: FRAME_P95_MAX_MS,
      over50_max: FRAME_OVER50_MAX,
      p95: frameP95,
      over50: framesOver50ms,
      pass: frameP95 <= FRAME_P95_MAX_MS && framesOver50ms <= FRAME_OVER50_MAX,
    },
  };
  await mkdir(resolve(REPORT_FILE, '..'), { recursive: true });
  await writeFile(REPORT_FILE, `${JSON.stringify(report, null, 2)}\n`);

  // Hard frame gates (W6a.6), asserted after the report is written.
  expect(frameP95).toBeLessThanOrEqual(FRAME_P95_MAX_MS);
  expect(framesOver50ms).toBe(FRAME_OVER50_MAX);
  expect(reconnected).toBe(true);
  expect(streamRequests).toBeGreaterThanOrEqual(2);
  expect(sampled).toHaveLength(SAMPLES);
  for (const n of sampled) expect(n).toBeLessThanOrEqual(LISTITEM_CAP);
  expect(heapAtEnd).toBeLessThan(heapAt10k * (1 + HEAP_GROWTH_LIMIT));

  expect(tap.gaps.slice(0, 5)).toEqual([]);
  expect(tap.last).toBe(apiLast);
  expect(topRendered).toBe(apiLast);
  expect(events).toBeGreaterThanOrEqual(FLOOD.count);
  expect(stack.provider.forbiddenCalls()).toBe(0);
});
