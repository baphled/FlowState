import { createPinia } from 'pinia';
import { createApp, nextTick } from 'vue';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { onCLS, onINP, onLCP } from 'web-vitals';
import type { Metric } from 'web-vitals';
import App from '../App.vue';
import { router } from '../router';

// The perf harness of `make web-size` (PLAN-WEB-001 W2c). It is e2e-labelled, not a spec: the
// unit run collects src/**/*.spec.ts only, so nothing here runs under `make web-test`, and the
// target starts Vitest with the include widened to this label. It measures the real shell and
// prints one perf-budget-report line: every metric's name, sample count, p50 and p95 with its
// raw samples. Under jsdom there is no browser to load the console in, so the numbers are
// workstation numbers, informational until D7 is calibrated on the CI runner class (W3). Only
// the deterministic gate fails the run.

/**
 * The budgets of PLAN-WEB-001 section 7, pinned here and nowhere else, so that a relaxed budget
 * is a diff against these lines and not a silent edit of a threshold elsewhere.
 */
export const BUDGET = {
  /** D7: at least 30 runs per metric, each reporting p50 and p95. */
  runs: 30,
  /**
   * At most 1,500 timeline DOM nodes. A hard gate: the run fails above it. Applied to the shell
   * until the timeline view exists (W3), which can only make the count grow.
   */
  domNodes: 1500,
  /** LCP under 1.5 s, INP under 100 ms, CLS under 0.05. Timings wait for D7's calibration: reported against these, never gated here. */
  lcpMs: 1500,
  inpMs: 100,
  cls: 0.05,
} as const;

/** The name of every metric the report carries: three web vitals and three shell measurements. */
export type MetricName =
  | 'CLS'
  | 'INP'
  | 'LCP'
  | 'shell-cold-mount-ms'
  | 'shell-dom-nodes'
  | 'shell-warm-navigate-ms';

/** One metric's samples with their nearest-rank p50 and p95, its gate and its budget. */
export interface Distribution {
  readonly metric: MetricName;
  /** ms for a duration, nodes for a count, the empty string for a unitless score (CLS). */
  readonly unit: 'ms' | 'nodes' | '';
  /** hard: the run fails above `budget`. informational: reported against `budget` only. */
  readonly gate: 'hard' | 'informational';
  /** The section 7 target, absent where the plan sets none. */
  readonly budget?: number;
  /** measured: the shell under test. synthetic: the timeline fixture, a proof of the harness. */
  readonly source: 'measured' | 'synthetic';
  /** The raw samples in run order. */
  readonly samples: readonly number[];
  readonly n: number;
  readonly p50: number;
  readonly p95: number;
}

/** The whole measurement: the profile it ran under and one distribution per metric name. */
export interface Report {
  readonly profile: {
    readonly environment: string;
    readonly runs: number;
    /** The origin of the vitals samples, and why a deterministic fixture reports no seed. */
    readonly fixture: string;
  };
  readonly metrics: Record<MetricName, Distribution>;
}

/** Nearest rank: the p-th percentile is the ceil(p * n / 100)-th smallest sample. */
export function percentile(sorted: readonly number[], p: number): number {
  return sorted[Math.ceil((p / 100) * sorted.length) - 1] ?? Number.NaN;
}

/**
 * Builds a metric's distribution from its raw samples. A hard gate without a budget throws, since
 * it would enforce nothing.
 */
export function distribution(
  metric: MetricName,
  unit: Distribution['unit'],
  gate: Distribution['gate'],
  budget: number | undefined,
  source: Distribution['source'],
  samples: readonly number[],
): Distribution {
  if (gate === 'hard' && budget === undefined) {
    throw new Error(`${metric}: a hard gate without a budget enforces nothing`);
  }
  const sorted = [...samples].sort((a, b) => a - b);
  return {
    metric,
    unit,
    gate,
    budget,
    source,
    samples,
    n: samples.length,
    p50: percentile(sorted, 50),
    p95: percentile(sorted, 95),
  };
}

/** Every hard gate the report exceeds, one line each. The run fails on any; an informational metric never appears. */
export function violations(report: Report): string[] {
  return Object.values(report.metrics)
    .filter(
      (metric) =>
        metric.gate === 'hard' && metric.p95 > (metric.budget ?? -Infinity),
    )
    .map(
      (metric) =>
        `${metric.metric}: p95 ${metric.p95} ${metric.unit} exceeds the budget of ${metric.budget} ${metric.unit}`,
    );
}

