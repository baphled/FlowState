import { mount, type DOMWrapper, type VueWrapper } from '@vue/test-utils';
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
import type { Session, SessionDoctor } from '../../contract/http';
import {
  SessionActionHttpError,
  type ActionOptions,
  type ActionStatus,
  type SessionActionError,
  type useSessionActionsStore,
} from '../../stores/session/actions';
import { axeViolations } from '../../testing/axe';
import SessionActions from './SessionActions.vue';

// The W4a.7 oracle: one Given per clause and one expectation per spec, each a store call, a
// button attribute, a present role, an emitted event or an axe result, never a rendered-text
// literal; every text compared is the fixture's own value. The store MODULE is replaced (vi.mock;
// @pinia/testing is not a dependency) by a REACTIVE fixture exposing the W4a.6 surface the
// controls read, so a change made through the proxy reaches the controls' watches as a store
// change would. The actions are spies that settle nothing: each spec moves the status itself, as
// the real store would. The error classes stay real, so a fixture failure is a typed
// SessionActionError. A clause holding for either control, or for every terminal status, is one
// `it.each` over them, still one expectation per spec.

/** The real store, whose field types the fixture borrows so it cannot hold one the store lacks. */
type Store = ReturnType<typeof useSessionActionsStore>;

/** The store surface the fixture provides, as the controls consume it: the W4a.6 refs as plain fields and the two actions as spies. */
interface Surface {
  diagnosis: Store['diagnosis'];
  doctorStatus: Store['doctorStatus'];
  doctorError: Store['doctorError'];
  closed: Store['closed'];
  closeStatus: Store['closeStatus'];
  closeError: Store['closeError'];
  doctor: Mock<(id: string, opts?: ActionOptions) => Promise<void>>;
  close: Mock<(id: string, opts?: ActionOptions) => Promise<void>>;
}

/** A control and its lane. */
type Action = 'doctor' | 'close';

/** Both controls, for the clauses that hold for either. */
const ACTIONS: Action[] = ['doctor', 'close'];

/** The event each control emits on its success. */
const EVENT: Record<Action, 'diagnosed' | 'closed'> = {
  doctor: 'diagnosed',
  close: 'closed',
};

/** The other control, which a clause under test must leave alone. */
const other = (action: Action): Action =>
  action === 'doctor' ? 'close' : 'doctor';

/** The statuses the server closes no further, its `terminalStatuses`. */
const TERMINAL = ['completed', 'cancelled', 'failed'];

/** The one fixture the mocked `useSessionActionsStore` hands the controls, replaced before every spec. */
const mocked = vi.hoisted(() => ({
  store: undefined as Surface | undefined,
}));

vi.mock('../../stores/session/actions', async (importOriginal) => ({
  // The error classes stay real, so a fixture failure is a typed SessionActionError, as the store's is.
  ...(await importOriginal<typeof import('../../stores/session/actions')>()),
  useSessionActionsStore: () => {
    if (mocked.store === undefined)
      throw new Error('SessionActions.spec: no store fixture');
    return mocked.store;
  },
}));

/** The configured token, passed as a prop and read back from the store calls. */
const TOKEN = 'tok';

/** A session status the server still closes. */
const RUNNING = 'running';

/** A server failure of either lane. */
const AWAY = new SessionActionHttpError(
  503,
  'internal',
  'the session could not be reached',
);

/** The 409 the server answers a close of a terminal session with. */
const CONFLICT = new SessionActionHttpError(
  409,
  'session_terminal',
  'the session is already terminal',
);

/** One frozen doctor answer of `s1`, every field deriving from its id, so a diagnosis the controls emit can only have come from this answer. */
const DIAGNOSIS: SessionDoctor = Object.freeze({
  session_id: 's1',
  status: 's1:status',
  crashed: false,
  run_activity: false,
  pending_messages: 0,
  reserved: 0,
  budget_pool: null,
  available: null,
  context_window: { tokens: null, source: 'unknown' as const },
  usage: {
    input_tokens: null,
    output_tokens: null,
    cache_read_tokens: null,
    cache_write_tokens: null,
    turns_reported: 0,
    turns_total: 0,
    last_context_tokens: null,
  },
  compactions: {
    count: 0,
    invalid: 0,
    last_tokens_after: null,
    summaries_reported: 0,
    summary_input_tokens: null,
    summary_output_tokens: null,
  },
});

