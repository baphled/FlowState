import { createRouter, createWebHistory } from 'vue-router';
import type { RouteRecordRaw } from 'vue-router';
import HomeView from '../views/HomeView.vue';

const routes: RouteRecordRaw[] = [
  // The catch-all: until features add their own routes, every path renders the
  // placeholder view, which reads no URL parameter.
  { path: '/:pathMatch(.*)*', component: HomeView },
];

/**
 * The console's router. The history base has one source, the Vite `base` in vite.config.ts,
 * inlined as BASE_URL at build time, so the router never hard-codes the prefix. It must be
 * passed here: without it the history would sit at the server root, where every path outside
 * the prefix is an API path.
 */
export const router = createRouter({
  history: createWebHistory(import.meta.env.BASE_URL),
  routes,
});
