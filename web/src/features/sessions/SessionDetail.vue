<script setup lang="ts">
/**
 * SessionDetail (W4a.4): one session's fields, the W4a.3 detail store rendered through the W5c
 * StateView. It takes the route's `sessionId` (untrusted input: the store percent-encodes it and
 * refuses an empty, blank or dot-only id), calls `loadDetail` once on mount and again whenever
 * the prop changes, and `clear`s on unmount so a stale detail is never shown when the view is
 * reused. Only one detail view is mounted at a time (the router renders a single route).
 *
 * The store's status reaches StateView through a computed map: `idle` and `loading` are both the
 * loading region (nothing is held in either) and StateView's `empty` is never used. The error
 * region carries the store error's message and a retry control ONLY for the failure classes a
 * retry can fix (`server`, `network`, `protocol`); an `unauthorized`, `notfound` or `usage`
 * failure shows the message alone. The ready region is a definition list of exactly the nine
 * session fields, each description bound from the store's frozen `detail` (only ever read), with
 * a root session's empty `parent_id` shown as a dash so no description is ever empty.
 */
import { computed, onMounted, onUnmounted, watch } from 'vue';
import BaseButton from '../../components/BaseButton.vue';
import StateView from '../../components/StateView.vue';
import type {
  DetailErrorKind,
  DetailStatus,
} from '../../stores/session/detail';
import { useSessionDetailStore } from '../../stores/session/detail';

/** The props of SessionDetail. */
interface Props {
  /** The session to show: the `{id}` of the route, untrusted input the store percent-encodes and refuses when empty, blank or dot-only. */
  sessionId: string;
  /** The bearer token sent with every detail load (mount, id change and retry); nothing is sent while it is unset. */
  token?: string;
}

/** The StateView statuses a detail takes: its `empty` is never a detail state, so it is left out. */
type ViewStatus = 'loading' | 'error' | 'ready';

/** The store status in StateView's vocabulary: `idle` and `loading` are both the loading region. Every `DetailStatus` is listed, so a new one fails the typecheck instead of falling through. */
const VIEW_STATUS: Record<DetailStatus, ViewStatus> = {
  idle: 'loading',
  loading: 'loading',
  error: 'error',
  ready: 'ready',
};

/** The failure classes a retry can fix. An `unauthorized`, `notfound` or `usage` failure is not fixed by asking again, so its region has no retry control. */
const RETRYABLE: ReadonlySet<DetailErrorKind> = new Set<DetailErrorKind>([
  'server',
  'network',
  'protocol',
]);

/** What an empty `parent_id` (a root session) shows: a description is never left empty. */
const DASH = '—';

const props = defineProps<Props>();
const store = useSessionDetailStore();

/** The StateView status for the store's current one. */
const viewStatus = computed(() => VIEW_STATUS[store.status]);

/** Whether the error region offers a retry: only for a failure class a retry can fix. */
const retryable = computed(
  () => store.error !== undefined && RETRYABLE.has(store.error.kind),
);

/** Loads the current session again after a retryable failure. */
function retry(): void {
  void store.loadDetail(props.sessionId, { token: props.token });
}

/** `value` when it has one, else the dash: a root session's empty `parent_id` still reads as a description. */
function shown(value: string | undefined): string {
  return value === undefined || value === '' ? DASH : value;
}

onMounted(() => {
  void store.loadDetail(props.sessionId, { token: props.token });
});

// Not immediate: onMounted makes the first call, so the prop is never loaded twice at mount.
watch(
  () => props.sessionId,
  (id) => {
    void store.loadDetail(id, { token: props.token });
  },
);

onUnmounted(() => {
  store.clear();
});
</script>

<template>
  <main>
    <h1>Session</h1>
    <StateView :status="viewStatus" :message="store.error?.message">
      <template v-if="retryable" #retry>
        <BaseButton @click="retry">Retry</BaseButton>
      </template>
      <dl>
        <dt>Id</dt>
        <dd data-field="id">{{ store.detail?.id }}</dd>
        <dt>Status</dt>
        <dd data-field="status">{{ store.detail?.status }}</dd>
        <dt>Provider</dt>
        <dd data-field="provider">{{ store.detail?.provider }}</dd>
        <dt>Model</dt>
        <dd data-field="model_id">{{ store.detail?.model_id }}</dd>
        <dt>Created (UTC)</dt>
        <dd data-field="created_at_utc">{{ store.detail?.created_at_utc }}</dd>
        <dt>Updated (UTC)</dt>
        <dd data-field="updated_at_utc">{{ store.detail?.updated_at_utc }}</dd>
        <dt>Harness</dt>
        <dd data-field="harness">{{ store.detail?.harness }}</dd>
        <dt>Config SHA-256</dt>
        <dd data-field="config_sha256">{{ store.detail?.config_sha256 }}</dd>
        <dt>Parent session</dt>
        <dd data-field="parent_id">{{ shown(store.detail?.parent_id) }}</dd>
      </dl>
    </StateView>
  </main>
</template>
