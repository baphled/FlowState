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
import { nextTick, reactive } from 'vue';
import { createMemoryHistory, createRouter, type Router } from 'vue-router';
import type { Session } from '../../contract/http';
import { routes } from '../../router';
import {
  SessionsHttpError,
  type SessionsError,
  type SessionsStatus,
} from '../../stores/session/sessions';
import { axeViolations } from '../../testing/axe';
import SessionPage from './SessionPage.vue';
import SessionsList from './SessionsList.vue';

// The W4a.2 oracle: one Given per clause and one expectation per spec, each a store call, a row
// id or count, a present region or role, document.activeElement or an axe result, never a
// rendered-text literal: every text compared is the fixture's own value. The store MODULE is
// replaced (vi.mock; @pinia/testing is not a dependency) by a REACTIVE fixture exposing the W4a.1
// surface the page reads, so a change made through the proxy re-renders the page as a store
// change would, and the two loaders are spies the page's calls are counted on.
//
// W4a.9: every mount installs a router, since a row's `RouterLink` needs one. It is a memory
// history under BASE, deliberately not the Vite base, over the console's REAL route table, so each
// row link resolves to the console's own session record; an expected `href` is computed from that
// router's base and a navigation is read from its current route, never from a console constant.

/** The store surface the fixture provides, as the page consumes it: the W4a.1 refs as plain fields and the two loaders as spies. */
interface Surface {
  rows: Session[];
  status: SessionsStatus;
  error: SessionsError | undefined;
  hasMore: boolean;
  moreError: SessionsError | undefined;
  loadList: Mock<() => Promise<void>>;
  loadMore: Mock<() => Promise<void>>;
}

/** The one fixture the mocked `useSessionsStore` hands the page, replaced before every spec. */
const mocked = vi.hoisted(() => ({
  store: undefined as Surface | undefined,
}));

vi.mock('../../stores/session/sessions', async (importOriginal) => ({
  // The error classes stay real, so a fixture failure is a typed SessionsError, as the store's is.
  ...(await importOriginal<typeof import('../../stores/session/sessions')>()),
  useSessionsStore: () => {
    if (mocked.store === undefined)
      throw new Error('SessionsList.spec: no store fixture');
    return mocked.store;
  },
}));

/** One frozen session row whose every field derives from `id`, so a value the page shows can only have come from that row. */
const row = (id: string): Session =>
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

/** Three ids in neither ascending nor descending order: the store order the page must keep. */
const IDS = ['s-7', 's-2', 's-9'];
/** The ids of the next page, which `loadMore` appends below the rows already listed. */
const NEXT = ['s-4', 's-1'];
/** The server's own text in a failed first page: the page shows it, never a copy. */
const SERVER_TEXT = 'the session store is unavailable';
/** The server's own text in a failed later page: the page shows it beneath the rows. */
const PAGE_TEXT = 'the next page could not be read';
/**
 * The history base the spec's router is created with: not the Vite base, so a row `href` matches
 * only by following the router the page is mounted with.
 */
const BASE = '/spec/';
/** The list's own route, where the spec's router stands when the page mounts. */
const LIST_PATH = '/sessions';

/** The data-region names present in the document, in DOM order. */
const regions = (): string[] =>
  Array.from(
    document.body.querySelectorAll('[data-region]'),
    (region) => region.getAttribute('data-region') ?? '',
  );

/** The session ids of the listed rows, first to last, as the page keyed them. */
const listed = (view: VueWrapper): string[] =>
  view
    .findAll('[role="listitem"]')
    .map((item) => item.attributes('data-session-id') ?? '');

/** The text of field `name` in the first listed row. */
const field = (view: VueWrapper, name: string): string =>
  view.find(`[role="listitem"] [data-field="${name}"]`).text();

/** Dispatches a bubbling click at `target`: it reaches the component in every state, so a swallowed click is the component's own doing. */
const activate = (target: Element): void => {
  target.dispatchEvent(new MouseEvent('click', { bubbles: true }));
};

/** True when `after` follows `before` in document order. */
const follows = (before: Element, after: Element): boolean =>
  (before.compareDocumentPosition(after) & Node.DOCUMENT_POSITION_FOLLOWING) !==
  0;

/** The anchor of the row listing `id`: the link inside its listitem. */
const linkOf = (view: VueWrapper, id: string): DOMWrapper<Element> =>
  view.find(`[role="listitem"][data-session-id="${id}"] a`);

