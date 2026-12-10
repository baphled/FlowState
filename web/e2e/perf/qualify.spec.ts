import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { mkdir, writeFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import {
  CPU_RATE,
  SLOW_4G_LIGHTHOUSE,
  detachedNodes,
  domCounters,
  type DetachedNodes,
  streamTracker,
  throttle,
} from '../fixture/cdp';
import { launch, type Stack } from '../fixture/launcher';

// Real-browser qualification (PLAN-WEB-001 W6a.1): one real binary, one never-run session whose
// event stream stays open. Two count gates are HARD (no stream left open after leaving the session
// page; no DOM node or listener growth over route cycles) and the cold-load timings are only
// REPORTED, except CLS p95 which is a hard gate at 0.05 (W6a.4; D7 baseline). No model call is
// made, so the fake provider's counters must stay at zero.

const COLD_SAMPLES = 30;
const CLS_THRESHOLD = 0.05;
const DCL_WARN_MS = 2275;
const WARM_CYCLES = 2;
const MEASURED_CYCLES = 50;
const POLL = { timeout: 10_000 };
const REPORT_DIR = resolve(import.meta.dirname, '../../test-results/perf');

test.describe.configure({ mode: 'serial' });

let stack: Stack;
let sessionId = '';
let detached: DetachedNodes | undefined;

test.beforeAll(async () => {
  stack = await launch({ mode: 'success' });
  // Created through the API and never run, so the session stays non-terminal and its follow
  // stream stays open for as long as the page holds it.
  const created = await fetch(`${stack.serverURL}/sessions`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ provider: 'z.ai', model: 'glm-5.3', task: 'greet' }),
  });
  expect(created.status).toBe(200);
  sessionId = ((await created.json()) as { id: string }).id;
});

test.afterAll(async () => {
  await stack.stop();
});

/** Activates the header's Sessions link: an in-app route change, never a document unload. */
async function toList(page: Page): Promise<void> {
  await page.getByRole('link', { name: 'Sessions', exact: true }).click();
  await expect(page.locator(`a[href$="/sessions/${sessionId}"]`)).toBeVisible();
}

/** Activates the session's row link on the list: an in-app route change to its page. */
async function toSession(page: Page): Promise<void> {
  await page.locator(`a[href$="/sessions/${sessionId}"]`).click();
  await expect(page.locator('dl')).toBeVisible();
}

test('no event stream is left open after leaving the session page', async ({
  page,
}) => {
  const tracker = streamTracker(page);
  await page.goto(`${stack.serverURL}/ui/sessions/${sessionId}`);
  await expect.poll(() => tracker.open().length, POLL).toBeGreaterThan(0);
  expect(tracker.open().length).toBeGreaterThan(0);

  const marker = await page.evaluate(() => {
    const w = window as unknown as { __alive?: boolean };
    w.__alive = true;
    return w.__alive;
  });
  await toList(page);
  // The document never unloaded: the SPA itself unmounted the timeline.
  expect(
    await page.evaluate(
      () => (window as unknown as { __alive?: boolean }).__alive,
    ),
  ).toBe(marker);

  await expect.poll(() => tracker.open().length, POLL).toBe(0);
  expect(tracker.open()).toEqual([]);
  expect(stack.provider.forbiddenCalls()).toBe(0);
});

test('DOM nodes and listeners do not grow over 50 route cycles', async ({
  page,
}) => {
  // The detached-node gate (W6a.3) reads a heap snapshot after the cycles; the DOM counters stay
  // as the cheap companion check.
  await page.goto(`${stack.serverURL}/ui/sessions`);
  await expect(page.locator(`a[href$="/sessions/${sessionId}"]`)).toBeVisible();
  const cycle = async (): Promise<void> => {
    await toSession(page);
    await toList(page);
  };
  for (let i = 0; i < WARM_CYCLES; i += 1) await cycle();
  const before = await domCounters(page);
  for (let i = 0; i < MEASURED_CYCLES; i += 1) await cycle();
  const after = await domCounters(page);
  detached = await detachedNodes(page);
  expect(
    detached.count,
    `detached nodes: ${JSON.stringify(detached.byName)}`,
  ).toBeLessThanOrEqual(5);
  expect(after.nodes - before.nodes).toBeLessThanOrEqual(5);
  expect(after.jsEventListeners - before.jsEventListeners).toBeLessThanOrEqual(
    0,
  );
  expect(after.documents - before.documents).toBe(0);
});

interface Sample {
  lcp: number;
  cls: number;
  domContentLoaded: number;
}

/** The nearest-rank percentile of the values. */
function percentile(values: number[], p: number): number {
  const sorted = [...values].sort((a, b) => a - b);
  return sorted[Math.max(0, Math.ceil((p / 100) * sorted.length) - 1)] ?? NaN;
}

const summary = (values: number[]): { p50: number; p95: number } => ({
  p50: percentile(values, 50),
  p95: percentile(values, 95),
});