/** One run of the shell: a cold mount, then a warm navigation inside it. */
export interface ShellSample {
  readonly coldMountMs: number;
  readonly warmNavigateMs: number;
  readonly domNodes: number;
}

/**
 * The real shell, App on the router main.ts installs, mounted the way main.ts mounts it. Cold is
 * a mount into an empty document whose router has not navigated: vue-router resets itself when
 * its last app unmounts, so every run navigates for real. Warm is a push inside the mounted
 * shell between two paths of the catch-all route. DOM nodes are the elements the shell renders.
 * `run` alternates the warm destination so that no push repeats the location it starts from.
 * The route is asserted reset before every mount: were the router not to reset, every cold
 * mount after the first would skip its navigation and the metric would silently turn warm.
 */
export async function measureShell(run: number): Promise<ShellSample> {
  if (router.currentRoute.value.path !== '/') {
    throw new Error(
      'the router did not reset when its last app unmounted: a cold mount would skip its navigation',
    );
  }
  const host = document.createElement('div');
  document.body.replaceChildren(host);
  const app = createApp(App);
  app.use(createPinia());
  app.use(router);
  try {
    const mountStart = performance.now();
    app.mount(host);
    await router.isReady();
    await nextTick();
    const coldMountMs = performance.now() - mountStart;
    const navigateStart = performance.now();
    await router.push(
      run % 2 === 0 ? '/sessions/budget-a' : '/sessions/budget-b',
    );
    await nextTick();
    const warmNavigateMs = performance.now() - navigateStart;
    const domNodes = host.querySelectorAll('*').length;
    return { coldMountMs, warmNavigateMs, domNodes };
  } finally {
    app.unmount();
  }
}

/** The Core Web Vitals the harness reads through web-vitals. */
export type VitalName = 'CLS' | 'INP' | 'LCP';

/** One reported value of a Core Web Vital. */
export interface Vital {
  readonly name: VitalName;
  readonly value: number;
}

/**
 * One navigation's Core Web Vitals through web-vitals. Call at the start of a navigation and read
 * `latest` at its end: a later report of a metric supersedes the earlier one, so the last report
 * within the navigation is that metric's final value. `reportAllChanges` is set because the
 * inputs that finalize a metric in a browser (a trusted first input, the page going hidden) are
 * not there to drive under automation. The options object is created per navigation on
 * purpose: web-vitals keys its per-navigation state on it.
 */
export function observeVitals(): { latest: Partial<Record<VitalName, Vital>> } {
  const latest: Partial<Record<VitalName, Vital>> = {};
  const report =
    (name: VitalName) =>
    (metric: Metric): void => {
      if (metric.name !== name) {
        throw new Error(
          `the ${name} callback received a ${metric.name} metric: the harness is mis-wired`,
        );
      }
      latest[name] = { name: metric.name, value: metric.value };
    };
  const opts = { reportAllChanges: true };
  onCLS(report('CLS'), opts);
  onINP(report('INP'), opts);
  onLCP(report('LCP'), opts);
  return { latest };
}

type TimelineListener = (observer: FakePerformanceObserver) => void;

/**
 * jsdom has no PerformanceObserver (the one Node exposes reports none of the entry types
 * web-vitals reads), so under jsdom the harness is proven against a controllable timeline: a
 * browser run, Playwright and CDP, puts the real one back and nothing of this reaches the
 * console. It behaves as web-vitals uses the real one: `observe` registers an entry type,
 * `emit` hands entries to every live observer of their type and the listener reads them back
 * through `getEntries`.
 */
class FakePerformanceObserver {
  static readonly supportedEntryTypes = [
    'paint',
    'largest-contentful-paint',
    'layout-shift',
    'event',
    'first-input',
  ];
  private static readonly live = new Set<FakePerformanceObserver>();
  private readonly types = new Set<string>();
  private entries: PerformanceEntry[] = [];

  constructor(private readonly listener: TimelineListener) {}

  observe({ type }: PerformanceObserverInit): void {
    this.types.add(String(type));
    FakePerformanceObserver.live.add(this);
  }

  takeRecords(): PerformanceEntry[] {
    const entries = this.entries;
    this.entries = [];
    return entries;
  }

  getEntries(): PerformanceEntry[] {
    return this.entries;
  }

  disconnect(): void {
    FakePerformanceObserver.live.delete(this);
  }

  static emit(entryType: string, entries: PerformanceEntry[]): void {
    for (const observer of this.live) {
      if (observer.types.has(entryType)) {
        observer.entries = entries;
        observer.listener(observer);
      }
    }
  }

