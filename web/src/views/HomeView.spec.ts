import { mount } from '@vue/test-utils';
import { describe, expect, it } from 'vitest';
import HomeView from './HomeView.vue';

// The smoke spec of the runner: one Given context, one spec, one expectation.
describe('HomeView', () => {
  describe('Given the placeholder view', () => {
    it('renders the FlowState heading', () => {
      const wrapper = mount(HomeView);
      expect(wrapper.find('h1').text()).toBe('FlowState');
    });
  });
});
