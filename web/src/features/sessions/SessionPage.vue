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
 * `SwarmControls` (W7b) mounts beneath the run controls for a root session only (a swarm creates
 * children, so a child shows none), with the same id, status and token. Its `runAccepted` is handled as
 * RunControls', and every `runAccepted` and `jobEnded`, from either control, bumps `childrenKey`, the
 * key of `ChildSessions`, so the children panel reloads and shows the children a swarm created.
 *
 * `SessionBudget` (W4d) mounts beneath the children panel with the same id and token; every `runAccepted` and
 * `jobEnded`, from either control, bumps its `reload` counter, as the reservation changes then.
 *
 * `SessionSteer` (W4e) mounts beneath the budget for a child session (`parent_id` non-empty) that is not
 * terminal, sending as its parent: the server accepts only an ancestor as sender, so a root session is never steered.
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
import SessionBudget from './SessionBudget.vue';
import SessionDetail from './SessionDetail.vue';
import SessionSteer from './SessionSteer.vue';
import SessionTimeline from './SessionTimeline.vue';
import SwarmControls from '../swarm/SwarmControls.vue';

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

/** Statuses after which a session takes no more turns, so steering it is pointless. */
const TERMINAL = new Set(['completed', 'cancelled', 'failed']);

/** Whether steering is offered: a child whose status is not terminal. */
const steerable = computed(
  () => parentId.value !== '' && !TERMINAL.has(sessionStatus.value),
);

/** Bumped when a run or follow-up was accepted: the timeline re-opens its stream from its last id on each change. */
const resume = ref(0);

/** Bumped on every accepted run and every ended job, from either control: it re-keys ChildSessions so its panel reloads. */
const childrenKey = ref(0);

/** Bumped on every accepted run and every ended job: SessionBudget reloads the budget on each change. */
const budgetReload = ref(0);

/** Reloads the detail after an accepted run (so `active` shows), tells the timeline to resume and reloads the children. */
function accepted(): void {
  reload();
  resume.value += 1;
  childrenKey.value += 1;
  budgetReload.value += 1;
}

/** Reloads the detail and the children once a job ended. */
function ended(): void {
  reload();
  childrenKey.value += 1;
  budgetReload.value += 1;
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
      @job-ended="ended"
      @run-accepted="accepted"
    />
    <SwarmControls
      v-if="parentId === ''"
      :session-id="id"
      :session-status="sessionStatus"
      :token="token"
      @run-accepted="accepted"
    />
    <ChildSessions :key="childrenKey" :session-id="id" :token="token" />
    <SessionBudget :session-id="id" :token="token" :reload="budgetReload" />
    <SessionSteer
      v-if="steerable"
      :session-id="id"
      :parent-id="parentId"
      :token="token"
    />
  </div>
</template>
