import {
  flushPromises,
  mount,
  type DOMWrapper,
  type VueWrapper,
} from '@vue/test-utils';
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  vi,
  type Mock,
  type MockInstance,
} from 'vitest';
import { nextTick, reactive } from 'vue';
import { createMemoryHistory, createRouter, type Router } from 'vue-router';
import type {
  Session,
  SessionCreateRequest,
  SessionNew,
} from '../../contract/http';
import { routes } from '../../router';
import type {
  CreateError,
  CreateOptions,
  CreateStatus,
} from '../../stores/session/create';
import {
  SessionsHttpError,
  SessionsNetworkError,
  SessionsProtocolError,
  type SessionsError,
  type SessionsStatus,
} from '../../stores/session/sessions';
import { axeViolations } from '../../testing/axe';
import NewSessionView from './NewSessionView.vue';
import SessionPage from './SessionPage.vue';
import SessionsList from './SessionsList.vue';

// The W4c oracle: one Given per clause and one expectation per spec, each a store call, a route
// record, an attribute, a field value or an axe result, never a rendered-text literal: every text
// compared is the fixture's own value. The create store MODULE is replaced (vi.mock;
// @pinia/testing is not a dependency) by a REACTIVE fixture exposing the W4c surface the form
// reads; `create` is a spy each spec scripts to settle the store as the real store would. The view
// mounts with a REAL router (a memory history under BASE, the console's own route table), so a
// navigation is read from that router's current route. The sessions store is mocked the same way
// for the list header clause, which leads to this page.

/** The create surface the fixture provides, as the form consumes it. */
interface Surface {
  status: CreateStatus;
  created: Readonly<SessionNew> | null;
  error: CreateError | undefined;
  create: Mock<
    (input: SessionCreateRequest, opts?: CreateOptions) => Promise<void>
  >;
  reset: Mock<() => void>;
}

/** The sessions surface the fixture provides, as the list consumes it. */
interface ListSurface {
  rows: Session[];
  status: SessionsStatus;
  error: SessionsError | undefined;
  hasMore: boolean;
  moreError: SessionsError | undefined;
  loadList: Mock<() => Promise<void>>;
  loadMore: Mock<() => Promise<void>>;
}

/** The one fixture each mocked store hook hands its view, replaced before every spec. */
const mocked = vi.hoisted(() => ({
  create: undefined as Surface | undefined,
  list: undefined as ListSurface | undefined,
}));

/** The fixture a store hook serves, or a thrown error naming the missing one. */
function served<S>(store: S | undefined, name: string): S {
  if (store === undefined)
    throw new Error(`NewSessionView.spec: no ${name} fixture`);
  return store;
}

// The error classes stay real, so a fixture failure is a typed CreateError, as the store's is.
vi.mock('../../stores/session/create', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../stores/session/create')>()),
  useSessionCreateStore: () => served(mocked.create, 'create'),
}));

vi.mock('../../stores/session/sessions', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../stores/session/sessions')>()),
  useSessionsStore: () => served(mocked.list, 'list'),
}));

/** The values typed into the three fields. */
const INPUT: SessionCreateRequest = {
  provider: 'z.ai',
  model: 'glm-5.3',
  task: 'greet the console',
};

/** The session-new answer the store holds once a create succeeded. */
const CREATED: SessionNew = Object.freeze({
  id: 's-1',
  status: 'active',
  parent_id: '',
});

/** The configured token, passed as a prop and read back from the store calls. */
const TOKEN = 'tok';

/** The server's own text in a failed create. */
const SERVER_TEXT = 'provider and model are required';

/** The 400 usage the server answers a body problem with. */
const USAGE = new SessionsHttpError(400, 'usage', SERVER_TEXT);

/** Every failure class of a create, the 400 usage first, each carrying the server's text. */
const FAILURES: [string, CreateError][] = [
  ['a 400 usage', USAGE],
  ['a 401 unauthorized', new SessionsHttpError(401, 'usage', SERVER_TEXT)],
  ['a 503 server', new SessionsHttpError(503, 'internal', SERVER_TEXT)],
  [
    'a network failure',
    new SessionsNetworkError(SERVER_TEXT, { cause: new TypeError('offline') }),
  ],
  ['a protocol failure', new SessionsProtocolError(SERVER_TEXT)],
];

