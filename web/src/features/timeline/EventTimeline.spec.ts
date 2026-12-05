import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { defineComponent, h, nextTick, type PropType } from 'vue';
import type { SessionEvent } from '../../api/sse';
import EventTimeline from './EventTimeline.vue';

// The W3d oracle: one Given per clause and one expectation per spec, each an exact count, a seq
// key, a scroll offset or a recorded call, never rendered text. jsdom has no layout, so the
// fixture gives the scroll port one: a 400 px client box, a scroll height of at least the sizer
// the component renders, and a `scrollTo` that moves the offset and fires the scroll event a
// browser would. The component's rows are a fixed 20 px with an overscan of 5, so the window
// at offset 1000 is rows 50..69 plus 45..49 and 70..74: 30 mounted rows, keyed seq 45..74.

const ROW = 20;
const OVERSCAN = 5;
const VIEWPORT = 400;
/** The mounted rows of a window in the middle of a ring: the viewport's rows plus the overscan on each side. */
const WINDOW = VIEWPORT / ROW + OVERSCAN * 2;
/** The bottom offset of a 100-event ring: 2000 px of rows in a 400 px port. */
const BOTTOM = 100 * ROW - VIEWPORT;
/** The ring cap of the W3c store: one more append evicts the oldest event. */
const CAP = 10_000;
const CAP_BOTTOM = CAP * ROW - VIEWPORT;

const event = (seq: number): SessionEvent =>
  Object.freeze({
    session_id: 's',
    seq,
    created_at_utc: 't',
    actor: 'a',
    type: 't',
    payload: {},
    payload_sha256: 'x',
  });

/** A frozen ring holding seq `from`..`to - 1`, oldest first. */
const ring = (from: number, to: number): readonly SessionEvent[] =>
  Object.freeze(
    Array.from({ length: to - from }, (_, index) => event(from + index)),
  );

type Port = {
  element: HTMLElement;
  /** Scrolls like a browser: clamped to the content, and silent when the offset does not move. */
  scrollTo: (top: number) => void;
  offset: () => number;
};

/** Lays out the scroll port: the viewport, the content height and `scrollTo` on one element. */
function layOut(element: HTMLElement): Port {
  const content = (): number =>
    Math.max(
      VIEWPORT,
      parseFloat(
        (element.firstElementChild as HTMLElement | null)?.style.height ?? '0',
      ),
    );
  Object.defineProperty(element, 'clientHeight', {
    get: () => VIEWPORT,
    configurable: true,
  });
  Object.defineProperty(element, 'clientWidth', {
    get: () => 300,
    configurable: true,
  });
  Object.defineProperty(element, 'scrollHeight', {
    get: content,
    configurable: true,
  });
  const scrollTo = (top: number): void => {
    const next = Math.max(0, Math.min(top, content() - VIEWPORT));
    if (next === element.scrollTop) return;
    element.scrollTop = next;
    element.dispatchEvent(new Event('scroll'));
  };
  Object.defineProperty(element, 'scrollTo', {
    value: (options: ScrollToOptions) => scrollTo(options.top ?? 0),
    configurable: true,
  });
  return { element, scrollTo, offset: () => element.scrollTop };
}

/** A stand-in ResizeObserver that records its calls; the component observes the port with it. */
class RecordingResizeObserver {
  static instances: RecordingResizeObserver[] = [];
  observe = vi.fn();
  unobserve = vi.fn();
  disconnect = vi.fn();
  constructor(readonly callback: ResizeObserverCallback) {
    RecordingResizeObserver.instances.push(this);
  }
}

/** A frozen ring behind a proxy that records every mutation attempt and every read of a mutator. */
function guarded(ring: readonly SessionEvent[]) {
  const MUTATORS = new Set([
    'copyWithin',
    'fill',
    'pop',
    'push',
    'reverse',
    'shift',
    'sort',
    'splice',
    'unshift',
  ]);
  const attempts: string[] = [];
  const proxy = new Proxy(ring, {
    get: (target, key) => {
      if (typeof key === 'string' && MUTATORS.has(key)) attempts.push(key);
      return Reflect.get(target, key);
    },
    set: (_target, key) => {
      attempts.push(`set ${String(key)}`);
      return false;
    },
    deleteProperty: (_target, key) => {
      attempts.push(`delete ${String(key)}`);
      return false;
    },
  });
  return { proxy, attempts };
}

/** The seq keys of the mounted rows, first to last. */
const seqs = (wrapper: VueWrapper): number[] =>
  wrapper
    .findAll('[role="listitem"]')
    .map((row) => Number(row.attributes('data-seq')));