test('cold-load timings are recorded in the report', async ({ browser }) => {
  const samples: Sample[] = [];
  for (let i = 0; i < COLD_SAMPLES; i += 1) {
    const context = await browser.newContext();
    try {
      await context.addInitScript(() => {
        const w = window as unknown as { __lcp?: number; __cls: number };
        w.__cls = 0;
        new PerformanceObserver((list) => {
          for (const e of list.getEntries()) w.__lcp = e.startTime;
        }).observe({ type: 'largest-contentful-paint', buffered: true });
        new PerformanceObserver((list) => {
          for (const e of list.getEntries()) {
            const shift = e as PerformanceEntry & {
              hadRecentInput: boolean;
              value: number;
            };
            if (!shift.hadRecentInput) w.__cls += shift.value;
          }
        }).observe({ type: 'layout-shift', buffered: true });
      });
      const page = await context.newPage();
      await throttle(page, CPU_RATE, SLOW_4G_LIGHTHOUSE);
      await page.goto(`${stack.serverURL}/ui/sessions`);
      await expect(
        page.locator(`a[href$="/sessions/${sessionId}"]`),
      ).toBeVisible({ timeout: 60_000 });
      await expect
        .poll(
          () =>
            page.evaluate(
              () => (window as unknown as { __lcp?: number }).__lcp ?? -1,
            ),
          { timeout: 60_000 },
        )
        .toBeGreaterThanOrEqual(0);
      samples.push(
        await page.evaluate(() => {
          const w = window as unknown as { __lcp: number; __cls: number };
          const nav = performance.getEntriesByType(
            'navigation',
          )[0] as PerformanceNavigationTiming;
          return {
            lcp: w.__lcp,
            cls: w.__cls,
            domContentLoaded: nav.domContentLoadedEventEnd,
          };
        }),
      );
    } finally {
      await context.close();
    }
  }

  const root = resolve(import.meta.dirname, '../..');
  const playwrightVersion = (
    JSON.parse(
      readFileSync(
        resolve(root, 'node_modules/@playwright/test/package.json'),
        'utf8',
      ),
    ) as { version: string }
  ).version;
  const commit =
    process.env.GITHUB_SHA ??
    execFileSync('git', ['rev-parse', 'HEAD'], { encoding: 'utf8' }).trim();
  const column = (k: keyof Sample): number[] => samples.map((s) => s[k]);
  const clsP95 = summary(column('cls')).p95;
  const dclP95 = summary(column('domContentLoaded')).p95;
  const gates = {
    cls: {
      threshold: CLS_THRESHOLD,
      p95: clsP95,
      pass: clsP95 <= CLS_THRESHOLD,
    },
    dcl: { warn_above: DCL_WARN_MS, p95: dclP95, warned: dclP95 > DCL_WARN_MS },
    lcp: { status: 'informational', until: 'p95 <= 1300 ms over ten runs' },
  };
  const report = {
    informational: true,
    environment: {
      runnerImage:
        process.env.ImageOS && process.env.ImageVersion
          ? `${process.env.ImageOS} ${process.env.ImageVersion}`
          : 'local',
      imageOS: process.env.ImageOS ?? 'local',
      imageVersion: process.env.ImageVersion ?? 'local',
      node: process.version,
      playwright: playwrightVersion,
      chromium: browser.version(),
      cpuThrottlingRate: CPU_RATE,
      network: SLOW_4G_LIGHTHOUSE,
      runId: process.env.GITHUB_RUN_ID ?? 'local',
      commit,
    },
    samples: {
      lcp: column('lcp'),
      cls: column('cls'),
      domContentLoaded: column('domContentLoaded'),
    },
    lcp: summary(column('lcp')),
    cls: summary(column('cls')),
    domContentLoaded: summary(column('domContentLoaded')),
    gates,
    detached,
  };
  await mkdir(REPORT_DIR, { recursive: true });
  await writeFile(
    resolve(REPORT_DIR, 'report.json'),
    `${JSON.stringify(report, null, 2)}\n`,
  );

  // CLS is the only hard timing gate (D7); LCP and DOMContentLoaded never fail the run.
  if (clsP95 > 0) {
    test.info().annotations.push({
      type: 'warning',
      description: `CLS p95 ${clsP95} is above 0 (hard limit ${CLS_THRESHOLD})`,
    });
  }
  if (dclP95 > DCL_WARN_MS) {
    test.info().annotations.push({
      type: 'warning',
      description: `DOMContentLoaded p95 ${dclP95} ms is above ${DCL_WARN_MS} ms`,
    });
  }
  expect(clsP95).toBeLessThanOrEqual(CLS_THRESHOLD);
  expect(report.samples.lcp).toHaveLength(COLD_SAMPLES);
  expect(report.samples.cls).toHaveLength(COLD_SAMPLES);
  expect(stack.provider.requests()).toBe(0);
  expect(stack.provider.forbiddenCalls()).toBe(0);
});
