<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue';

/**
 * StateView: the console's async-state container, a headless wrapper for W4a's list and detail
 * views that renders EXACTLY ONE region for its `status` prop. The inactive regions are absent
 * from the DOM (a `v-if` chain, never display-hidden), so a screen reader is never shown a stale
 * region. Each region root carries its `data-region` name for selection and `tabindex="-1"`, so it
 * is programmatically focusable without joining the tab order.
 *
 * Regions:
 * - `loading`: `role="status"` (a polite live region) named and labelled by `label`, "Loading" by
 *   default; its visible text is its accessible name.
 * - `empty`: a `role="region"` landmark named by `label` ("Empty" by default), carrying the
 *   empty-state `message` ("Nothing to show" by default).
 * - `error`: `role="alert"` (assertive), carrying the error `message` ("Something went wrong" by
 *   default) and a named `retry` slot, empty by default, for the consumer's retry control. It has
 *   no accessible name unless `label` gives one: the message is what gets announced.
 * - `ready`: the default slot, passed through unchanged for short or long content.
 *
 * Focus management: `status` is watched with the default `pre` flush, so the callback runs while
 * the DOM still shows the outgoing region. When that region holds `document.activeElement` (the
 * retry button, or the root an earlier move landed on), focus moves to the incoming region's root
 * once the DOM has been patched, so a retry that flips `error` to `loading` never drops keyboard
 * focus to the body. Focus elsewhere is left alone.
 */

/** The async states a view can be in; exactly one region renders for each. */
type Status = 'loading' | 'empty' | 'error' | 'ready';

/** The props of StateView. */
interface Props {
  /** The state to render: `loading`, `empty`, `error` or `ready`. */
  status: Status;
  /** The empty-state or error text; the `empty` and `error` regions carry it. */
  message?: string;
  /** The accessible name of the `loading` and `empty` regions: "Loading" and "Empty" by default. */
  label?: string;
}

const props = defineProps<Props>();

/** The root of the region currently rendered; rebound to the incoming root on every status change. */
const region = ref<HTMLElement | null>(null);

/** The accessible name, and the visible text, of the loading region. */
const loadingName = computed(() => props.label ?? 'Loading');

// The callback runs before the DOM updates, so `region` is still the outgoing root and
// document.activeElement is still whatever was focused inside it; nextTick resolves once the
// incoming root is in place. The ref is read again after the await because it is rebound to the
// incoming root by the patch; it is null only if the view itself was unmounted in that same tick.
watch(
  () => props.status,
  async () => {
    const outgoing = region.value;
    const active = document.activeElement;
    if (outgoing !== null && outgoing.contains(active)) {
      await nextTick();
      region.value?.focus();
    }
  },
);
</script>

<template>
  <div
    v-if="status === 'loading'"
    ref="region"
    role="status"
    :aria-label="loadingName"
    tabindex="-1"
    data-region="loading"
  >
    {{ loadingName }}
  </div>
  <div
    v-else-if="status === 'empty'"
    ref="region"
    role="region"
    :aria-label="label ?? 'Empty'"
    tabindex="-1"
    data-region="empty"
  >
    {{ message ?? 'Nothing to show' }}
  </div>
  <div
    v-else-if="status === 'error'"
    ref="region"
    role="alert"
    :aria-label="label"
    tabindex="-1"
    data-region="error"
  >
    {{ message ?? 'Something went wrong' }}
    <slot name="retry" />
  </div>
  <div
    v-else-if="status === 'ready'"
    ref="region"
    tabindex="-1"
    data-region="ready"
  >
    <slot />
  </div>
</template>
