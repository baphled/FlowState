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
import { createPinia } from 'pinia';
import { nextTick, reactive } from 'vue';
import { createMemoryHistory, createRouter, type Router } from 'vue-router';
import App from '../../App.vue';
import type { SessionEvent } from '../../api/sse';
import type { Session } from '../../contract/http';
import { routes } from '../../router';
import type {
  ActionOptions,
  useSessionActionsStore,
} from '../../stores/session/actions';
import type { useSessionBudgetStore } from '../../stores/session/budget';
import type {
  DetailError,
  DetailOptions,
  DetailStatus,
} from '../../stores/session/detail';
import type { useEventsStore } from '../../stores/events';
import { axeViolations } from '../../testing/axe';
import ChildSessions from './ChildSessions.vue';
import RunControls from './RunControls.vue';
import SessionActions from './SessionActions.vue';
import SessionBudget from './SessionBudget.vue';
import SessionDetail from './SessionDetail.vue';
import SessionPage from './SessionPage.vue';
import SessionSteer from './SessionSteer.vue';
import SessionTimeline from './SessionTimeline.vue';
import SwarmControls from '../swarm/SwarmControls.vue';

// The W4a.8 oracle: one Given per clause and one expectation per spec, each a child component's
// prop, a store call, a document order, a button attribute or an axe result, never a rendered-text
// literal. The three children mount for real under the REAL route table (a memory history), so the
// composition is proved through them: `SessionDetail` OWNS the detail load (the page adds none:
// exactly one `loadDetail` per id) and the page only reads the store and reloads it on the
// controls' `closed`. For the route clauses the page mounts through the console's shell, so a
// navigation unmounts it. The three store MODULES are replaced (vi.mock; @pinia/testing is not a
// dependency) by REACTIVE fixtures exposing the surfaces the children read, so a change made
// through a proxy re-renders the page as a store change would, and the actions are spies.
// `ChildSessions` (W7a.1) is STUBBED likewise (ChildSessions.spec owns it): the page is proved through its props and the parent link.
// `SwarmControls` (W7b) is STUBBED likewise, except in the one clause that proves a refused swarm start shows one alert, where it
// and RunControls mount for real over a stubbed fetch.
// `RunControls` (W4b.1) is STUBBED (its store and lifecycle are RunControls.spec's): the page is proved through its props and `jobEnded`.

/** The detail surface the fixture provides, as the page and `SessionDetail` consume it. */
interface DetailSurface {
  detail: Readonly<Session> | null;
  status: DetailStatus;
  error: DetailError | undefined;
  loadDetail: Mock<(id: string, opts?: DetailOptions) => Promise<void>>;
  clear: Mock<() => void>;
}

/** The events surface the fixture provides, as `SessionTimeline` consumes it. */
interface EventsSurface {
  events: readonly SessionEvent[];
  status: ReturnType<typeof useEventsStore>['status'];
  error: Error | undefined;
  open: Mock<(sessionId: string, opts?: { token?: string }) => void>;
  close: Mock<() => void>;
}

/** The real actions store, whose field types the fixture borrows so it cannot hold one the store lacks. */
type ActionsStore = ReturnType<typeof useSessionActionsStore>;

/** The actions surface the fixture provides, as `SessionActions` consumes it. */
interface ActionsSurface {
  diagnosis: ActionsStore['diagnosis'];
  doctorStatus: ActionsStore['doctorStatus'];
  doctorError: ActionsStore['doctorError'];
  closed: ActionsStore['closed'];
  closeStatus: ActionsStore['closeStatus'];
  closeError: ActionsStore['closeError'];
  doctor: Mock<(id: string, opts?: ActionOptions) => Promise<void>>;
  close: Mock<(id: string, opts?: ActionOptions) => Promise<void>>;
}

/** The real budget store, whose field types the fixture borrows. */
type BudgetStore = ReturnType<typeof useSessionBudgetStore>;

