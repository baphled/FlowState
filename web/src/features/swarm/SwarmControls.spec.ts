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
import { createPinia, setActivePinia } from 'pinia';
import { nextTick, reactive } from 'vue';
import type { SessionJob } from '../../contract/http';
import type { useSessionJobsStore } from '../../stores/session/jobs';
import { axeViolations } from '../../testing/axe';
import SwarmControls from './SwarmControls.vue';

// The W7b oracle, controls half: one Given per clause and one expectation per spec, each a request, a store call, a button or
// field attribute, a role count or an axe result, never rendered text. The jobs store MODULE is replaced by a REACTIVE fixture
// (its `run` is a spy; `load` and `reset` must never be called); the validate store is the real one over a stubbed fetch.

type Store = ReturnType<typeof useSessionJobsStore>;
/** The jobs surface the fixture provides. */
interface Surface {
  active: Store['active'];
  runStatus: Store['runStatus'];
  load: Mock<Store['load']>;
  run: Mock<Store['run']>;
  reset: Mock<() => void>;
}

const mocked = vi.hoisted(() => ({ store: undefined as Surface | undefined }));

vi.mock('../../stores/session/jobs', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../stores/session/jobs')>()),
  useSessionJobsStore: () => {
    if (mocked.store === undefined)
      throw new Error('SwarmControls.spec: no store fixture');
    return mocked.store;
  },
}));

const TOKEN = 'tok';
const PATH = '/m/a.yaml';
const JOB: SessionJob = Object.freeze({
  job_id: 'j1',
  session_id: 's1',
  command_id: 'c1',
  state: 'accepted',
  cursor: 1,
});

