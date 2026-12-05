<script setup lang="ts">
/**
 * SessionActions (W4a.7): the doctor and the lifecycle close controls of one session, two
 * BaseButtons wired to the W4a.6 actions store. It takes the route's `sessionId` (untrusted
 * input: the store percent-encodes it and refuses an empty, blank or dot-only id), the session's
 * `status` and an optional bearer `token` handed to both actions.
 *
 * The store is a SINGLETON whose status, error and result carry no session id, so two local
 * flags, `doctorRequested` and `closeRequested`, record that THIS component issued the call for
 * the CURRENT `sessionId`: a button is loading, an alert is shown and an event is emitted only
 * for a requested action, and a `sessionId` change resets BOTH flags, so the store's leftover
 * state from another session is never shown or emitted here. Each button is `loading` only while
 * its own action is `loading`, and each action's error is shown in its own `role="alert"` only
 * while requested and `error` (a close `conflict` is shown, never hidden). On the status
 * TRANSITION to `ready` while requested (a `watch`, never a render), `diagnosed` is emitted once
 * with the store's `diagnosis` and `closed` once with its `closed`, so the detail view can react.
 * Doctor is always enabled; close is natively `disabled` when `sessionStatus` is terminal
 * (`completed`, `cancelled`, `failed`: the server answers that close with a 409) or once this
 * component's close reached `ready`, so a terminal or just-closed session is never closed again.
 * The controls are independent; close is the lifecycle close, never a run cancel.
 */
import { computed, ref, watch } from 'vue';
import BaseButton from '../../components/BaseButton.vue';
import type { Session, SessionDoctor } from '../../contract/http';
import { useSessionActionsStore } from '../../stores/session/actions';

/** The props of SessionActions. */
interface Props {
  /** The session to act on: the `{id}` of the route, untrusted input the store percent-encodes and refuses when empty, blank or dot-only. */
  sessionId: string;
  /** The session's status: a terminal one disables close, since the server answers that close with a 409 conflict. */
  sessionStatus: string;
  /** The bearer token sent as `Authorization: Bearer` when set; nothing is sent while it is unset. */
  token?: string;
}

/** The events SessionActions emits. */
interface Emits {
  /** The diagnosis, once the doctor status of this component's call becomes `ready`. */
  diagnosed: [diagnosis: Readonly<SessionDoctor>];
  /** The updated session, once the close status of this component's call becomes `ready`. */
  closed: [session: Readonly<Session>];
}

/** The statuses the server closes no further: a close of one is a 409 `conflict`, so the control pre-empts it. */
const TERMINAL = new Set(['completed', 'cancelled', 'failed']);

const props = defineProps<Props>();
const emit = defineEmits<Emits>();
const store = useSessionActionsStore();

/** Whether THIS component asked for the doctor of the current `sessionId`: set on activation, cleared when the id changes. */
const doctorRequested = ref(false);

/** Whether THIS component asked for the close of the current `sessionId`: set on activation, cleared when the id changes. */
const closeRequested = ref(false);

// Not immediate: both flags start cleared, so the store's state at mount is nobody's request.
watch(
  () => props.sessionId,
  () => {
    doctorRequested.value = false;
    closeRequested.value = false;
  },
);

/** Whether the doctor button is busy: only while this component's doctor call is in flight. */
const doctorLoading = computed(
  () => doctorRequested.value && store.doctorStatus === 'loading',
);

/** The doctor failure to show, else none: an alert renders only for this component's failed call. */
const doctorFailure = computed(() =>
  doctorRequested.value && store.doctorStatus === 'error'
    ? store.doctorError
    : undefined,
);

/** Whether the close button is natively disabled: the session is terminal, or this component's close already succeeded. */
const closeDisabled = computed(
  () =>
    TERMINAL.has(props.sessionStatus) ||
    (closeRequested.value && store.closeStatus === 'ready'),
);

/** Whether the close button is busy: only while this component's close call is in flight. */
const closeLoading = computed(
  () => closeRequested.value && store.closeStatus === 'loading',
);

/** The close failure to show, else none: an alert renders only for this component's failed call. */
const closeFailure = computed(() =>
  closeRequested.value && store.closeStatus === 'error'
    ? store.closeError
    : undefined,
);

/** Records the request and runs the doctor of the current session with the configured token. */
function diagnose(): void {
  doctorRequested.value = true;
  void store.doctor(props.sessionId, { token: props.token });
}

/** Records the request and closes the current session with the configured token. */
function closeSession(): void {
  closeRequested.value = true;
  void store.close(props.sessionId, { token: props.token });
}

// Emits on the status TRANSITION to ready while this component's call is outstanding: a leftover or stale ready is never emitted, and each success emits exactly once.
watch(
  () => store.doctorStatus,
  (now, was) => {
    if (!doctorRequested.value || was === 'ready' || now !== 'ready') return;
    if (store.diagnosis !== null) emit('diagnosed', store.diagnosis);
  },
);

watch(
  () => store.closeStatus,
  (now, was) => {
    if (!closeRequested.value || was === 'ready' || now !== 'ready') return;
    if (store.closed !== null) emit('closed', store.closed);
  },
);
</script>

<template>
  <div>
    <div data-action="doctor">
      <BaseButton :loading="doctorLoading" @click="diagnose">
        Run doctor
      </BaseButton>
      <div v-if="doctorFailure" role="alert">
        {{ doctorFailure.message }}
      </div>
    </div>
    <div data-action="close">
      <BaseButton
        :disabled="closeDisabled"
        :loading="closeLoading"
        @click="closeSession"
      >
        Close session
      </BaseButton>
      <div v-if="closeFailure" role="alert">
        {{ closeFailure.message }}
      </div>
    </div>
  </div>
</template>
