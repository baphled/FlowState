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
import type { SessionEvent } from '../../api/sse';
import { SseProtocolError } from '../../api/sse';
import BaseButton from '../../components/BaseButton.vue';
import {
  EventsHttpError,
  EventsNetworkError,
  EventsRetryExhaustedError,
  type useEventsStore,
} from '../../stores/events';
import { axeViolations } from '../../testing/axe';
import EventTimeline from '../timeline/EventTimeline.vue';
import SessionTimeline from './SessionTimeline.vue';

// The W4a.5 oracle: one Given per clause and one expectation per spec, each a store call, a bound
// `events` prop, a present region or control, an attribute, an element's identity or an axe
// result, never a rendered-text literal. Every text compared is the fixture's own value. The store
// MODULE is replaced (vi.mock; @pinia/testing is not a dependency) by a REACTIVE fixture exposing
// the W3c surface the timeline reads, so a change made through the proxy re-renders the timeline
// as a store change would, and the two actions are spies the timeline's calls are counted on.
// The error classes stay real, so the reopen rule is decided by the real types, as in production.
// W4a.5 tests the WIRING: the EventTimeline mounts for real (jsdom has no layout, so no row is
// expected) and only its bound `events` prop is asserted, never its window (W3d proved that).

/** The store's connection status, taken from the store so the fixture cannot hold one it lacks. */
type Status = ReturnType<typeof useEventsStore>['status'];

/** The store surface the fixture provides, as the timeline consumes it: the W3c refs as plain fields and the two actions as spies. */
interface Surface {
  events: readonly SessionEvent[];
  status: Status;
  error: Error | undefined;
  open: Mock<(sessionId: string, opts?: { token?: string }) => void>;
  close: Mock<() => void>;
}

/** What a spy records that orders its calls against another spy's. */
type Orderable = { mock: { invocationCallOrder: number[] } };

/** The one fixture the mocked `useEventsStore` hands the timeline, replaced before every spec. */
const mocked = vi.hoisted(() => ({
  store: undefined as Surface | undefined,
}));

vi.mock('../../stores/events', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../stores/events')>()),
  useEventsStore: () => {
    if (mocked.store === undefined)
      throw new Error('SessionTimeline.spec: no store fixture');
    return mocked.store;
  },
}));

/** The configured token, passed as a prop and read back from the store calls. */
const TOKEN = 'tok';

/** One frozen event whose fields derive from `seq`, so a value shown can only have come from it. */
const event = (seq: number): SessionEvent =>
  Object.freeze({
    session_id: 's',
    seq,
    created_at_utc: 't',
    actor: 'a',
    type: 't',
    payload: {},
    payload_sha256: 'x',
  });

/** The store's frozen ring of three events, oldest first, as the store hands it to the timeline. */
const RING: readonly SessionEvent[] = Object.freeze([
  event(1),
  event(2),
  event(3),
]);

/** The data-region names present in the document, in DOM order. */
const regions = (): string[] =>
  Array.from(
    document.body.querySelectorAll('[data-region]'),
    (region) => region.getAttribute('data-region') ?? '',
  );

/** The live region beneath the timeline: the polite region whose `data-state` is the stream's. */
const live = (view: VueWrapper): DOMWrapper<Element> =>
  view.find('[data-region="ready"] [aria-live="polite"]');

/** The reopen control inside the error region. */
const reopenControl = (view: VueWrapper): DOMWrapper<Element> =>
  view.find('[data-region="error"] button');

/** The global call position of `spy`'s call `index`: two spies' positions are one sequence. */
function calledAt(spy: Orderable, index: number): number {
  const position = spy.mock.invocationCallOrder[index];
  if (position === undefined)
    throw new RangeError(`no call ${index} was recorded`);
  return position;
}

/** Dispatches a bubbling click at `target`: it reaches the component in every state. */
const activate = (target: Element): void => {
  target.dispatchEvent(new MouseEvent('click', { bubbles: true }));
};

