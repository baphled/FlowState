<script setup lang="ts">
// The application shell: a header with the sessions and sign-in links and the held-token state,
// then the routed page. The route table in src/router decides what renders in the RouterView.
import { watch } from 'vue';
import { RouterLink, RouterView, useRoute, useRouter } from 'vue-router';
import { useAuthStore } from './stores/auth';

const auth = useAuthStore();
const current = useRoute();
const router = useRouter();

// W1g.3: an API 401 flags the store; off the sign-in page the flag is consumed by one redirect
// back to it, carrying the current route. On the sign-in page the flag waits until the user leaves.
watch([() => auth.unauthorized, () => current.path], () => {
  if (auth.unauthorized && current.name !== 'sign-in') {
    auth.acknowledgeUnauthorized();
    void router.replace({
      path: '/sign-in',
      query: { redirect: current.fullPath },
    });
  }
});
</script>

<template>
  <header>
    <nav aria-label="Console" :data-signed-in="auth.token !== null">
      <RouterLink to="/sessions">Sessions</RouterLink>
      <RouterLink to="/sign-in">Sign in</RouterLink>
    </nav>
  </header>
  <!-- The token goes only to a route that declares it, and as undefined (never null) when none is held: the stores send the header unless the token is undefined. -->
  <RouterView v-slot="{ Component, route }">
    <component
      :is="Component"
      v-bind="route.meta.token ? { token: auth.token ?? undefined } : {}"
    />
  </RouterView>
</template>
