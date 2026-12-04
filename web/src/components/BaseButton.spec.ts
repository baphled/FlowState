import { mount, type VueWrapper } from '@vue/test-utils';
import { afterEach, describe, expect, it } from 'vitest';
import BaseButton from './BaseButton.vue';
import source from './BaseButton.vue?raw';
import { axeViolations } from '../testing/axe';

// The proof of the console's first primitive: its states (disabled, loading), keyboard
// reachability, accessible name (axe) and focus ring. jsdom has no layout and no :focus-visible
// matching, so the ring is read from the SFC's own style block. Every assertion reads an
// attribute, an emitted event, document.activeElement, an axe result or the source, never
// rendered text.

type Props = InstanceType<typeof BaseButton>['$props'];

// The content of the SFC's <style> block; empty when the block is gone.
const style = source.match(/<style[^>]*>([\s\S]*?)<\/style>/)?.[1] ?? '';

describe('BaseButton', () => {
  let wrapper: VueWrapper | undefined;

  /** Mounts the button on document.body (axe rejects a detached subtree); `slot` is its name, when given. */
  function attach(props: Props = {}, slot?: string): VueWrapper {
    wrapper = mount(BaseButton, {
      props,
      slots: slot === undefined ? undefined : { default: slot },
      attachTo: document.body,
    });
    return wrapper;
  }

  /**
   * Dispatches a bubbling click at the root. Not test-utils' `trigger`, which skips a natively
   * disabled element: this reaches the component in every state, so a swallowed click is the
   * component's own doing.
   */
  function activate(button: VueWrapper): void {
    button.element.dispatchEvent(new MouseEvent('click', { bubbles: true }));
  }

  afterEach(() => {
    wrapper?.unmount();
    document.body.replaceChildren();
  });

  describe('Given slot text as the accessible name', () => {
    it('yields no axe violation', async () => {
      const button = attach({}, 'Save');
      expect(await axeViolations(button.element)).toEqual([]);
    });
  });

  describe('Given no accessible name', () => {
    it('yields the button-name axe rule', async () => {
      const button = attach();
      const ids = (await axeViolations(button.element)).map((rule) => rule.id);
      expect(ids).toContain('button-name');
    });
  });

  describe('Given the ariaLabel prop', () => {
    it('sets the aria-label attribute', () => {
      const button = attach({ ariaLabel: 'Close' });
      expect(button.attributes('aria-label')).toBe('Close');
    });
  });

  describe('Given the default state', () => {
    it('emits exactly one click on activation', () => {
      const button = attach({}, 'Save');
      activate(button);
      expect(button.emitted('click')).toHaveLength(1);
    });
  });

  describe('Given the disabled prop', () => {
    it('sets the native disabled attribute', () => {
      const button = attach({ disabled: true }, 'Save');
      expect(button.element.hasAttribute('disabled')).toBe(true);
    });

    it('emits no click on activation', () => {
      const button = attach({ disabled: true }, 'Save');
      activate(button);
      expect(button.emitted('click')).toBeUndefined();
    });
  });

  describe('Given the loading prop', () => {
    it('sets aria-busy to true', () => {
      const button = attach({ loading: true }, 'Save');
      expect(button.attributes('aria-busy')).toBe('true');
    });

    it('keeps the native disabled attribute unset', () => {
      const button = attach({ loading: true }, 'Save');
      expect(button.element.hasAttribute('disabled')).toBe(false);
    });

    it('emits no click on activation', () => {
      const button = attach({ loading: true }, 'Save');
      activate(button);
      expect(button.emitted('click')).toBeUndefined();
    });
  });

  describe('Given a mounted button', () => {
    it('is a button element', () => {
      const button = attach({}, 'Save');
      expect(button.element.tagName).toBe('BUTTON');
    });

    it('is type=button, never a submit', () => {
      const button = attach({}, 'Save');
      expect(button.attributes('type')).toBe('button');
    });

    it('is document.activeElement after focus()', () => {
      const button = attach({}, 'Save');
      (button.element as HTMLButtonElement).focus();
      expect(document.activeElement).toBe(button.element);
    });

    it('has no negative tabindex', () => {
      const button = attach({}, 'Save');
      const tabindex = Number(button.attributes('tabindex') ?? 0);
      expect(tabindex).toBeGreaterThanOrEqual(0);
    });
  });

  describe('Given the SFC style block', () => {
    it('styles the :focus-visible ring', () => {
      expect(style).toContain(':focus-visible');
    });

    it('never removes the outline', () => {
      expect(style).not.toMatch(/outline\s*:\s*none/);
    });
  });
});
