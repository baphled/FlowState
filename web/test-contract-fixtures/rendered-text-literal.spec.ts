// Intentionally violating fixture for `make web-test-contract-selftest`: exactly one rendered-text-literal
// finding. Vitest never collects it (its include is src/**/*.spec.ts) and the checker skips this directory.
import { mount } from '@vue/test-utils';
import { describe, expect, it } from 'vitest';
import HomeView from '../src/views/HomeView.vue';

describe('HomeView', () => {
  describe('Given the placeholder view', () => {
    it('renders the heading', () => {
      const wrapper = mount(HomeView);
      expect(wrapper.find('h1').text()).toBe('FlowState');
    });
  });
});