/** The budget surface the fixture provides, as `SessionBudget` consumes it. */
interface BudgetSurface {
  budget: BudgetStore['budget'];
  loadStatus: BudgetStore['loadStatus'];
  loadError: BudgetStore['loadError'];
  setStatus: BudgetStore['setStatus'];
  setError: BudgetStore['setError'];
  load: Mock<(id: string, opts?: ActionOptions) => Promise<void>>;
  setPool: Mock<
    (id: string, pool: number, opts?: ActionOptions) => Promise<void>
  >;
  clear: Mock<() => void>;
}

/** The one fixture each mocked store hook hands the page and its children, replaced before every spec. */
const mocked = vi.hoisted(() => ({
  detail: undefined as DetailSurface | undefined,
  events: undefined as EventsSurface | undefined,
  actions: undefined as ActionsSurface | undefined,
  budget: undefined as BudgetSurface | undefined,
}));

/** The fixture a store hook serves, or a thrown error naming the missing one. */
function served<S>(store: S | undefined, name: string): S {
  if (store === undefined)
    throw new Error(`SessionPage.spec: no ${name} fixture`);
  return store;
}

// The error classes stay real, so a fixture failure is a typed error, as the store's is.
vi.mock('../../stores/session/detail', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../stores/session/detail')>()),
  useSessionDetailStore: () => served(mocked.detail, 'detail'),
}));

vi.mock('../../stores/events', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../stores/events')>()),
  useEventsStore: () => served(mocked.events, 'events'),
}));

vi.mock('../../stores/session/actions', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../stores/session/actions')>()),
  useSessionActionsStore: () => served(mocked.actions, 'actions'),
}));

vi.mock('../../stores/session/budget', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../stores/session/budget')>()),
  useSessionBudgetStore: () => served(mocked.budget, 'budget'),
}));

/** The session the route names. */
const ID = 'abc';

/** Another session, for the route param changing under the same page. */
const OTHER = 'def';

/** The configured token, passed as a prop and read back from the store calls and the children. */
const TOKEN = 'tok';

/** A detail loader spy that settles nothing. */
const loader = (): Mock<(id: string, opts?: DetailOptions) => Promise<void>> =>
  vi.fn<(id: string, opts?: DetailOptions) => Promise<void>>(() =>
    Promise.resolve(),
  );

/** An action spy that settles nothing. */
const action = (): Mock<(id: string, opts?: ActionOptions) => Promise<void>> =>
  vi.fn<(id: string, opts?: ActionOptions) => Promise<void>>(() =>
    Promise.resolve(),
  );

/** One frozen session whose every field derives from `id`, so a status the controls are bound to can only have come from that session. */
const session = (id: string): Session =>
  Object.freeze({
    id,
    created_at_utc: `${id}:created`,
    updated_at_utc: `${id}:updated`,
    status: `${id}:status`,
    provider: `${id}:provider`,
    model_id: `${id}:model`,
    harness: 'pi',
    config_sha256: `${id}:sha`,
    parent_id: '',
  });

/** The frozen row of the session once closed (close sets `cancelled`), every other field the same as before. */
const CLOSED: Session = Object.freeze({ ...session(ID), status: 'cancelled' });

/** The store's empty frozen ring, as it hands it to the timeline (jsdom has no layout, so no row renders). */
const RING: readonly SessionEvent[] = Object.freeze([]);

/** True when the three elements stand in document order: `second` after `first`, `third` after `second`. */
const inOrder = (first: Element, second: Element, third: Element): boolean =>
  (first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING) !==
    0 &&
  (second.compareDocumentPosition(third) & Node.DOCUMENT_POSITION_FOLLOWING) !==
    0;

/** The close control's button, as the element its state is read from. */
const closeButton = (view: VueWrapper): HTMLButtonElement =>
  view.find('[data-action="close"] button').element as HTMLButtonElement;

