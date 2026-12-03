import { defineConfig } from 'vite';

// Every path outside /ui/ is an API path, so all built asset URLs must sit under it.
// `make web-build` checks the built index.html against this prefix independently.
export default defineConfig({
  base: '/ui/',
  build: {
    outDir: 'dist',
  },
});
