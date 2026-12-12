<script setup lang="ts">
/**
 * SessionSteer (W4e): records a steering directive for one CHILD session, sent as its parent, over
 * the W4e steer store. The server accepts only a sender that is an ancestor of the session, so the
 * sender is always `parentId`: it is shown read-only in `data-steer-sender` and never typed, and a
 * root session (empty `parentId`) can never be steered, so the page does not mount this for one.
 * The labelled message area is distinct from the run controls' message: its hint, tied by
 * `aria-describedby`, says the directive is recorded for the child's next turn and starts none.
 * Send is natively disabled while the message is blank or a send is in flight, and one click is
 * one request carrying exactly `{from, body}`. On success the message clears and the directive's id
 * is shown in `data-steer-recorded`; on a failure the text stays and one `role="alert"` shows it.
 * The markup is a plain list (the e2e specs locate the page's one `dl`).
 *
 * The store is a singleton, so a local flag records that THIS component asked for the current
 * session's send; it clears when the session changes, so another session's outcome is never shown.
 */
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import BaseButton from '../../components/BaseButton.vue';
import { useSessionSteerStore } from '../../stores/session/steer';

/** The props of SessionSteer. */
interface Props {
  /** The child session being steered: untrusted input the store percent-encodes and refuses when empty, blank or dot-only. */
  sessionId: string;
  /** The session's parent, the sender of every directive. */
  parentId: string;
  /** The bearer token sent as `Authorization: Bearer` when set. */
  token?: string;
}

const props = defineProps<Props>();
const store = useSessionSteerStore();

/** The text of the message area. */
const draft = ref('');

/** Whether THIS component asked for a send of the current session. */
const requested = ref(false);

/** Whether this component's send is in flight. */
const sending = computed(() => requested.value && store.status === 'loading');

/** The directive recorded for the current session by this component, else none. */
const recorded = computed(() =>
  requested.value && store.recorded?.session_id === props.sessionId
    ? store.recorded
    : null,
);

/** The failure to show, else none: this component's failed send. */
const failure = computed(() =>
  requested.value && store.status === 'error' ? store.error : undefined,
);

watch(
  () => props.sessionId,
  () => {
    requested.value = false;
    draft.value = '';
  },
);
onBeforeUnmount(() => store.clear());

/** Sends the message as the parent; nothing is sent for a blank message, a missing parent or while a send is in flight. */
async function submit(): Promise<void> {
  if (
    draft.value.trim() === '' ||
    props.parentId.trim() === '' ||
    store.status === 'loading'
  )
    return;
  const sent = draft.value;
  const id = props.sessionId;
  requested.value = true;
  await store.send(
    id,
    { from: props.parentId, body: sent },
    { token: props.token },
  );
  if (
    id === props.sessionId &&
    store.status === 'ready' &&
    draft.value === sent
  )
    draft.value = '';
}
</script>

<template>
  <section aria-label="Steer" data-control="steer">
    <ul>
      <li>
        Sender:
        <span :data-steer-sender="parentId">{{ parentId }}</span>
      </li>
      <li v-if="recorded">
        Recorded:
        <span :data-steer-recorded="recorded.id">{{ recorded.id }}</span>
      </li>
    </ul>
    <label for="steer-message">Steering message</label>
    <textarea
      id="steer-message"
      v-model="draft"
      rows="3"
      aria-describedby="steer-hint"
    />
    <p id="steer-hint">
      Recorded from the parent session for this session's next turn; it does not
      start one.
    </p>
    <BaseButton
      :disabled="draft.trim() === '' || sending"
      :loading="sending"
      @click="submit"
    >
      Send
    </BaseButton>
    <div v-if="failure" role="alert">{{ failure.message }}</div>
  </section>
</template>
