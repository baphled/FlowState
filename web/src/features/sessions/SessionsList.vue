<script setup lang="ts">
/**
 * SessionsList (W4a.2): the console's first visible screen, the W4a.1 sessions store rendered
 * through the W5c StateView. It calls `loadList` once on mount and binds the store's `status`, so
 * exactly one accessible region is present: the loading `status`, the empty `region`, the `alert`
 * carrying the store error's message (the server's text when present) with a retry control that
 * calls `loadList` again, or the ready region with the rows.
 *
 * The rows are the store's frozen `rows` in STORE ORDER (oldest first: the route pages forward
 * ascending and `loadMore` appends below), keyed by id and only ever read, each showing its id,
 * status, provider, model and `created_at_utc` as-is (formatting is deferred). Each row's
 * content is wrapped in a `RouterLink` to its session page (`/sessions/<id>`), the anchor INSIDE
 * the row: the row keeps `role="listitem"` and `data-session-id`, so the list structure is
 * unchanged while each row is reachable by keyboard and pointer (W4a.9). The list container
 * takes `tabindex="-1"` so focus can land on it. The page header carries a "New session" link to
 * the create page (`/sessions/new`, W4c), outside StateView, so a session can be created from any
 * list state. The "Load more" button is present only while
 * `hasMore`; its `loading` comes from a LOCAL flag set around the awaited `loadMore`, because the
 * store status stays `ready` during paging, and the loading button then swallows a second
 * activation. When the page that lands is the last one the button is removed: focus that was on
 * it moves to the list container instead of dropping to the body, and focus elsewhere is left
 * alone, as StateView leaves it. A failed `loadMore` sets the store's `moreError`, shown in an
 * `alert` beneath the list while the rows stay listed.
 */
import { nextTick, onMounted, ref, useTemplateRef } from 'vue';
import { RouterLink } from 'vue-router';
import BaseButton from '../../components/BaseButton.vue';
import StateView from '../../components/StateView.vue';
import { useSessionsStore } from '../../stores/session/sessions';

/** The props of SessionsList. */
interface Props {
  /** The bearer token passed to `loadList` (and so to every `loadMore` page); nothing is sent while it is unset. */
  token?: string;
}

const props = defineProps<Props>();
const store = useSessionsStore();

/** The list container, where focus goes when the "Load more" button that held it is removed. */
const list = useTemplateRef<HTMLElement>('list');

/** The "Load more" button, read at activation to know whether it holds focus. */
const more = useTemplateRef<InstanceType<typeof BaseButton>>('more');

/** True while a `loadMore` is awaited: the store status stays `ready` during paging, so the button's loading state is the page's own. */
const loadingMore = ref(false);

onMounted(() => {
  void store.loadList({ token: props.token });
});

/** Replaces a failed first page with a fresh one. */
function retry(): void {
  void store.loadList({ token: props.token });
}

/**
 * Loads the next page under the local loading flag. When the page that lands is the last one the
 * button is removed, so focus that was on it moves to the list container rather than dropping to
 * the body; focus elsewhere is left alone.
 */
async function loadMore(): Promise<void> {
  const held = document.activeElement === more.value?.$el;
  loadingMore.value = true;
  try {
    await store.loadMore();
  } finally {
    loadingMore.value = false;
  }
  if (held && !store.hasMore) {
    await nextTick();
    list.value?.focus();
  }
}
</script>

<template>
  <main>
    <header>
      <h1>Sessions</h1>
      <RouterLink to="/sessions/new">New session</RouterLink>
    </header>
    <StateView :status="store.status" :message="store.error?.message">
      <template #retry>
        <BaseButton @click="retry">Retry</BaseButton>
      </template>
      <div ref="list" role="list" aria-label="Sessions" tabindex="-1">
        <div
          v-for="row in store.rows"
          :key="row.id"
          role="listitem"
          :data-session-id="row.id"
        >
          <RouterLink :to="`/sessions/${row.id}`">
            <span data-field="id">{{ row.id }}</span>
            <span data-field="status">{{ row.status }}</span>
            <span data-field="provider">{{ row.provider }}</span>
            <span data-field="model_id">{{ row.model_id }}</span>
            <span data-field="created_at_utc">{{ row.created_at_utc }}</span>
          </RouterLink>
        </div>
      </div>
      <BaseButton
        v-if="store.hasMore"
        ref="more"
        :loading="loadingMore"
        @click="loadMore"
      >
        Load more
      </BaseButton>
      <div v-if="store.moreError" role="alert">
        {{ store.moreError.message }}
      </div>
    </StateView>
  </main>
</template>