/** Every blank task: empty and spaces. */
const BLANK = ['', '   '] as const;

/** The history base the spec's router is created with: not the Vite base, so a link `href` matches only by following the router the view is mounted with. */
const BASE = '/spec/';

/** The create page's own path. */
const CREATE_PATH = '/sessions/new';

/** The `id` of the per-field alert, which the task field describes itself by. */
const BLANK_ID = 'new-session-task-blank';

type Field = 'provider' | 'model' | 'task';

/** The `name` field, as the element its value and attributes are read from. */
const field = (
  view: VueWrapper,
  name: Field,
): HTMLInputElement | HTMLTextAreaElement =>
  view.find(`#new-session-${name}`).element as HTMLInputElement;

/** The create button, as the element its state is read from. */
const button = (view: VueWrapper): HTMLButtonElement =>
  view.find('button').element as HTMLButtonElement;

/** The form-level alert: absent unless this form's call failed. */
const formAlert = (view: VueWrapper): DOMWrapper<Element> =>
  view.find('[data-alert="request"]');

/** The per-field blank-task alert: absent unless a submission was refused. */
const fieldAlert = (view: VueWrapper): DOMWrapper<Element> =>
  view.find('[data-field="task"] [role="alert"]');

/** The number of alerts of either kind in the view. */
const alertCount = (view: VueWrapper): number =>
  view.findAll('[role="alert"]').length;

/** The typed values of the three fields, in form order. */
const values = (view: VueWrapper): string[] =>
  (['provider', 'model', 'task'] as const).map(
    (name) => field(view, name).value,
  );

/** A button's state as one value, `[disabled, aria-busy]`: `[false, null]` is an enabled, idle control. */
const stateOf = (button: HTMLButtonElement): [boolean, string | null] => [
  button.disabled,
  button.ariaBusy,
];

/** The components of the records the spec's router currently stands on, outermost first. */
const current = (router: Router): unknown[] =>
  router.currentRoute.value.matched.map((record) => record.components?.default);

/** Dispatches a bubbling click at `target`: it reaches the component in every state, so a swallowed click is the component's own doing. */
const activate = (target: Element): void => {
  target.dispatchEvent(new MouseEvent('click', { bubbles: true }));
};