/** The frozen row of `s1` once closed (close sets `cancelled`), every field deriving from its id. */
const CLOSED: Session = Object.freeze({
  id: 's1',
  status: 'cancelled',
  created_at_utc: 's1:created',
  updated_at_utc: 's1:updated',
  provider: 's1:provider',
  model_id: 's1:model',
  harness: 's1:harness',
  config_sha256: 's1:sha',
  parent_id: '',
});

/** The result each lane holds once ready. */
const READY: Record<Action, SessionDoctor | Session> = {
  doctor: DIAGNOSIS,
  close: CLOSED,
};

/** The `action` control's button, as the element its state is read from. */
const control = (view: VueWrapper, action: Action): HTMLButtonElement =>
  view.find(`[data-action="${action}"] button`).element as HTMLButtonElement;

/** The `action` control's alert: absent unless that control's own call failed. */
const alertOf = (view: VueWrapper, action: Action): DOMWrapper<Element> =>
  view.find(`[data-action="${action}"] [role="alert"]`);

/** A button's state as one value, `[disabled, aria-busy]`: `[false, null]` is an enabled, idle control. */
const stateOf = (button: HTMLButtonElement): [boolean, string | null] => [
  button.disabled,
  button.ariaBusy,
];

/** Dispatches a bubbling click at `target`: it reaches the component in every state. */
const activate = (target: Element): void => {
  target.dispatchEvent(new MouseEvent('click', { bubbles: true }));
};

