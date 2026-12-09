/**
 * The `Authorization` header for `token`: `{ Authorization: 'Bearer <token>' }` when a token is
 * held, an empty record without one. The one place the header is built (W1g.4).
 */
export function bearer(token: string | undefined): Record<string, string> {
  return token === undefined ? {} : { Authorization: `Bearer ${token}` };
}

/** The `Authorization` value a request carries: from `init.headers` when set, else from a Request input. */
function authorizationOf(
  input: RequestInfo | URL,
  init?: RequestInit,
): string | undefined {
  const source =
    init?.headers ?? (input instanceof Request ? input.headers : undefined);
  if (source === undefined) return undefined;
  if (source instanceof Headers)
    return source.get('Authorization') ?? undefined;
  if (Array.isArray(source)) {
    const pair = source.find(
      ([name]) => name.toLowerCase() === 'authorization',
    );
    return pair?.[1];
  }
  for (const [name, value] of Object.entries(source)) {
    if (name.toLowerCase() === 'authorization') return value;
  }
  return undefined;
}

/**
 * The bearer token a request carried, or undefined when it carried none or used another scheme.
 * The scheme match is case-insensitive; headers are read from `init` (a Headers, pair array or
 * record, name matched case-insensitively), else from a Request input.
 */
export function bearerOf(
  input: RequestInfo | URL,
  init?: RequestInit,
): string | undefined {
  const match = /^bearer (.+)$/i.exec(authorizationOf(input, init) ?? '');
  return match?.[1];
}
