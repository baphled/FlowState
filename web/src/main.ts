import { createApp } from 'vue';
import { createPinia } from 'pinia';
import App from './App.vue';
import { installAuthObserver } from './api/authFetch';
import { router } from './router';
import { useAuthStore } from './stores/auth';

// Pinia is created once and installed before the router: installing the router starts
// the first navigation, whose guards will read stores through that injection.
const app = createApp(App);
app.use(createPinia());
// Any same-origin API 401 marks the auth store unauthorized; the shell then redirects to sign-in.
installAuthObserver(window, (sent) => useAuthStore().markUnauthorizedFor(sent));
app.use(router);
app.mount('#app');
