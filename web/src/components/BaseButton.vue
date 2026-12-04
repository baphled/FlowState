<script setup lang="ts">
/**
 * BaseButton: the console's headless button primitive, a native `<button type="button">`, so it is
 * focusable and keyboard-operable (Enter, Space) with no custom key handling and is never a
 * `submit` trap. Its default slot is its accessible name unless the `ariaLabel` prop supplies one.
 *
 * States:
 * - `disabled` sets the native `disabled` attribute: the browser drops the click and removes the
 *   button from the tab order.
 * - `loading` sets `aria-busy="true"` and swallows activation (no `click` is emitted) while the
 *   button STAYS focusable (no native `disabled`), so keyboard focus is kept where a flow shows
 *   progress. `aria-busy` is rarely announced by screen readers: a documented limitation,
 *   revisited when a live-status primitive lands.
 *
 * The `click` event is emitted only when neither `disabled` nor `loading` is set. The focus ring
 * is the `:focus-visible` outline of the scoped style: `var(--fs-focus-ring, ...)` with a
 * hard-coded fallback, so it works before the token file is globally loaded.
 */

/** The props of BaseButton. */
interface Props {
  /** Sets the native `disabled` attribute: no click is emitted and the button leaves the tab order. */
  disabled?: boolean;
  /** Sets `aria-busy="true"` and swallows activation; the button stays focusable (no native `disabled`). */
  loading?: boolean;
  /** The accessible name, as `aria-label`, for a button whose slot carries no text. */
  ariaLabel?: string;
}

/** The events BaseButton emits. */
interface Emits {
  /** An activation, emitted only when neither `disabled` nor `loading` is set. */
  click: [nativeEvent: MouseEvent];
}

const props = defineProps<Props>();
const emit = defineEmits<Emits>();

/** Forwards the native click as `click`, unless the button is `disabled` or `loading`. */
function onClick(nativeEvent: MouseEvent): void {
  if (props.disabled || props.loading) {
    return;
  }
  emit('click', nativeEvent);
}
</script>

<template>
  <button
    type="button"
    :disabled="disabled"
    :aria-busy="loading ? 'true' : undefined"
    :aria-label="ariaLabel"
    @click="onClick"
  >
    <slot />
  </button>
</template>

<style scoped>
button:focus-visible {
  outline: var(--fs-focus-ring, 2px solid currentColor);
}
</style>
