import { createApp, h } from 'vue';

// A render function, not a single-file component: Vite cannot compile .vue without a plugin.
createApp({
  render: () => h('div', 'FlowState'),
}).mount('#app');
