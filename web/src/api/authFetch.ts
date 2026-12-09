import { bearerOf } from './bearer';

/** The marker a wrapper carries, so a second install finds it and does nothing. */
const INSTALLED = Symbol('flowstate.authObserver');

type Wrapped = typeof fetch & { [INSTALLED]?: true };

/** The URL a fetch input names, as text; a Request or URL is read by its own URL. */
function inputURL(input: Parameters<typeof fetch>[0]): string {
  if (typeof input === 'string') return input;
  if (input instanceof URL) return input.href;
  return input.url;
}

/** True when `input` is the page's own origin and its path is not under the reserved `/ui/` prefix. */
function isApiRequest(input: Parameters<typeof fetch>[0]): boolean {
  try {
    const base = globalThis.location.href;
    const url = new URL(inputURL(input), base);
    return (
      url.origin === new URL(base).origin && !url.pathname.startsWith('/ui/')
    );
  } catch {
    return false;
  }
}

/** The bearer token a call carries at dispatch, or undefined; a header read that throws is none. */
function sentToken(args: Parameters<typeof fetch>): string | undefined {
  try {
    return bearerOf(args[0], args[1]);
  } catch {
    return undefined;
  }
}

/**
 * Wraps `target.fetch` once (W1g.3) so a 401 answer to a same-origin request outside `/ui/` calls
 * `onUnauthorized` with the bearer token the request carried (W1g.4). Every call is passed through unchanged: the same arguments, the very response
 * object and the very rejection; bodies and headers are never read or altered. A second install on
 * the same target is a no-op. Returns an uninstall function that restores the original fetch.
 */
export function installAuthObserver(
  target: { fetch: typeof fetch },
  onUnauthorized: (sent: string | undefined) => void,
): () => void {
  const original = target.fetch as Wrapped;
  if (original[INSTALLED]) return () => {};

  const wrapper: Wrapped = (...args: Parameters<typeof fetch>) => {
    // The token is captured at dispatch: caller-owned headers may change while the request is
    // pending, and the 401 belongs to the token that was actually sent.
    const sent = sentToken(args);
    return Reflect.apply(original, target, args).then((response: Response) => {
      if (response.status === 401 && isApiRequest(args[0])) {
        try {
          onUnauthorized(sent);
        } catch {
          // The observer must never change what the caller sees.
        }
      }
      return response;
    });
  };
  wrapper[INSTALLED] = true;
  target.fetch = wrapper;

  return () => {
    if (target.fetch === wrapper) target.fetch = original;
  };
}
