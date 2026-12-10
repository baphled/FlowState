<script setup lang="ts">
// EventTimeline (W3d): the session's event ring as a virtual list. Only the rows of the viewport
// plus an overscan are mounted, whatever the ring's size (W3c caps it; W3e calibrates the cap),
// so the DOM stays bounded while the reader scrolls ten thousand events. The ring is the store's
// frozen `events`, passed as a prop and only ever read.
//
// Two reading positions survive an append. Pinned to the tail, within PIN_TAIL_PX of the bottom,
// the view follows the newest event. Scrolled up, the event at the top of the viewport stays
// there by its `seq`: an append at the cap evicts the oldest events and shifts every index, so
// the offset moves by the rows evicted before the anchor, and an anchor that was itself evicted
// re-anchors to the oldest remaining event.
//
// The list is labelled but not a live region, so appended rows are not announced. Everything the
// virtualizer observes is released on unmount: its scroll listener, and the ResizeObserver this
// component hands it, whose release disconnects it (the core's own observer only unobserves).
import { useVirtualizer } from '@tanstack/vue-virtual';
import type { Rect, Virtualizer } from '@tanstack/vue-virtual';
import { computed, ref, watch } from 'vue';
import type { SessionEvent } from '../../api/sse';

/** The fixed height of one row, so every row's place is known without measuring it. */
const ROW_HEIGHT = 20;
/** Rows mounted above and below the viewport, so a short scroll mounts nothing. */
const OVERSCAN = 5;
/** How far from the bottom (px) still counts as reading the tail. */
const PIN_TAIL_PX = 8;

const props = defineProps<{
  /** The store's frozen ring, oldest first; every event carries its immutable `seq`. */
  events: readonly SessionEvent[];
}>();

const scrollElement = ref<HTMLElement | null>(null);

/**
 * The event at `index` of the ring. The virtualizer asks only for indexes below the count it was
 * given with the ring, so a miss is a bug and is thrown, never papered over with another key.
 */
const eventAt = (
  ring: readonly SessionEvent[],
  index: number,
): SessionEvent => {
  const event = ring[index];
  if (event === undefined)
    throw new RangeError(`no event at ${index} in a ring of ${ring.length}`);
  return event;
};

/**
 * Reports the viewport's client box now and on every resize. Without a ResizeObserver (jsdom, old
 * engines) the one measurement stands, as in the core's own observer; unlike it, the release
 * disconnects the observer outright, so an unmount leaves none behind.
 */
const observeViewport = (
  instance: Virtualizer<HTMLElement, HTMLElement>,
  report: (rect: Rect) => void,
): (() => void) => {
  // The core calls its observers only while it holds the scroll element.
  const element = instance.scrollElement!;
  const measure = (): void =>
    report({
      width: Math.round(element.clientWidth),
      height: Math.round(element.clientHeight),
    });
  measure();
  if (typeof ResizeObserver === 'undefined') return () => {};
  const observer = new ResizeObserver(measure);
  observer.observe(element);
  return () => observer.disconnect();
};

/** The options are rebuilt whenever the ring changes, so the count and the keys follow it. */
const virtualizer = useVirtualizer<HTMLElement, HTMLElement>(
  computed(() => {
    const ring = props.events;
    return {
      count: ring.length,
      getScrollElement: () => scrollElement.value,
      estimateSize: () => ROW_HEIGHT,
      overscan: OVERSCAN,
      getItemKey: (index: number): number => eventAt(ring, index).seq,
      observeElementRect: observeViewport,
    };
  }),
);

/** The mounted window: every virtual row paired with its event. */
const rows = computed(() => {
  const ring = props.events;
  return virtualizer.value.getVirtualItems().map((row) => {
    const event = eventAt(ring, row.index);
    return { key: event.seq, start: row.start, size: row.size, event };
  });
});

/**
 * Keeps the reader's place across an append. Runs after the DOM carries the new size, so a scroll
 * to the new bottom is not clamped to the old one, and still before the browser paints.
 */
watch(
  () => props.events,
  (ring, previous) => {
    // A ring change arrives only while mounted, so the port exists. Its layout is already the new
    // one, so the distance to the bottom is taken from the previous ring, the one in view.
    const port = scrollElement.value!;
    const list = virtualizer.value;
    const offset = port.scrollTop;
    const fromBottom =
      previous.length * ROW_HEIGHT - port.clientHeight - offset;
    if (fromBottom <= PIN_TAIL_PX) {
      if (ring.length > 0)
        list.scrollToIndex(ring.length - 1, { align: 'end' });
      return;
    }
    // Clamped at 0: an overscroll bounce above the top reports a negative offset.
    const top = Math.max(
      0,
      Math.min(Math.floor(offset / ROW_HEIGHT), previous.length - 1),
    );
    // An anchored seq that was evicted is not found, which re-anchors to the oldest remaining.
    const index = Math.max(
      ring.findIndex((event) => event.seq === previous[top]?.seq),
      0,
    );
    const target = index * ROW_HEIGHT + (offset - top * ROW_HEIGHT);
    if (target !== offset) list.scrollToOffset(target);
  },
  { flush: 'post' },
);
</script>

<template>
  <div
    ref="scrollElement"
    class="event-timeline"
    role="list"
    aria-label="Session events"
    tabindex="0"
  >
    <div
      class="event-timeline__sizer"
      :style="{ height: `${virtualizer.getTotalSize()}px` }"
    >
      <div
        v-for="row in rows"
        :key="row.key"
        class="event-timeline__row"
        role="listitem"
        :data-seq="row.event.seq"
        :style="{
          height: `${row.size}px`,
          transform: `translateY(${row.start}px)`,
        }"
      >
        <span class="event-timeline__seq">{{ row.event.seq }}</span>
        <span class="event-timeline__type">{{ row.event.type }}</span>
        <span class="event-timeline__actor">{{ row.event.actor }}</span>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* The scroll port bounds itself rather than relying on a sized parent: a parent with no definite
   height would let it grow to its content and the virtualiser would mount every row. A host may
   override the height through --fs-timeline-height; the rows are placed inside the sizer. */
.event-timeline {
  height: var(--fs-timeline-height, min(60vh, 32rem));
  overflow-y: auto;
  contain: strict;
}

.event-timeline__sizer {
  position: relative;
}

.event-timeline__row {
  position: absolute;
  top: 0;
  left: 0;
  width: 100%;
  overflow: hidden;
  white-space: nowrap;
}
</style>
