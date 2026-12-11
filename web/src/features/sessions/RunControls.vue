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
 *
 * Follow-up (W9, the R1d rule): a non-empty message is a conversational follow-up. `cancelled` and
 * `failed` sessions disable Run; a `completed` root enables it only while the message is non-empty
 * (a plain run of it stays refused); a `completed` child disables it; an `active` or `paused` root
 * keeps it enabled (a message there is a follow-up); an `active` or `paused` child keeps it enabled
 * for a plain run only, its message box disabled because the server refuses a child's follow-up.
 * A hint tied to the box by `aria-describedby` says which applies. When the run was accepted the
 * message is cleared and `runAccepted` is emitted ONCE; on a failure the typed text stays.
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
  /** The session's parent id: non-empty for a child session, which never takes a follow-up. */
  parentId?: string;
}

/** The events RunControls emits. */
interface Emits {
  /** Emitted once when a run (or follow-up) was accepted and the jobs reloaded after it. */
  runAccepted: [];
  /** Emitted once when the active job is gone after having been present. */
  jobEnded: [];
}

const REFRESH_MS = 2000;

const props = defineProps<Props>();
const emit = defineEmits<Emits>();
const store = useSessionJobsStore();

/** The typed optional message of the next run; an empty one is a plain run. */
const message = ref('');

/** Whether the session is a child, which the server never lets take a follow-up. */
const child = computed(() => (props.parentId ?? '') !== '');

/** Whether the message box is disabled: a child never takes a follow-up. */
const messageDisabled = computed(() => child.value);

/** Whether the message is a follow-up to send: typed, and the box takes one. */
const followUp = computed(() => !messageDisabled.value && message.value !== '');

/** Whether the Run button is natively disabled: a job is active, the session is cancelled, failed or a completed child, or a completed root has no message to continue it with. */
const runDisabled = computed(() => {
  if (store.active !== null) return true;
  const status = props.sessionStatus;
  if (status === 'cancelled' || status === 'failed') return true;
  if (status === 'completed') return child.value || !followUp.value;
  return false;
});

/** The id of the hint the message box is described by. */
const HINT_ID = 'run-message-hint';

/** The kind of hint to show: how a follow-up applies to this session, or none. */
const hint = computed(() => {
  if (child.value) return 'child';
  return props.sessionStatus === 'completed' ? 'continue' : '';
});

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
async function start(): Promise<void> {
  if (runDisabled.value || store.runStatus === 'loading') return;
  await store.run(
    props.sessionId,
    { message: messageDisabled.value ? '' : message.value },
    { token: props.token },
  );
  // Only a run the store settled ready (after its reload) was accepted: a failure keeps the text.
  if (store.runStatus !== 'ready') return;
  message.value = '';
  emit('runAccepted');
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
      <textarea
        id="run-message"
        v-model="message"
        :disabled="messageDisabled"
        :aria-describedby="hint === '' ? undefined : HINT_ID"
      ></textarea>
      <p v-if="hint !== ''" :id="HINT_ID" :data-hint="hint">
        {{
          hint === 'child'
            ? 'A child session cannot take a follow-up.'
            : 'A message continues this session.'
        }}
      </p>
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
