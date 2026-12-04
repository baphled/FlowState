import { mount, type VueWrapper } from '@vue/test-utils';
import { afterEach, describe, expect, it } from 'vitest';
import { h, type VNode } from 'vue';
import { axeViolations } from './axe';

// The W5a proof that the helper runs real axe-core: under jsdom, against a subtree ATTACHED to
// document.body, an accessible fixture yields no violation and an inaccessible one yields its
// rule id. The fixtures are built with h() because the runtime-only Vue build has no template
// compiler. Every assertion reads the returned violations (ids), never rendered text.

describe('axeViolations', () => {
  let wrapper: VueWrapper | undefined;

  /** Mounts a fixture on document.body and returns its attached root. */
  function attach(render: () => VNode): Element {
    wrapper = mount({ render }, { attachTo: document.body });
    return wrapper.element;
  }

  afterEach(() => {
    wrapper?.unmount();
    document.body.replaceChildren();
  });

  describe('Given an attached input with an associated label', () => {
    it('returns no violations', async () => {
      const el = attach(() => h('label', ['Name', h('input')]));
      expect(await axeViolations(el)).toEqual([]);
    });
  });

  describe('Given an attached input with no label', () => {
    it('returns the label rule violation', async () => {
      const el = attach(() => h('div', [h('input')]));
      const ids = (await axeViolations(el)).map((rule) => rule.id);
      expect(ids).toContain('label');
    });
  });

  describe('Given an attached button with text', () => {
    it('returns no violations', async () => {
      const el = attach(() => h('button', ['Save']));
      expect(await axeViolations(el)).toEqual([]);
    });
  });

  describe('Given an attached button with no accessible name', () => {
    it('returns the button-name rule violation', async () => {
      const el = attach(() => h('button'));
      const ids = (await axeViolations(el)).map((rule) => rule.id);
      expect(ids).toContain('button-name');
    });
  });
});
