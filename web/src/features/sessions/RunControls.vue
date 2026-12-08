<script setup lang="ts">
/**
 * RunControls (W4b.1): the run and cancel controls of one session, wired to the W4b.1 jobs store,
 * a SINGLETON whose lifetime the component owns: `load` once on mount, `reset()` then `load` on a
 * `sessionId` change and `reset()` on unmount, so a revisit or another session never shows a
 * previous session's job. The route's `sessionId` (untrusted input the store percent-encodes),
 * the session's `status` and an optional bearer `token` are handed to every call. A labelled
 * optional message textarea (Enter is a newline: a run starts from the Run button alone) and a Run
 * BaseButton, natively `disabled` while a job is `accepted` or the session is terminal
 * (`completed`, `cancelled`, `failed`) and `loading` through the run and its reload, so a second
 * activation sends no second request. While a job is active a `role="status"` region exposes its
 * state in `data-job-state`, a Cancel BaseButton cancels that job id and ONE timer reloads the
 * jobs every 2000 ms (cleared when no job is active, on an id change and on unmount); each store
 * failure (load, run, cancel) is one `role="alert"`. When the active job goes from present to
 * absent `jobEnded` is emitted ONCE (a reset is not an end), so the page reloads its detail.
 */
import { computed, onMounted, onUnmounted, ref, watch } from 'vue';
import BaseButton from '../../components/BaseButton.vue';
import { useSessionJobsStore } from '../../stores/session/jobs';

/** The props of RunControls. */
interface Props {
  /** The session to run: the `{id}` of the route, untrusted input the store percent-encodes. */
  sessionId: string;
  /** The session's status: a terminal one disables Run, since the server refuses a run of it. */
  sessionStatus: string;
  /** The bearer token sent as `Authorization: Bearer` when set; nothing is sent while it is unset. */
  token?: string;
}

/** The events RunControls emits. */
interface Emits {
  /** Emitted once when the active job is gone after having been present. */
  jobEnded: [];
}

const TERMINAL = new Set(['completed', 'cancelled', 'failed']);

const REFRESH_MS = 2000;

const props = defineProps<Props>();
const emit = defineEmits<Emits>();
const store = useSessionJobsStore();

/** The typed optional message of the next run; an empty one is a plain run. */
const message = ref('');

/** Whether the Run button is natively disabled: a job is active, or the session is terminal. */
const runDisabled = computed(
  () => store.active !== null || TERMINAL.has(props.sessionStatus),
);

/** The failures to show, one alert each: those the store holds. */
const failures = computed(() =>
  [store.loadError, store.runError, store.cancelError].filter(
    (failure) => failure !== undefined,
  ),
);

let timer: ReturnType<typeof setInterval> | undefined;

/** True while the store is being left with a job still active: that job leaving is a reset, not an end. */
let leaving = false;

/** Starts the single refresh timer while a job is active, else clears it. */
function schedule(): void {
  clearInterval(timer);
  timer = undefined;
  if (store.active !== null)
    timer = setInterval(() => {
      // A load in flight is never aborted by the timer: the next tick waits for it to settle.
      if (store.loadStatus === 'loading') return;
      void store.load(props.sessionId, { token: props.token });
    }, REFRESH_MS);
}

/** Starts a run of the current session with the typed message and the configured token. */
function start(): void {
  void store.run(
    props.sessionId,
    { message: message.value },
    { token: props.token },
  );
}

/** Cancels the active job of the current session with the configured token. */
function cancel(): void {
  if (store.active === null) return;
  void store.cancel(props.sessionId, store.active.job_id, {
    token: props.token,
  });
}

// The active job id changing: the timer follows it (a poll returning the same job keeps the
// timer), and a job that was present and is gone has ended once (never on a reset).
watch(
  () => store.active?.job_id ?? null,
  (now, was) => {
    const ended = was !== null && now === null && !leaving;
    leaving = false;
    schedule();
    if (ended) emit('jobEnded');
  },
);

// Not immediate: onMounted makes the first call, so the first session is never loaded twice.
watch(
  () => props.sessionId,
  (id) => {
    leaving = store.active !== null;
    store.reset();
    schedule();
    void store.load(id, { token: props.token });
  },
);

onMounted(() => {
  void store.load(props.sessionId, { token: props.token });
  schedule();
});

onUnmounted(() => {
  clearInterval(timer);
  store.reset();
});
</script>

<template>
  <div>
    <div data-control="run">
      <label for="run-message">Message (optional)</label>
      <textarea id="run-message" v-model="message"></textarea>
      <BaseButton
        :disabled="runDisabled"
        :loading="store.runStatus === 'loading'"
        @click="start"
      >
        Run
      </BaseButton>
    </div>
    <div
      v-if="store.active"
      data-control="job"
      role="status"
      :data-job-state="store.active.state"
    >
      Job {{ store.active.state }}
      <BaseButton :loading="store.cancelStatus === 'loading'" @click="cancel">
        Cancel
      </BaseButton>
    </div>
    <p v-for="(failure, i) in failures" :key="i" role="alert">
      {{ failure.message }}
    </p>
  </div>
</template>
