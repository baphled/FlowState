<script setup lang="ts">
/**
 * SessionPage (W4a.8): the session detail page, the delivered pieces composed for the route's
 * `{id}`: the fields (W4a.4's `SessionDetail`), the live timeline (W4a.5) and the action controls
 * (W4a.7) beneath. The id is read from the route (`useRoute`): untrusted input, which each child's
 * store percent-encodes and refuses when empty, blank or dot-only. An optional bearer `token` is
 * handed to the timeline and the actions; nothing is sent while it is unset.
 *
 * The page does NOT load the detail. `SessionDetail` owns the W4a.3 store's load (mount, prop
 * change and clear), so there is exactly one load per id; the page only READS the same singleton
 * store for the `status` it binds to the controls' `sessionStatus`, so a terminal session's close
 * and run are disabled, and reloads it when the controls report a `closed` or a `jobEnded`: one
 * `loadDetail` for the same id and token, after which the fields and the status refresh and close
 * disables. `diagnosed` has no listener here: the doctor changes nothing the page holds, and the
 * controls show their own outcome. `RunControls` (W4b.1) mounts beneath the actions with the same
 * id, status and token and owns its own store's lifetime. The router mounts one route at a time,
 * so the children's clear-on-unmount is safe.
 * On `runAccepted` (W9) the page reloads the detail and bumps a `resume` counter for the timeline.
 * `ChildSessions` (W7a.1) mounts beneath the run controls with the same id and token, and a child
 * session's page (`parent_id` non-empty) opens with a `data-parent-link` to its parent's page.
 *
 * The page root is a plain element, not a `main`: `SessionDetail` carries the page's landmark and
 * heading, and the timeline and the controls keep the same landmark context they were audited in.
 */
import { computed, ref } from 'vue';
import { RouterLink, useRoute } from 'vue-router';
import { useSessionDetailStore } from '../../stores/session/detail';
import SessionActions from './SessionActions.vue';
import ChildSessions from './ChildSessions.vue';
import RunControls from './RunControls.vue';
import SessionDetail from './SessionDetail.vue';
import SessionTimeline from './SessionTimeline.vue';

/** The props of SessionPage. */
interface Props {
  /** The bearer token handed to the timeline, the actions and the run controls and sent on the reload after a close or a job ending; nothing is sent while it is unset. */
  token?: string;
}

const props = defineProps<Props>();
const route = useRoute();
const detail = useSessionDetailStore();

/** The route's session id, `{id}` of `/sessions/:id`, as one string whatever the matcher held: empty when the route names none, which every store refuses before any request. */
const id = computed(() => String(route.params.id ?? ''));

/** The detail store's current status for the controls' close rule: empty until the detail is held, so close stays enabled. */
const sessionStatus = computed(() => detail.detail?.status ?? '');

/** The parent session's id, empty for a root session or while no detail is held. */
const parentId = computed(() => detail.detail?.parent_id ?? '');

/** Bumped when a run or follow-up was accepted: the timeline re-opens its stream from its last id on each change. */
const resume = ref(0);

/** Reloads the detail after an accepted run (so `active` shows) and tells the timeline to resume. */
function accepted(): void {
  reload();
  resume.value += 1;
}

/** Reloads the route's session once the controls closed it or its active job ended, so the status refreshes and close and run disable. */
function reload(): void {
  void detail.loadDetail(id.value, { token: props.token });
}
</script>

<template>
  <div>
    <nav v-if="parentId !== ''" aria-label="Parent session">
      <RouterLink
        :to="`/sessions/${encodeURIComponent(parentId)}`"
        data-parent-link
      >
        Parent session
      </RouterLink>
    </nav>
    <SessionDetail :session-id="id" :token="token" />
    <SessionTimeline :session-id="id" :token="token" :resume="resume" />
    <SessionActions
      :session-id="id"
      :session-status="sessionStatus"
      :token="token"
      @closed="reload"
    />
    <RunControls
      :session-id="id"
      :session-status="sessionStatus"
      :token="token"
      :parent-id="parentId"
      @job-ended="reload"
      @run-accepted="accepted"
    />
    <ChildSessions :session-id="id" :token="token" />
  </div>
</template>
