<script setup lang="ts">
/**
 * NewSessionView (W4c): the session create form, three labelled fields (provider, model and
 * task) and one create BaseButton over the W4c create store. An optional bearer `token` is
 * handed to the store; nothing is sent while it is unset.
 *
 * The form is created ONLY by the button: it is a `type="button"` BaseButton, the form's own
 * `submit` event is refused (so no browser implicit submission from the provider or model field
 * ever reaches the store), and the task textarea has no Enter handler (Enter is a newline). A
 * blank task is refused HERE, before any request: a per-field `role="alert"` beside the task,
 * which the field describes through `aria-describedby` under `aria-invalid`. It shows only after
 * a refused submission and leaves as soon as the task is filled. Every other failure (the
 * server's 400 usage message, a server, network or protocol failure) is ONE form-level
 * `role="alert"` carrying the store error's message; the typed values are never cleared, so a
 * failed create can be corrected and submitted again.
 *
 * While the store is `loading` the button is busy and swallows activation, so a second click
 * never calls the store again. On success the view navigates ONCE to the created session's page
 * (`/sessions/<id>`, the store's `created.id`) after the awaited call settles `ready`; a call
 * that settles any other way navigates nowhere. The store is a singleton, so the view `reset`s
 * it on unmount: a revisit starts idle and a late answer never navigates.
 */
import { computed, onUnmounted, ref } from 'vue';
import { useRouter } from 'vue-router';
import BaseButton from '../../components/BaseButton.vue';
import { useSessionCreateStore } from '../../stores/session/create';

/** The props of NewSessionView. */
interface Props {
  /** The bearer token handed to the store and sent as `Authorization: Bearer` when set; nothing is sent while it is unset. */
  token?: string;
}

const props = defineProps<Props>();
const router = useRouter();
const store = useSessionCreateStore();

/** The typed provider: sent as given, empty when the user leaves it to the serve configuration. */
const provider = ref('');

/** The typed model: sent as given, empty when the user leaves it to the serve configuration. */
const model = ref('');

/** The typed task: the one required field. */
const task = ref('');

/** True once a submission was refused for a blank task: the per-field alert shows only after a refusal, never while a first task is still being typed. */
const refused = ref(false);

/** Whether the per-field alert shows: a submission was refused and the task is still blank. */
const blankTask = computed(() => refused.value && task.value.trim() === '');

/** Whether the create button is busy: only while the store's request is in flight. */
const loading = computed(() => store.status === 'loading');

/** The failure to show in the form-level alert, else none: the store error of this form's failed call. */
const failure = computed(() =>
  store.status === 'error' ? store.error : undefined,
);

/** Submits the typed values: a blank task is refused beside its field with no request, a create that settles `ready` navigates to the new session's page once. */
async function submit(): Promise<void> {
  if (task.value.trim() === '') {
    refused.value = true;
    return;
  }
  refused.value = false;
  await store.create(
    { provider: provider.value, model: model.value, task: task.value },
    { token: props.token },
  );
  if (store.status !== 'ready' || store.created === null) return;
  await router.push(`/sessions/${store.created.id}`);
}

/** Refuses the form's own submission: creating is the create button's click alone. */
function refuseSubmit(event: Event): void {
  event.preventDefault();
}

onUnmounted(() => {
  store.reset();
});
</script>

<template>
  <main>
    <h1 id="new-session-heading">New session</h1>
    <form aria-labelledby="new-session-heading" @submit="refuseSubmit">
      <div data-field="provider">
        <label for="new-session-provider">Provider</label>
        <input id="new-session-provider" v-model="provider" name="provider" />
      </div>
      <div data-field="model">
        <label for="new-session-model">Model</label>
        <input id="new-session-model" v-model="model" name="model" />
      </div>
      <div data-field="task">
        <label for="new-session-task">Task</label>
        <textarea
          id="new-session-task"
          v-model="task"
          name="task"
          aria-required="true"
          :aria-invalid="blankTask ? 'true' : undefined"
          :aria-describedby="blankTask ? 'new-session-task-blank' : undefined"
        ></textarea>
        <p v-if="blankTask" id="new-session-task-blank" role="alert">
          The task is required.
        </p>
      </div>
      <BaseButton :loading="loading" @click="submit">Create session</BaseButton>
      <p v-if="failure" data-alert="request" role="alert">
        {{ failure.message }}
      </p>
    </form>
  </main>
</template>
