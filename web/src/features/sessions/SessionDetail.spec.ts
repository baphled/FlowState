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
} from 'vitest';
import { reactive } from 'vue';
import type { Session } from '../../contract/http';
import {
  DetailHttpError,
  DetailNetworkError,
  DetailProtocolError,
  DetailUsageError,
  type DetailError,
  type DetailOptions,
  type DetailStatus,
} from '../../stores/session/detail';
import { axeViolations } from '../../testing/axe';
import SessionDetail from './SessionDetail.vue';

// The W4a.4 oracle: one Given per clause and one expectation per spec, each a store call, a bound
// field value, a present region or role, document.activeElement or an axe result, never a
// rendered-text literal. Every text compared is the fixture's own value, except the placeholder a
// root session's empty `parent_id` shows (ROOT: the dash the contract names, which the store never
// holds). The store MODULE is replaced (vi.mock; @pinia/testing is not a dependency) by a REACTIVE
// fixture exposing the W4a.3 surface the view reads, so a change made through the proxy re-renders
// the view as a store change would, and the two actions are spies the view's calls are counted on.

/** The store surface the fixture provides, as the view consumes it: the W4a.3 refs as plain fields and the two actions as spies. */
interface Surface {
  detail: Readonly<Session> | null;
  status: DetailStatus;
  error: DetailError | undefined;
  loadDetail: Mock<(id: string, opts?: DetailOptions) => Promise<void>>;
  clear: Mock<() => void>;
}

/** The one fixture the mocked `useSessionDetailStore` hands the view, replaced before every spec. */
const mocked = vi.hoisted(() => ({
  store: undefined as Surface | undefined,
}));

vi.mock('../../stores/session/detail', async (importOriginal) => ({
  // The error classes stay real, so a fixture failure is a typed DetailError, as the store's is.
  ...(await importOriginal<typeof import('../../stores/session/detail')>()),
  useSessionDetailStore: () => {
    if (mocked.store === undefined)
      throw new Error('SessionDetail.spec: no store fixture');
    return mocked.store;
  },
}));

/** The nine session fields in the order the view lists them. */
const FIELDS = [
  'id',
  'status',
  'provider',
  'model_id',
  'created_at_utc',
  'updated_at_utc',
  'harness',
  'config_sha256',
  'parent_id',
] as const;

/** A field of the fixture session. */
type Field = (typeof FIELDS)[number];

/** The fields other than `parent_id`, whose description is always the store's value. */
const BOUND: readonly Field[] = FIELDS.filter((name) => name !== 'parent_id');

/** One frozen session whose every field derives from `id`, so a value the view shows can only have come from that session; a root session has no parent. */
const session = (id: string, parent = ''): Session =>
  Object.freeze({
    id,
    created_at_utc: `${id}:created`,
    updated_at_utc: `${id}:updated`,
    status: `${id}:status`,
    provider: `${id}:provider`,
    model_id: `${id}:model`,
    harness: `${id}:harness`,
    config_sha256: `${id}:sha`,
    parent_id: parent,
  });

/** The placeholder the W4a.4 contract names for a root session's empty `parent_id`: an em dash, so a description is never empty. */
const ROOT = '—';

/** The server's own text in a failure: the view shows it, never a copy. */
const SERVER_TEXT = 'the session could not be read';

/** The data-region names present in the document, in DOM order. */
const regions = (): string[] =>
  Array.from(
    document.body.querySelectorAll('[data-region]'),
    (region) => region.getAttribute('data-region') ?? '',
  );

/** The description of field `name`. */
const field = (view: VueWrapper, name: Field): string =>
  view.find(`dl dd[data-field="${name}"]`).text();

/** The retry control inside the error region. */
const retryControl = (view: VueWrapper): DOMWrapper<Element> =>
  view.find('[data-region="error"] button');

/** Dispatches a bubbling click at `target`: it reaches the component in every state. */
const activate = (target: Element): void => {
  target.dispatchEvent(new MouseEvent('click', { bubbles: true }));
};

