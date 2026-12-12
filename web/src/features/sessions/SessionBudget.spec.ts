import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { createPinia } from 'pinia';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { axeViolations } from '../../testing/axe';
import SessionBudget from './SessionBudget.vue';

// The W4d oracle: the view over the REAL budget store and a recorded fetch. Each spec is one
// expectation on a request, an attribute, a role or an axe result, never a prose literal.

/** The wire form of a budget answer. */
const wire = (id: string, reserved: number, pool: number | null) =>
  JSON.stringify({
    session_id: id,
    reserved,
    budget_pool: pool,
    available: pool === null ? null : pool - reserved,
  });

interface Call {
  method: string;
  url: string;
  body: BodyInit | null | undefined;
}

/** One scripted answer, or `hold` for one the test releases itself. */
type Reply = { status?: number; body: string } | 'hold';

describe('SessionBudget', () => {
  let wrapper: VueWrapper | undefined;
  let calls: Call[];
  let queue: Reply[];
  let release: ((r: Response) => void)[];

  /** Stubs fetch with the queue and mounts the view on document.body. */
  async function attach(
    replies: Reply[],
    props: { sessionId?: string; token?: string; reload?: number } = {},
  ): Promise<VueWrapper> {
    calls = [];
    release = [];
    queue = [...replies];
    vi.stubGlobal(
      'fetch',
      vi.fn((input: RequestInfo | URL, init: RequestInit = {}) => {
        calls.push({
          method: init.method ?? 'GET',
          url: String(input),
          body: init.body,
        });
        const reply = queue.shift() ?? { status: 500, body: '' };
        if (reply === 'hold')
          return new Promise<Response>((r) => release.push(r));
        return Promise.resolve(
          new Response(reply.body, { status: reply.status ?? 200 }),
        );
      }),
    );
    wrapper = mount(SessionBudget, {
      props: { sessionId: 's1', ...props },
      attachTo: document.body,
      global: { plugins: [createPinia()] },
    });
    await flushPromises();
    return wrapper;
  }

  /** An attribute of the first element matching `selector`. */
  const attr = (view: VueWrapper, selector: string, name: string) =>
    view.find(selector).attributes(name);

  const setButton = (view: VueWrapper) =>
    view.find('button').element as HTMLButtonElement;

  /** Types `text` into the pool field. */
  const type = (view: VueWrapper, text: string) =>
    view.find('input').setValue(text);

  /** Clicks Set. */
  async function set(view: VueWrapper): Promise<void> {
    await view.find('button').trigger('click');
    await flushPromises();
  }

  afterEach(() => {
    wrapper?.unmount();
    document.body.replaceChildren();
    vi.unstubAllGlobals();
  });

  describe('Given a session with a pool', () => {
    it('loads once on mount with a GET', async () => {
      await attach([{ body: wire('s1', 2, 10) }]);
      expect(calls).toEqual([
        { method: 'GET', url: '/sessions/s1/budget', body: undefined },
      ]);
    });

    it.each([
      ['data-budget-reserved', '2'],
      ['data-budget-pool', '10'],
      ['data-budget-available', '8'],
    ])('shows %s from the answer', async (name, value) => {
      const view = await attach([{ body: wire('s1', 2, 10) }]);
      expect(attr(view, `[${name}]`, name)).toBe(value);
    });

    it('shows no no-pool marker', async () => {
      const view = await attach([{ body: wire('s1', 2, 10) }]);
      expect(view.find('[data-budget-no-pool]').exists()).toBe(false);
    });

    it('yields no axe violation', async () => {
      const view = await attach([{ body: wire('s1', 2, 10) }]);
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given a session with no pool declared', () => {
    it('shows the no-pool marker', async () => {
      const view = await attach([{ body: wire('s1', 0, null) }]);
      expect(view.find('[data-budget-no-pool]').exists()).toBe(true);
    });

    it('leaves the pool and available attributes empty', async () => {
      const view = await attach([{ body: wire('s1', 0, null) }]);
      expect([
        attr(view, '[data-budget-pool]', 'data-budget-pool'),
        attr(view, '[data-budget-available]', 'data-budget-available'),
      ]).toEqual(['', '']);
    });

    it('yields no axe violation', async () => {
      const view = await attach([{ body: wire('s1', 0, null) }]);
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given the pool field', () => {
    it('labels the field', async () => {
      const view = await attach([{ body: wire('s1', 0, null) }]);
      expect(view.find('label').attributes('for')).toBe(
        view.find('input').attributes('id'),
      );
    });

    it.each(['', '  ', '0', '-1', '1.5', 'abc', '1e3'])(
      'disables Set for %j',
      async (text) => {
        const view = await attach([{ body: wire('s1', 0, null) }]);
        await type(view, text);
        expect(setButton(view).disabled).toBe(true);
      },
    );

    it('enables Set for a positive integer', async () => {
      const view = await attach([{ body: wire('s1', 0, null) }]);
      await type(view, '12');
      expect(setButton(view).disabled).toBe(false);
    });

    it('sends nothing on a click with an invalid field', async () => {
      const view = await attach([{ body: wire('s1', 0, null) }]);
      await type(view, '1.5');
      await set(view);
      expect(calls).toHaveLength(1);
    });
  });

  describe('Given a valid pool set', () => {
    it('posts exactly {"pool":12} once', async () => {
      const view = await attach([
        { body: wire('s1', 0, null) },
        { body: wire('s1', 0, 12) },
      ]);
      await type(view, '12');
      await set(view);
      expect(calls.slice(1)).toEqual([
        { method: 'POST', url: '/sessions/s1/budget', body: '{"pool":12}' },
      ]);
    });

    it('shows the answer values', async () => {
      const view = await attach([
        { body: wire('s1', 0, null) },
        { body: wire('s1', 0, 12) },
      ]);
      await type(view, '12');
      await set(view);
      expect(attr(view, '[data-budget-pool]', 'data-budget-pool')).toBe('12');
    });

    it('drops the no-pool marker', async () => {
      const view = await attach([
        { body: wire('s1', 0, null) },
        { body: wire('s1', 0, 12) },
      ]);
      await type(view, '12');
      await set(view);
      expect(view.find('[data-budget-no-pool]').exists()).toBe(false);
    });

    it('disables Set while in flight and sends one request for two clicks', async () => {
      const view = await attach([{ body: wire('s1', 0, null) }, 'hold']);
      await type(view, '12');
      await view.find('button').trigger('click');
      await view.find('button').trigger('click');
      expect([setButton(view).disabled, calls.length]).toEqual([true, 2]);
    });

    it('yields no axe violation while in flight', async () => {
      const view = await attach([{ body: wire('s1', 0, null) }, 'hold']);
      await type(view, '12');
      await view.find('button').trigger('click');
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given a refused set (400)', () => {
    const refused: Reply = {
      status: 400,
      body: '{"code":"usage","message":"pool must be positive"}',
    };

    it('shows one alert', async () => {
      const view = await attach([{ body: wire('s1', 2, 10) }, refused]);
      await type(view, '5');
      await set(view);
      expect(view.findAll('[role="alert"]')).toHaveLength(1);
    });

    it('keeps the previous values', async () => {
      const view = await attach([{ body: wire('s1', 2, 10) }, refused]);
      await type(view, '5');
      await set(view);
      expect([
        attr(view, '[data-budget-reserved]', 'data-budget-reserved'),
        attr(view, '[data-budget-pool]', 'data-budget-pool'),
        attr(view, '[data-budget-available]', 'data-budget-available'),
      ]).toEqual(['2', '10', '8']);
    });

    it('enables Set again', async () => {
      const view = await attach([{ body: wire('s1', 2, 10) }, refused]);
      await type(view, '5');
      await set(view);
      expect(setButton(view).disabled).toBe(false);
    });

    it('yields no axe violation', async () => {
      const view = await attach([{ body: wire('s1', 2, 10) }, refused]);
      await type(view, '5');
      await set(view);
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given a failed load', () => {
    it('shows one alert and no invented values', async () => {
      const view = await attach([{ status: 404, body: '' }]);
      expect([
        view.findAll('[role="alert"]').length,
        view.find('li > span').attributes('data-budget-reserved'),
      ]).toEqual([1, undefined]);
    });
  });

  describe('Given a session change', () => {
    it('loads the new session', async () => {
      const view = await attach([
        { body: wire('s1', 2, 10) },
        { body: wire('s2', 3, 9) },
      ]);
      await view.setProps({ sessionId: 's2' });
      await flushPromises();
      expect(calls.map((c) => c.url)).toEqual([
        '/sessions/s1/budget',
        '/sessions/s2/budget',
      ]);
    });

    it('shows nothing of the old session while the new one loads', async () => {
      const view = await attach([{ body: wire('s1', 2, 10) }, 'hold']);
      await view.setProps({ sessionId: 's2' });
      await flushPromises();
      expect(
        view.find('li > span').attributes('data-budget-reserved'),
      ).toBeUndefined();
    });
  });

  describe('Given a reload counter change', () => {
    it('loads again and shows the new values', async () => {
      const view = await attach(
        [{ body: wire('s1', 2, 10) }, { body: wire('s1', 4, 10) }],
        { reload: 0 },
      );
      await view.setProps({ reload: 1 });
      await flushPromises();
      expect([
        calls.length,
        attr(view, '[data-budget-reserved]', 'data-budget-reserved'),
      ]).toEqual([2, '4']);
    });
  });

  describe('Given a token', () => {
    it('hands it to the load as a Bearer header', async () => {
      await attach([{ body: wire('s1', 2, 10) }], { token: 'tok' });
      const init = vi.mocked(fetch).mock.calls[0]?.[1];
      expect(new Headers(init?.headers).get('authorization')).toBe(
        'Bearer tok',
      );
    });
  });
});
