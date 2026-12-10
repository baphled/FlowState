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
const LCP_THRESHOLD = 1500;
const LCP_WARN_MS = 1300;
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

interface Req {
  path: string;
  initiatorType: string;
  startTime: number;
  responseStart: number;
  responseEnd: number;
  transferSize: number;
}

interface Breakdown {
  document: {
    responseStart: number;
    responseEnd: number;
    domContentLoadedEventEnd: number;
  };
  resources: Req[];
  api: Req | null;
  lcpEntry: {
    startTime: number;
    renderTime: number;
    loadTime: number;
    size: number;
    tag: string;
    role: string | null;
    data: Record<string, string>;
  };
  criticalPath: Req[];
}

interface Sample {
  lcp: number;
  cls: number;
  domContentLoaded: number;
  breakdown: Breakdown;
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
        const w = window as unknown as {
          __lcp?: number;
          __lcpEntry?: Breakdown['lcpEntry'];
          __cls: number;
        };
        w.__cls = 0;
        performance.setResourceTimingBufferSize(1000);
        new PerformanceObserver((list) => {
          for (const e of list.getEntries()) {
            w.__lcp = e.startTime;
            const l = e as PerformanceEntry & {
              renderTime: number;
              loadTime: number;
              size: number;
              element: Element | null;
            };
            const data: Record<string, string> = {};
            for (const a of Array.from(l.element?.attributes ?? []))
              if (a.name.startsWith('data-')) data[a.name] = a.value;
            // Tag, role and data-* only: never the element's text.
            w.__lcpEntry = {
              startTime: l.startTime,
              renderTime: l.renderTime,
              loadTime: l.loadTime,
              size: l.size,
              tag: l.element?.tagName ?? '',
              role: l.element?.getAttribute('role') ?? null,
              data,
            };
          }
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
          const w = window as unknown as {
            __lcp: number;
            __cls: number;
            __lcpEntry: Breakdown['lcpEntry'];
          };
          const collect = (
            nav: PerformanceNavigationTiming,
            lcp: number,
            lcpEntry: Breakdown['lcpEntry'],
          ): Breakdown => {
            const reqs = performance
              .getEntriesByType('resource')
              .map((e) => {
                const r = e as PerformanceResourceTiming;
                return {
                  path: new URL(r.name).pathname,
                  initiatorType: r.initiatorType,
                  startTime: r.startTime,
                  responseStart: r.responseStart,
                  responseEnd: r.responseEnd,
                  transferSize: r.transferSize,
                };
              })
              .filter(
                (r) =>
                  r.path.startsWith('/ui/assets/') || r.path === '/sessions',
              );
            return {
              document: {
                responseStart: nav.responseStart,
                responseEnd: nav.responseEnd,
                domContentLoadedEventEnd: nav.domContentLoadedEventEnd,
              },
              resources: reqs.filter((r) => r.path !== '/sessions'),
              api: reqs.find((r) => r.path === '/sessions') ?? null,
              lcpEntry,
              criticalPath: reqs
                .filter((r) => r.responseEnd < lcp)
                .sort((a, b) => a.responseEnd - b.responseEnd),
            };
          };
          const nav = performance.getEntriesByType(
            'navigation',
          )[0] as PerformanceNavigationTiming;
          return {
            lcp: w.__lcp,
            cls: w.__cls,
            domContentLoaded: nav.domContentLoadedEventEnd,
            breakdown: collect(nav, w.__lcp, w.__lcpEntry),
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
  const column = (k: 'lcp' | 'cls' | 'domContentLoaded'): number[] =>
    samples.map((s) => s[k]);
  const clsP95 = summary(column('cls')).p95;
  const dclP95 = summary(column('domContentLoaded')).p95;
  const lcpP95 = summary(column('lcp')).p95;
  const ended = (b: Breakdown, ext: string): number =>
    Math.max(
      ...b.resources
        .filter((r) => r.path.endsWith(ext))
        .map((r) => r.responseEnd),
    ) || NaN;
  const med = (f: (b: Breakdown) => number): number =>
    percentile(samples.map((s) => f(s.breakdown)).filter(Number.isFinite), 50);
  const tags: Record<string, number> = {};
  for (const s of samples) {
    const t = s.breakdown.lcpEntry.tag || 'none';
    tags[t] = (tags[t] ?? 0) + 1;
  }
  const lcpBreakdown = {
    samples: samples.map((s) => s.breakdown),
    medians: {
      documentResponseEnd: med((b) => b.document.responseEnd),
      scriptsResponseEnd: med((b) => ended(b, '.js')),
      stylesResponseEnd: med((b) => ended(b, '.css')),
      apiStart: med((b) => b.api?.startTime ?? NaN),
      apiResponseEnd: med((b) => b.api?.responseEnd ?? NaN),
      lcp: med((b) => b.lcpEntry.startTime),
    },
    lcpElementTags: tags,
  };
  const gates = {
    cls: {
      threshold: CLS_THRESHOLD,
      p95: clsP95,
      pass: clsP95 <= CLS_THRESHOLD,
    },
    dcl: { warn_above: DCL_WARN_MS, p95: dclP95, warned: dclP95 > DCL_WARN_MS },
    lcp: {
      threshold: LCP_THRESHOLD,
      warn_above: LCP_WARN_MS,
      p95: lcpP95,
      pass: lcpP95 <= LCP_THRESHOLD,
      baseline: 'baseline2.json',
      decision: 'decision-baseline-addendum-1.json',
    },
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
    lcpBreakdown,
  };
  await mkdir(REPORT_DIR, { recursive: true });
  await writeFile(
    resolve(REPORT_DIR, 'report.json'),
    `${JSON.stringify(report, null, 2)}\n`,
  );

  // CLS and LCP are the hard timing gates (D7; W6a.6); DOMContentLoaded never fails the run.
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
  if (lcpP95 > LCP_WARN_MS) {
    test.info().annotations.push({
      type: 'warning',
      description: `LCP p95 ${lcpP95} ms is above ${LCP_WARN_MS} ms (hard limit ${LCP_THRESHOLD})`,
    });
  }
  expect(clsP95).toBeLessThanOrEqual(CLS_THRESHOLD);
  expect(lcpP95).toBeLessThanOrEqual(LCP_THRESHOLD);
  expect(report.samples.lcp).toHaveLength(COLD_SAMPLES);
  expect(report.samples.cls).toHaveLength(COLD_SAMPLES);
  expect(stack.provider.requests()).toBe(0);
  expect(stack.provider.forbiddenCalls()).toBe(0);
});
