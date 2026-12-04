import { mount, type VueWrapper } from '@vue/test-utils';
import { afterEach, describe, expect, it } from 'vitest';
import { nextTick } from 'vue';
import StateView from './StateView.vue';
import { axeViolations } from '../testing/axe';

// The proof of the console's async-state container: exactly one region per status, the inactive
// ones absent from the DOM (not hidden), each with its role, accessible name and tabindex, every
// state free of axe violations, and focus moved to the incoming region's root when the outgoing
// region held it. Every assertion reads a present element, an attribute, a role, the slot's
// elements, document.activeElement or an axe result, never rendered text: the message is compared
// to the prop the test passed in.

type Props = InstanceType<typeof StateView>['$props'];

/** Slot markup by name, as test-utils takes it. */
type Slots = Record<string, string>;

/** The retry control a consumer passes to the error region. */
const RETRY = '<button data-probe="retry" type="button">Retry</button>';

/** A ready body well past a screenful, as a list of LONG_ROWS rows. */
const LONG_ROWS = 1000;
const LONG_BODY = `<ul data-probe="list">${Array.from(
  { length: LONG_ROWS },
  (_, row) => `<li data-probe="row">${row}</li>`,
).join('')}</ul>`;

describe('StateView', () => {
  let wrapper: VueWrapper | undefined;

  /** Mounts the view on document.body (axe rejects a detached subtree) with the given slot markup. */
  function attach(props: Props, slots: Slots = {}): VueWrapper {
    wrapper = mount(StateView, { props, slots, attachTo: document.body });
    return wrapper;
  }

  /** The data-region names present in the document, in DOM order. */
  function regions(): string[] {
    const present = document.body.querySelectorAll('[data-region]');
    return Array.from(
      present,
      (region) => region.getAttribute('data-region') ?? '',
    );
  }

  afterEach(() => {
    wrapper?.unmount();
    document.body.replaceChildren();
  });

  describe('Given status loading', () => {
    it('renders only the loading region', () => {
      attach({ status: 'loading' });
      expect(regions()).toEqual(['loading']);
    });

    it('has role status', () => {
      const view = attach({ status: 'loading' });
      expect(view.attributes('role')).toBe('status');
    });

    it('has no alert region', () => {
      attach({ status: 'loading' });
      expect(document.querySelector('[role="alert"]')).toBeNull();
    });

    it('is named Loading by default', () => {
      const view = attach({ status: 'loading' });
      expect(view.attributes('aria-label')).toBe('Loading');
    });

    it('is named by the label prop', () => {
      const name = 'Sessions';
      const view = attach({ status: 'loading', label: name });
      expect(view.attributes('aria-label')).toBe(name);
    });

    it('stays out of the tab order', () => {
      const view = attach({ status: 'loading' });
      expect(view.attributes('tabindex')).toBe('-1');
    });

    it('yields no axe violation', async () => {
      const view = attach({ status: 'loading' });
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given status empty', () => {
    it('renders only the empty region', () => {
      attach({ status: 'empty' });
      expect(regions()).toEqual(['empty']);
    });

    it('is a labelled region', () => {
      const view = attach({ status: 'empty' });
      expect(view.attributes('role')).toBe('region');
    });

    it('is named Empty by default', () => {
      const view = attach({ status: 'empty' });
      expect(view.attributes('aria-label')).toBe('Empty');
    });

    it('is named by the label prop', () => {
      const name = 'Sessions';
      const view = attach({ status: 'empty', label: name });
      expect(view.attributes('aria-label')).toBe(name);
    });

    it('carries the message prop', () => {
      const text = 'No sessions yet';
      attach({ status: 'empty', message: text });
      const region = document.querySelector('[data-region="empty"]');
      expect(region?.textContent).toContain(text);
    });

    it('stays out of the tab order', () => {
      const view = attach({ status: 'empty' });
      expect(view.attributes('tabindex')).toBe('-1');
    });

    it('yields no axe violation', async () => {
      const view = attach({ status: 'empty', message: 'No sessions yet' });
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given status error', () => {
    it('renders only the error region', () => {
      attach({ status: 'error', message: 'Boom' });
      expect(regions()).toEqual(['error']);
    });

    it('has role alert', () => {
      const view = attach({ status: 'error', message: 'Boom' });
      expect(view.attributes('role')).toBe('alert');
    });

    it('carries the message prop', () => {
      const msg = 'Boom';
      attach({ status: 'error', message: msg });
      const region = document.querySelector('[data-region="error"]');
      expect(region?.textContent).toContain(msg);
    });

    it('has no accessible name of its own', () => {
      const view = attach({ status: 'error', message: 'Boom' });
      expect(view.attributes('aria-label')).toBeUndefined();
    });

    it('is named by the label prop', () => {
      const name = 'Load failed';
      const view = attach({ status: 'error', message: 'Boom', label: name });
      expect(view.attributes('aria-label')).toBe(name);
    });

    it('renders no child element without a retry slot', () => {
      const view = attach({ status: 'error', message: 'Boom' });
      expect(view.find('[data-region="error"]').element.children).toHaveLength(
        0,
      );
    });

    it('renders markup in the message as text, never as elements', () => {
      const markup = '<img data-probe="injected" src=x onerror=alert(1)>';
      const view = attach({ status: 'error', message: markup });
      expect(view.find('[data-region="error"]').element.children).toHaveLength(
        0,
      );
    });

    it('renders the retry slot when provided', () => {
      const view = attach(
        { status: 'error', message: 'Boom' },
        { retry: RETRY },
      );
      expect(
        view.find('[data-region="error"] [data-probe="retry"]').exists(),
      ).toBe(true);
    });

    it('stays out of the tab order', () => {
      const view = attach({ status: 'error', message: 'Boom' });
      expect(view.attributes('tabindex')).toBe('-1');
    });

    it('yields no axe violation', async () => {
      const view = attach(
        { status: 'error', message: 'Boom' },
        { retry: RETRY },
      );
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given status ready', () => {
    it('renders only the ready region', () => {
      attach(
        { status: 'ready' },
        { default: '<p data-probe="body">Short</p>' },
      );
      expect(regions()).toEqual(['ready']);
    });

    it('renders the default slot', () => {
      const view = attach(
        { status: 'ready' },
        { default: '<p data-probe="body">Short</p>' },
      );
      expect(
        view.find('[data-region="ready"] [data-probe="body"]').exists(),
      ).toBe(true);
    });

    it('is no live region', () => {
      const view = attach(
        { status: 'ready' },
        { default: '<p data-probe="body">Short</p>' },
      );
      expect(view.attributes('role')).toBeUndefined();
    });

    it('stays out of the tab order', () => {
      const view = attach(
        { status: 'ready' },
        { default: '<p data-probe="body">Short</p>' },
      );
      expect(view.attributes('tabindex')).toBe('-1');
    });

    it('yields no axe violation', async () => {
      const view = attach(
        { status: 'ready' },
        { default: '<p data-probe="body">Short</p>' },
      );
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given a long ready body', () => {
    it('renders every row of the default slot', () => {
      const view = attach({ status: 'ready' }, { default: LONG_BODY });
      expect(
        view.findAll('[data-region="ready"] [data-probe="row"]'),
      ).toHaveLength(LONG_ROWS);
    });

    it('yields no axe violation', async () => {
      const view = attach({ status: 'ready' }, { default: LONG_BODY });
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given a status change', () => {
    it('swaps which region is present', async () => {
      const view = attach(
        { status: 'ready' },
        { default: '<p data-probe="body">Short</p>' },
      );
      await view.setProps({ status: 'error', message: 'Boom' });
      expect(regions()).toEqual(['error']);
    });

    it('leaves focus alone when it is outside the view', async () => {
      const view = attach({ status: 'error', message: 'Boom' });
      const outside = document.createElement('button');
      document.body.appendChild(outside);
      outside.focus();
      await view.setProps({ status: 'ready' });
      await nextTick();
      expect(document.activeElement).toBe(outside);
    });
  });

  describe('Given focus on a control inside the error region', () => {
    it('moves document.activeElement to the loading region root', async () => {
      const view = attach(
        { status: 'error', message: 'Boom' },
        { retry: RETRY },
      );
      (view.find('[data-probe="retry"]').element as HTMLButtonElement).focus();
      await view.setProps({ status: 'loading' });
      await nextTick();
      const root = document.querySelector('[data-region="loading"]');
      expect(document.activeElement).toBe(root);
    });

    it('does not drop focus to the body', async () => {
      const view = attach(
        { status: 'error', message: 'Boom' },
        { retry: RETRY },
      );
      (view.find('[data-probe="retry"]').element as HTMLButtonElement).focus();
      await view.setProps({ status: 'loading' });
      await nextTick();
      expect(document.activeElement).not.toBe(document.body);
    });
  });

  describe('Given focus on the loading region root', () => {
    it('follows into the ready region root', async () => {
      const view = attach({ status: 'loading' });
      (view.element as HTMLElement).focus();
      await view.setProps({ status: 'ready' });
      await nextTick();
      const root = document.querySelector('[data-region="ready"]');
      expect(document.activeElement).toBe(root);
    });
  });
});