/** The first row anchor of the page, as the element focus is set on. */
const firstLink = (view: VueWrapper): HTMLAnchorElement =>
  view.find('[role="listitem"] a').element as HTMLAnchorElement;

/**
 * The `href` the router gives the session page of `id`: the base of the history it was created
 * with, then the path. The page never sees that base, so an anchor carries it only by resolving
 * through the router.
 */
const hrefOf = (router: Router, id: string): string =>
  `${router.options.history.base}/sessions/${id}`;

/** True when `row` holds exactly one child, a real HTML anchor: its content wrapped in the link. */
const wrapped = (row: Element): boolean =>
  row.children.length === 1 &&
  row.firstElementChild instanceof HTMLAnchorElement;

describe('SessionsList', () => {
  let store: Surface;
  let router: Router;
  let wrapper: VueWrapper | undefined;

  /**
   * Mounts the page on document.body (axe rejects a detached subtree) with the spec's router
   * installed, so the row links resolve.
   */
  function attach(token?: string): VueWrapper {
    wrapper = mount(SessionsList, {
      props: { token },
      attachTo: document.body,
      global: { plugins: [router] },
    });
    return wrapper;
  }

  /** Puts the store in the ready state over the three rows, with `hasMore` pages to come. */
  function ready(hasMore: boolean): void {
    store.status = 'ready';
    store.rows = IDS.map(row);
    store.hasMore = hasMore;
  }

  /** Scripts `loadMore` to stay pending until `release` is called; the page then still has more. */
  function pending(): { release: () => void } {
    let release: () => void = () => {};
    store.loadMore = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          release = resolve;
        }),
    );
    return { release: () => release() };
  }

  /** Scripts `loadMore` to append the next page below the rows and end the pages. */
  function exhausted(): void {
    store.loadMore = vi.fn(async () => {
      store.rows = [...store.rows, ...NEXT.map(row)];
      store.hasMore = false;
    });
  }

  beforeEach(async () => {
    store = reactive({
      rows: [],
      status: 'loading',
      error: undefined,
      hasMore: false,
      moreError: undefined,
      loadList: vi.fn(() => Promise.resolve()),
      loadMore: vi.fn(() => Promise.resolve()),
    });
    mocked.store = store;
    // A fresh router per spec, in a memory history under BASE and standing on the list route, so
    // every row link resolves and navigates against the console's own route table.
    router = createRouter({ history: createMemoryHistory(BASE), routes });
    await router.push(LIST_PATH);
    await router.isReady();
  });

  afterEach(() => {
    wrapper?.unmount();
    document.body.replaceChildren();
    mocked.store = undefined;
  });

  describe('Given the store', () => {
    it('calls loadList exactly once on mount', () => {
      attach();
      expect(store.loadList).toHaveBeenCalledTimes(1);
    });
  });

  // W1g.1: the optional token prop reaches the store's loader.
  describe('Given a token prop', () => {
    it('passes it to loadList on mount', () => {
      attach('tok');
      expect(store.loadList).toHaveBeenCalledWith({ token: 'tok' });
    });

    it('passes it to loadList again on retry', () => {
      store.status = 'error';
      store.error = new SessionsHttpError(503, 'internal', SERVER_TEXT);
      const view = attach('tok');
      activate(view.find('[data-region="error"] button').element);
      expect(store.loadList).toHaveBeenLastCalledWith({ token: 'tok' });
    });

    it('keeps the token off the DOM', () => {
      ready(true);
      attach('tok');
      const values = Array.from(document.body.querySelectorAll('*')).flatMap(
        (el) => Array.from(el.attributes, (a) => a.value),
      );
      expect(values).not.toContain('tok');
    });
  });

  describe('Given no token prop', () => {
    it('passes an undefined token to loadList', () => {
      attach();
      expect(store.loadList).toHaveBeenCalledWith({ token: undefined });
    });
  });

  describe('Given status loading', () => {
    it('renders the StateView region with role status', () => {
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

  describe('Given status empty', () => {
    beforeEach(() => {
      store.status = 'empty';
    });

    it('renders the StateView region with role region', () => {
      const view = attach();
      expect(view.find('[data-region="empty"]').attributes('role')).toBe(
        'region',
      );
    });

    it('renders no other region', () => {
      attach();
      expect(regions()).toEqual(['empty']);
    });
  });

  describe('Given status error', () => {
    let failure: SessionsHttpError;

    beforeEach(() => {
      failure = new SessionsHttpError(503, 'internal', SERVER_TEXT);
      store.status = 'error';
      store.error = failure;
    });

    it('carries the store error message in the alert region', () => {
      attach();
      expect(document.querySelector('[role="alert"]')?.textContent).toContain(
        failure.message,
      );
    });

    it('renders a retry control inside the error region', () => {
      const view = attach();
      expect(view.find('[data-region="error"] button').exists()).toBe(true);
    });

    it('calls loadList when the retry control is activated', () => {
      const view = attach();
      activate(view.find('[data-region="error"] button').element);
      expect(store.loadList).toHaveBeenCalledTimes(2);
    });

    it('yields no axe violation', async () => {
      const view = attach();
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given status ready with three rows', () => {
    beforeEach(() => {
      ready(false);
    });

    it('renders only the StateView ready region', () => {
      attach();
      expect(regions()).toEqual(['ready']);
    });

    it('renders exactly one list', () => {
      const view = attach();
      expect(view.findAll('[role="list"]')).toHaveLength(1);
    });

    it('renders one listitem per store row', () => {
      const view = attach();
      expect(view.findAll('[role="listitem"]')).toHaveLength(store.rows.length);
    });

    it('lists the row ids in store order', () => {
      const view = attach();
      expect(listed(view)).toEqual(IDS);
    });

    it('renders exactly one page heading', () => {
      const view = attach();
      expect(view.findAll('h1')).toHaveLength(1);
    });

    it('lets focus land on the list container', () => {
      const view = attach();
      expect(view.find('[role="list"]').attributes('tabindex')).toBe('-1');
    });

    it('shows the bound id of the first row', () => {
      const view = attach();
      expect(field(view, 'id')).toBe(store.rows[0]?.id);
    });

    it('shows the bound status of the first row', () => {
      const view = attach();
      expect(field(view, 'status')).toBe(store.rows[0]?.status);
    });

    it('shows the bound provider of the first row', () => {
      const view = attach();
      expect(field(view, 'provider')).toBe(store.rows[0]?.provider);
    });

    it('shows the bound model of the first row', () => {
      const view = attach();
      expect(field(view, 'model_id')).toBe(store.rows[0]?.model_id);
    });

    it('shows the bound created_at_utc of the first row', () => {
      const view = attach();
      expect(field(view, 'created_at_utc')).toBe(store.rows[0]?.created_at_utc);
    });

    it('yields no axe violation', async () => {
      const view = attach();
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  // W4a.9: the row links, under the same ready rows.
  describe('Given status ready with three rows linked to their session pages', () => {
    /** The listed row the activation specs follow: the middle one, so a link every row copied from the first fails. */
    const PICKED = 1;

    /** Activates the anchor of the `PICKED` row, lets its navigation land, and answers the row's id. */
    async function follow(view: VueWrapper): Promise<string> {
      const id = store.rows[PICKED]?.id;
      if (id === undefined) throw new Error('SessionsList.spec: no picked row');
      await linkOf(view, id).trigger('click');
      await flushPromises();
      return id;
    }

    beforeEach(() => {
      ready(false);
    });

    it('wraps the content of every row in exactly one real anchor', () => {
      const view = attach();
      expect(
        view.findAll('[role="listitem"]').filter((row) => wrapped(row.element)),
      ).toHaveLength(store.rows.length);
    });

    it('gives each row anchor the href of its session page under the router base', () => {
      const view = attach();
      expect(IDS.map((id) => linkOf(view, id).attributes('href'))).toEqual(
        IDS.map((id) => hrefOf(router, id)),
      );
    });

    it('keeps the row around its anchor as the listitem carrying data-session-id', () => {
      const view = attach();
      expect(
        view.findAll('[role="listitem"][data-session-id] > a'),
      ).toHaveLength(store.rows.length);
    });

    it('keeps every row inside the single role=list', () => {
      const view = attach();
      expect(view.findAll('[role="list"] > [role="listitem"]')).toHaveLength(
        store.rows.length,
      );
    });

    it('lets keyboard focus land on a row anchor', () => {
      const view = attach();
      const anchor = firstLink(view);
      anchor.focus();
      expect(document.activeElement).toBe(anchor);
    });

    it('resolves the activated row to the session page record', async () => {
      const view = attach();
      await follow(view);
      expect(
        router.currentRoute.value.matched.map(
          (record) => record.components?.default,
        ),
      ).toEqual([SessionPage]);
    });

    it('carries the activated row id as the session route param', async () => {
      const view = attach();
      const id = await follow(view);
      expect(router.currentRoute.value.params).toEqual({ id });
    });

    it('moves the router location to the activated row session path', async () => {
      const view = attach();
      const id = await follow(view);
      expect(router.currentRoute.value.fullPath).toBe(`/sessions/${id}`);
    });

    it('yields no axe violation over the list', async () => {
      const view = attach();
      expect(await axeViolations(view.find('[role="list"]').element)).toEqual(
        [],
      );
    });
  });

  describe('Given hasMore', () => {
    beforeEach(() => {
      ready(true);
    });

    it('renders a Load more button below the list', () => {
      const view = attach();
      expect(
        follows(
          view.find('[role="list"]').element,
          view.find('button').element,
        ),
      ).toBe(true);
    });

    it('calls loadMore when the button is activated', () => {
      const view = attach();
      activate(view.find('button').element);
      expect(store.loadMore).toHaveBeenCalledTimes(1);
    });

    it('shows the button loading while the page is in flight', async () => {
      pending();
      const view = attach();
      activate(view.find('button').element);
      await nextTick();
      expect(view.find('button').attributes('aria-busy')).toBe('true');
    });

    it('clears the loading state once the page has settled', async () => {
      const page = pending();
      const view = attach();
      activate(view.find('button').element);
      await nextTick();
      page.release();
      await flushPromises();
      expect(view.find('button').attributes('aria-busy')).toBeUndefined();
    });
  });

  describe('Given hasMore false', () => {
    beforeEach(() => {
      ready(false);
    });

    it('renders no Load more button', () => {
      const view = attach();
      expect(view.find('button').exists()).toBe(false);
    });
  });

  describe('Given a Load more activation that exhausts the pages', () => {
    beforeEach(() => {
      ready(true);
      exhausted();
    });

    it('removes the button', async () => {
      const view = attach();
      activate(view.find('button').element);
      await flushPromises();
      expect(view.find('button').exists()).toBe(false);
    });

    it('appends the next page below the rows already listed', async () => {
      const view = attach();
      activate(view.find('button').element);
      await flushPromises();
      expect(listed(view)).toEqual([...IDS, ...NEXT]);
    });

    it('moves document.activeElement to the list container', async () => {
      const view = attach();
      const button = view.find('button').element as HTMLButtonElement;
      button.focus();
      activate(button);
      await flushPromises();
      expect(document.activeElement).toBe(view.find('[role="list"]').element);
    });

    it('does not drop focus to the body', async () => {
      const view = attach();
      const button = view.find('button').element as HTMLButtonElement;
      button.focus();
      activate(button);
      await flushPromises();
      expect(document.activeElement).not.toBe(document.body);
    });
  });

  describe('Given focus outside the page when the last page lands', () => {
    beforeEach(() => {
      ready(true);
      exhausted();
    });

    it('leaves document.activeElement where it was', async () => {
      const view = attach();
      const outside = document.createElement('button');
      document.body.appendChild(outside);
      outside.focus();
      activate(view.find('button').element);
      await flushPromises();
      expect(document.activeElement).toBe(outside);
    });
  });

  describe('Given focus on a row anchor when the last page lands', () => {
    beforeEach(() => {
      ready(true);
      exhausted();
    });

    it('leaves document.activeElement on that anchor', async () => {
      const view = attach();
      const anchor = firstLink(view);
      anchor.focus();
      activate(view.find('button').element);
      await flushPromises();
      expect(document.activeElement).toBe(anchor);
    });
  });

  describe('Given a Load more activation that fails', () => {
    let failure: SessionsHttpError;

    beforeEach(() => {
      ready(true);
      failure = new SessionsHttpError(502, 'bad_gateway', PAGE_TEXT);
      store.loadMore = vi.fn(async () => {
        store.moreError = failure;
      });
    });

    it('carries the moreError message in a role=alert', async () => {
      const view = attach();
      activate(view.find('button').element);
      await flushPromises();
      expect(document.querySelector('[role="alert"]')?.textContent).toContain(
        failure.message,
      );
    });

    it('places the alert beneath the list', async () => {
      const view = attach();
      activate(view.find('button').element);
      await flushPromises();
      expect(
        follows(
          view.find('[role="list"]').element,
          view.find('[role="alert"]').element,
        ),
      ).toBe(true);
    });

    it('keeps every listed row', async () => {
      const view = attach();
      activate(view.find('button').element);
      await flushPromises();
      expect(view.findAll('[role="listitem"]')).toHaveLength(store.rows.length);
    });

    it('yields no axe violation', async () => {
      const view = attach();
      activate(view.find('button').element);
      await flushPromises();
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });
});