/** The element of the mounted row at `position`: its identity is what a seq key preserves. */
const rowElement = (wrapper: VueWrapper, position: number): Element => {
  const row = wrapper.findAll('[role="listitem"]')[position];
  if (!row) throw new RangeError(`no mounted row at ${position}`);
  return row.element;
};

/** The seq of the row under the top edge of the port: the last mounted row placed at or above it. */
const topSeq = (wrapper: VueWrapper, port: Port): number => {
  let seq = Number.NaN;
  for (const row of wrapper.findAll('[role="listitem"]')) {
    const top = Number(
      (row.element as HTMLElement).style.transform.match(
        /translateY\(([\d.]+)px\)/,
      )?.[1],
    );
    if (top <= port.offset()) seq = Number(row.attributes('data-seq'));
  }
  return seq;
};

type Spy = { mock: { calls: unknown[][]; contexts: unknown[] } };

/** How many `scroll` listeners the spied method received for `element`. */
const scrollCalls = (spy: Spy, element: HTMLElement): number =>
  spy.mock.calls.filter(
    (call, index) =>
      call[0] === 'scroll' && spy.mock.contexts[index] === element,
  ).length;

const mounted: VueWrapper[] = [];

/** The host owns the ring prop, as the session view will; its root is not the scroll port. */
const Host = defineComponent({
  props: {
    events: {
      type: Array as PropType<readonly SessionEvent[]>,
      required: true,
    },
  },
  setup: (props) => () =>
    h('section', [h(EventTimeline, { events: props.events })]),
});

/** Mounts the timeline over `events` in a laid-out port, scrolls to `offset` and lets it settle. */
async function timeline(events: readonly SessionEvent[], offset = 0) {
  const wrapper = mount(Host, { props: { events } });
  mounted.push(wrapper);
  const port = layOut(wrapper.find('[role="list"]').element as HTMLElement);
  await flushPromises();
  port.scrollTo(offset);
  await nextTick();
  return { wrapper, port };
}

/** Mounts over `events`, then unmounts: what the spies recorded is what the component released. */
async function unmounted(events: readonly SessionEvent[]): Promise<Port> {
  const { wrapper, port } = await timeline(events);
  wrapper.unmount();
  mounted.splice(mounted.indexOf(wrapper), 1);
  return port;
}

