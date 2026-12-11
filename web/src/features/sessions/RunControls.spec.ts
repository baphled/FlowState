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
import type { SessionJob } from '../../contract/http';
import {
  JobsHttpError,
  type useSessionJobsStore,
} from '../../stores/session/jobs';
import { axeViolations } from '../../testing/axe';
import RunControls from './RunControls.vue';

// The W4b.1 oracle, controls half: one Given per clause and one expectation per spec, each a store
// call, a button attribute, a present role, an emitted event, a timer count or an axe result,
// never a rendered-text literal (the message field's label is gated by axe's label rule). The
// store MODULE is replaced by a REACTIVE fixture the controls read (a change made through the
// proxy reaches their watches); the actions are spies that settle nothing, `reset` clears the
// fixture as the real store does, and the error class stays real, so a fixture failure is typed.

/** The real store, whose field types the fixture borrows so it cannot hold one the store lacks. */
type Store = ReturnType<typeof useSessionJobsStore>;
/** The store surface the fixture provides, as the controls consume it: the W4b.1 fields as plain values and the actions as spies. */
interface Surface {
  jobs: Store['jobs'];
  active: Store['active'];
  loadStatus: Store['loadStatus'];
  loadError: Store['loadError'];
  runStatus: Store['runStatus'];
  runError: Store['runError'];
  cancelStatus: Store['cancelStatus'];
  cancelError: Store['cancelError'];
  load: Mock<Store['load']>;
  run: Mock<Store['run']>;
  cancel: Mock<Store['cancel']>;
  reset: Mock<() => void>;
}
/** The one fixture the mocked `useSessionJobsStore` hands the controls, replaced before every spec. */
const mocked = vi.hoisted(() => ({
  store: undefined as Surface | undefined,
}));

vi.mock('../../stores/session/jobs', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../stores/session/jobs')>()),
  useSessionJobsStore: () => {
    if (mocked.store === undefined)
      throw new Error('RunControls.spec: no store fixture');
    return mocked.store;
  },
}));

const LANES = ['load', 'run', 'cancel'] as const;
/** The statuses the server runs no further. */
const TERMINAL = ['completed', 'cancelled', 'failed'];
/** The configured token, passed as a prop and read back from the store calls. */
const TOKEN = 'tok';
const RUNNING = 'running';
/** The accepted job of `s1`, every field deriving from its id. */
const JOB: SessionJob = Object.freeze({
  job_id: 's1:job',
  session_id: 's1',
  command_id: 's1:cmd',
  state: 'accepted',
  cursor: 1,
});
const TIMERS = [
  [0, null],
  [1, JOB],
] as const;
/** A server failure of any lane. */
const AWAY = new JobsHttpError(503, 'internal', 'away');

type Lane = (typeof LANES)[number];
const fields = (
  lane: Lane,
  status: Store['loadStatus'],
  error?: Store['loadError'],
): Partial<Surface> =>
  ({ [`${lane}Status`]: status, [`${lane}Error`]: error }) as Partial<Surface>;

/** The store as `reset` leaves it: nothing held, every lane idle. */
const IDLE = Object.assign(
  { jobs: [], active: null },
  ...LANES.map((lane) => fields(lane, 'idle')),
) as Omit<Surface, 'load' | 'run' | 'cancel' | 'reset'>;

/** The `control`'s button (run, or the active job's cancel), as the element its state is read from. */
const button = (view: VueWrapper, control: 'run' | 'job'): HTMLButtonElement =>
  view.find(`[data-control="${control}"] button`).element as HTMLButtonElement;
/** The texts of every alert the controls render, one per failure. */
const alerts = (view: VueWrapper): string[] =>
  view.findAll('[role="alert"]').map((alert) => alert.text());
/** Dispatches a bubbling click at `target`: it reaches the component in every state. */
const activate = (target: Element): void => {
  target.dispatchEvent(new MouseEvent('click', { bubbles: true }));
};

