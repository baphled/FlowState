<script setup lang="ts">
/**
 * ChildSessions (W7a.1): the children of one session, from the W7a.1 store through the W5c
 * StateView. It loads on mount, resets and reloads when `sessionId` changes and resets on unmount.
 * Children come only from the `parent_id` filter; the console invents no swarm identity or
 * progress. Each child is a `role="listitem"` carrying `data-session-id`, `data-status`,
 * `data-provider` and `data-model` (an empty attribute, shown as "unknown", when the row has none)
 * around a `RouterLink` to the child's own session page. No children is a `role="status"` region
 * and no listitems; a truncated list carries `data-truncated="true"` and a `role="status"` notice. A first-page failure is the
 * StateView alert with a retry; a later-page failure keeps the rows and shows the alert beneath
 * them with the same retry, which resumes from the last cursor.
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { RouterLink } from 'vue-router';
import BaseButton from '../../components/BaseButton.vue';
import StateView from '../../components/StateView.vue';
import { useSessionChildrenStore } from '../../stores/session/children';

/** The props of ChildSessions. */
interface Props {
  /** The parent session whose children are listed. */
  sessionId: string;
  /** The bearer token passed to the store; nothing is sent while it is unset. */
  token?: string;
}

const props = defineProps<Props>();
const store = useSessionChildrenStore();
const list = ref<HTMLElement | null>(null);

/** The StateView status: rows already read stay on screen whatever the store is doing. */
const view = computed(() => {
  if (store.rows.length > 0) return 'ready';
  if (store.status === 'idle' || store.status === 'loading') return 'loading';
  return store.status === 'error' ? 'error' : 'ready';
});

onMounted(() => {
  void store.load(props.sessionId, { token: props.token });
});

watch(
  () => props.sessionId,
  (id) => {
    store.reset();
    void store.load(id, { token: props.token });
  },
);

onBeforeUnmount(() => {
  store.reset();
});

/** Resumes a failed load: from the first page when nothing was read, else from the last cursor. */
function retry(): void {
  // The alert's retry button is removed once the error clears while the rows keep the view
  // 'ready', so StateView never moves focus: park it on the persistent list first.
  list.value?.focus();
  void store.retry();
}
</script>

<template>
  <section
    aria-label="Child sessions"
    :data-truncated="store.truncated || undefined"
  >
    <div v-if="store.truncated" role="status" data-truncated-notice>
      Only the first children are shown; the list was cut off.
    </div>
    <StateView :status="view" :message="store.error?.message">
      <template #retry>
        <BaseButton @click="retry">Retry</BaseButton>
      </template>
      <div
        v-if="store.rows.length === 0"
        role="status"
        aria-label="No child sessions"
      >
        No child sessions
      </div>
      <div v-else ref="list" role="list" aria-label="Children" tabindex="-1">
        <div
          v-for="child in store.rows"
          :key="child.id"
          role="listitem"
          :data-session-id="child.id"
          :data-status="child.status"
          :data-provider="child.provider"
          :data-model="child.model_id"
        >
          <RouterLink :to="`/sessions/${encodeURIComponent(child.id)}`">
            <span>{{ child.id }}</span>
            <span>{{ child.status }}</span>
            <span>{{ child.provider || 'unknown' }}</span>
            <span>{{ child.model_id || 'unknown' }}</span>
          </RouterLink>
        </div>
      </div>
      <div v-if="store.rows.length > 0 && store.error" role="alert">
        {{ store.error.message }}
        <BaseButton @click="retry">Retry</BaseButton>
      </div>
    </StateView>
  </section>
</template>