  /**
   * A new document: nothing observed before it is observed after it. The listeners web-vitals
   * adds to window for a navigation cannot be removed; they stay for this file's lifetime and
   * are inert, since only a trusted input or the page going hidden would run them.
   */
  static reset(): void {
    this.live.clear();
  }
}

/** web-vitals reports INP only when event timings carry an interaction id, which it probes on the prototype. */
class FakePerformanceEventTiming {
  get interactionId(): number {
    return 0;
  }
}

/**
 * web-vitals defers INP's aggregation to requestIdleCallback and falls back to setTimeout with
 * an options object, which jsdom's setTimeout (the one this environment runs on) reads as a NaN
 * delay. The idle callback here runs on the next timer turn, which is idle enough to aggregate on.
 */
function requestIdleCallback(callback: IdleRequestCallback): number {
  return setTimeout(
    () => callback({ didTimeout: false, timeRemaining: () => 50 }),
    0,
  ) as unknown as number;
}

function cancelIdleCallback(handle: number): void {
  clearTimeout(handle);
}

const TIMELINE_GLOBALS = {
  PerformanceObserver: FakePerformanceObserver,
  PerformanceEventTiming: FakePerformanceEventTiming,
  requestIdleCallback,
  cancelIdleCallback,
};
const realm = globalThis as unknown as Record<string, unknown>;
const replaced = new Map<string, unknown>();

function installTimeline(): void {
  for (const [key, fake] of Object.entries(TIMELINE_GLOBALS)) {
    if (!replaced.has(key)) {
      replaced.set(key, realm[key]);
    }
    realm[key] = fake;
  }
}

function restoreTimeline(): void {
  for (const key of Object.keys(TIMELINE_GLOBALS)) {
    const original = replaced.get(key);
    if (original === undefined) {
      delete realm[key];
    } else {
      realm[key] = original;
    }
  }
  replaced.clear();
}

function entry(
  init: Pick<PerformanceEntry, 'entryType' | 'name' | 'startTime'> &
    Record<string, unknown>,
): PerformanceEntry {
  return { duration: 0, ...init } as PerformanceEntry;
}

/** Two timer turns: web-vitals hands entries over in a microtask and aggregates INP on an idle callback. */
const settle = (): Promise<void> =>
  new Promise((resolve) => {
    setTimeout(() => {
      setTimeout(resolve, 0);
    }, 0);
  });

/**
 * The synthetic timeline, an arithmetic progression per metric so that every percentile has one
 * exact expected value: LCP 1000 ms by 10, INP 40 ms by 2, CLS 0.01 by 0.01.
 */
const timeline = {
  lcp: (run: number): number => 1000 + 10 * run,
  inp: (run: number): number => 40 + 2 * run,
  cls: (run: number): number => (1 + run) / 100,
};

/** One synthetic navigation through the fixture. */
async function syntheticLoad(
  run: number,
): Promise<Partial<Record<VitalName, Vital>>> {
  const { latest } = observeVitals();
  // web-vitals starts CLS at the first contentful paint, so the timeline paints first.
  FakePerformanceObserver.emit('paint', [
    entry({
      entryType: 'paint',
      name: 'first-contentful-paint',
      startTime: 400,
    }),
  ]);
  await settle();
  FakePerformanceObserver.emit('largest-contentful-paint', [
    entry({
      entryType: 'largest-contentful-paint',
      name: '',
      startTime: timeline.lcp(run),
    }),
  ]);
  FakePerformanceObserver.emit('layout-shift', [
    entry({
      entryType: 'layout-shift',
      name: '',
      startTime: 500,
      value: timeline.cls(run),
      hadRecentInput: false,
    }),
  ]);
  FakePerformanceObserver.emit('event', [
    entry({
      entryType: 'event',
      name: 'pointerup',
      startTime: 600,
      duration: timeline.inp(run),
      interactionId: run + 1,
    }),
  ]);
  await settle();
  return { ...latest };
}

function vitalOf(
  load: Partial<Record<VitalName, Vital>>,
  name: VitalName,
): number {
  const vital = load[name];
  if (vital === undefined) {
    throw new Error(
      `web-vitals reported no ${name}: the harness is not wired to the timeline`,
    );
  }
  return vital.value;
}

