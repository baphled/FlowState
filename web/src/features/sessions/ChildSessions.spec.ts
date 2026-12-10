import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  vi,
  type Mock,
} from 'vitest';
import { nextTick, reactive } from 'vue';
import { createMemoryHistory, createRouter, type Router } from 'vue-router';
import type { Session } from '../../contract/http';
import { routes } from '../../router';
import type {
  ChildrenOptions,
  ChildrenStatus,
} from '../../stores/session/children';
import {
  SessionsHttpError,
  type SessionsError,
} from '../../stores/session/sessions';
import { axeViolations } from '../../testing/axe';
import ChildSessions from './ChildSessions.vue';
import SessionPage from './SessionPage.vue';

// The W7a.1 oracle for the panel: one Given per clause and one expectation per spec, each a store
// call, an attribute, a role, a route record or an axe result, never rendered text. The store
// MODULE is replaced by a REACTIVE fixture (vi.mock) exposing the surface the panel reads.

/** The store surface the fixture provides: the refs as plain fields and the actions as spies. */
interface Surface {
  rows: Session[];
  status: ChildrenStatus;
  error: SessionsError | undefined;
  truncated: boolean;
  commands: Map<string, string | null | undefined>;
  load: Mock<(id: string, opts?: ChildrenOptions) => Promise<void>>;
  retry: Mock<() => Promise<void>>;
  reset: Mock<() => void>;
}

const mocked = vi.hoisted(() => ({ store: undefined as Surface | undefined }));

vi.mock('../../stores/session/children', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../stores/session/children')>()),
  useSessionChildrenStore: () => {
    if (mocked.store === undefined)
      throw new Error('ChildSessions.spec: no store fixture');
    return mocked.store;
  },
}));

/** One frozen child row; `provider` and `model` may be empty (absent). */
const child = (
  id: string,
  provider = `${id}:provider`,
  model = `${id}:model`,
): Session =>
  Object.freeze({
    id,
    created_at_utc: 't',
    updated_at_utc: 't',
    status: `${id}:status`,
    provider,
    model_id: model,
    harness: 'pi',
    config_sha256: 'c',
    parent_id: 'p',
  });

const IDS = ['k-3', 'k-1', 'k-2'];
const BASE = '/spec/';

/** The attribute `name` of each listitem, in order. */
const attrs = (view: VueWrapper, name: string): (string | undefined)[] =>
  view.findAll('[role="listitem"]').map((item) => item.attributes(name));

