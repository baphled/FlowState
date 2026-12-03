import { createApp } from 'vue';
import { createPinia } from 'pinia';
import App from './App.vue';
import { router } from './router';

// Pinia is created once and installed before the router: installing the router starts
// the first navigation, whose guards will read stores through that injection.
const app = createApp(App);
app.use(createPinia());
app.use(router);
app.mount('#app');