describe('EventTimeline', () => {
  let addSpy: Spy;
  let removeSpy: Spy;

  beforeEach(() => {
    RecordingResizeObserver.instances = [];
    vi.stubGlobal('ResizeObserver', RecordingResizeObserver);
    addSpy = vi.spyOn(EventTarget.prototype, 'addEventListener');
    removeSpy = vi.spyOn(EventTarget.prototype, 'removeEventListener');
  });

  afterEach(() => {
    for (const wrapper of mounted.splice(0)) wrapper.unmount();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  describe('Given an empty ring', () => {
    it('mounts no row', async () => {
      const { wrapper } = await timeline(ring(0, 0));
      expect(seqs(wrapper).length).toBe(0);
    });
  });

  describe('Given a ring of 10 000 events scrolled to offset 1000', () => {
    it('mounts exactly the rows of the viewport plus the overscan on each side', async () => {
      const { wrapper } = await timeline(ring(0, CAP), 1000);
      expect(seqs(wrapper).length).toBe(WINDOW);
    });
  });

  describe('Given a ring of 100 events scrolled to offset 1000', () => {
    it('mounts the same number of rows as the 10 000-event ring', async () => {
      const { wrapper } = await timeline(ring(0, 100), 1000);
      expect(seqs(wrapper).length).toBe(WINDOW);
    });

    it('keys the first and last mounted rows with the seqs at the edges of the window', async () => {
      const { wrapper } = await timeline(ring(0, 100), 1000);
      const keys = seqs(wrapper);
      expect([keys.at(0), keys.at(-1)]).toEqual([45, 74]);
    });
  });

  describe('Given the view at the bottom of a 100-event ring', () => {
    it('scrolls to the new bottom when an event is appended', async () => {
      const { wrapper, port } = await timeline(ring(0, 100), BOTTOM);
      await wrapper.setProps({ events: ring(0, 101) });
      expect(port.offset()).toBe(BOTTOM + ROW);
    });

    it('mounts the appended event as the last row', async () => {
      const { wrapper } = await timeline(ring(0, 100), BOTTOM);
      await wrapper.setProps({ events: ring(0, 101) });
      expect(seqs(wrapper).at(-1)).toBe(100);
    });
  });

  describe('Given the view 8 px above the bottom of a 100-event ring', () => {
    it('still follows an appended event', async () => {
      const { wrapper, port } = await timeline(ring(0, 100), BOTTOM - 8);
      await wrapper.setProps({ events: ring(0, 101) });
      expect(port.offset()).toBe(BOTTOM + ROW);
    });
  });

  describe('Given the view 9 px above the bottom of a 100-event ring', () => {
    it('keeps the row at the top of the port in place instead of following', async () => {
      const { wrapper, port } = await timeline(ring(0, 100), BOTTOM - 9);
      await wrapper.setProps({ events: ring(0, 101) });
      expect(topSeq(wrapper, port)).toBe(79);
    });
  });

  describe('Given the view scrolled 1000 px into a 100-event ring', () => {
    it('keeps the seq at the top of the port when an event is appended', async () => {
      const { wrapper, port } = await timeline(ring(0, 100), 1000);
      await wrapper.setProps({ events: ring(0, 101) });
      expect(topSeq(wrapper, port)).toBe(50);
    });
  });

  describe('Given the view scrolled 1000 px into a ring at the cap', () => {
    // Appending seq 10 000 evicts seq 0, so every surviving event moves one index up.
    const appendAtCap = async () => {
      const { wrapper, port } = await timeline(ring(0, CAP), 1000);
      await wrapper.setProps({ events: ring(1, CAP + 1) });
      return { wrapper, port };
    };

    it('moves the offset up by the one evicted row', async () => {
      const { port } = await appendAtCap();
      expect(port.offset()).toBe(1000 - ROW);
    });

    it('keeps the seq at the top of the port across the eviction', async () => {
      const { wrapper, port } = await appendAtCap();
      expect(topSeq(wrapper, port)).toBe(50);
    });
  });

  describe('Given the view at the bottom of a ring at the cap', () => {
    // The window's seqs shift by one: 9975..9999, then 9976..10000. A row keyed by its seq
    // keeps its element at the shifted index; one keyed by its index would keep the element at
    // the old index and repaint it.
    it('keeps the row of a surviving seq as the same element', async () => {
      const { wrapper } = await timeline(ring(0, CAP), CAP_BOTTOM);
      const seq9980 = rowElement(wrapper, 5);
      await wrapper.setProps({ events: ring(1, CAP + 1) });
      expect(rowElement(wrapper, 4)).toBe(seq9980);
    });
  });

  describe('Given the view 10 px into a ring at the cap', () => {
    it('re-anchors to the oldest remaining seq once the anchored one is evicted', async () => {
      const { wrapper, port } = await timeline(ring(0, CAP), 10);
      await wrapper.setProps({ events: ring(1, CAP + 1) });
      expect(topSeq(wrapper, port)).toBe(1);
    });
  });

  describe('Given the view at the bottom of a 100-event ring that then empties', () => {
    it('mounts no row', async () => {
      const { wrapper } = await timeline(ring(0, 100), BOTTOM);
      await wrapper.setProps({ events: ring(0, 0) });
      expect(seqs(wrapper).length).toBe(0);
    });
  });

  describe('Given a mounted timeline', () => {
    it('disconnects the ResizeObserver that observed the port', async () => {
      await unmounted(ring(0, 100));
      expect(
        RecordingResizeObserver.instances
          .filter((observer) => observer.observe.mock.calls.length > 0)
          .map((observer) => observer.disconnect.mock.calls.length),
      ).toEqual([1]);
    });

    it('leaves no ResizeObserver connected', async () => {
      await unmounted(ring(0, 100));
      expect(
        RecordingResizeObserver.instances.filter(
          (observer) => observer.disconnect.mock.calls.length === 0,
        ).length,
      ).toBe(0);
    });

    it('removes the one scroll listener it added to the port', async () => {
      const port = await unmounted(ring(0, 100));
      expect([
        scrollCalls(addSpy, port.element),
        scrollCalls(removeSpy, port.element),
      ]).toEqual([1, 1]);
    });
  });

  describe('Given an environment without a ResizeObserver', () => {
    it('still adds and removes the scroll listener it scrolls by', async () => {
      vi.stubGlobal('ResizeObserver', undefined);
      const port = await unmounted(ring(0, 100));
      expect([
        scrollCalls(addSpy, port.element),
        scrollCalls(removeSpy, port.element),
      ]).toEqual([1, 1]);
    });
  });

  describe('Given a frozen ring behind a proxy recording every mutation', () => {
    it('mounts without throwing', async () => {
      let thrown: unknown;
      try {
        await timeline(guarded(ring(0, 100)).proxy);
      } catch (error) {
        thrown = error;
      }
      expect(thrown).toBeUndefined();
    });

    it('attempts no mutation and reads no array mutator', async () => {
      const { proxy, attempts } = guarded(ring(0, 100));
      await timeline(proxy);
      expect(attempts).toEqual([]);
    });
  });
});
