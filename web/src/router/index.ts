import { createRouter, createWebHistory } from 'vue-router';
import type { RouteRecordRaw } from 'vue-router';
import SessionsList from '../features/sessions/SessionsList.vue';
import SessionPage from '../features/sessions/SessionPage.vue';
import HomeView from '../views/HomeView.vue';

/**
 * The console's route table. Each feature's pages come BEFORE the catch-all, so their paths
 * resolve to them and not to it: `/sessions` is the list page and `/sessions/:id` the session
 * page, whose `{id}` the page reads from the route. The catch-all stays for every path without a
 * route of its own.
 */
export const routes: RouteRecordRaw[] = [
  { path: '/sessions', name: 'sessions', component: SessionsList },
  { path: '/sessions/:id', name: 'session', component: SessionPage },
  // The catch-all: every path without a route of its own renders the placeholder view,
  // which reads no URL parameter.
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
