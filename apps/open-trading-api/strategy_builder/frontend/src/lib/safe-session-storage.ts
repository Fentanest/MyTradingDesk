/** Minimal storage contract used by in-memory/sessionStorage-backed intent stores. */
export type KeyValueStore = Pick<Storage, "getItem" | "setItem">;

/** Browser sessionStorage access guard — SSR and blocked storage return null. */
export function getSafeSessionStorage(): Storage | null {
  try {
    return typeof window === "undefined" ? null : window.sessionStorage;
  } catch {
    return null;
  }
}

/** Compatibility alias for callers that only need the safe accessor. */
export const sessionStore = getSafeSessionStorage;
