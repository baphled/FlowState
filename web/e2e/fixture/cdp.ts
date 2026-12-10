import type { CDPSession, Page } from '@playwright/test';

// TEST-ONLY. Chrome DevTools Protocol helpers for the real-browser qualification harness
// (web/e2e/perf): D7's CPU and network throttling, forced-GC DOM counters and a tracker of the
// console's event-stream requests. Chromium only; every helper runs over a Playwright CDPSession.

/** A network profile as the throttling decision names it; rates are megabits per second. */
export interface NetworkProfile {
  readonly name: string;
  readonly latencyMs: number;
  readonly downloadMbps: number;
  readonly uploadMbps: number;
}

/** D7's `slow-4g-lighthouse` profile: 150 ms RTT, 1.6 Mbps down, 0.75 Mbps up. */
export const SLOW_4G_LIGHTHOUSE: NetworkProfile = {
  name: 'slow-4g-lighthouse',
  latencyMs: 150,
  downloadMbps: 1.6,
  uploadMbps: 0.75,
};

/** D7's CPU throttling rate for every timing measurement. */
export const CPU_RATE = 4;

/** Megabits per second as the bytes per second CDP takes. */
const bytesPerSecond = (mbps: number): number => (mbps * 1_000_000) / 8;

/**
 * Throttles the page's CPU (`cpuRate` times slower) and network. The returned session must stay
 * attached for the emulation to hold, so the caller never detaches it before the page closes.
 */
export async function throttle(
  page: Page,
  cpuRate: number,
  network: NetworkProfile,
): Promise<CDPSession> {
  const session = await page.context().newCDPSession(page);
  await session.send('Emulation.setCPUThrottlingRate', { rate: cpuRate });
  await session.send('Network.enable');
  await session.send('Network.emulateNetworkConditions', {
    offline: false,
    latency: network.latencyMs,
    downloadThroughput: bytesPerSecond(network.downloadMbps),
    uploadThroughput: bytesPerSecond(network.uploadMbps),
  });
  return session;
}

/** The renderer's live counts, read after a forced garbage collection. */
export interface DomCounters {
  readonly nodes: number;
  readonly documents: number;
  readonly jsEventListeners: number;
}

/** Collects garbage twice (so finalisers and weak references settle), then reads the DOM counters. */
export async function domCounters(page: Page): Promise<DomCounters> {
  const session = await page.context().newCDPSession(page);
  try {
    await session.send('HeapProfiler.enable');
    await session.send('HeapProfiler.collectGarbage');
    await session.send('HeapProfiler.collectGarbage');
    return await session.send('Memory.getDOMCounters');
  } finally {
    await session.detach();
  }
}

/** One tracked event-stream request. */
export interface TrackedStream {
  readonly url: string;
  state: 'started' | 'finished' | 'failed';
}

/** What `streamTracker` returns. */
export interface StreamTracker {
  /** Every request seen whose URL path ends in `/events/stream`, in start order. */
  readonly streams: () => readonly TrackedStream[];
  /** The tracked requests that have neither finished nor failed. */
  readonly open: () => readonly TrackedStream[];
}

/** Records every `/events/stream` request of the page and whether it has finished or failed (an aborted fetch fails). */
export function streamTracker(page: Page): StreamTracker {
  const seen = new Map<unknown, TrackedStream>();
  page.on('request', (request) => {
    if (new URL(request.url()).pathname.endsWith('/events/stream'))
      seen.set(request, { url: request.url(), state: 'started' });
  });
  const settle = (request: unknown, state: 'finished' | 'failed'): void => {
    const entry = seen.get(request);
    if (entry) entry.state = state;
  };
  page.on('requestfinished', (request) => settle(request, 'finished'));
  page.on('requestfailed', (request) => settle(request, 'failed'));
  return {
    streams: () => [...seen.values()],
    open: () => [...seen.values()].filter((s) => s.state === 'started'),
  };
}

/** Collects garbage twice, then reads the renderer's used JS heap in bytes. */
export async function heapUsed(page: Page): Promise<number> {
  const session = await page.context().newCDPSession(page);
  try {
    await session.send('HeapProfiler.enable');
    await session.send('HeapProfiler.collectGarbage');
    await session.send('HeapProfiler.collectGarbage');
    const usage = await session.send('Runtime.getHeapUsage');
    return usage.usedSize;
  } finally {
    await session.detach();
  }
}

/** What `frameSampler` returns. */
export interface FrameSampler {
  /** Starts the in-page requestAnimationFrame loop; a second start restarts the recording. */
  start(): Promise<void>;
  /** Stops the loop and returns the frame-to-frame deltas in milliseconds, in order. */
  stop(): Promise<number[]>;
}

/** Records the page's frame deltas with an in-page requestAnimationFrame loop. */
export function frameSampler(page: Page): FrameSampler {
  return {
    start: () =>
      page.evaluate(() => {
        const w = window as unknown as {
          __frames?: { deltas: number[]; running: boolean };
        };
        if (w.__frames) w.__frames.running = false;
        const state = { deltas: [] as number[], running: true };
        w.__frames = state;
        let last = performance.now();
        const tick = (now: number): void => {
          if (!state.running) return;
          state.deltas.push(now - last);
          last = now;
          requestAnimationFrame(tick);
        };
        requestAnimationFrame(tick);
      }),
    stop: () =>
      page.evaluate(() => {
        const w = window as unknown as {
          __frames?: { deltas: number[]; running: boolean };
        };
        if (!w.__frames) return [];
        w.__frames.running = false;
        return w.__frames.deltas;
      }),
  };
}