describe('NewSessionView', () => {
  let store: Surface;
  let list: ListSurface;
  let router: Router;
  let view: VueWrapper | undefined;

  /** Mounts the form on document.body (axe rejects a detached subtree) at the create route of the real route table, with `token` when one is configured. */
  async function attach(token?: string): Promise<VueWrapper> {
    router = createRouter({ history: createMemoryHistory(BASE), routes });
    await router.push(CREATE_PATH);
    await router.isReady();
    view = mount(NewSessionView, {
      props: { token },
      attachTo: document.body,
      global: { plugins: [router] },
    });
    return view;
  }

  /** Types the three values into the fields, `task` unless a blank one is given. */
  async function fill(form: VueWrapper, task = INPUT.task): Promise<void> {
    await form.find('#new-session-provider').setValue(INPUT.provider);
    await form.find('#new-session-model').setValue(INPUT.model);
    await form.find('#new-session-task').setValue(task);
  }

  /** Scripts `create` to settle the store as the real store would with `outcome`. */
  function settling(outcome: Partial<Surface>): void {
    store.create = vi.fn<
      (input: SessionCreateRequest, opts?: CreateOptions) => Promise<void>
    >(() => {
      Object.assign(store, outcome);
      return Promise.resolve();
    });
  }

  /** Mounts, fills, scripts the create to settle as `outcome`, submits and lets it all land. Returns the view. */
  async function submitted(outcome: Partial<Surface>): Promise<VueWrapper> {
    settling(outcome);
    const form = await attach();
    await fill(form);
    activate(button(form));
    await flushPromises();
    return form;
  }

  beforeEach(() => {
    store = reactive({
      status: 'idle',
      created: null,
      error: undefined,
      create: vi.fn<
        (input: SessionCreateRequest, opts?: CreateOptions) => Promise<void>
      >(() => Promise.resolve()),
      // The real reset returns the store to idle, as the fixture does here.
      reset: vi.fn<() => void>(() => {
        Object.assign(store, {
          status: 'idle',
          created: null,
          error: undefined,
        });
      }),
    });
    list = reactive({
      rows: [],
      status: 'loading',
      error: undefined,
      hasMore: false,
      moreError: undefined,
      loadList: vi.fn(() => Promise.resolve()),
      loadMore: vi.fn(() => Promise.resolve()),
    });
    mocked.create = store;
    mocked.list = list;
  });

  afterEach(() => {
    view?.unmount();
    document.body.replaceChildren();
    mocked.create = undefined;
    mocked.list = undefined;
    vi.restoreAllMocks();
  });

  describe('Given a filled form', () => {
    it('calls create once with the typed provider, model and task and no token', async () => {
      const form = await attach();
      await fill(form);
      activate(button(form));
      expect(store.create.mock.calls).toStrictEqual([
        [INPUT, { token: undefined }],
      ]);
    });

    it('yields no axe violation', async () => {
      const form = await attach();
      await fill(form);
      expect(await axeViolations(form.element)).toEqual([]);
    });
  });

  describe('Given a configured token', () => {
    it('hands the token to create with the typed values', async () => {
      const form = await attach(TOKEN);
      await fill(form);
      activate(button(form));
      expect(store.create.mock.calls).toEqual([[INPUT, { token: TOKEN }]]);
    });
  });

  describe('Given the form untouched', () => {
    it('labels every field', async () => {
      const form = await attach();
      expect(
        (['provider', 'model', 'task'] as const).map((name) =>
          form.find(`label[for="new-session-${name}"]`).exists(),
        ),
      ).toEqual([true, true, true]);
    });

    it('renders a plain, enabled, idle button: never a submit button', async () => {
      const form = await attach();
      expect([
        form.find('button').attributes('type'),
        stateOf(button(form)),
      ]).toEqual(['button', [false, null]]);
    });

    it('yields no axe violation', async () => {
      const form = await attach();
      expect(await axeViolations(form.element)).toEqual([]);
    });
  });

  describe('Given a blank task submitted', () => {
    /** Fills the form with the blank `task`, submits and lets the refusal render. */
    async function refused(task: string): Promise<VueWrapper> {
      const form = await attach();
      await fill(form, task);
      activate(button(form));
      await nextTick();
      return form;
    }

    it.each(BLANK)(
      'renders a per-field alert beside the blank task %j',
      async (task) => {
        const form = await refused(task);
        const alert = fieldAlert(form);
        expect([
          alert.exists(),
          field(form, 'task').compareDocumentPosition(alert.element) &
            Node.DOCUMENT_POSITION_FOLLOWING,
        ]).toEqual([true, Node.DOCUMENT_POSITION_FOLLOWING]);
      },
    );

    it('marks the task field invalid and described by the alert', async () => {
      const form = await refused(BLANK[1]);
      expect([
        field(form, 'task').getAttribute('aria-invalid'),
        field(form, 'task').getAttribute('aria-describedby'),
      ]).toEqual(['true', BLANK_ID]);
    });

    it('calls create no times and renders no form-level alert', async () => {
      const form = await refused(BLANK[1]);
      expect([
        store.create.mock.calls.length,
        formAlert(form).exists(),
        alertCount(form),
      ]).toEqual([0, false, 1]);
    });

    it('keeps the typed provider and model', async () => {
      const form = await refused(BLANK[1]);
      expect(values(form)).toEqual([INPUT.provider, INPUT.model, BLANK[1]]);
    });

    it('yields no axe violation', async () => {
      const form = await refused(BLANK[1]);
      expect(await axeViolations(form.element)).toEqual([]);
    });

    it('removes the per-field alert once the task is filled', async () => {
      const form = await refused(BLANK[1]);
      await form.find('#new-session-task').setValue(INPUT.task);
      expect([
        fieldAlert(form).exists(),
        field(form, 'task').getAttribute('aria-invalid'),
      ]).toEqual([false, null]);
    });
  });

  describe('Given a failed create', () => {
    it.each(FAILURES)(
      'renders one form-level alert carrying the message of %s',
      async (_, failure) => {
        const form = await submitted({ status: 'error', error: failure });
        expect([
          alertCount(form),
          fieldAlert(form).exists(),
          formAlert(form).text().includes(failure.message),
        ]).toEqual([1, false, true]);
      },
    );

    it('keeps the typed values and the task field valid', async () => {
      const form = await submitted({ status: 'error', error: USAGE });
      expect([
        values(form),
        field(form, 'task').getAttribute('aria-invalid'),
      ]).toEqual([[INPUT.provider, INPUT.model, INPUT.task], null]);
    });

    it('navigates nowhere', async () => {
      await submitted({ status: 'error', error: USAGE });
      expect(router.currentRoute.value.fullPath).toBe(CREATE_PATH);
    });

    it('yields no axe violation', async () => {
      const form = await submitted({ status: 'error', error: USAGE });
      expect(await axeViolations(form.element)).toEqual([]);
    });
  });

  describe('Given the create in flight', () => {
    it('marks the button busy, keeps it enabled and swallows a second activation', async () => {
      const form = await submitted({ status: 'loading' });
      activate(button(form));
      expect([stateOf(button(form)), store.create.mock.calls.length]).toEqual([
        [false, 'true'],
        1,
      ]);
    });

    it('keeps the typed values', async () => {
      const form = await submitted({ status: 'loading' });
      expect(values(form)).toEqual([INPUT.provider, INPUT.model, INPUT.task]);
    });

    it('yields no axe violation', async () => {
      const form = await submitted({ status: 'loading' });
      expect(await axeViolations(form.element)).toEqual([]);
    });
  });

  describe('Given the create succeeded', () => {
    let push: MockInstance<Router['push']>;

    beforeEach(async () => {
      settling({ status: 'ready', created: CREATED });
      const form = await attach();
      await fill(form);
      push = vi.spyOn(router, 'push');
      activate(button(form));
      await flushPromises();
    });

    it('navigates exactly once', () => {
      expect(push).toHaveBeenCalledTimes(1);
    });

    it('lands on the session page record with the created id as its param', () => {
      expect([
        current(router),
        router.currentRoute.value.params,
        router.currentRoute.value.fullPath,
      ]).toEqual([
        [SessionPage],
        { id: CREATED.id },
        `/sessions/${CREATED.id}`,
      ]);
    });
  });

  describe('Given the form submitted by the browser rather than the button', () => {
    it('refuses a submit event and calls create no times', async () => {
      const form = await attach();
      await fill(form);
      const event = new Event('submit', { bubbles: true, cancelable: true });
      form.find('form').element.dispatchEvent(event);
      expect([event.defaultPrevented, store.create.mock.calls.length]).toEqual([
        true,
        0,
      ]);
    });

    it('ignores an Enter keydown in the task field', async () => {
      const form = await attach();
      await fill(form);
      await form.find('#new-session-task').trigger('keydown', { key: 'Enter' });
      expect(store.create).not.toHaveBeenCalled();
    });
  });

  describe('Given the view unmounted', () => {
    it('resets the store', async () => {
      const form = await submitted({ status: 'loading' });
      form.unmount();
      view = undefined;
      expect(store.reset).toHaveBeenCalledTimes(1);
    });

    it('starts a revisit idle', async () => {
      const form = await submitted({ status: 'loading' });
      form.unmount();
      const again = await attach();
      expect([stateOf(button(again)), alertCount(again)]).toEqual([
        [false, null],
        0,
      ]);
    });
  });

  describe('Given the sessions list', () => {
    /** The header's link to the create page. */
    const headerLink = (page: VueWrapper): DOMWrapper<Element> =>
      page.find('header a');

    /** Mounts the list page on document.body with a fresh spec router standing on the list route. */
    async function attachList(): Promise<VueWrapper> {
      router = createRouter({ history: createMemoryHistory(BASE), routes });
      await router.push('/sessions');
      await router.isReady();
      view = mount(SessionsList, {
        attachTo: document.body,
        global: { plugins: [router] },
      });
      return view;
    }

    it('carries a link to the create page in its header, under the router base', async () => {
      const page = await attachList();
      expect(headerLink(page).attributes('href')).toBe(
        `${router.options.history.base}${CREATE_PATH}`,
      );
    });

    it('navigates to the NewSessionView record at the create path', async () => {
      const page = await attachList();
      await headerLink(page).trigger('click');
      await flushPromises();
      expect([current(router), router.currentRoute.value.fullPath]).toEqual([
        [NewSessionView],
        CREATE_PATH,
      ]);
    });

    it('yields no axe violation with the header link', async () => {
      const page = await attachList();
      expect(await axeViolations(page.element)).toEqual([]);
    });
  });
});