/** Dispatches a bubbling click at `target`: it reaches the component in every state. */
const activate = (target: Element): void => {
  target.dispatchEvent(new MouseEvent('click', { bubbles: true }));
};

describe('SessionPage', () => {
  let detail: DetailSurface;
  let events: EventsSurface;
  let actions: ActionsSurface;
  let budget: BudgetSurface;
  let router: Router;
  let wrapper: VueWrapper | undefined;

  /** Mounts on document.body (axe rejects a detached subtree) at `path` of the real route table, in a memory history: the page as the root, or the console's shell when `shell` is set, so the ROUTED page mounts and unmounts with the route. `token` is the page's prop. */
  async function attach({
    token,
    path = `/sessions/${ID}`,
    shell = false,
    real = false,
  }: {
    token?: string;
    path?: string;
    shell?: boolean;
    real?: boolean;
  } = {}): Promise<VueWrapper> {
    router = createRouter({ history: createMemoryHistory(), routes });
    await router.push(path);
    await router.isReady();
    const global = {
      plugins: real ? [router, createPinia()] : [router],
      stubs: (real
        ? { ChildSessions: true, SessionSteer: true }
        : {
            RunControls: true,
            ChildSessions: true,
            SwarmControls: true,
            SessionSteer: true,
          }) as Record<string, boolean>,
    };
    wrapper = shell
      ? mount(App, {
          attachTo: document.body,
          // The shell reads the auth store (W1g.1), so it needs a Pinia; the session stores stay mocked.
          global: { ...global, plugins: [router, createPinia()] },
        })
      : mount(SessionPage, {
          props: { token },
          attachTo: document.body,
          global,
        });
    return wrapper;
  }

  /** Puts the detail store in the ready state over `held`. */
  function ready(held: Session): void {
    detail.status = 'ready';
    detail.detail = held;
  }

  /** Activates the close control, lets it load, then answers it with `answer`, as the store settles. */
  async function closeAnswered(
    view: VueWrapper,
    answer: Partial<ActionsSurface>,
  ): Promise<void> {
    activate(closeButton(view));
    Object.assign(actions, { closeStatus: 'loading' });
    await nextTick();
    Object.assign(actions, answer);
    await nextTick();
  }

  /** A detail loader whose reload publishes the closed session, as the real store after a close. */
  function reloadingClosed(): void {
    detail.loadDetail = vi.fn<
      (id: string, opts?: DetailOptions) => Promise<void>
    >(() => {
      ready(CLOSED);
      return Promise.resolve();
    });
  }

  beforeEach(() => {
    detail = reactive({
      detail: null,
      status: 'loading',
      error: undefined,
      loadDetail: loader(),
      clear: vi.fn<() => void>(),
    });
    events = reactive({
      events: RING,
      status: 'connecting',
      error: undefined,
      open: vi.fn<(sessionId: string, opts?: { token?: string }) => void>(),
      close: vi.fn<() => void>(),
    });
    actions = reactive({
      diagnosis: null,
      doctorStatus: 'idle',
      doctorError: undefined,
      closed: null,
      closeStatus: 'idle',
      closeError: undefined,
      doctor: action(),
      close: action(),
    });
    budget = reactive({
      budget: null,
      loadStatus: 'idle',
      loadError: undefined,
      setStatus: 'idle',
      setError: undefined,
      load: action(),
      setPool: vi.fn<
        (id: string, pool: number, opts?: ActionOptions) => Promise<void>
      >(() => Promise.resolve()),
      clear: vi.fn<() => void>(),
    });
    mocked.budget = budget;
    mocked.detail = detail;
    mocked.events = events;
    mocked.actions = actions;
  });

  afterEach(() => {
    wrapper?.unmount();
    document.body.replaceChildren();
    mocked.detail = undefined;
    mocked.events = undefined;
    mocked.actions = undefined;
    mocked.budget = undefined;
  });

  describe('Given the session route /sessions/abc', () => {
    it('renders the SessionDetail for the route id', async () => {
      const view = await attach();
      expect(view.findComponent(SessionDetail).props('sessionId')).toBe(ID);
    });

    it('renders the SessionTimeline for the route id', async () => {
      const view = await attach();
      expect(view.findComponent(SessionTimeline).props('sessionId')).toBe(ID);
    });

    it('renders the SessionActions for the route id', async () => {
      const view = await attach();
      expect(view.findComponent(SessionActions).props('sessionId')).toBe(ID);
    });

    it('renders the detail, then the timeline, then the actions, then the run controls', async () => {
      const view = await attach();
      const child = (component: Parameters<typeof view.findComponent>[0]) =>
        view.findComponent(component).element;
      expect([
        inOrder(
          child(SessionDetail),
          child(SessionTimeline),
          child(SessionActions),
        ),
        inOrder(
          child(SessionTimeline),
          child(SessionActions),
          child(RunControls),
        ),
      ]).toEqual([true, true]);
    });

    it('loads the detail exactly once on mount', async () => {
      // SessionDetail owns the load; the page adds none, so there is no double load.
      await attach();
      expect(detail.loadDetail.mock.calls).toStrictEqual([
        [ID, { token: undefined }],
      ]);
    });

    it('opens the timeline stream exactly once on mount', async () => {
      await attach();
      expect(events.open.mock.calls).toStrictEqual([
        [ID, { token: undefined }],
      ]);
    });
  });

  describe('Given a configured token', () => {
    it('hands the token to the timeline', async () => {
      await attach({ token: TOKEN });
      expect(events.open.mock.calls).toEqual([[ID, { token: TOKEN }]]);
    });

    it('hands the token to the detail', async () => {
      const view = await attach({ token: TOKEN });
      expect(view.findComponent(SessionDetail).props('token')).toBe(TOKEN);
    });

    it('loads the detail with the token on mount', async () => {
      await attach({ token: TOKEN });
      expect(detail.loadDetail.mock.calls[0]).toEqual([ID, { token: TOKEN }]);
    });

    it('hands the token to the actions', async () => {
      const view = await attach({ token: TOKEN });
      expect(view.findComponent(SessionActions).props('token')).toBe(TOKEN);
    });

    it('reloads the detail with the route id and the token after a close', async () => {
      const view = await attach({ token: TOKEN });
      view.findComponent(SessionActions).vm.$emit('closed', CLOSED);
      expect(detail.loadDetail.mock.calls).toEqual([
        [ID, { token: TOKEN }],
        [ID, { token: TOKEN }],
      ]);
    });

    it('renders the RunControls with the route id, the detail status and the token', async () => {
      ready(session(ID));
      const view = await attach({ token: TOKEN });
      const run = view.findComponent(RunControls);
      expect([
        run.props('sessionId'),
        run.props('sessionStatus'),
        run.props('token'),
      ]).toEqual([ID, session(ID).status, TOKEN]);
    });

    it('reloads the detail with the route id and the token once a job ended', async () => {
      const view = await attach({ token: TOKEN });
      view.findComponent(RunControls).vm.$emit('jobEnded');
      expect(detail.loadDetail.mock.calls).toEqual([
        [ID, { token: TOKEN }],
        [ID, { token: TOKEN }],
      ]);
    });
  });

  describe('Given an accepted run (W9)', () => {
    /** A reload that publishes the session as `active`, as the real store after a follow-up. */
    function reloadingActive(): void {
      detail.loadDetail = vi.fn<
        (id: string, opts?: DetailOptions) => Promise<void>
      >(() => {
        ready({ ...session(ID), status: 'active' });
        return Promise.resolve();
      });
    }

    it('reloads the detail with the route id and the token', async () => {
      const view = await attach({ token: TOKEN });
      view.findComponent(RunControls).vm.$emit('runAccepted');
      expect(detail.loadDetail.mock.calls).toEqual([
        [ID, { token: TOKEN }],
        [ID, { token: TOKEN }],
      ]);
    });

    it('bumps the timeline resume counter once', async () => {
      const view = await attach();
      const before = view.findComponent(SessionTimeline).props('resume');
      view.findComponent(RunControls).vm.$emit('runAccepted');
      await nextTick();
      expect(view.findComponent(SessionTimeline).props('resume')).toBe(
        (before ?? 0) + 1,
      );
    });

    it('shows the reloaded active status to the run controls', async () => {
      reloadingActive();
      const view = await attach();
      view.findComponent(RunControls).vm.$emit('runAccepted');
      await nextTick();
      expect(view.findComponent(RunControls).props('sessionStatus')).toBe(
        'active',
      );
    });

    it('hands the run controls the parent id', async () => {
      ready({ ...session(ID), parent_id: 'par' });
      const view = await attach();
      expect(view.findComponent(RunControls).props('parentId')).toBe('par');
    });
  });

  describe('Given a root session (W7b)', () => {
    beforeEach(() => {
      ready({ ...session(ID), status: 'active' });
    });

    it('mounts SwarmControls with the route id, the status and the token', async () => {
      const view = await attach({ token: TOKEN });
      const swarm = view.findComponent(SwarmControls);
      expect([
        swarm.props('sessionId'),
        swarm.props('sessionStatus'),
        swarm.props('token'),
      ]).toEqual([ID, 'active', TOKEN]);
    });

    it('reloads the detail when SwarmControls reports an accepted run', async () => {
      const view = await attach();
      view.findComponent(SwarmControls).vm.$emit('runAccepted');
      expect(detail.loadDetail).toHaveBeenCalledTimes(2);
    });

    it.each([
      ['RunControls', RunControls, 'runAccepted'],
      ['SwarmControls', SwarmControls, 'runAccepted'],
      ['RunControls', RunControls, 'jobEnded'],
    ] as const)(
      'remounts the children panel on %s %s',
      async (_name, component, event) => {
        const view = await attach();
        const before = view.findComponent(ChildSessions).element;
        view.findComponent(component).vm.$emit(event);
        await nextTick();
        expect(view.findComponent(ChildSessions).element).not.toBe(before);
      },
    );

    it('keeps the children panel mounted as it was with no event', async () => {
      const view = await attach();
      const before = view.findComponent(ChildSessions).element;
      await nextTick();
      expect(view.findComponent(ChildSessions).element).toBe(before);
    });
  });

  describe('Given a child session (W7b)', () => {
    it('mounts no SwarmControls', async () => {
      ready({ ...session(ID), status: 'active', parent_id: 'par' });
      const view = await attach();
      expect(view.findComponent(SwarmControls).exists()).toBe(false);
    });
  });

  describe('Given RunControls and SwarmControls mounted together and a swarm start refused with 409', () => {
    afterEach(() => vi.unstubAllGlobals());

    it('shows exactly one alert on the page', async () => {
      ready({ ...session(ID), status: 'active' });
      const answers: Record<string, Response> = {
        'GET /sessions/abc/jobs': new Response('[]'),
        'POST /swarm/validate': new Response('{"name":"n","valid":true}'),
        'POST /sessions/abc/jobs': new Response(
          '{"code":"session_busy","message":"busy"}',
          { status: 409 },
        ),
      };
      vi.stubGlobal(
        'fetch',
        vi.fn((input: RequestInfo | URL, init: RequestInit = {}) =>
          Promise.resolve(
            (
              answers[`${init.method ?? 'GET'} ${String(input)}`] ??
              new Response('[]')
            ).clone(),
          ),
        ),
      );
      const view = await attach({ real: true });
      await view.find('#swarm-path').setValue('/m/a.yaml');
      await view.find('#swarm-budget').setValue('5');
      activate(view.find('[data-control="swarm"] button').element);
      await flushPromises();
      const buttons = view.findAll('[data-control="swarm"] button');
      activate(buttons[1]?.element as Element);
      await flushPromises();
      expect(view.findAll('[role="alert"]')).toHaveLength(1);
    });
  });

  describe('Given no token configured', () => {
    it('reloads the detail with the route id and no token after a close', async () => {
      const view = await attach();
      view.findComponent(SessionActions).vm.$emit('closed', CLOSED);
      expect(detail.loadDetail.mock.calls).toStrictEqual([
        [ID, { token: undefined }],
        [ID, { token: undefined }],
      ]);
    });
  });

  describe('Given the detail store holding the session', () => {
    beforeEach(() => {
      ready(session(ID));
    });

    it('binds the actions sessionStatus to the detail store status', async () => {
      const view = await attach();
      expect(view.findComponent(SessionActions).props('sessionStatus')).toBe(
        detail.detail?.status,
      );
    });

    it('yields no axe violation', async () => {
      const view = await attach();
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given the session route and a token (W7a.1)', () => {
    it('renders ChildSessions with the route id and the token', async () => {
      const view = await attach({ token: TOKEN });
      const children = view.findComponent(ChildSessions);
      expect([children.props('sessionId'), children.props('token')]).toEqual([
        ID,
        TOKEN,
      ]);
    });

    it('renders ChildSessions beneath the run controls', async () => {
      const view = await attach();
      const after = view
        .findComponent(RunControls)
        .element.compareDocumentPosition(
          view.findComponent(ChildSessions).element,
        );
      expect(after & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0);
    });
  });

  describe('Given a child session whose parent_id is set', () => {
    beforeEach(() => {
      ready({ ...session(ID), parent_id: 'par' });
    });

    it('links to the parent session page', async () => {
      const view = await attach();
      expect(view.find('[data-parent-link]').attributes('href')).toBe(
        `${router.options.history.base}/sessions/par`,
      );
    });

    it('yields no axe violation', async () => {
      const view = await attach();
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given a root session', () => {
    it('renders no parent link', async () => {
      ready(session(ID));
      const view = await attach();
      expect(view.find('[data-parent-link]').exists()).toBe(false);
    });
  });

  describe('Given the detail store holding nothing', () => {
    it('binds the actions sessionStatus to an empty status', async () => {
      const view = await attach();
      expect(
        view.findComponent(SessionActions).props('sessionStatus'),
      ).toHaveLength(0);
    });
  });

  describe('Given the close control succeeding', () => {
    beforeEach(() => {
      ready(session(ID));
    });

    it('reloads the detail once the close lands', async () => {
      const view = await attach();
      await closeAnswered(view, { closeStatus: 'ready', closed: CLOSED });
      expect(detail.loadDetail.mock.calls).toStrictEqual([
        [ID, { token: undefined }],
        [ID, { token: undefined }],
      ]);
    });

    it('binds the reloaded status to the controls', async () => {
      reloadingClosed();
      const view = await attach();
      await closeAnswered(view, { closeStatus: 'ready', closed: CLOSED });
      expect(view.findComponent(SessionActions).props('sessionStatus')).toBe(
        CLOSED.status,
      );
    });

    it('disables the close control once the reloaded detail is terminal', async () => {
      reloadingClosed();
      const view = await attach();
      await closeAnswered(view, { closeStatus: 'ready', closed: CLOSED });
      expect(closeButton(view).disabled).toBe(true);
    });
  });

  describe('Given the route param changing under the routed page', () => {
    it('loads the new session id', async () => {
      await attach({ shell: true });
      await router.push(`/sessions/${OTHER}`);
      await flushPromises();
      expect(detail.loadDetail.mock.calls).toStrictEqual([
        [ID, { token: undefined }],
        [OTHER, { token: undefined }],
      ]);
    });
  });

  describe('Given a route that names no session', () => {
    it('hands the detail store an empty id, which it refuses before any request', async () => {
      await attach({ path: '/sessions' });
      expect(detail.loadDetail.mock.calls).toStrictEqual([
        ['', { token: undefined }],
      ]);
    });
  });

  describe('Given navigation away from the session route', () => {
    it('clears the detail store', async () => {
      await attach({ shell: true });
      await router.push('/');
      await flushPromises();
      expect(detail.clear).toHaveBeenCalledTimes(1);
    });

    it('closes the timeline stream', async () => {
      await attach({ shell: true });
      await router.push('/');
      await flushPromises();
      expect(events.close).toHaveBeenCalledTimes(1);
    });
  });

  describe('Given the session route and a token (W4d)', () => {
    it('mounts SessionBudget with the route id and the token', async () => {
      const view = await attach({ token: TOKEN });
      const shown = view.findComponent(SessionBudget);
      expect([shown.props('sessionId'), shown.props('token')]).toEqual([
        ID,
        TOKEN,
      ]);
    });

    it('loads the budget exactly once on mount', async () => {
      await attach({ token: TOKEN });
      expect(budget.load.mock.calls).toEqual([[ID, { token: TOKEN }]]);
    });

    it('mounts SessionBudget beneath the children panel', async () => {
      const view = await attach();
      const after = view
        .findComponent(ChildSessions)
        .element.compareDocumentPosition(
          view.findComponent(SessionBudget).element,
        );
      expect(after & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0);
    });

    it.each([
      ['RunControls', RunControls, 'runAccepted'],
      ['RunControls', RunControls, 'jobEnded'],
      ['SwarmControls', SwarmControls, 'runAccepted'],
    ] as const)(
      'reloads the budget with the id and token on %s %s',
      async (_name, component, event) => {
        ready(session(ID));
        const view = await attach({ token: TOKEN });
        view.findComponent(component).vm.$emit(event);
        await nextTick();
        expect(budget.load.mock.calls).toEqual([
          [ID, { token: TOKEN }],
          [ID, { token: TOKEN }],
        ]);
      },
    );

    it('does not reload the budget when the actions report a close', async () => {
      const view = await attach();
      view.findComponent(SessionActions).vm.$emit('closed', CLOSED);
      await nextTick();
      expect(budget.load).toHaveBeenCalledTimes(1);
    });

    it('yields no axe violation with the budget held', async () => {
      ready(session(ID));
      budget.budget = Object.freeze({
        session_id: ID,
        reserved: 1,
        budget_pool: 5,
        available: 4,
      });
      const view = await attach();
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });
  describe('Given a session page and the steering form (W4e)', () => {
    it.each(['active', 'paused', 'pending'])(
      'mounts SessionSteer for a %s child with its id, parent and token',
      async (status) => {
        ready({ ...session(ID), status, parent_id: 'par' });
        const view = await attach({ token: TOKEN });
        const shown = view.findComponent(SessionSteer);
        expect([
          shown.props('sessionId'),
          shown.props('parentId'),
          shown.props('token'),
        ]).toEqual([ID, 'par', TOKEN]);
      },
    );

    it.each(['active', 'paused', 'completed', 'cancelled', 'failed', ''])(
      'mounts no SessionSteer for a root session with status %j',
      async (status) => {
        ready({ ...session(ID), status, parent_id: '' });
        const view = await attach();
        expect(view.findComponent(SessionSteer).exists()).toBe(false);
      },
    );

    it.each(['completed', 'cancelled', 'failed'])(
      'mounts no SessionSteer for a %s child',
      async (status) => {
        ready({ ...session(ID), status, parent_id: 'par' });
        const view = await attach();
        expect(view.findComponent(SessionSteer).exists()).toBe(false);
      },
    );

    it('mounts no SessionSteer before the detail is held', async () => {
      const view = await attach();
      expect(view.findComponent(SessionSteer).exists()).toBe(false);
    });
  });
});
