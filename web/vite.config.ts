import vue from '@vitejs/plugin-vue';
import { defineConfig } from 'vite';

// Every path outside /ui/ is an API path, so all built asset URLs must sit under it.
// `make web-build` checks the built index.html against this prefix independently.
// plugin-vue is the only plugin: it compiles the single-file components.
export default defineConfig({
  base: '/ui/',
  plugins: [vue()],
  build: {
    outDir: 'dist',
  },
});
