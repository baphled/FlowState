<script setup lang="ts">
/**
 * SwarmControls (W7b): validate and start a durable swarm job on one root session. A labelled path
 * field (a hint tied to it by `aria-describedby` says it is a manifest path on the server host, and
 * must be absolute: the server refuses a relative one) and a labelled budget field (a positive
 * integer), a Validate button and a Start button. Validate posts the path through the W7b validate
 * store, which this component owns the lifecycle of (reset on a session change and on unmount);
 * editing the path clears the validation; the validated manifest name is exposed in
 * `data-swarm-name`. Start is natively disabled unless the current path is the validated one, the
 * budget is a positive integer, the session is `active`, no job is active and the shared jobs
 * store's run is not `loading` (an in-flight guard, so a double click sends one request); it starts
 * the swarm through that store's `run` and emits `runAccepted` once the run settled ready. It never
 * calls the jobs store's `load` or `reset`: RunControls owns that lifecycle, the job's refresh and
 * the Cancel. A validate failure is this component's one `role="alert"`; a start failure lands in
 * the jobs store's `runError`, which RunControls shows once. The synchronous swarm run route is
 * never called.
 */
import { computed, onUnmounted, ref, watch } from 'vue';
import BaseButton from '../../components/BaseButton.vue';
import { useSessionJobsStore } from '../../stores/session/jobs';
import { useSwarmValidateStore } from '../../stores/swarm/validate';

/** The props of SwarmControls. */
interface Props {
  /** The root session the swarm runs on: the `{id}` of the route, untrusted input the store percent-encodes. */
  sessionId: string;
  /** The session's status: only `active` can start a swarm (the server refuses any other). */
  sessionStatus: string;
  /** The bearer token sent as `Authorization: Bearer` when set; nothing is sent while it is unset. */
  token?: string;
}

/** The events SwarmControls emits. */
interface Emits {
  /** Emitted once when a swarm start was accepted and the jobs reloaded after it. */
  runAccepted: [];
}

const PATH_HINT_ID = 'swarm-path-hint';

const props = defineProps<Props>();
const emit = defineEmits<Emits>();
const jobs = useSessionJobsStore();
const checked = useSwarmValidateStore();

/** The typed manifest path. */
const path = ref('');

/** The typed budget, as text: a positive integer is required to start. */
const budget = ref('');

/** The budget as a number when the text is a positive integer, else null. */
const budgetValue = computed<number | null>(() => {
  const value = Number(budget.value);
  return /^[1-9]\d*$/.test(budget.value) && Number.isSafeInteger(value)
    ? value
    : null;
});

/** Whether Validate is enabled: an absolute path, and no validation in flight. */
const canValidate = computed(
  () => path.value.startsWith('/') && checked.status !== 'loading',
);

/** Whether Start is enabled: see the component's contract. */
const canStart = computed(
  () =>
    props.sessionStatus === 'active' &&
    checked.validatedPath !== null &&
    checked.validatedPath === path.value &&
    budgetValue.value !== null &&
    jobs.active === null &&
    jobs.runStatus !== 'loading',
);

/** Validates the typed path with the configured token. */
function validate(): void {
  if (!canValidate.value) return;
  void checked.validate(path.value, { token: props.token });
}

/** Starts the swarm at the validated path with the typed budget. */
async function start(): Promise<void> {
  const budgetNow = budgetValue.value;
  if (!canStart.value || budgetNow === null) return;
  await jobs.run(
    props.sessionId,
    { swarm: { path: path.value, budget: budgetNow } },
    { token: props.token },
  );
  if (jobs.runStatus === 'ready') emit('runAccepted');
}

// Editing the path clears the validation, so Start is never enabled for an unvalidated path.
watch(path, () => {
  checked.reset();
});

watch(
  () => props.sessionId,
  () => {
    checked.reset();
  },
);

onUnmounted(() => {
  checked.reset();
});
</script>

<template>
  <div data-control="swarm" :data-swarm-name="checked.name ?? undefined">
    <label for="swarm-path">Swarm manifest path</label>
    <input
      id="swarm-path"
      v-model="path"
      type="text"
      :aria-describedby="PATH_HINT_ID"
    />
    <p :id="PATH_HINT_ID">
      An absolute path to a manifest file on the server host.
    </p>
    <label for="swarm-budget">Swarm budget</label>
    <input id="swarm-budget" v-model="budget" type="text" inputmode="numeric" />
    <BaseButton
      :disabled="!canValidate"
      :loading="checked.status === 'loading'"
      @click="validate"
    >
      Validate
    </BaseButton>
    <BaseButton
      :disabled="!canStart"
      :loading="jobs.runStatus === 'loading'"
      @click="start"
    >
      Start swarm
    </BaseButton>
    <p v-if="checked.error" role="alert">{{ checked.error.message }}</p>
  </div>
</template>