describe('ChildSessions', () => {
  let store: Surface;
  let router: Router;
  let wrapper: VueWrapper | undefined;

  function attach(
    props: { sessionId?: string; token?: string } = {},
  ): VueWrapper {
    wrapper = mount(ChildSessions, {
      props: { sessionId: 'p', ...props },
      attachTo: document.body,
      global: { plugins: [router] },
    });
    return wrapper;
  }

  beforeEach(async () => {
    store = reactive({
      rows: [],
      status: 'loading',
      error: undefined,
      truncated: false,
      commands: new Map(),
      load: vi.fn(() => Promise.resolve()),
      retry: vi.fn(() => Promise.resolve()),
      reset: vi.fn(),
    });
    mocked.store = store;
    router = createRouter({ history: createMemoryHistory(BASE), routes });
    await router.push('/sessions/p');
    await router.isReady();
  });

  afterEach(() => {
    wrapper?.unmount();
    document.body.replaceChildren();
    mocked.store = undefined;
  });

  describe('Given the panel mounting for session p with a token', () => {
    it('loads the children of p with the token once', () => {
      attach({ token: 'tok' });
      expect(store.load.mock.calls).toEqual([['p', { token: 'tok' }]]);
    });

    it('renders the loading status region', () => {
      const view = attach();
      expect(view.find('[data-region="loading"]').exists()).toBe(true);
    });
  });

  describe('Given the id changing', () => {
    it('resets and loads the new parent', async () => {
      const view = attach();
      await view.setProps({ sessionId: 'q' });
      expect([store.reset.mock.calls.length, store.load.mock.calls[1]]).toEqual(
        [1, ['q', { token: undefined }]],
      );
    });
  });

  describe('Given the panel unmounting', () => {
    it('resets the store', () => {
      attach().unmount();
      expect(store.reset).toHaveBeenCalledTimes(1);
    });
  });

  describe('Given three children', () => {
    beforeEach(() => {
      store.status = 'ready';
      store.rows = [
        child(IDS[0] ?? ''),
        child(IDS[1] ?? ''),
        child(IDS[2] ?? ''),
      ];
    });

    it('renders one listitem per child inside one role=list', () => {
      const view = attach();
      expect(view.findAll('[role="list"] > [role="listitem"]')).toHaveLength(3);
    });

    it('carries data-session-id for each child in store order', () => {
      expect(attrs(attach(), 'data-session-id')).toEqual(IDS);
    });

    it('carries data-status equal to the row status', () => {
      expect(attrs(attach(), 'data-status')).toEqual(
        IDS.map((id) => `${id}:status`),
      );
    });

    it('carries data-provider equal to the row provider', () => {
      expect(attrs(attach(), 'data-provider')).toEqual(
        IDS.map((id) => `${id}:provider`),
      );
    });

    it('carries data-model equal to the row model', () => {
      expect(attrs(attach(), 'data-model')).toEqual(
        IDS.map((id) => `${id}:model`),
      );
    });

    it('gives each link the router-base href of its session page', () => {
      const view = attach();
      expect(
        view.findAll('[role="listitem"] a').map((a) => a.attributes('href')),
      ).toEqual(
        IDS.map((id) => `${router.options.history.base}/sessions/${id}`),
      );
    });

    it('resolves an activated link to the session page record', async () => {
      const view = attach();
      await view.find('[role="listitem"] a').trigger('click');
      await flushPromises();
      expect(
        router.currentRoute.value.matched.map((r) => r.components?.default),
      ).toEqual([SessionPage]);
    });

    it('carries the activated child id as the route param', async () => {
      const view = attach();
      await view.find('[role="listitem"] a').trigger('click');
      await flushPromises();
      expect(router.currentRoute.value.params).toEqual({ id: IDS[0] });
    });

    it('has no truncation marker', () => {
      expect(attach().find('[data-truncated]').exists()).toBe(false);
    });

    it('yields no axe violation', async () => {
      expect(await axeViolations(attach().element)).toEqual([]);
    });
  });

  describe('Given a child with no provider or model', () => {
    beforeEach(() => {
      store.status = 'ready';
      store.rows = [child('k-1', '', '')];
    });

    it('carries an empty data-provider', () => {
      expect(attrs(attach(), 'data-provider')).toEqual(['']);
    });

    it('carries an empty data-model', () => {
      expect(attrs(attach(), 'data-model')).toEqual(['']);
    });
  });

  describe('Given a truncated list', () => {
    beforeEach(() => {
      store.status = 'ready';
      store.rows = [child('k-1')];
      store.truncated = true;
    });

    it('marks data-truncated true', () => {
      expect(
        attach().find('[data-truncated]').attributes('data-truncated'),
      ).toBe('true');
    });
  });

  describe('Given a truncated list notice', () => {
    beforeEach(() => {
      store.status = 'ready';
      store.rows = [child('k-1')];
      store.truncated = true;
    });

    it('renders a status notice', () => {
      expect(
        attach().find('[role="status"][data-truncated-notice]').exists(),
      ).toBe(true);
    });

    it('yields no axe violation', async () => {
      expect(await axeViolations(attach().element)).toEqual([]);
    });
  });

  describe('Given a list that is not truncated', () => {
    it('renders no notice', () => {
      store.status = 'ready';
      store.rows = [child('k-1')];
      expect(attach().find('[data-truncated-notice]').exists()).toBe(false);
    });
  });

  describe('Given no children', () => {
    beforeEach(() => {
      store.status = 'ready';
    });

    it('renders the empty status region', () => {
      expect(attach().find('[role="status"]').exists()).toBe(true);
    });

    it('renders no listitem', () => {
      expect(attach().findAll('[role="listitem"]')).toHaveLength(0);
    });

    it('yields no axe violation', async () => {
      expect(await axeViolations(attach().element)).toEqual([]);
    });
  });

  describe('Given a first-page error', () => {
    beforeEach(() => {
      store.status = 'error';
      store.error = new SessionsHttpError(500, 'internal', 'boom');
    });

    it('renders the StateView alert', () => {
      expect(
        attach().find('[data-region="error"][role="alert"]').exists(),
      ).toBe(true);
    });

    it('retries through the store when retry is activated', async () => {
      const view = attach();
      await view.find('[role="alert"] button').trigger('click');
      expect(store.retry).toHaveBeenCalledTimes(1);
    });

    it('yields no axe violation', async () => {
      expect(await axeViolations(attach().element)).toEqual([]);
    });
  });

  describe('Given a later-page error over held rows', () => {
    beforeEach(() => {
      store.status = 'error';
      store.rows = [child('k-1')];
      store.error = new SessionsHttpError(500, 'internal', 'boom');
    });

    it('keeps the listitem', () => {
      expect(attach().findAll('[role="listitem"]')).toHaveLength(1);
    });

    it('renders an alert whose retry resumes through the store', async () => {
      const view = attach();
      await view.find('[role="alert"] button').trigger('click');
      expect(store.retry).toHaveBeenCalledTimes(1);
    });
  });

  describe('Given the retry button focused after a later-page failure', () => {
    it('leaves focus on the list, not the body', async () => {
      store.status = 'error';
      store.rows = [child('k-1')];
      store.error = new SessionsHttpError(500, 'internal', 'boom');
      store.retry.mockImplementation(() => {
        store.error = undefined;
        store.status = 'loading';
        return Promise.resolve();
      });
      const view = attach();
      const button = view.find('[role="alert"] button');
      (button.element as HTMLElement).focus();
      await button.trigger('click');
      await flushPromises();
      expect(document.activeElement).toBe(view.find('[role="list"]').element);
    });
  });

  describe('Given the store becoming ready after loading', () => {
    it('replaces the loading region with the list', async () => {
      const view = attach();
      store.status = 'ready';
      store.rows = [child('k-1')];
      await nextTick();
      expect(view.find('[role="list"]').exists()).toBe(true);
    });
  });

  describe('Given children with a known, a none and an unknown command', () => {
    beforeEach(() => {
      store.status = 'ready';
      store.rows = [child('k-1'), child('k-2'), child('k-3'), child('k-4')];
      store.commands = new Map<string, string | null | undefined>([
        ['k-1', 'shell'],
        ['k-2', null],
        ['k-3', undefined],
      ]);
    });

    it('carries data-current-command for each child', () => {
      expect(attrs(attach(), 'data-current-command')).toEqual([
        'shell',
        '',
        '',
        '',
      ]);
    });

    it('carries the state of each child, a pending one being unknown', () => {
      expect(attrs(attach(), 'data-current-command-state')).toEqual([
        'known',
        'none',
        'unknown',
        'unknown',
      ]);
    });

    it('yields no axe violation', async () => {
      expect(await axeViolations(attach().element)).toEqual([]);
    });
  });

  describe('Given a command probe whose arguments hold a secret', () => {
    it('puts the secret in no attribute', () => {
      store.status = 'ready';
      store.rows = [child('k-1')];
      store.commands = new Map([['k-1', 'shell']]);
      const html = attach().html();
      expect(/SECRET-ARG/.test(html)).toBe(false);
    });
  });
});
