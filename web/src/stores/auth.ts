import { defineStore } from 'pinia';
import { ref } from 'vue';

/** The one `sessionStorage` key the serve token is kept under: one tab's lifetime, nowhere else. */
export const TOKEN_KEY = 'flowstate.serveToken';

/** The stored token, or null when none is held or storage is unavailable (a SecurityError on access). */
function readStored(): string | null {
  try {
    const value = sessionStorage.getItem(TOKEN_KEY);
    return value === null || value === '' ? null : value;
  } catch {
    return null;
  }
}

/** Writes (or, for null, removes) the stored token; a storage failure is swallowed so the token stays in memory only. */
function writeStored(value: string | null): void {
  try {
    if (value === null) sessionStorage.removeItem(TOKEN_KEY);
    else sessionStorage.setItem(TOKEN_KEY, value);
  } catch {
    // Storage is unavailable or full: the in-memory token still serves this tab.
  }
}

/**
 * The serve-token store (W1g.1). `token` is read once from `sessionStorage` when the store is
 * created. `setToken` trims its value and a blank value clears; `clear` removes the token. Every
 * storage access is guarded, so when storage throws the token is held in memory only and nothing
 * breaks. The token is never logged and is written nowhere but the one key.
 */
export const useAuthStore = defineStore('auth', () => {
  const token = ref<string | null>(readStored());
  /** True after an API 401 until the shell consumes it (W1g.3), or a token is set or cleared. */
  const unauthorized = ref(false);

  /** Records that the API answered 401. */
  function markUnauthorized(): void {
    unauthorized.value = true;
  }

  /** Records a 401 only when `sent`, the token the request carried, is the token now held (W1g.4). */
  function markUnauthorizedFor(sent: string | undefined): void {
    if (sent === (token.value ?? undefined)) unauthorized.value = true;
  }

  /** Consumes the unauthorized flag. */
  function acknowledgeUnauthorized(): void {
    unauthorized.value = false;
  }

  /** Holds `value` trimmed as the token; a blank value clears it. */
  function setToken(value: string): void {
    const trimmed = value.trim();
    if (trimmed === '') {
      clear();
      return;
    }
    token.value = trimmed;
    unauthorized.value = false;
    writeStored(trimmed);
  }

  /** Forgets the token, in memory and in storage. */
  function clear(): void {
    token.value = null;
    unauthorized.value = false;
    writeStored(null);
  }

  return {
    token,
    unauthorized,
    markUnauthorized,
    markUnauthorizedFor,
    acknowledgeUnauthorized,
    setToken,
    clear,
  };
});