describe('SessionDetail', () => {
  let store: Surface;
  let wrapper: VueWrapper | undefined;

  /** Mounts the view for `id` on document.body (axe rejects a detached subtree). */
  function attach(id = 's1', token?: string): VueWrapper {
    wrapper = mount(SessionDetail, {
      props: { sessionId: id, token },
      attachTo: document.body,
    });
    return wrapper;
  }

  /** Puts the store in the error state over `failure`. */
  function failed(failure: DetailError): void {
    store.status = 'error';
    store.error = failure;
  }

  beforeEach(() => {
    store = reactive({
      detail: null,
      status: 'loading',
      error: undefined,
      loadDetail: vi.fn<(id: string, opts?: DetailOptions) => Promise<void>>(
        () => Promise.resolve(),
      ),
      clear: vi.fn<() => void>(),
    });
    mocked.store = store;
  });

  afterEach(() => {
    wrapper?.unmount();
    document.body.replaceChildren();
    mocked.store = undefined;
  });

  describe('Given the sessionId prop', () => {
    it('calls loadDetail with the prop exactly once on mount', () => {
      attach('s1');
      expect(store.loadDetail.mock.calls).toEqual([
        ['s1', { token: undefined }],
      ]);
    });

    it('calls loadDetail with the new id when the prop changes', async () => {
      const view = attach('s1');
      await view.setProps({ sessionId: 's2' });
      expect(store.loadDetail.mock.calls).toEqual([
        ['s1', { token: undefined }],
        ['s2', { token: undefined }],
      ]);
    });

    it('calls clear on unmount', () => {
      const view = attach('s1');
      view.unmount();
      expect(store.clear).toHaveBeenCalledTimes(1);
    });
  });

  describe('Given a token prop', () => {
    const TOKEN = 'tok';

    it('calls loadDetail with the id and the token on mount', () => {
      attach('s1', TOKEN);
      expect(store.loadDetail.mock.calls).toEqual([['s1', { token: TOKEN }]]);
    });

    it('calls loadDetail with the new id and the token when the id changes', async () => {
      const view = attach('s1', TOKEN);
      await view.setProps({ sessionId: 's2' });
      expect(store.loadDetail.mock.calls[1]).toEqual(['s2', { token: TOKEN }]);
    });

    it('calls loadDetail with the id and the token on retry', () => {
      failed(new DetailNetworkError('down', { cause: undefined }));
      const view = attach('s1', TOKEN);
      activate(retryControl(view).element);
      expect(store.loadDetail.mock.calls[1]).toEqual(['s1', { token: TOKEN }]);
    });

    it('puts the token in no DOM attribute', () => {
      attach('s1', TOKEN);
      const values = Array.from(
        document.body.querySelectorAll<Element>('*'),
        (el) => Array.from(el.attributes, (a) => a.value),
      ).flat();
      expect(values).not.toContain(TOKEN);
    });
  });

  describe('Given status idle (before the first load)', () => {
    beforeEach(() => {
      store.status = 'idle';
    });

    it('renders the StateView loading region with role status', () => {
      const view = attach();
      expect(view.find('[data-region="loading"][role="status"]').exists()).toBe(
        true,
      );
    });

    it('renders no other region', () => {
      attach();
      expect(regions()).toEqual(['loading']);
    });

    it('yields no axe violation', async () => {
      const view = attach();
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given status loading', () => {
    it('renders the StateView loading region with role status', () => {
      const view = attach();
      expect(view.find('[data-region="loading"][role="status"]').exists()).toBe(
        true,
      );
    });

    it('renders no other region', () => {
      attach();
      expect(regions()).toEqual(['loading']);
    });

    it('yields no axe violation', async () => {
      const view = attach();
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given status error with a server failure', () => {
    let failure: DetailError;

    beforeEach(() => {
      failure = new DetailHttpError(503, 'unavailable', SERVER_TEXT);
      failed(failure);
    });

    it('renders only the StateView error region', () => {
      attach();
      expect(regions()).toEqual(['error']);
    });

    it('carries the store error message in the alert region', () => {
      attach();
      expect(document.querySelector('[role="alert"]')?.textContent).toContain(
        failure.message,
      );
    });

    it('renders a retry control inside the error region', () => {
      const view = attach();
      expect(retryControl(view).exists()).toBe(true);
    });

    it('calls loadDetail with the current session id when the retry control is activated', async () => {
      const view = attach('s1');
      await view.setProps({ sessionId: 's2' });
      activate(retryControl(view).element);
      expect(store.loadDetail.mock.calls).toEqual([
        ['s1', { token: undefined }],
        ['s2', { token: undefined }],
        ['s2', { token: undefined }],
      ]);
    });

    it('yields no axe violation', async () => {
      const view = attach();
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given status error with a network failure', () => {
    beforeEach(() => {
      failed(new DetailNetworkError('offline', { cause: undefined }));
    });

    it('renders a retry control inside the error region', () => {
      const view = attach();
      expect(retryControl(view).exists()).toBe(true);
    });
  });

  describe('Given status error with a protocol failure', () => {
    beforeEach(() => {
      failed(new DetailProtocolError('the session answer is not an object'));
    });

    it('renders a retry control inside the error region', () => {
      const view = attach();
      expect(retryControl(view).exists()).toBe(true);
    });
  });

  describe('Given status error with a notfound failure', () => {
    let failure: DetailError;

    beforeEach(() => {
      failure = new DetailHttpError(404, 'not_found', 'no such session');
      failed(failure);
    });

    it('carries the store error message in the alert region', () => {
      attach();
      expect(document.querySelector('[role="alert"]')?.textContent).toContain(
        failure.message,
      );
    });

    it('renders no retry control', () => {
      const view = attach();
      expect(retryControl(view).exists()).toBe(false);
    });
  });

  describe('Given status error with an unauthorized failure', () => {
    beforeEach(() => {
      failed(new DetailHttpError(401, 'unauthorized', 'sign in first'));
    });

    it('renders no retry control', () => {
      const view = attach();
      expect(retryControl(view).exists()).toBe(false);
    });
  });

  describe('Given status error with a usage failure', () => {
    beforeEach(() => {
      failed(
        new DetailUsageError('the session id is empty, blank or dot-only'),
      );
    });

    it('renders no retry control', () => {
      const view = attach();
      expect(retryControl(view).exists()).toBe(false);
    });
  });

  describe('Given status ready with a root session', () => {
    beforeEach(() => {
      store.status = 'ready';
      store.detail = session('s1');
    });

    it('renders only the StateView ready region', () => {
      attach();
      expect(regions()).toEqual(['ready']);
    });

    it('renders exactly one definition list', () => {
      const view = attach();
      expect(view.findAll('dl')).toHaveLength(1);
    });

    it('renders exactly nine terms', () => {
      const view = attach();
      expect(view.findAll('dt')).toHaveLength(FIELDS.length);
    });

    it('renders exactly nine descriptions', () => {
      const view = attach();
      expect(view.findAll('dd')).toHaveLength(FIELDS.length);
    });

    it('pairs each term with its description', () => {
      const view = attach();
      expect(
        view.findAll('dl > *').map((child) => child.element.tagName),
      ).toEqual(FIELDS.flatMap(() => ['DT', 'DD']));
    });

    it('shows the bound id', () => {
      const view = attach();
      expect(field(view, 'id')).toBe(store.detail?.id);
    });

    it('shows the bound status', () => {
      const view = attach();
      expect(field(view, 'status')).toBe(store.detail?.status);
    });

    it('shows the bound model_id', () => {
      const view = attach();
      expect(field(view, 'model_id')).toBe(store.detail?.model_id);
    });

    it('binds every other description to the store value of its field', () => {
      const view = attach();
      expect(BOUND.map((name) => field(view, name))).toEqual(
        BOUND.map((name) => store.detail?.[name]),
      );
    });

    it('shows the placeholder for the empty parent_id of a root session', () => {
      const view = attach();
      expect(field(view, 'parent_id')).toBe(ROOT);
    });

    it('renders exactly one page heading', () => {
      const view = attach();
      expect(view.findAll('h1')).toHaveLength(1);
    });

    it('yields no axe violation', async () => {
      const view = attach();
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given status ready with a child session', () => {
    beforeEach(() => {
      store.status = 'ready';
      store.detail = session('s2', 's1');
    });

    it('shows the bound parent_id', () => {
      const view = attach('s2');
      expect(field(view, 'parent_id')).toBe(store.detail?.parent_id);
    });
  });

  describe('Given focus on the retry control when the retry starts a new load', () => {
    beforeEach(() => {
      failed(new DetailHttpError(503, 'unavailable', SERVER_TEXT));
      store.loadDetail = vi.fn<(id: string) => Promise<void>>(() => {
        store.status = 'loading';
        return Promise.resolve();
      });
    });

    it('moves document.activeElement to the loading region root', async () => {
      const view = attach();
      const button = retryControl(view).element as HTMLButtonElement;
      button.focus();
      activate(button);
      await flushPromises();
      expect(document.activeElement).toBe(
        document.querySelector('[data-region="loading"]'),
      );
    });

    it('does not drop focus to the body', async () => {
      const view = attach();
      const button = retryControl(view).element as HTMLButtonElement;
      button.focus();
      activate(button);
      await flushPromises();
      expect(document.activeElement).not.toBe(document.body);
    });
  });
});