describe('RunControls', () => {
  let store: Surface;
  let wrapper: VueWrapper | undefined;
  let loadsAtReset = -1;

  /** Mounts the controls for `id` in `status` on document.body (axe rejects a detached subtree), with `token` when one is configured. */
  function attach(id = 's1', status = RUNNING, token?: string): VueWrapper {
    wrapper = mount(RunControls, {
      props: { sessionId: id, sessionStatus: status, token },
      attachTo: document.body,
    });
    return wrapper;
  }
  /** Applies `patch` to the store, as the store settles after a request, and lets the controls react. */
  async function settle(patch: Partial<Surface>): Promise<void> {
    Object.assign(store, patch);
    await nextTick();
  }
  async function running(token?: string): Promise<VueWrapper> {
    const view = attach('s1', RUNNING, token);
    await settle({ active: JOB, jobs: [JOB] });
    return view;
  }

  beforeEach(() => {
    const idle = (): Promise<void> => Promise.resolve();
    store = reactive({
      ...IDLE,
      load: vi.fn<Store['load']>(idle),
      run: vi.fn<Store['run']>(idle),
      cancel: vi.fn<Store['cancel']>(idle),
      reset: vi.fn<() => void>(),
    });
    store.reset.mockImplementation(() => {
      loadsAtReset = store.load.mock.calls.length;
      void Object.assign(store, IDLE);
    });
    mocked.store = store;
  });
  afterEach(() => {
    wrapper?.unmount();
    document.body.replaceChildren();
    mocked.store = undefined;
  });

  describe('Given a mount', () => {
    it.each([undefined, TOKEN])('loads the jobs once, token %s', (token) => {
      attach('s1', RUNNING, token);
      expect(store.load.mock.calls).toStrictEqual([['s1', { token }]]);
    });
  });

  describe('Given the session left', () => {
    it('resets, then loads the new id with the token', async () => {
      const view = attach('s1', RUNNING, TOKEN);
      await view.setProps({ sessionId: 's2' });
      expect([
        loadsAtReset,
        store.reset.mock.calls.length,
        store.load.mock.calls.at(-1),
      ]).toEqual([1, 1, ['s2', { token: TOKEN }]]);
    });
    it('emits no jobEnded for the previous session job', async () => {
      const view = await running();
      await view.setProps({ sessionId: 's2' });
      expect(view.emitted('jobEnded')).toBeUndefined();
    });
    it('resets the store on unmount', () => {
      attach().unmount();
      expect(store.reset).toHaveBeenCalledTimes(1);
    });
  });

  describe('Given a run requested', () => {
    it('starts it with the typed message and the token', async () => {
      const view = attach('s1', RUNNING, TOKEN);
      await view.find('#run-message').setValue('hello');
      activate(button(view, 'run'));
      expect(store.run.mock.calls).toEqual([
        ['s1', { message: 'hello' }, { token: TOKEN }],
      ]);
    });
    it('ignores an Enter keydown in the message field', async () => {
      const view = attach();
      await view.find('#run-message').trigger('keydown', { key: 'Enter' });
      expect(store.run).not.toHaveBeenCalled();
    });
    it('marks the Run button busy and sends no second run on a second activation', async () => {
      const view = attach();
      activate(button(view, 'run'));
      await settle(fields('run', 'loading'));
      const busy = button(view, 'run').ariaBusy;
      activate(button(view, 'run'));
      expect([busy, store.run.mock.calls.length]).toEqual(['true', 1]);
    });
  });

  describe('Given an active job', () => {
    it('exposes its state in the status region', async () => {
      const view = await running();
      expect(view.find('[role="status"]').attributes('data-job-state')).toBe(
        JOB.state,
      );
    });
    it('cancels that job id with the token', async () => {
      const view = await running(TOKEN);
      activate(button(view, 'job'));
      expect(store.cancel.mock.calls).toEqual([
        ['s1', JOB.job_id, { token: TOKEN }],
      ]);
    });
    it('emits jobEnded once', async () => {
      const view = await running();
      await settle({ active: null, jobs: [] });
      await settle({ jobs: [] });
      expect(view.emitted('jobEnded')).toEqual([[]]);
    });
    it('emits no jobEnded when a poll replaces the still-active job', async () => {
      const view = await running();
      await settle({ active: { ...JOB }, jobs: [{ ...JOB }] });
      expect(view.emitted('jobEnded')).toBeUndefined();
    });
  });

  describe('Given a poll timer', () => {
    beforeEach(() => vi.useFakeTimers());
    afterEach(() => vi.useRealTimers());
    it('starts no load while one is in flight', async () => {
      await running();
      await settle(fields('load', 'loading'));
      vi.advanceTimersByTime(6000);
      expect(store.load).toHaveBeenCalledTimes(1);
    });
    it('keeps the timer when a poll returns the same accepted job', async () => {
      await running();
      const set = vi.spyOn(globalThis, 'setInterval');
      await settle({ active: { ...JOB }, jobs: [{ ...JOB }] });
      expect(set).not.toHaveBeenCalled();
    });
  });

  describe('Given the session status and the jobs held', () => {
    it.each([
      ['an active job', RUNNING, { active: JOB }, true],
      ...TERMINAL.map((status) => [status, status, {}, true] as const),
      ['a paused session', 'paused', {}, false],
      ['no job and a running session', RUNNING, {}, false],
    ] as const)(
      'the Run button disabled is %s with %s',
      async (_, status, patch, disabled) => {
        const view = attach('s1', status);
        await settle(patch);
        expect(button(view, 'run').disabled).toBe(disabled);
      },
    );
  });

  describe('Given the follow-up rule (W9)', () => {
    /** Mounts `status` (child when `parentId` is set) and types `text` when given. */
    async function composing(
      status: string,
      parentId: string,
      text = '',
    ): Promise<VueWrapper> {
      wrapper = mount(RunControls, {
        props: { sessionId: 's1', sessionStatus: status, parentId },
        attachTo: document.body,
      });
      if (text !== '') await wrapper.find('#run-message').setValue(text);
      return wrapper;
    }
    const message = (view: VueWrapper): HTMLTextAreaElement =>
      view.find('#run-message').element as HTMLTextAreaElement;

    it.each([
      ['a completed root with no message', 'completed', '', '', true],
      ['a completed root with a message', 'completed', '', 'more', false],
      ['a completed child with a message', 'completed', 'par', 'more', true],
      ['a cancelled root with a message', 'cancelled', '', 'more', true],
      ['a failed root with a message', 'failed', '', 'more', true],
      ['an active child with no message', 'active', 'par', '', false],
    ])('the Run button disabled is %s', async (_, status, par, text, off) => {
      const view = await composing(status, par, text);
      expect(button(view, 'run').disabled).toBe(off);
    });
    it('keeps Run enabled for an active root with a message', async () => {
      const view = await composing('active', '', 'more');
      expect(button(view, 'run').disabled).toBe(false);
    });
    it('disables the message box of an active child', async () => {
      const view = await composing('active', 'par');
      expect(message(view).disabled).toBe(true);
    });
    it('leaves the message box of an active root enabled', async () => {
      const view = await composing('active', '');
      expect(message(view).disabled).toBe(false);
    });
    it('ties the box to its hint by aria-describedby for a completed root', async () => {
      const view = await composing('completed', '');
      const id = message(view).getAttribute('aria-describedby') ?? '';
      expect(view.find(`[id="${id}"]`).exists()).toBe(true);
    });
    it('ties the box to its hint by aria-describedby for an active child', async () => {
      const view = await composing('active', 'par');
      const id = message(view).getAttribute('aria-describedby') ?? '';
      expect(view.find(`[id="${id}"]`).exists()).toBe(true);
    });
    it('describes the box by nothing for an active root', async () => {
      const view = await composing('active', '');
      expect(message(view).hasAttribute('aria-describedby')).toBe(false);
    });
    it('posts the message of an active root as a follow-up', async () => {
      const view = await composing('active', '', 'more');
      activate(button(view, 'run'));
      expect(store.run.mock.calls).toEqual([
        ['s1', { message: 'more' }, { token: undefined }],
      ]);
    });
    it('posts a completed root follow-up in exactly one request', async () => {
      const view = await composing('completed', '', 'more');
      store.run.mockImplementation(() => {
        store.runStatus = 'loading';
        return new Promise(() => {});
      });
      activate(button(view, 'run'));
      activate(button(view, 'run'));
      expect(store.run).toHaveBeenCalledTimes(1);
    });
    it('sends no message from an active child', async () => {
      const view = await composing('active', 'par');
      activate(button(view, 'run'));
      expect(store.run.mock.calls).toEqual([
        ['s1', { message: '' }, { token: undefined }],
      ]);
    });
    it('sends nothing from a completed root with no message', async () => {
      const view = await composing('completed', '');
      activate(button(view, 'run'));
      expect(store.run).not.toHaveBeenCalled();
    });
  });

  describe('Given a run the store accepts (W9)', () => {
    /** A run that settles ready, as the store after the 202 and its reload. */
    function accepting(): void {
      store.run.mockImplementation(() => {
        store.runStatus = 'ready';
        return Promise.resolve();
      });
    }
    /** Types `text`, activates Run and lets the run settle. */
    async function sent(view: VueWrapper, text: string): Promise<void> {
      await view.find('#run-message').setValue(text);
      activate(button(view, 'run'));
      await flushPromises();
    }
    it('emits runAccepted once', async () => {
      accepting();
      const view = attach('s1', 'active');
      await sent(view, 'more');
      expect(view.emitted('runAccepted')).toEqual([[]]);
    });
    it('clears the message', async () => {
      accepting();
      const view = attach('s1', 'active');
      await sent(view, 'more');
      expect(
        (view.find('#run-message').element as HTMLTextAreaElement).value,
      ).toBe('');
    });
  });

  describe('Given a run the store refuses (W9)', () => {
    const REFUSALS = [404, 409, 401, 0] as const;
    /** A run that fails with `status` (0 a network failure) and keeps the store's error. */
    function refusing(status: number): JobsHttpError | Error {
      const failure =
        status === 0
          ? new Error('offline')
          : new JobsHttpError(status, 'c', `no ${status}`);
      store.run.mockImplementation(() => {
        Object.assign(store, fields('run', 'error', failure as JobsHttpError));
        return Promise.resolve();
      });
      return failure;
    }
    async function sent(status: number): Promise<VueWrapper> {
      refusing(status);
      const view = attach('s1', 'active');
      await view.find('#run-message').setValue('more');
      activate(button(view, 'run'));
      await flushPromises();
      return view;
    }
    it.each(REFUSALS)('keeps the typed text after %i', async (status) => {
      const view = await sent(status);
      expect(
        (view.find('#run-message').element as HTMLTextAreaElement).value,
      ).toBe('more');
    });
    it.each(REFUSALS)('shows one alert after %i', async (status) => {
      const view = await sent(status);
      expect(view.findAll('[role="alert"]')).toHaveLength(1);
    });
    it.each(REFUSALS)('emits no runAccepted after %i', async (status) => {
      const view = await sent(status);
      expect(view.emitted('runAccepted')).toBeUndefined();
    });
  });

  describe('Given a failed request', () => {
    it.each(LANES)('shows one alert with the %s failure', async (lane) => {
      const view = attach();
      await settle(fields(lane, 'error', AWAY));
      expect(alerts(view)).toEqual([AWAY.message]);
    });
    it.each([404, 409, 429])('shows one alert for a %i', async (status) => {
      const view = attach();
      const refused = new JobsHttpError(status, 'code', `refused ${status}`);
      await settle(fields('cancel', 'error', refused));
      expect(alerts(view)).toEqual([refused.message]);
    });
  });

  describe('Given fake timers', () => {
    beforeEach(() => vi.useFakeTimers());
    afterEach(() => vi.useRealTimers());

    it.each(TIMERS)(
      'pending timers are %i with the job %j',
      async (n, active) => {
        attach();
        await settle({ active });
        expect(vi.getTimerCount()).toBe(n);
      },
    );
    it('reloads the jobs every 2000 ms, never twice at once', async () => {
      await running();
      await vi.advanceTimersByTimeAsync(6000);
      expect([store.load.mock.calls.length, vi.getTimerCount()]).toEqual([
        4, 1,
      ]);
    });

    const ENDS: [string, () => Promise<void>][] = [
      ['the job is not active', () => settle({ active: null, jobs: [] })],
      [
        'unmount',
        async () => {
          wrapper?.unmount();
        },
      ],
      ['a session id change', () => wrapper!.setProps({ sessionId: 's2' })],
    ];
    it.each(ENDS)('clears the timer once %s', async (_, act) => {
      await running();
      await act();
      expect(vi.getTimerCount()).toBe(0);
    });
  });

  describe('Given the axe audit', () => {
    const STATES: [string, Partial<Surface>][] = [
      ['idle', {}],
      ['an active job', { active: JOB, jobs: [JOB] }],
      ['a failed run', fields('run', 'error', AWAY)],
    ];
    const FOLLOW_UPS: [string, string, string][] = [
      ['a completed root', 'completed', ''],
      ['an active child', 'active', 'par'],
      ['a cancelled root', 'cancelled', ''],
    ];
    it.each(FOLLOW_UPS)(
      'yields no violation with %s',
      async (_, status, par) => {
        wrapper = mount(RunControls, {
          props: { sessionId: 's1', sessionStatus: status, parentId: par },
          attachTo: document.body,
        });
        expect(await axeViolations(wrapper.element)).toEqual([]);
      },
    );
    it.each(STATES)('yields no violation with %s', async (_, patch) => {
      const view = attach();
      await settle(patch);
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });
});
