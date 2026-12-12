<script setup lang="ts">
/**
 * SessionBudget (W4d): the budget of one session and the control that sets its shared pool, over
 * the W4d budget store. It loads the budget on mount, whenever `sessionId` changes and whenever
 * `reload` changes (the page bumps it when a run is accepted or a job ends, as the reservation
 * changes then). The values are a plain list (the e2e specs locate the page's one `dl`, so a second would break them): `reserved`, `budget_pool` and `available` in
 * `data-budget-reserved`, `-pool` and `-available`; a null pool shows `data-budget-no-pool` and
 * its attributes stay empty, as nothing is invented. The labelled field takes a positive integer:
 * Set is natively disabled for anything else and while a set is in flight, and one click is one
 * request carrying exactly `{"pool": N}`. A failed set leaves the shown values as they were and
 * shows one `role="alert"`.
 *
 * The store is a singleton, so a local flag records that THIS component asked for the set of the
 * current session; it is cleared when the session changes, so another session's failure is never
 * shown. The budget is shown only while it names the current `sessionId`.
 */
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import BaseButton from '../../components/BaseButton.vue';
import { useSessionBudgetStore } from '../../stores/session/budget';

/** The props of SessionBudget. */
interface Props {
  /** The session whose budget is shown: untrusted input the store percent-encodes and refuses when empty, blank or dot-only. */
  sessionId: string;
  /** The bearer token sent as `Authorization: Bearer` when set. */
  token?: string;
  /** A counter whose change reloads the budget. */
  reload?: number;
}

const props = defineProps<Props>();
const store = useSessionBudgetStore();

/** The text of the pool field. */
const draft = ref('');

/** Whether THIS component asked for a set of the current session. */
const setRequested = ref(false);

/** The pool the field holds when it is a positive integer, else undefined. */
const pool = computed((): number | undefined => {
  const text = draft.value.trim();
  const n = /^\d+$/.test(text) ? Number(text) : NaN;
  return Number.isSafeInteger(n) && n > 0 ? n : undefined;
});

/** The budget shown: the held one, only while it names the current session. */
const shown = computed(() =>
  store.budget?.session_id === props.sessionId ? store.budget : null,
);

/** Whether this component's set is in flight. */
const setting = computed(
  () => setRequested.value && store.setStatus === 'loading',
);

/** The failure to show, else none: this component's failed set, else a failed load. */
const failure = computed(() =>
  setRequested.value && store.setStatus === 'error'
    ? store.setError
    : store.loadStatus === 'error'
      ? store.loadError
      : undefined,
);

/** Loads the budget of the current session. */
function load(): void {
  void store.load(props.sessionId, { token: props.token });
}

watch(
  () => props.sessionId,
  () => {
    setRequested.value = false;
  },
);
watch(() => [props.sessionId, props.reload], load, { immediate: true });
onBeforeUnmount(() => store.clear());

/** Sets the pool to the field's value; nothing is sent for an invalid field or while a set is in flight. */
function submit(): void {
  if (pool.value === undefined || store.setStatus === 'loading') return;
  setRequested.value = true;
  void store.setPool(props.sessionId, pool.value, { token: props.token });
}
</script>

<template>
  <section aria-label="Budget" data-control="budget">
    <ul>
      <li>
        Reserved:
        <span :data-budget-reserved="shown?.reserved">{{
          shown?.reserved
        }}</span>
      </li>
      <li>
        Pool:
        <span :data-budget-pool="shown?.budget_pool ?? ''">
          <template v-if="shown !== null && shown.budget_pool === null">
            <span data-budget-no-pool>No pool declared</span>
          </template>
          <template v-else>{{ shown?.budget_pool }}</template>
        </span>
      </li>
      <li>
        Available:
        <span :data-budget-available="shown?.available ?? ''">{{
          shown?.available
        }}</span>
      </li>
    </ul>
    <label for="budget-pool">Set pool (positive whole number)</label>
    <input
      id="budget-pool"
      v-model="draft"
      type="text"
      inputmode="numeric"
      autocomplete="off"
      @keydown.enter.prevent="submit"
    />
    <BaseButton
      :disabled="pool === undefined || setting"
      :loading="setting"
      @click="submit"
    >
      Set pool
    </BaseButton>
    <div v-if="failure" role="alert">{{ failure.message }}</div>
  </section>
</template>
