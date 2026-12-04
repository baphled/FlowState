import { mount } from '@vue/test-utils';
import { describe, expect, it } from 'vitest';
import HomeView from './HomeView.vue';

// The smoke spec of the runner: one Given context, one spec, one expectation. It asserts the a11y
// structure (a page has exactly one top-level heading), never the heading's copied text.
describe('HomeView', () => {
  describe('Given the placeholder view', () => {
    it('renders exactly one top-level heading', () => {
      const wrapper = mount(HomeView);
      expect(wrapper.findAll('h1').length).toBe(1);
    });
  });
});
