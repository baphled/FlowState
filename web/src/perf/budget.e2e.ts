import { createPinia, setActivePinia } from 'pinia';
import { createApp, defineComponent, h, nextTick, watch } from 'vue';
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';
import { onCLS, onINP, onLCP } from 'web-vitals';
import type { Metric } from 'web-vitals';
import App from '../App.vue';
import type { SessionEvent } from '../api/sse';
import EventTimeline from '../features/timeline/EventTimeline.vue';
import { router } from '../router';
import { EVENT_RING_CAP, useEventsStore } from '../stores/events';

// The perf harness of `make web-size` (PLAN-WEB-001 W2c, W3e). It is e2e-labelled, not a spec: the
// unit run collects src/**/*.spec.ts only, so nothing here runs under `make web-test`, and the
// target starts Vitest with the include widened to this label. It measures the real shell and the
// W3d timeline and prints one perf-budget-report line: every metric's name, sample count, p50 and
// p95 with its raw samples, and the readings behind the timeline's metrics. Under jsdom there is
// no browser to load the console in, so the numbers are workstation numbers, informational until
// D7 is calibrated on the CI runner class (W3). Only the deterministic gates fail the run: the
// shell's DOM nodes and the timeline's mounted rows.
//
// The timeline (W3e) is measured two ways over one synthetic workload of 100 000 events: its
// mounted rows over a direct 100k array, a hard gate that 1 000 events must match, and the
// workload streamed through the store into the timeline, its appends tapped for resume integrity
// and one in a thousand timed, informationally. Frame time, heap and the final cap are W6a's.

/**
 * The budgets of PLAN-WEB-001 section 7, pinned here and nowhere else, so that a relaxed budget
 * is a diff against these lines and not a silent edit of a threshold elsewhere.
 */
export const BUDGET = {
  /** D7: at least 30 runs per metric, each reporting p50 and p95. */
  runs: 30,
  /**
   * At most 1,500 DOM nodes in the shell, the routes outside the timeline. A hard gate: the run
   * fails above it. For the timeline it is superseded by `timelineDomNodes`: the shell mounts no
   * timeline, and the timeline's own bound is its window.
   */
  domNodes: 1500,
  /** LCP under 1.5 s, INP under 100 ms, CLS under 0.05. Timings wait for D7's calibration: reported against these, never gated here. */
  lcpMs: 1500,
  inpMs: 100,
  cls: 0.05,
  /**
   * At most 31 mounted timeline rows, whatever the ring's size (W3e). Measured over a direct
   * 100k-event array under the W3d stubbed layout: the 400 px viewport shows 20 rows of 20 px,
   * 21 while the scroll offset straddles a row boundary, plus the overscan of 5 on each side.
   * Hard on both `timeline-dom-nodes` metrics, a literal from that measurement.
   */
  timelineDomNodes: 31,
} as const;

/**
 * The name of every metric the report carries: three web vitals, three shell measurements, the
 * timeline's mounted rows over a direct 100k-event and a direct 1 000-event array, and the
 * JavaScript update time of one ring flush through the store (`timeline_flush`, which
 * `timeline-append-ms` aliases for one release).
 */
export type MetricName =
  | 'CLS'
  | 'INP'
  | 'LCP'
  | 'shell-cold-mount-ms'
  | 'shell-dom-nodes'
  | 'shell-warm-navigate-ms'
  | 'timeline-dom-nodes'
  | 'timeline-dom-nodes-1k'
  | 'timeline-append-ms'
  | 'timeline_flush';

/** One metric's samples with their nearest-rank p50 and p95, its gate and its budget. */
export interface Distribution {
  readonly metric: MetricName;
  /** ms for a duration, nodes for a count, the empty string for a unitless score (CLS). */
  readonly unit: 'ms' | 'nodes' | '';
  /** hard: the run fails above `budget`. informational: reported against `budget` only. */
  readonly gate: 'hard' | 'informational';
  /** The section 7 target, absent where the plan sets none. */
  readonly budget?: number;
  /** measured: the shell, or the timeline under the W3d stubbed layout. synthetic: the vitals fixture and the over-budget proofs, which test the harness. */
  readonly source: 'measured' | 'synthetic';
  /** The raw samples in run order. */
  readonly samples: readonly number[];
  readonly n: number;
  readonly p50: number;
  readonly p95: number;
}

/** The rows the timeline mounted at one scroll offset of the port: the offset, the seq keys at the window's edges, and the count the gate measures (`role="listitem"` elements). */
export interface TimelineWindow {
  readonly offset: number;
  readonly first: number;
  readonly last: number;
  readonly rows: number;
}