describe('SwarmControls', () => {
  let store: Surface;
  let wrapper: VueWrapper | undefined;
  let fetched: { url: string; init: RequestInit }[];
  let verdict: () => Response;

  /** Mounts the controls on document.body (axe rejects a detached subtree). */
  function attach(status = 'active', token?: string): VueWrapper {
    wrapper = mount(SwarmControls, {
      props: { sessionId: 's1', sessionStatus: status, token },
      attachTo: document.body,
    });
    return wrapper;
  }
  const validateButton = (view: VueWrapper): HTMLButtonElement =>
    view.findAll('button')[0]?.element as HTMLButtonElement;
  const startButton = (view: VueWrapper): HTMLButtonElement =>
    view.findAll('button')[1]?.element as HTMLButtonElement;
  const activate = (target: Element): void => {
    target.dispatchEvent(new MouseEvent('click', { bubbles: true }));
  };
  /** Types a path and a budget, then validates and lets the answer land. */
  async function validated(view: VueWrapper, budget = '5'): Promise<void> {
    await view.find('#swarm-path').setValue(PATH);
    await view.find('#swarm-budget').setValue(budget);
    activate(validateButton(view));
    await flushPromises();
  }

  beforeEach(() => {
    setActivePinia(createPinia());
    store = reactive({
      active: null,
      runStatus: 'idle',
      load: vi.fn<Store['load']>(() => Promise.resolve()),
      run: vi.fn<Store['run']>(() => Promise.resolve()),
      reset: vi.fn<() => void>(),
    });
    mocked.store = store;
    fetched = [];
    verdict = () => new Response('{"name":"demo","valid":true}');
    vi.stubGlobal(
      'fetch',
      vi.fn((input: RequestInfo | URL, init: RequestInit = {}) => {
        fetched.push({ url: String(input), init });
        return Promise.resolve(verdict());
      }),
    );
  });
  afterEach(() => {
    wrapper?.unmount();
    document.body.replaceChildren();
    mocked.store = undefined;
    vi.unstubAllGlobals();
  });

  describe('Given the fields', () => {
    it('labels the path field and describes it by its hint', () => {
      const view = attach();
      const input = view.find('#swarm-path');
      const hint = view.find(`#${input.attributes('aria-describedby')}`);
      expect([
        view.find('label[for="swarm-path"]').exists(),
        hint.exists(),
      ]).toEqual([true, true]);
    });
    it('labels the budget field', () => {
      expect(attach().find('label[for="swarm-budget"]').exists()).toBe(true);
    });
  });

  describe('Given a relative or empty path', () => {
    it.each(['', 'm/a.yaml', './a.yaml'])(
      'keeps Validate disabled for %j',
      async (value) => {
        const view = attach();
        await view.find('#swarm-path').setValue(value);
        expect(validateButton(view).disabled).toBe(true);
      },
    );
  });

  describe('Given an absolute path', () => {
    it('enables Validate', async () => {
      const view = attach();
      await view.find('#swarm-path').setValue(PATH);
      expect(validateButton(view).disabled).toBe(false);
    });
    it('posts {path} once to /swarm/validate with the token and starts nothing', async () => {
      const view = attach('active', TOKEN);
      await validated(view);
      expect([
        fetched.map((f) => [f.url, f.init.body]),
        new Headers(fetched[0]?.init.headers).get('authorization'),
        store.run.mock.calls.length,
      ]).toEqual([
        [['/swarm/validate', `{"path":"${PATH}"}`]],
        'Bearer tok',
        0,
      ]);
    });
    it('exposes the validated manifest name', async () => {
      const view = attach();
      await validated(view);
      expect(
        view.find('[data-control="swarm"]').attributes('data-swarm-name'),
      ).toBe('demo');
    });
  });

  describe('Given Start', () => {
    it('is disabled before any validation', async () => {
      const view = attach();
      await view.find('#swarm-path').setValue(PATH);
      await view.find('#swarm-budget').setValue('5');
      expect(startButton(view).disabled).toBe(true);
    });
    it('is enabled once the current path is validated and the budget is positive', async () => {
      const view = attach();
      await validated(view);
      expect(startButton(view).disabled).toBe(false);
    });
    it.each(['', '0', '-1', '1.5', 'x', '1e3'])(
      'stays disabled for the budget %j',
      async (budget) => {
        const view = attach();
        await validated(view, budget);
        expect(startButton(view).disabled).toBe(true);
      },
    );
    it('is disabled again when the path is edited', async () => {
      const view = attach();
      await validated(view);
      await view.find('#swarm-path').setValue(`${PATH}x`);
      expect(startButton(view).disabled).toBe(true);
    });
    it('clears the validated name when the path is edited', async () => {
      const view = attach();
      await validated(view);
      await view.find('#swarm-path').setValue(`${PATH}x`);
      expect(
        view.find('[data-control="swarm"]').attributes('data-swarm-name'),
      ).toBeUndefined();
    });
    it('is disabled while a job is active', async () => {
      const view = attach();
      await validated(view);
      Object.assign(store, { active: JOB });
      await nextTick();
      expect(startButton(view).disabled).toBe(true);
    });
    it('is disabled while the run is loading', async () => {
      const view = attach();
      await validated(view);
      Object.assign(store, { runStatus: 'loading' });
      await nextTick();
      expect(startButton(view).disabled).toBe(true);
    });
    it.each(['paused', 'completed', 'cancelled', 'failed', ''])(
      'is disabled for a %j session',
      async (status) => {
        const view = attach(status);
        await validated(view);
        expect(startButton(view).disabled).toBe(true);
      },
    );
  });

  describe('Given a start', () => {
    it('runs the swarm with the validated path, the budget and the token', async () => {
      const view = attach('active', TOKEN);
      await validated(view, '7');
      activate(startButton(view));
      expect(store.run.mock.calls).toEqual([
        ['s1', { swarm: { path: PATH, budget: 7 } }, { token: TOKEN }],
      ]);
    });
    it('sends one request on a double click while the run is loading', async () => {
      store.run.mockImplementation(() => {
        store.runStatus = 'loading';
        return Promise.resolve();
      });
      const view = attach();
      await validated(view);
      activate(startButton(view));
      await nextTick();
      activate(startButton(view));
      expect(store.run).toHaveBeenCalledTimes(1);
    });
    it('emits runAccepted once the run settled ready', async () => {
      store.run.mockImplementation(() => {
        store.runStatus = 'ready';
        return Promise.resolve();
      });
      const view = attach();
      await validated(view);
      activate(startButton(view));
      await flushPromises();
      expect(view.emitted('runAccepted')).toHaveLength(1);
    });
    it('emits nothing when the run failed', async () => {
      store.run.mockImplementation(() => {
        store.runStatus = 'error';
        return Promise.resolve();
      });
      const view = attach();
      await validated(view);
      activate(startButton(view));
      await flushPromises();
      expect(view.emitted('runAccepted')).toBeUndefined();
    });
    it('renders no alert of its own for a failed start', async () => {
      store.run.mockImplementation(() => {
        store.runStatus = 'error';
        return Promise.resolve();
      });
      const view = attach();
      await validated(view);
      activate(startButton(view));
      await flushPromises();
      expect(view.findAll('[role="alert"]')).toHaveLength(0);
    });
  });

  describe('Given a 400 on validate', () => {
    it('shows exactly one alert and keeps Start disabled', async () => {
      verdict = () =>
        new Response('{"code":"usage","message":"bad"}', { status: 400 });
      const view = attach();
      await validated(view);
      expect([
        view.findAll('[role="alert"]').length,
        startButton(view).disabled,
      ]).toEqual([1, true]);
    });
  });

  describe('Given the lifecycle', () => {
    it('never calls the jobs store load or reset', async () => {
      const view = attach();
      await validated(view);
      activate(startButton(view));
      await view.setProps({ sessionId: 's2' });
      view.unmount();
      wrapper = undefined;
      expect([
        store.load.mock.calls.length,
        store.reset.mock.calls.length,
      ]).toEqual([0, 0]);
    });
    it('clears the validation when the session changes', async () => {
      const view = attach();
      await validated(view);
      await view.setProps({ sessionId: 's2' });
      expect(startButton(view).disabled).toBe(true);
    });
  });

  describe('Given each state', () => {
    it('has no axe violation when idle', async () => {
      expect(await axeViolations(attach().element)).toEqual([]);
    });
    it('has no axe violation once validated', async () => {
      const view = attach();
      await validated(view);
      expect(await axeViolations(view.element)).toEqual([]);
    });
    it('has no axe violation with a validate alert', async () => {
      verdict = () =>
        new Response('{"code":"usage","message":"bad"}', { status: 400 });
      const view = attach();
      await validated(view);
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });
});