describe('SessionActions', () => {
  let store: Surface;
  let wrapper: VueWrapper | undefined;

  /** Mounts the controls for `id` in `status` on document.body (axe rejects a detached subtree), with `token` when one is configured. */
  function attach(id = 's1', status = RUNNING, token?: string): VueWrapper {
    wrapper = mount(SessionActions, {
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

  /** The store patch answering a request on the `action` lane with `status`, over `failure` when it is `error`. */
  const lane = (
    action: Action,
    status: ActionStatus,
    failure?: SessionActionError,
  ): Partial<Surface> =>
    action === 'doctor'
      ? { doctorStatus: status, doctorError: failure }
      : { closeStatus: status, closeError: failure };

  /** Activates the `action` control and answers its request with `patch`. */
  async function requested(
    view: VueWrapper,
    action: Action,
    patch: Partial<Surface>,
  ): Promise<void> {
    activate(control(view, action));
    await settle(patch);
  }

  /** Activates `action`, lets it load, then succeed with the lane's ready result. */
  async function succeeded(view: VueWrapper, action: Action): Promise<void> {
    await requested(view, action, lane(action, 'loading'));
    await settle({
      ...lane(action, 'ready'),
      diagnosis: DIAGNOSIS,
      closed: CLOSED,
    });
  }

  beforeEach(() => {
    store = reactive({
      diagnosis: null,
      doctorStatus: 'idle',
      doctorError: undefined,
      closed: null,
      closeStatus: 'idle',
      closeError: undefined,
      doctor: vi.fn<(id: string, opts?: ActionOptions) => Promise<void>>(() =>
        Promise.resolve(),
      ),
      close: vi.fn<(id: string, opts?: ActionOptions) => Promise<void>>(() =>
        Promise.resolve(),
      ),
    });
    mocked.store = store;
  });

  afterEach(() => {
    wrapper?.unmount();
    document.body.replaceChildren();
    mocked.store = undefined;
  });

  describe('Given a configured token', () => {
    it.each(ACTIONS)('calls %s with the session id and the token', (action) => {
      const view = attach('s1', RUNNING, TOKEN);
      activate(control(view, action));
      expect(store[action].mock.calls).toEqual([['s1', { token: TOKEN }]]);
    });
  });

  describe('Given no token configured', () => {
    it.each(ACTIONS)('calls %s with no token', (action) => {
      const view = attach();
      activate(control(view, action));
      expect(store[action].mock.calls).toStrictEqual([
        ['s1', { token: undefined }],
      ]);
    });
  });

  describe('Given the status loading after the request', () => {
    it.each(ACTIONS)('marks the %s button busy', async (action) => {
      const view = attach();
      await requested(view, action, lane(action, 'loading'));
      expect(control(view, action).ariaBusy).toBe('true');
    });

    it.each(ACTIONS)(
      'keeps the other button idle while %s is loading',
      async (action) => {
        const view = attach();
        await requested(view, action, lane(action, 'loading'));
        expect(stateOf(control(view, other(action)))).toEqual([false, null]);
      },
    );
  });

  describe('Given the status error after the request', () => {
    it.each(ACTIONS)(
      'carries the store error message in the %s alert',
      async (action) => {
        const view = attach();
        await requested(view, action, lane(action, 'error', AWAY));
        expect(alertOf(view, action).text()).toContain(AWAY.message);
      },
    );

    it('carries the conflict message in the close alert', async () => {
      const view = attach();
      await requested(view, 'close', lane('close', 'error', CONFLICT));
      expect(alertOf(view, 'close').text()).toContain(CONFLICT.message);
    });

    it.each(ACTIONS)(
      'keeps the other button idle while %s has failed',
      async (action) => {
        const view = attach();
        await requested(view, action, lane(action, 'error', AWAY));
        expect(stateOf(control(view, other(action)))).toEqual([false, null]);
      },
    );

    it.each(ACTIONS)(
      'renders no alert on the other control while %s has failed',
      async (action) => {
        const view = attach();
        await requested(view, action, lane(action, 'error', AWAY));
        expect(alertOf(view, other(action)).exists()).toBe(false);
      },
    );
  });

  describe('Given the status ready after the request', () => {
    it.each(ACTIONS)('emits %s once with the store result', async (action) => {
      const view = attach();
      await succeeded(view, action);
      expect(view.emitted(EVENT[action])).toEqual([[READY[action]]]);
    });

    it('disables the close button once the close succeeded', async () => {
      const view = attach();
      await succeeded(view, 'close');
      expect(control(view, 'close').disabled).toBe(true);
    });

    it('does not call close again when the disabled button is activated', async () => {
      const view = attach();
      await succeeded(view, 'close');
      activate(control(view, 'close'));
      expect(store.close).toHaveBeenCalledTimes(1);
    });
  });

  describe('Given a terminal session status', () => {
    it.each(TERMINAL)(
      'disables the close button when the status is %s',
      (status) => {
        const view = attach('s1', status);
        expect(control(view, 'close').disabled).toBe(true);
      },
    );

    it.each(TERMINAL)(
      'does not call close when the disabled button is activated with %s',
      (status) => {
        const view = attach('s1', status);
        activate(control(view, 'close'));
        expect(store.close).not.toHaveBeenCalled();
      },
    );

    it('yields no axe violation', async () => {
      const view = attach('s1', 'completed');
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given a non-terminal session status', () => {
    it('keeps the close button enabled', () => {
      const view = attach('s1', RUNNING);
      expect(control(view, 'close').disabled).toBe(false);
    });
  });

  describe('Given the store holding another session state before any request', () => {
    it('renders no alert for a leftover error', () => {
      Object.assign(
        store,
        lane('doctor', 'error', AWAY),
        lane('close', 'error', CONFLICT),
      );
      const view = attach();
      expect(view.find('[role="alert"]').exists()).toBe(false);
    });

    it('emits nothing for a leftover ready', () => {
      Object.assign(store, {
        doctorStatus: 'ready',
        diagnosis: DIAGNOSIS,
        closeStatus: 'ready',
        closed: CLOSED,
      });
      const view = attach();
      expect(view.emitted()).toEqual({});
    });
  });

  describe('Given the sessionId prop changing after a failed request', () => {
    it.each(ACTIONS)('removes the %s alert', async (action) => {
      const view = attach();
      await requested(view, action, lane(action, 'error', AWAY));
      await view.setProps({ sessionId: 's2' });
      expect(alertOf(view, action).exists()).toBe(false);
    });
  });

  describe('Given the sessionId prop changing while a request is in flight', () => {
    it.each(ACTIONS)(
      'emits nothing when the previous session %s answer lands',
      async (action) => {
        const view = attach();
        await requested(view, action, lane(action, 'loading'));
        await view.setProps({ sessionId: 's2' });
        await settle({
          ...lane(action, 'ready'),
          diagnosis: DIAGNOSIS,
          closed: CLOSED,
        });
        expect(view.emitted(EVENT[action])).toBeUndefined();
      },
    );
  });

  describe('Given the sessionId prop changing after this close succeeded', () => {
    it('emits nothing when another session is closed', async () => {
      const view = attach();
      await requested(view, 'close', { closeStatus: 'ready', closed: CLOSED });
      await view.setProps({ sessionId: 's2' });
      await settle(lane('close', 'loading'));
      await settle(lane('close', 'ready'));
      expect(view.emitted('closed')).toEqual([[CLOSED]]);
    });
  });

  describe('Given no request made', () => {
    it('yields no axe violation', async () => {
      const view = attach();
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given both requests failed', () => {
    it('yields no axe violation', async () => {
      const view = attach();
      await requested(view, 'doctor', lane('doctor', 'error', AWAY));
      await requested(view, 'close', lane('close', 'error', CONFLICT));
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });
});