/** The whole measurement: the shell BUDGET.runs times, then as many synthetic navigations. */
export async function measure(): Promise<Report> {
  const runs = BUDGET.runs;
  const shell: ShellSample[] = [];
  for (let run = 0; run < runs; run += 1) {
    shell.push(await measureShell(run));
  }
  const loads: Array<Partial<Record<VitalName, Vital>>> = [];
  for (let run = 0; run < runs; run += 1) {
    FakePerformanceObserver.reset();
    loads.push(await syntheticLoad(run));
  }
  const vital = (
    name: VitalName,
    unit: 'ms' | '',
    budget: number,
  ): Distribution =>
    distribution(
      name,
      unit,
      'informational',
      budget,
      'synthetic',
      loads.map((load) => vitalOf(load, name)),
    );
  return {
    profile: {
      environment: 'jsdom',
      runs,
      // The plan asks for the fixture's seed with its samples: nothing here is random, so there is none to report.
      fixture: 'arithmetic timeline, deterministic: no seed',
    },
    metrics: {
      CLS: vital('CLS', '', BUDGET.cls),
      INP: vital('INP', 'ms', BUDGET.inpMs),
      LCP: vital('LCP', 'ms', BUDGET.lcpMs),
      'shell-cold-mount-ms': distribution(
        'shell-cold-mount-ms',
        'ms',
        'informational',
        undefined,
        'measured',
        shell.map((sample) => sample.coldMountMs),
      ),
      'shell-dom-nodes': distribution(
        'shell-dom-nodes',
        'nodes',
        'hard',
        BUDGET.domNodes,
        'measured',
        shell.map((sample) => sample.domNodes),
      ),
      'shell-warm-navigate-ms': distribution(
        'shell-warm-navigate-ms',
        'ms',
        'informational',
        undefined,
        'measured',
        shell.map((sample) => sample.warmNavigateMs),
      ),
    },
  };
}

describe('perf budget', () => {
  let report: Report;

  beforeAll(async () => {
    installTimeline();
    report = await measure();
    console.log(`perf-budget-report ${JSON.stringify(report)}`);
  });

  afterAll(() => {
    FakePerformanceObserver.reset();
    restoreTimeline();
    document.body.replaceChildren();
    window.history.replaceState(null, '', '/');
  });

  describe('Given the shell measured 30 times under jsdom', () => {
    it('reports exactly the six metric names', () => {
      expect(Object.keys(report.metrics)).toEqual([
        'CLS',
        'INP',
        'LCP',
        'shell-cold-mount-ms',
        'shell-dom-nodes',
        'shell-warm-navigate-ms',
      ]);
    });

    it('reports 30 samples for every metric', () => {
      expect(Object.values(report.metrics).map((metric) => metric.n)).toEqual([
        30, 30, 30, 30, 30, 30,
      ]);
    });

    it('derives p50 and p95 by nearest rank', () => {
      const at = (name: VitalName): number[] => {
        const metric = report.metrics[name];
        return [metric.p50, metric.p95];
      };
      expect({ LCP: at('LCP'), CLS: at('CLS'), INP: at('INP') }).toEqual({
        LCP: [1140, 1280],
        CLS: [0.15, 0.29],
        INP: [68, 96],
      });
    });
  });

  describe('Given the budgets of PLAN-WEB-001 section 7', () => {
    it('pins 30 runs, 1,500 DOM nodes, LCP 1,500 ms, INP 100 ms and CLS 0.05', () => {
      expect(BUDGET).toEqual({
        runs: 30,
        domNodes: 1500,
        lcpMs: 1500,
        inpMs: 100,
        cls: 0.05,
      });
    });

    it('gates DOM nodes hard and reports every timing as informational', () => {
      expect(
        Object.values(report.metrics).map((metric) => metric.gate),
      ).toEqual([
        'informational',
        'informational',
        'informational',
        'informational',
        'hard',
        'informational',
      ]);
    });
  });

  describe('Given the hard gates', () => {
    const withMetric = (name: MetricName, p95: number): Report => ({
      ...report,
      metrics: { ...report.metrics, [name]: { ...report.metrics[name], p95 } },
    });

    it('find no violation in the measured shell', () => {
      expect(violations(report)).toEqual([]);
    });

    it('flag a DOM-node count over its budget', () => {
      expect(violations(withMetric('shell-dom-nodes', 1501))).toEqual([
        'shell-dom-nodes: p95 1501 nodes exceeds the budget of 1500 nodes',
      ]);
    });

    it('never flag an informational metric, however far over its target', () => {
      expect(violations(withMetric('LCP', 9999))).toEqual([]);
    });
  });
});
