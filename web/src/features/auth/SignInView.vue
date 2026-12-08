<script setup lang="ts">
/**
 * SignInView (W1g.1): the page at `/sign-in` where the serve token is entered once per tab. A
 * labelled password field (never pre-filled, `autocomplete="off"`) and a Save button that stores
 * the token and navigates to the `redirect` query when it is a single string naming an internal
 * path (one leading `/`, not `//`, no backslash), else to `/sessions`; a Clear button forgets the
 * token. Nothing submits except the buttons.
 */
import { ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import BaseButton from '../../components/BaseButton.vue';
import { useAuthStore } from '../../stores/auth';

const auth = useAuthStore();
const route = useRoute();
const router = useRouter();

/** The typed token: local only, empty on mount whatever the store holds. */
const value = ref('');

/** Where Save goes: the `redirect` query when it is an internal path, else the sessions list. */
function destination(): string {
  const target = route.query.redirect;
  const internal =
    typeof target === 'string' &&
    target.startsWith('/') &&
    !target.startsWith('//') &&
    !target.includes('\\');
  return internal ? target : '/sessions';
}

/** Stores the typed token (a blank one clears) and leaves for the destination. */
async function save(): Promise<void> {
  auth.setToken(value.value);
  value.value = '';
  await router.push(destination());
}

/** Forgets the held token and empties the field. */
function clear(): void {
  auth.clear();
  value.value = '';
}

/** Refuses the form's own submission: only the buttons act. */
function refuseSubmit(event: Event): void {
  event.preventDefault();
}
</script>

<template>
  <main>
    <h1 id="sign-in-heading">Sign in</h1>
    <form aria-labelledby="sign-in-heading" @submit="refuseSubmit">
      <label for="sign-in-token">Access token</label>
      <input
        id="sign-in-token"
        v-model="value"
        type="password"
        name="token"
        autocomplete="off"
      />
      <BaseButton @click="save">Save</BaseButton>
      <BaseButton @click="clear">Clear</BaseButton>
    </form>
  </main>
</template>