describe('SessionTimeline', () => {
  let store: Surface;
  let wrapper: VueWrapper | undefined;

  /** Mounts the timeline for `id` on document.body (axe rejects a detached subtree), with `token` when one is configured. */
  function attach(id = 's1', token?: string): VueWrapper {
    wrapper = mount(SessionTimeline, {
      props: { sessionId: id, token },
      attachTo: document.body,
    });
    return wrapper;
  }

  /** Unmounts `view` now: the after-hook then leaves it alone. */
  function detach(view: VueWrapper): void {
    view.unmount();
    if (wrapper === view) wrapper = undefined;
  }

  /** Puts the store in the error state over `failure`. */
  function failed(failure: Error): void {
    store.status = 'error';
    store.error = failure;
  }

  beforeEach(() => {
    store = reactive({
      events: RING,
      status: 'connecting',
      error: undefined,
      open: vi.fn<(sessionId: string, opts?: { token?: string }) => void>(),
      close: vi.fn<() => void>(),
    });
    mocked.store = store;
  });

  afterEach(() => {
    wrapper?.unmount();
    document.body.replaceChildren();
    mocked.store = undefined;
  });

  describe('Given the sessionId prop and a configured token', () => {
    it('calls open with the session id and the token exactly once on mount', () => {
      attach('s1', TOKEN);
      expect(store.open.mock.calls).toEqual([['s1', { token: TOKEN }]]);
    });

    it('closes the previous stream when the prop changes', async () => {
      const view = attach('s1', TOKEN);
      await view.setProps({ sessionId: 's2' });
      expect(store.close).toHaveBeenCalledTimes(1);
    });

    it('opens the new session with the token when the prop changes', async () => {
      const view = attach('s1', TOKEN);
      await view.setProps({ sessionId: 's2' });
      expect(store.open.mock.calls).toEqual([
        ['s1', { token: TOKEN }],
        ['s2', { token: TOKEN }],
      ]);
    });

    it('closes the previous stream before opening the new session', async () => {
      const view = attach('s1', TOKEN);
      await view.setProps({ sessionId: 's2' });
      expect(calledAt(store.close, 0)).toBeLessThan(calledAt(store.open, 1));
    });

    it('closes the stream on unmount', () => {
      detach(attach('s1', TOKEN));
      expect(store.close).toHaveBeenCalledTimes(1);
    });
  });

  describe('Given the resume counter (W9)', () => {
    it('opens the same session again with the token when it changes', async () => {
      const view = attach('s1', TOKEN);
      await view.setProps({ resume: 1 });
      expect(store.open.mock.calls).toEqual([
        ['s1', { token: TOKEN }],
        ['s1', { token: TOKEN }],
      ]);
    });

    it('does not close the stream when it changes', async () => {
      const view = attach('s1', TOKEN);
      await view.setProps({ resume: 1 });
      expect(store.close).not.toHaveBeenCalled();
    });

    it('opens nothing more for an unrelated prop change', async () => {
      const view = attach('s1', TOKEN);
      await view.setProps({ token: 'other' });
      expect(store.open).toHaveBeenCalledTimes(1);
    });
  });

  describe('Given no token configured', () => {
    it('calls open with no token on mount', () => {
      attach('s1');
      expect(store.open.mock.calls).toStrictEqual([
        ['s1', { token: undefined }],
      ]);
    });

    it('calls open with no token when the prop changes', async () => {
      const view = attach('s1');
      await view.setProps({ sessionId: 's2' });
      expect(store.open.mock.calls).toStrictEqual([
        ['s1', { token: undefined }],
        ['s2', { token: undefined }],
      ]);
    });

    it('calls open with no token on reopen', () => {
      failed(
        new EventsRetryExhaustedError(10, {
          cause: new EventsNetworkError('offline', { cause: undefined }),
        }),
      );
      const view = attach('s1');
      activate(reopenControl(view).element);
      expect(store.open.mock.calls).toStrictEqual([
        ['s1', { token: undefined }],
        ['s1', { token: undefined }],
      ]);
    });
  });

  describe('Given status idle (before the stream opens)', () => {
    beforeEach(() => {
      store.status = 'idle';
    });

    it('renders the StateView loading region with role status', () => {
      const view = attach();
      expect(view.find('[data-region="loading"][role="status"]').exists()).toBe(
        true,
      );
    });
  });

  describe('Given status connecting', () => {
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

  describe('Given status error with a retry-exhausted failure', () => {
    let failure: EventsRetryExhaustedError;

    beforeEach(() => {
      failure = new EventsRetryExhaustedError(10, {
        cause: new EventsNetworkError('offline', { cause: undefined }),
      });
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

    it('renders the reopen BaseButton inside the error region', () => {
      const view = attach();
      expect(
        view.find('[data-region="error"]').findComponent(BaseButton).exists(),
      ).toBe(true);
    });

    it('calls open with the current session id and the token when the reopen control is activated', async () => {
      const view = attach('s1', TOKEN);
      await view.setProps({ sessionId: 's2' });
      activate(reopenControl(view).element);
      expect(store.open.mock.calls).toEqual([
        ['s1', { token: TOKEN }],
        ['s2', { token: TOKEN }],
        ['s2', { token: TOKEN }],
      ]);
    });

    it('yields no axe violation', async () => {
      const view = attach();
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given status error with a server HTTP failure', () => {
    beforeEach(() => {
      failed(new EventsHttpError(503, 'internal', 'the stream is away'));
    });

    it('renders the reopen BaseButton inside the error region', () => {
      const view = attach();
      expect(reopenControl(view).exists()).toBe(true);
    });
  });

  describe('Given status error with a protocol failure', () => {
    beforeEach(() => {
      failed(new SseProtocolError('the stream broke its framing'));
    });

    it('renders the reopen BaseButton inside the error region', () => {
      const view = attach();
      expect(reopenControl(view).exists()).toBe(true);
    });
  });

  describe('Given status error with an unauthorized failure', () => {
    let failure: EventsHttpError;

    beforeEach(() => {
      failure = new EventsHttpError(401, 'unauthorized', 'sign in first');
      failed(failure);
    });

    it('carries the store error message in the alert region', () => {
      attach();
      expect(document.querySelector('[role="alert"]')?.textContent).toContain(
        failure.message,
      );
    });

    it('renders no reopen control', () => {
      const view = attach();
      expect(reopenControl(view).exists()).toBe(false);
    });

    it('yields no axe violation', async () => {
      const view = attach();
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given status error with a usage failure', () => {
    beforeEach(() => {
      failed(new EventsHttpError(429, 'usage', 'quota exhausted'));
    });

    it('renders no reopen control', () => {
      const view = attach();
      expect(reopenControl(view).exists()).toBe(false);
    });
  });

  describe('Given status open', () => {
    beforeEach(() => {
      store.status = 'open';
    });

    it('renders only the StateView ready region', () => {
      attach();
      expect(regions()).toEqual(['ready']);
    });

    it('renders the EventTimeline bound to the store events ring', () => {
      const view = attach();
      expect(view.findComponent(EventTimeline).props('events')).toBe(
        store.events,
      );
    });

    it('keeps the live region polite', () => {
      const view = attach();
      expect(live(view).attributes('aria-live')).toBe('polite');
    });

    it('marks the live region open', () => {
      const view = attach();
      expect(live(view).attributes('data-state')).toBe('open');
    });

    it('keeps the live region empty', () => {
      const view = attach();
      expect(live(view).text()).toHaveLength(0);
    });

    it('yields no axe violation', async () => {
      const view = attach();
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given status reconnecting', () => {
    beforeEach(() => {
      store.status = 'reconnecting';
    });

    it('still renders the EventTimeline', () => {
      const view = attach();
      expect(view.findComponent(EventTimeline).exists()).toBe(true);
    });

    it('marks the live region reconnecting', () => {
      const view = attach();
      expect(live(view).attributes('data-state')).toBe('reconnecting');
    });

    it('yields no axe violation', async () => {
      const view = attach();
      expect(await axeViolations(view.element)).toEqual([]);
    });
  });

  describe('Given status closed', () => {
    beforeEach(() => {
      store.status = 'closed';
    });

    it('renders the StateView ready region', () => {
      attach();
      expect(regions()).toEqual(['ready']);
    });

    it('still renders the EventTimeline', () => {
      const view = attach();
      expect(view.findComponent(EventTimeline).exists()).toBe(true);
    });

    it('marks the live region closed', () => {
      const view = attach();
      expect(live(view).attributes('data-state')).toBe('closed');
    });
  });

  describe('Given the stream dropping while the timeline is open', () => {
    beforeEach(() => {
      store.status = 'open';
    });

    it('keeps the same live region element across the change', async () => {
      const view = attach();
      const before = live(view).element;
      store.status = 'reconnecting';
      await nextTick();
      expect(live(view).element).toBe(before);
    });

    it('marks the live region reconnecting after the change', async () => {
      const view = attach();
      store.status = 'reconnecting';
      await nextTick();
      expect(live(view).attributes('data-state')).toBe('reconnecting');
    });
  });
});
