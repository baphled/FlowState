<script setup lang="ts">
/**
 * SessionTimeline (W4a.5): one session's events, streamed live. It takes the route's `sessionId`
 * (untrusted input: the store percent-encodes it into the stream URL) and an optional bearer
 * `token`, and opens the W3c events store for that session: once on mount, again for the new id
 * (after closing the old stream) whenever `sessionId` changes, and never left open on unmount.
 * The store is a singleton and the router mounts one timeline at a time, so that open/close order
 * is safe: a reused component never streams a stale session.
 *
 * The store's status reaches the W5c StateView through a computed map: `idle` and `connecting`
 * are the loading region, `error` is the error region, and `open`, `reconnecting` and `closed`
 * are the ready region, so the W3d EventTimeline stays up across a reconnect or a clean close.
 * The store retries 5xx, network and drop failures itself, so only two failure classes reach
 * `error`: a retry-exhausted one, which reopening can fix, and a 401 or a usage answer from the
 * server, which it cannot. The error region therefore offers a reopen BaseButton for every error
 * but an `EventsHttpError` of kind `unauthorized` or `usage`, and the reopen calls `open` with
 * the SAME session id and token as the mount, so a token-protected server is never met with a
 * tokenless request.
 *
 * The ready region holds the EventTimeline bound to the store's frozen `events` (only ever read;
 * the mounted window is the timeline's own business) and, beneath it, a polite live region that
 * is always present while the region shows: empty while the stream is open, so appending events
 * is not announced, and carrying a line when the store reconnects or the stream closes. Its
 * `data-state` is the store's own status, so the state is read from the attribute, and the change
 * is announced because the element already existed when its text changed.
 *
 * `resume` (W9) is a counter: when it changes the SAME session is opened again, and the store
 * resumes from its last id, so a follow-up turn follows the earlier ones with no gap and no
 * repeated event. No other prop change reopens it.
 */
import { computed, onMounted, onUnmounted, watch } from 'vue';
import BaseButton from '../../components/BaseButton.vue';
import StateView from '../../components/StateView.vue';
import { EventsHttpError, useEventsStore } from '../../stores/events';
import EventTimeline from '../timeline/EventTimeline.vue';

/** The props of SessionTimeline. */
interface Props {
  /** The session whose events stream: the `{id}` of the route, untrusted input the store percent-encodes into the stream URL. */
  sessionId: string;
  /** The bearer token sent as `Authorization: Bearer` when set; nothing is sent while it is unset. */
  token?: string;
  /** A counter the page bumps when a turn was accepted: each change re-opens the same session, so the store resumes from its last id. */
  resume?: number;
}

/** The StateView statuses a timeline takes: StateView's `empty` is never a timeline state, so it is left out. */
type ViewStatus = 'loading' | 'error' | 'ready';

const props = defineProps<Props>();
const store = useEventsStore();

/** The store's connection status, read off the store so every member is listed in the maps below. */
type StoreStatus = typeof store.status;

/** The StateView status of each store status: `idle` and `connecting` are both the loading region, and the timeline stays up across a reconnect or a clean close. Every store status is listed, so a new one fails the typecheck instead of falling through. */
const VIEW_STATUS: Record<StoreStatus, ViewStatus> = {
  idle: 'loading',
  connecting: 'loading',
  open: 'ready',
  reconnecting: 'ready',
  closed: 'ready',
  error: 'error',
};

/** What the live region says in each store status: nothing while the stream is healthy, before it opens or once it has failed; a line while the store reconnects and another when it has closed. */
const LIVE_MESSAGE: Record<StoreStatus, string> = {
  idle: '',
  connecting: '',
  open: '',
  reconnecting: 'Connection lost. Reconnecting to the event stream…',
  closed: 'The event stream has ended.',
  error: '',
};

/** The StateView status for the store's current one. */
const viewStatus = computed(() => VIEW_STATUS[store.status]);

/** Whether the error region offers a reopen: for every error but an `EventsHttpError` of kind `unauthorized` or `usage`, which asking again cannot fix. */
const reopenable = computed(
  () =>
    !(
      store.error instanceof EventsHttpError &&
      (store.error.kind === 'unauthorized' || store.error.kind === 'usage')
    ),
);

/** Opens the current session's stream with the configured token: the mount's call again, so a reopen is never tokenless. */
function open(): void {
  store.open(props.sessionId, { token: props.token });
}

onMounted(open);

// Not immediate: onMounted makes the first call, so the first session is never opened twice.
watch(
  () => props.sessionId,
  (id) => {
    store.close();
    store.open(id, { token: props.token });
  },
);

watch(
  () => props.resume,
  () => {
    open();
  },
);

onUnmounted(() => {
  store.close();
});
</script>

<template>
  <StateView :status="viewStatus" :message="store.error?.message">
    <template v-if="reopenable" #retry>
      <BaseButton @click="open">Reopen stream</BaseButton>
    </template>
    <EventTimeline :events="store.events" />
    <p aria-live="polite" :data-state="store.status">
      {{ LIVE_MESSAGE[store.status] }}
    </p>
  </StateView>
</template>