/** What the tap and the store recorded while the workload streamed through the store (W3e). */
export interface ReplayReading {
  /** The `after` cursor of every request the store made, in order. */
  readonly cursors: readonly number[];
  /** How many events the tap saw delivered: one per change of the store's lastId. */
  readonly delivered: number;
  /** Steps between consecutive delivered seqs that are not +1: each is a seq never appended, or appended twice. */
  readonly breaks: number;
  /** The seq delivered last before the reconnect was requested, and the first delivered after it. */
  readonly junction: readonly [number, number];
  /** The store's lastId once the stream had ended. */
  readonly lastId: number;
  /** The ring the store retained: its first and last seq, and the steps in it that are not +1. */
  readonly ring: Readonly<Record<'first' | 'last' | 'breaks', number>>;
  /**
   * Read after the unmount: the event listeners added to the port and removed from it, and the
   * ResizeObservers constructed, those of them that observed the port, and those disconnected.
   * Nothing remains when each added was removed and each constructed was disconnected.
   */
  readonly listeners: {
    readonly port: Readonly<Record<'added' | 'removed', number>>;
    readonly resize: Readonly<
      Record<'constructed' | 'observed' | 'disconnected', number>
    >;
  };
}

/** The whole measurement: the profile it ran under, one distribution per metric name, and the timeline's readings. */
export interface Report {
  readonly profile: {
    readonly environment: string;
    readonly runs: number;
    /** The origin of the vitals samples, and why a deterministic fixture reports no seed. */
    readonly fixture: string;
  };
  readonly metrics: Record<MetricName, Distribution>;
  /** The window at every probed offset over the direct 100 000-event array. Every run's windows are checked to equal these, and the 1 000-event array's to mount as many rows at each. */
  readonly windows: readonly TimelineWindow[];
  /** The workload streamed through the store. */
  readonly replay: ReplayReading;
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

/**
 * jsdom has no ResizeObserver either. The timeline observes its port with one whenever the global
 * exists, and the virtualizer's cleanup constructs another only to disconnect it, so this stand-in
 * lets both happen and counts them: a mount that left the port observed shows in the counts.
 */
class CountingResizeObserver {
  static tally = { constructed: 0, observed: 0, disconnected: 0 };
  observe = (): void => {
    CountingResizeObserver.tally.observed += 1;
  };
  unobserve = (): void => {};
  disconnect = (): void => {
    CountingResizeObserver.tally.disconnected += 1;
  };
  constructor(readonly callback: ResizeObserverCallback) {
    CountingResizeObserver.tally.constructed += 1;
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
  ResizeObserver: CountingResizeObserver,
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

/** The W3d stubbed layout: the scroll port's client height, and the component's fixed row height, in px. */
const VIEWPORT = 400;
const ROW = 20;
/** The synthetic workload, seq 0..99 999, the same events in both halves of the measurement; and the direct-array control over 1 000 events, which must mount as many rows. */
const WORKLOAD = 100_000;
const SMALL = 1_000;
/** The stream drops after this many events, half way into the last EVENT_RING_CAP: the junction falls inside the ring the store retains, so both the tap and the ring show it. */
const DROP_AT = WORKLOAD - EVENT_RING_CAP / 2;
/** Events per chunk of the fake stream, so the workload arrives over many turns as a socket's would. */
const CHUNK = 1_000;
const TERMINAL = 'data: {"session_id":"s","status":"completed"}\n\n';

/** The event fields the workload holds constant: nothing in it is random. */
const FIELDS = {
  session_id: 's',
  created_at_utc: '2026-12-04T00:00:00Z',
  actor: 'a',
  type: 't',
  payload: {},
  payload_sha256: 'x',
};

/** The event of the workload at `seq`, frozen as the store freezes what it appends. */
const event = (seq: number): SessionEvent => Object.freeze({ ...FIELDS, seq });

/** A frozen direct ring holding seq `from`..`to - 1`, oldest first. */
const directRing = (from: number, to: number): readonly SessionEvent[] =>
  Object.freeze(
    Array.from({ length: to - from }, (_, index) => event(from + index)),
  );

/** The event frames of seq `from`..`to - 1` as the server writes them, in one text. */
const frames = (from: number, to: number): string =>
  Array.from({ length: to - from }, (_, index) => {
    const seq = from + index;
    return `id: ${seq}\ndata: ${JSON.stringify({ ...FIELDS, seq })}\n\n`;
  }).join('');

/** How many steps between consecutive seqs are not +1: each is a missed seq or a repeated one. */
const breaks = (seqs: readonly number[]): number =>
  seqs.reduce(
    (count, seq, index) =>
      count +
      (index > 0 && seq - (seqs[index - 1] ?? Number.NaN) !== 1 ? 1 : 0),
    0,
  );

/**
 * Gives the scroll port the layout jsdom has not (the W3d fixture): a 400 px client box, a scroll
 * height of at least the rendered sizer, and a `scrollTo` that moves the offset and fires scroll.
 */
function layOut(element: HTMLElement): void {
  const content = (): number =>
    Math.max(
      VIEWPORT,
      parseFloat(
        (element.firstElementChild as HTMLElement | null)?.style.height ?? '0',
      ),
    );
  const sizes = { clientHeight: VIEWPORT, clientWidth: 300, scrollHeight: 0 };
  for (const [key, px] of Object.entries(sizes)) {
    Object.defineProperty(element, key, {
      get: () => (key === 'scrollHeight' ? content() : px),
      configurable: true,
    });
  }
  Object.defineProperty(element, 'scrollTo', {
    value: (options: ScrollToOptions) => {
      const next = Math.max(
        0,
        Math.min(options.top ?? 0, content() - VIEWPORT),
      );
      if (next === element.scrollTop) return;
      element.scrollTop = next;
      element.dispatchEvent(new Event('scroll'));
    },
    configurable: true,
  });
}

/** A mounted timeline: its laid-out port and its unmount. */
interface Mounted {
  readonly element: HTMLElement;
  unmount: () => void;
}

/**
 * Mounts the timeline over `ring()`, as the session view will over the store's ring, on a host
 * whose root is not the scroll port, laid out before the next tick measures it.
 */
function mountTimeline(ring: () => readonly SessionEvent[]): Mounted {
  const host = document.createElement('div');
  document.body.replaceChildren(host);
  const app = createApp(
    defineComponent({
      setup: () => () => h('section', [h(EventTimeline, { events: ring() })]),
    }),
  );
  app.mount(host);
  const element = host.querySelector('[role="list"]') as HTMLElement;
  layOut(element);
  return { element, unmount: () => app.unmount() };
}

/** Reads the mounted window: the offset, the seq keys at its edges and its row count. */
function windowAt(element: HTMLElement): TimelineWindow {
  const seqs = [...element.querySelectorAll('[role="listitem"]')].map((row) =>
    Number(row.getAttribute('data-seq')),
  );
  return {
    offset: element.scrollTop,
    first: seqs[0] ?? Number.NaN,
    last: seqs[seqs.length - 1] ?? Number.NaN,
    rows: seqs.length,
  };
}

/**
 * Scrolls the port to the top, to two probes (on the row grid, then straddling a row boundary,
 * where the window is at its widest) and to the bottom of a ring of `size` rows, reading the
 * window at each. The first scroll is silent: the port starts at the top, measured on next tick.
 */
async function windows(
  element: HTMLElement,
  size: number,
): Promise<TimelineWindow[]> {
  const reads: TimelineWindow[] = [];
  for (const offset of [0, 1000, 1010, size * ROW - VIEWPORT]) {
    element.scrollTo({ top: offset });
    await nextTick();
    reads.push(windowAt(element));
  }
  return reads;
}

/** Mounts the timeline over each direct array in turn and reads the window of each at every probed offset. */
type WindowSample = Awaited<ReturnType<typeof measureWindow>>;
async function measureWindow(
  large: readonly SessionEvent[],
  small: readonly SessionEvent[],
) {
  const big = mountTimeline(() => large);
  const largeWindows = await windows(big.element, large.length);
  big.unmount();
  const little = mountTimeline(() => small);
  const smallWindows = await windows(little.element, small.length);
  little.unmount();
  return { large: largeWindows, small: smallWindows };
}

/** The most rows one mount mounted at any of its probed offsets. */
const mostRows = (reads: readonly TimelineWindow[]): number =>
  Math.max(...reads.map((read) => read.rows));

/**
 * A stand-in stream route: each request gets the next stretch of the workload in CHUNK-frame
 * chunks, a macrotask apart. The first connection ends after DROP_AT events without its terminal
 * frame, a drop; the second carries the rest and the terminal frame. Each request's URL is logged
 * with the appends the tap had recorded when it arrived: its `after` cursor proves where it resumed.
 */
function fakeStream(delivered: () => number) {
  const requests: string[] = [];
  const deliveredAt: number[] = [];
  const fetch = (input: URL | RequestInfo): Promise<Response> => {
    requests.push(String(input));
    deliveredAt.push(delivered());
    const first = requests.length === 1;
    const body: [number, number, boolean] = first
      ? [0, DROP_AT, false]
      : [DROP_AT, WORKLOAD, true];
    return Promise.resolve(new Response(stream(...body)));
  };
  return { fetch, requests, deliveredAt };
}

/** The SSE body of one connection: seq `from`..`to - 1` in chunks, then the terminal frame, or a bare end. */
function stream(
  from: number,
  to: number,
  terminal: boolean,
): ReadableStream<Uint8Array> {
  let next = from;
  return new ReadableStream<Uint8Array>({
    async pull(controller) {
      if (next >= to) {
        if (terminal) controller.enqueue(new TextEncoder().encode(TERMINAL));
        controller.close();
        return;
      }
      await new Promise((resolve) => setTimeout(resolve, 0));
      const stop = Math.min(next + CHUNK, to);
      controller.enqueue(new TextEncoder().encode(frames(next, stop)));
      next = stop;
    },
  });
}

/** The `after` cursor of a stream request's URL. */
const cursor = (url: string): number =>
  Number(url.slice(url.indexOf('after=') + 'after='.length));

/** What the tap recorded: every delivered seq, and the update time of every ring flush. */
interface Tap {
  readonly seqs: number[];
  readonly flushMs: number[];
  /** The seq of a timed flush whose last row was not mounted by its next tick: the tap timed the wrong thing. */
  unflushed: number | undefined;
}

/**
 * Streams the workload through the store into a mounted timeline and reads the resume integrity
 * off a client-side tap: a synchronous watcher on the store's lastId, which moves once per
 * delivered event (the ring now moves once per 16 ms flush). The connection drops after DROP_AT
 * events and the store reconnects by its `after` cursor under its real backoff. Every ring
 * assignment (one flush) is timed to the end of the render that applies it (its nextTick): the
 * JavaScript update one flush costs the timeline, since the view is pinned to the tail and the
 * last row must then be mounted. The timeline's per-flush rebuild is still O(cap): W6a.2 measures it.
 */
async function measureReplay(): Promise<{
  readonly reading: ReplayReading;
  readonly appendMs: readonly number[];
}> {
  setActivePinia(createPinia());
  const store = useEventsStore();
  const tap: Tap = { seqs: [], flushMs: [], unflushed: undefined };
  const server = fakeStream(() => tap.seqs.length);
  vi.stubGlobal('fetch', server.fetch);
  CountingResizeObserver.tally = {
    constructed: 0,
    observed: 0,
    disconnected: 0,
  };
  const addSpy = vi.spyOn(EventTarget.prototype, 'addEventListener');
  const removeSpy = vi.spyOn(EventTarget.prototype, 'removeEventListener');
  const mounted = mountTimeline(() => store.events);
  const stopSeqs = watch(
    () => store.lastId,
    (seq) => {
      if (seq === undefined) return;
      tap.seqs.push(seq);
    },
    { flush: 'sync' },
  );
  // Subscribed after the host rendered, so each flush queues the render before the tap times it.
  const stopFlush = watch(
    () => store.events,
    (ring) => {
      const seq = ring[ring.length - 1]?.seq;
      if (seq === undefined)
        throw new RangeError('a flush left the ring empty');
      const start = performance.now();
      void nextTick(() => {
        tap.flushMs.push(performance.now() - start);
        const rows = mounted.element.querySelectorAll('[role="listitem"]');
        if (Number(rows[rows.length - 1]?.getAttribute('data-seq')) !== seq)
          tap.unflushed = seq;
      });
    },
    { flush: 'sync' },
  );
  let added: number;
  let removed: number;
  try {
    store.open('s');
    // The stream ends closed by its terminal frame, or in error.
    while (store.status !== 'closed' && store.status !== 'error') {
      await new Promise((resolve) => setTimeout(resolve, 5));
    }
  } finally {
    mounted.unmount();
    stopSeqs();
    stopFlush();
    added = addSpy.mock.contexts.filter((c) => c === mounted.element).length;
    removed = removeSpy.mock.contexts.filter(
      (c) => c === mounted.element,
    ).length;
    addSpy.mockRestore();
    removeSpy.mockRestore();
    vi.unstubAllGlobals();
  }
  if (store.status === 'error') {
    throw new Error(`the stream ended in error: ${store.error?.message}`);
  }
  if (tap.unflushed !== undefined) {
    throw new Error(
      `the nextTick of flush ${tap.unflushed} ran before the flush that mounts it: the tap is mis-wired`,
    );
  }
  const at = server.deliveredAt[1] ?? 0;
  const seqs = tap.seqs;
  const ring = store.events.map((e) => e.seq);
  return {
    appendMs: tap.flushMs,
    reading: {
      cursors: server.requests.map(cursor),
      delivered: seqs.length,
      breaks: breaks(seqs),
      junction: [seqs[at - 1] ?? Number.NaN, seqs[at] ?? Number.NaN],
      lastId: store.lastId ?? Number.NaN,
      ring: {
        first: ring[0] ?? Number.NaN,
        last: ring[ring.length - 1] ?? Number.NaN,
        breaks: breaks(ring),
      },
      listeners: {
        port: { added, removed },
        resize: { ...CountingResizeObserver.tally },
      },
    },
  };
}

/** The whole measurement: the shell BUDGET.runs times, as many synthetic navigations, the timeline's window as many times, then the workload through the store. */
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
  const large = directRing(0, WORKLOAD);
  const small = directRing(0, SMALL);
  const window: WindowSample[] = [];
  for (let run = 0; run < runs; run += 1) {
    window.push(await measureWindow(large, small));
  }
  // The layout is a fixture, so every run must mount the same windows, and the window must not
  // scale with N: one run that differed is a harness whose readings cannot be reported.
  const mounted = window[window.length - 1];
  if (
    mounted === undefined ||
    window.some(
      (sample) => JSON.stringify(sample) !== JSON.stringify(mounted),
    ) ||
    mounted.small.some(
      (read, index) => read.rows !== mounted.large[index]?.rows,
    )
  ) {
    throw new Error(
      'the mounted window differs between runs or with the array size',
    );
  }
  const { reading: replay, appendMs } = await measureReplay();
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
  const rows = (
    metric: MetricName,
    reads: (sample: WindowSample) => readonly TimelineWindow[],
  ) =>
    distribution(
      metric,
      'nodes',
      'hard',
      BUDGET.timelineDomNodes,
      'measured',
      window.map((sample) => mostRows(reads(sample))),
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
      'timeline-dom-nodes': rows(
        'timeline-dom-nodes',
        (sample) => sample.large,
      ),
      'timeline-dom-nodes-1k': rows(
        'timeline-dom-nodes-1k',
        (sample) => sample.small,
      ),
      timeline_flush: distribution(
        'timeline_flush',
        'ms',
        'informational',
        undefined,
        'measured',
        appendMs,
      ),
      'timeline-append-ms': distribution(
        'timeline-append-ms',
        'ms',
        'informational',
        undefined,
        'measured',
        appendMs,
      ),
    },
    windows: mounted.large,
    replay,
  };
}

describe('perf budget', () => {
  let report: Report;

  // The measurement streams 100 000 appends: 46 s where it was first run, past
  // the target's 60 s hook timeout on a slower runner. Ten times that.
  beforeAll(async () => {
    installTimeline();
    report = await measure();
    console.log(`perf-budget-report ${JSON.stringify(report)}`);
  }, 600_000);

  afterAll(() => {
    FakePerformanceObserver.reset();
    restoreTimeline();
    vi.unstubAllGlobals();
    document.body.replaceChildren();
    window.history.replaceState(null, '', '/');
  });

  describe('Given the console measured 30 times under jsdom', () => {
    it('reports exactly the ten metric names', () => {
      expect(Object.keys(report.metrics)).toEqual([
        'CLS',
        'INP',
        'LCP',
        'shell-cold-mount-ms',
        'shell-dom-nodes',
        'shell-warm-navigate-ms',
        'timeline-dom-nodes',
        'timeline-dom-nodes-1k',
        'timeline_flush',
        'timeline-append-ms',
      ]);
    });

    it('reports 30 samples for every metric but the timed flushes, which the alias repeats', () => {
      const [flushes] = [report.metrics.timeline_flush.n];
      expect(Object.values(report.metrics).map((metric) => metric.n)).toEqual([
        30,
        30,
        30,
        30,
        30,
        30,
        30,
        30,
        flushes,
        flushes,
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

  describe('Given the budgets of PLAN-WEB-001 section 7 and the W3e window', () => {
    it('pins 30 runs, 1,500 shell DOM nodes, 31 timeline rows, LCP 1,500 ms, INP 100 ms and CLS 0.05', () => {
      expect(BUDGET).toEqual({
        runs: 30,
        domNodes: 1500,
        lcpMs: 1500,
        inpMs: 100,
        cls: 0.05,
        timelineDomNodes: 31,
      });
    });

    it('gates both DOM-node counts hard and reports every timing as informational', () => {
      expect(
        Object.values(report.metrics).map((metric) => metric.gate),
      ).toEqual([
        'informational',
        'informational',
        'informational',
        'informational',
        'hard',
        'informational',
        'hard',
        'hard',
        'informational',
        'informational',
      ]);
    });
  });

  describe('Given the timeline mounted over a direct 100k-event array', () => {
    it('mounts as many rows over 100k events as over 1 000 on every run', () => {
      expect(report.metrics['timeline-dom-nodes-1k'].samples).toEqual(
        report.metrics['timeline-dom-nodes'].samples,
      );
    });

    it('keys the first and last mounted rows at every probed offset of the 100 000', () => {
      expect(report.windows).toEqual([
        { offset: 0, first: 0, last: 24, rows: 25 },
        { offset: 1000, first: 45, last: 74, rows: 30 },
        { offset: 1010, first: 45, last: 75, rows: 31 },
        { offset: 1_999_600, first: 99_975, last: 99_999, rows: 25 },
      ]);
    });
  });

  describe('Given the 100k workload streamed through the store into the timeline', () => {
    it('reports the per-flush update time as informational: at least one timed flush, a p50 and a p95', () => {
      const { gate, budget, n, p50, p95 } = report.metrics.timeline_flush;
      expect([
        gate,
        budget,
        n > 0,
        Number.isFinite(p50) && p50 > 0,
        Number.isFinite(p95) && p95 >= p50,
      ]).toEqual(['informational', undefined, true, true, true]);
    });

    it('delivers every seq exactly once, in order, across the drop', () => {
      const { delivered, breaks, junction } = report.replay;
      expect({ delivered, breaks, junction }).toEqual({
        delivered: 100_000,
        breaks: 0,
        junction: [94_999, 95_000],
      });
    });

    it('asks for after=-1 first, resumes from the last seq delivered before the drop, and ends with lastId at the last seq', () => {
      const { cursors, junction, lastId } = report.replay;
      expect({ cursors, junction, lastId }).toEqual({
        cursors: [-1, 94_999],
        junction: [94_999, 95_000],
        lastId: 99_999,
      });
    });

    it('holds the last EVENT_RING_CAP seqs contiguously in the ring, across the junction', () => {
      expect(report.replay.ring).toEqual({
        first: 90_000,
        last: 99_999,
        breaks: 0,
      });
    });

    it('leaves no scroll listener or resize observer behind: each one added was removed', () => {
      // Four listeners, the scroll one and three touch ones of the virtualizer's gesture
      // detector; two observers, the component's that observed the port and the virtualizer's
      // own, which its cleanup constructs only to disconnect.
      expect(report.replay.listeners).toEqual({
        port: { added: 4, removed: 4 },
        resize: { constructed: 2, observed: 1, disconnected: 2 },
      });
    });
  });

  describe('Given the hard gates', () => {
    const withMetric = (name: MetricName, p95: number): Report => ({
      ...report,
      metrics: { ...report.metrics, [name]: { ...report.metrics[name], p95 } },
    });

    it('find no violation in the measured console', () => {
      expect(violations(report)).toEqual([]);
    });

    it('flag a DOM-node count over its budget', () => {
      expect(violations(withMetric('shell-dom-nodes', 1501))).toEqual([
        'shell-dom-nodes: p95 1501 nodes exceeds the budget of 1500 nodes',
      ]);
    });

    it('flag a timeline that mounts its whole ring', () => {
      const unbounded: Report = {
        ...report,
        metrics: {
          ...report.metrics,
          'timeline-dom-nodes': distribution(
            'timeline-dom-nodes',
            'nodes',
            'hard',
            BUDGET.timelineDomNodes,
            'synthetic',
            Array<number>(BUDGET.runs).fill(WORKLOAD),
          ),
        },
      };
      expect(violations(unbounded)).toEqual([
        'timeline-dom-nodes: p95 100000 nodes exceeds the budget of 31 nodes',
      ]);
    });

    it('never flag an informational metric, however far over its target', () => {
      expect(violations(withMetric('LCP', 9999))).toEqual([]);
    });
  });
});
