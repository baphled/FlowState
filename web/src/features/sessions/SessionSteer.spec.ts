import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { createPinia } from 'pinia';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { axeViolations } from '../../testing/axe';
import SessionSteer from './SessionSteer.vue';

// The W4e oracle: the view over the REAL steer store and a recorded fetch. Each spec is one
// expectation on a request, an attribute, a role or an axe result, never a prose literal.

interface Call {
  method: string;
  url: string;
  body: BodyInit | null | undefined;
  headers: Record<string, string>;
}

/** One scripted answer, or `hold` for one the test releases itself. */
type Reply = { status?: number; body: string } | 'hold';

/** The wire form of a recorded directive. */
const ok = (id = 's1'): { body: string } => ({
  body: JSON.stringify({ id: 'dir-9', session_id: id, sender: 'p1' }),
});

/** A 400 refusal. */
const refused: Reply = {
  status: 400,
  body: JSON.stringify({ code: 'usage', message: 'refused' }),
};

describe('SessionSteer', () => {
  let wrapper: VueWrapper | undefined;
  let calls: Call[];
  let release: ((r: Response) => void)[];

  /** Stubs fetch with `replies` and mounts the view on document.body. */
  async function attach(
    replies: Reply[],
    props: { sessionId?: string; parentId?: string; token?: string } = {},
  ): Promise<VueWrapper> {
    calls = [];
    release = [];
    const queue = [...replies];
    vi.stubGlobal(
      'fetch',
      vi.fn((input: RequestInfo | URL, init: RequestInit = {}) => {
        calls.push({
          method: init.method ?? 'GET',
          url: String(input),
          body: init.body,
          headers: Object.fromEntries(new Headers(init.headers)),
        });
        const reply = queue.shift() ?? { status: 500, body: '' };
        if (reply === 'hold')
          return new Promise<Response>((r) => release.push(r));
        return Promise.resolve(
          new Response(reply.body, { status: reply.status ?? 200 }),
        );
      }),
    );
    wrapper = mount(SessionSteer, {
      props: { sessionId: 's1', parentId: 'p1', ...props },
      attachTo: document.body,
      global: { plugins: [createPinia()] },
    });
    await flushPromises();
    return wrapper;
  }

  const area = (view: VueWrapper) =>
    view.find('textarea').element as HTMLTextAreaElement;
  const sendButton = (view: VueWrapper) =>
    view.find('button').element as HTMLButtonElement;
  const type = (view: VueWrapper, text: string) =>
    view.find('textarea').setValue(text);

  /** Clicks Send. */
  async function send(view: VueWrapper): Promise<void> {
    await view.find('button').trigger('click');
    await flushPromises();
  }

  afterEach(() => {
    wrapper?.unmount();
    document.body.replaceChildren();
    vi.unstubAllGlobals();
  });

  describe('Given a child session', () => {
    it('shows the parent as the read-only sender', async () => {
      const view = await attach([]);
      expect(
        view.find('[data-steer-sender]').attributes('data-steer-sender'),
      ).toBe('p1');
    });

    it('offers no input for the sender', async () => {
      const view = await attach([]);
      expect(view.findAll('input')).toHaveLength(0);
    });

    it('makes no request on mount', async () => {
      await attach([]);
      expect(calls).toEqual([]);
    });

    it('labels the message area', async () => {
      const view = await attach([]);
      expect(view.find('label').attributes('for')).toBe(
        view.find('textarea').attributes('id'),
      );
    });

    it('ties the hint to the area by aria-describedby', async () => {
      const view = await attach([]);
      const hint = view
        .find('textarea')
        .attributes('aria-describedby') as string;
      expect(view.find(`#${hint}`).exists()).toBe(true);
    });

    it('has no definition list', async () => {
      const view = await attach([]);
      expect(view.findAll('dl')).toHaveLength(0);
    });

    it('yields no axe violation', async () => {
      const view = await attach([]);
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given a blank message', () => {
    it.each(['', '   ', '\n\t '])('disables Send for %j', async (text) => {
      const view = await attach([]);
      await type(view, text);
      expect(sendButton(view).disabled).toBe(true);
    });

    it('sends nothing on a click', async () => {
      const view = await attach([]);
      await type(view, '  ');
      await send(view);
      expect(calls).toEqual([]);
    });

    it('enables Send for text', async () => {
      const view = await attach([]);
      await type(view, 'go');
      expect(sendButton(view).disabled).toBe(false);
    });
  });

  describe('Given a message sent and recorded', () => {
    it('posts exactly {from, body} once, with the Bearer token', async () => {
      const view = await attach([ok()], { token: 'tok' });
      await type(view, 'turn left');
      await send(view);
      const [call] = calls;
      expect([
        calls.length,
        call?.method,
        call?.url,
        call?.body,
        call?.headers.authorization,
      ]).toEqual([
        1,
        'POST',
        '/sessions/s1/message',
        '{"from":"p1","body":"turn left"}',
        'Bearer tok',
      ]);
    });

    it('shows the directive id', async () => {
      const view = await attach([ok()]);
      await type(view, 'x');
      await send(view);
      expect(
        view.find('[data-steer-recorded]').attributes('data-steer-recorded'),
      ).toBe('dir-9');
    });

    it('clears the message', async () => {
      const view = await attach([ok()]);
      await type(view, 'x');
      await send(view);
      expect(area(view).value).toBe('');
    });

    it('shows no alert', async () => {
      const view = await attach([ok()]);
      await type(view, 'x');
      await send(view);
      expect(view.findAll('[role="alert"]')).toHaveLength(0);
    });

    it('yields no axe violation', async () => {
      const view = await attach([ok()]);
      await type(view, 'x');
      await send(view);
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given a refused send', () => {
    it('keeps the text', async () => {
      const view = await attach([refused]);
      await type(view, 'keep me');
      await send(view);
      expect(area(view).value).toBe('keep me');
    });

    it('shows exactly one alert', async () => {
      const view = await attach([refused]);
      await type(view, 'x');
      await send(view);
      expect(view.findAll('[role="alert"]')).toHaveLength(1);
    });

    it('shows no recorded directive', async () => {
      const view = await attach([refused]);
      await type(view, 'x');
      await send(view);
      expect(view.find('[data-steer-recorded]').exists()).toBe(false);
    });

    it('yields no axe violation', async () => {
      const view = await attach([refused]);
      await type(view, 'x');
      await send(view);
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given a send in flight', () => {
    it('disables Send', async () => {
      const view = await attach(['hold']);
      await type(view, 'x');
      await view.find('button').trigger('click');
      expect(sendButton(view).disabled).toBe(true);
    });

    it('sends one request for a double click', async () => {
      const view = await attach(['hold']);
      await type(view, 'x');
      await view.find('button').trigger('click');
      await view.find('button').trigger('click');
      expect(calls).toHaveLength(1);
    });

    it('drops the answer once the session changed', async () => {
      const view = await attach(['hold']);
      await type(view, 'x');
      await view.find('button').trigger('click');
      await view.setProps({ sessionId: 's2' });
      release[0]?.(new Response(ok().body));
      await flushPromises();
      expect(view.find('[data-steer-recorded]').exists()).toBe(false);
    });
  });
});
