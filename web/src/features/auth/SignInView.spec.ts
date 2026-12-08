import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { createPinia, setActivePinia, type Pinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createMemoryHistory, createRouter, type Router } from 'vue-router';
import { routes } from '../../router';
import { TOKEN_KEY, useAuthStore } from '../../stores/auth';
import { axeViolations } from '../../testing/axe';
import SignInView from './SignInView.vue';

// The W1g.1 sign-in oracle: store calls, storage, route records, attributes and axe, never
// rendered text. The router is the console's real table in a memory history.

describe('SignInView', () => {
  let router: Router;
  let pinia: Pinia;
  let wrapper: VueWrapper | undefined;

  /** Navigates to /sign-in with `query` and mounts the page attached to the body. */
  async function attach(query = ''): Promise<VueWrapper> {
    await router.push(`/sign-in${query}`);
    await router.isReady();
    wrapper = mount(SignInView, {
      attachTo: document.body,
      global: { plugins: [pinia, router] },
    });
    return wrapper;
  }

  /** Types `text` into the field and activates the button named by `which` (0 Save, 1 Clear). */
  async function press(
    view: VueWrapper,
    text: string,
    which: number,
  ): Promise<void> {
    await view.find('input').setValue(text);
    await view.findAll('button')[which]?.trigger('click');
    await flushPromises();
  }

  beforeEach(() => {
    sessionStorage.clear();
    pinia = createPinia();
    setActivePinia(pinia);
    router = createRouter({ history: createMemoryHistory(), routes });
  });

  afterEach(() => {
    wrapper?.unmount();
    document.body.replaceChildren();
  });

  describe('Given the page', () => {
    it('has a password field', async () => {
      const view = await attach();
      expect(view.find('input').attributes('type')).toBe('password');
    });

    it('turns autocomplete off', async () => {
      const view = await attach();
      expect(view.find('input').attributes('autocomplete')).toBe('off');
    });

    it('labels the field', async () => {
      const view = await attach();
      const id = view.find('input').attributes('id');
      expect(view.find(`label[for="${id}"]`).exists()).toBe(true);
    });

    it('uses non-submitting buttons', async () => {
      const view = await attach();
      expect(view.findAll('button').map((b) => b.attributes('type'))).toEqual([
        'button',
        'button',
      ]);
    });

    it('yields no axe violation', async () => {
      const view = await attach();
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given a token already held', () => {
    it('leaves the field empty on mount', async () => {
      sessionStorage.setItem(TOKEN_KEY, 'held-token');
      setActivePinia((pinia = createPinia()));
      const view = await attach();
      expect((view.find('input').element as HTMLInputElement).value).toBe('');
    });
  });

  describe('Given Save', () => {
    it('stores the typed token', async () => {
      const view = await attach();
      await press(view, ' typed ', 0);
      expect(sessionStorage.getItem(TOKEN_KEY)).toBe('typed');
    });

    it('calls the store setToken with the typed value', async () => {
      const view = await attach();
      const spy = vi.spyOn(useAuthStore(), 'setToken');
      await press(view, 'typed', 0);
      expect(spy).toHaveBeenCalledWith('typed');
    });

    it('empties the field afterwards', async () => {
      const view = await attach();
      await press(view, 'typed', 0);
      expect((view.find('input').element as HTMLInputElement).value).toBe('');
    });

    it('goes to /sessions without a redirect', async () => {
      const view = await attach();
      await press(view, 'typed', 0);
      expect(router.currentRoute.value.fullPath).toBe('/sessions');
    });

    it('goes to an internal redirect', async () => {
      const view = await attach('?redirect=/sessions/new');
      await press(view, 'typed', 0);
      expect(router.currentRoute.value.fullPath).toBe('/sessions/new');
    });

    it.each([
      ['a protocol-relative URL', '//evil.example'],
      ['an absolute URL', 'https://evil.example'],
      ['a backslash path', '/\\evil'],
    ])('ignores %s as a redirect', async (_name, target) => {
      const view = await attach(`?redirect=${encodeURIComponent(target)}`);
      await press(view, 'typed', 0);
      expect(router.currentRoute.value.fullPath).toBe('/sessions');
    });

    it('ignores a redirect given as an array', async () => {
      const view = await attach('?redirect=/sessions/new&redirect=/sessions/x');
      await press(view, 'typed', 0);
      expect(router.currentRoute.value.fullPath).toBe('/sessions');
    });

    it('clears the token on a blank save', async () => {
      sessionStorage.setItem(TOKEN_KEY, 'held');
      setActivePinia((pinia = createPinia()));
      const view = await attach();
      await press(view, '   ', 0);
      expect(sessionStorage.getItem(TOKEN_KEY)).toBeNull();
    });
  });

  describe('Given Clear', () => {
    it('removes the held token', async () => {
      sessionStorage.setItem(TOKEN_KEY, 'held');
      setActivePinia((pinia = createPinia()));
      const view = await attach();
      await press(view, 'half-typed', 1);
      expect(sessionStorage.getItem(TOKEN_KEY)).toBeNull();
    });

    it('empties the field', async () => {
      const view = await attach();
      await press(view, 'half-typed', 1);
      expect((view.find('input').element as HTMLInputElement).value).toBe('');
    });

    it('stays on the page', async () => {
      const view = await attach();
      await press(view, '', 1);
      expect(router.currentRoute.value.name).toBe('sign-in');
    });
  });

  describe('Given the form is submitted natively', () => {
    it('prevents the default submission', async () => {
      const view = await attach();
      const event = new Event('submit', { cancelable: true });
      view.find('form').element.dispatchEvent(event);
      expect(event.defaultPrevented).toBe(true);
    });
  });
});
