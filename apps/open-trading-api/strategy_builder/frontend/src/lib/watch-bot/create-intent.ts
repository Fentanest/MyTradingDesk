import type { WatchBotWorkspaceKind } from "@/lib/watch-bot-profile";
import type { UpsertWatchBotJobRequest } from "@/types/watch-bot";

type KeyValueStore = Pick<Storage, "getItem" | "setItem">;

const WATCH_BOT_CREATE_STORAGE_KEY = "watch-bot-create-intents";
const AGENTS_WATCH_JOB_STORAGE_KEY = "agents-watch-job-intents";

/** Server explicitly rejected a watch-bot API call with an error envelope (not a lost response). */
export class WatchBotServerRejectionError extends Error {
  public readonly serverRejected = true;

  constructor(message: string) {
    super(message);
    this.name = "WatchBotServerRejectionError";
  }
}

export function newCreateIntentId(): string {
  const cryptoApi = globalThis.crypto;
  if (typeof cryptoApi?.randomUUID === "function") return cryptoApi.randomUUID();
  return Array.from(
    cryptoApi.getRandomValues(new Uint8Array(16)),
    (byte) => byte.toString(16).padStart(2, "0"),
  ).join("");
}

/**
 * Whether a failure leaves create outcome uncertain (network drop, timeout, 502/504/5xx).
 * Confirmed validation/conflict rejections (4xx except 408, or explicit error envelopes) settle the key.
 */
export function isUncertainWatchBotCreateError(error: unknown): boolean {
  if (error instanceof WatchBotServerRejectionError) return false;
  const status =
    typeof error === "object" && error !== null
      ? (error as { statusCode?: unknown }).statusCode
      : undefined;
  if (typeof status === "number") {
    return status === 408 || status >= 500;
  }
  return true;
}

function stableNormalize(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(stableNormalize);
  if (value !== null && typeof value === "object") {
    const out: Record<string, unknown> = {};
    for (const key of Object.keys(value as Record<string, unknown>).sort()) {
      const next = (value as Record<string, unknown>)[key];
      if (next !== undefined) out[key] = stableNormalize(next);
    }
    return out;
  }
  return value;
}

export function watchBotCreateIntentKey(
  kind: WatchBotWorkspaceKind,
  executionProvider: string,
  request: UpsertWatchBotJobRequest,
): string {
  const {
    client_request_id: _ignoredId,
    live_confirmed: _ignoredConfirm,
    execution_provider: _ignoredProvider,
    execution_profile: _ignoredProfile,
    ...rest
  } = request;
  void _ignoredId;
  void _ignoredConfirm;
  void _ignoredProvider;
  void _ignoredProfile;
  return JSON.stringify(
    stableNormalize({
      op: "create",
      kind,
      execution_provider: executionProvider,
      request: rest,
    }),
  );
}

export function promoteWatchBotIntentKey(
  sourceKind: WatchBotWorkspaceKind,
  targetKind: WatchBotWorkspaceKind,
  dryJobId: string,
): string {
  return `promote:${sourceKind}:${targetKind}:${dryJobId}`;
}

export function agentsWatchJobIntentKey(
  runId: string,
  request: {
    targets: ReadonlyArray<string>;
    execution_provider: string;
    quantity_per_trade: number;
  },
): string {
  return JSON.stringify([
    runId,
    {
      targets: [...new Set(request.targets)].sort(),
      execution_provider: request.execution_provider,
      quantity_per_trade: request.quantity_per_trade,
    },
  ]);
}

export function createIntentKeyStore(
  storageKey: string,
  getStore: () => KeyValueStore | null = sessionStore,
  makeId: () => string = newCreateIntentId,
) {
  const memory = new Map<string, string>();
  let loaded = false;
  let loadedStore: KeyValueStore | null = null;

  const ensureLoaded = (): Map<string, string> => {
    const store = safeGetStore(getStore);
    if (!loaded || store !== loadedStore) {
      loaded = true;
      loadedStore = store;
      if (store !== null) {
        memory.clear();
        try {
          const raw = store.getItem(storageKey);
          const parsed = raw ? (JSON.parse(raw) as Record<string, unknown>) : {};
          if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
            for (const [k, v] of Object.entries(parsed)) {
              if (typeof v === "string" && v.trim()) memory.set(k, v);
            }
          }
        } catch {
          // Storage unreadable; fall back to in-memory map.
        }
      }
    }
    return memory;
  };

  const persist = () => {
    try {
      safeGetStore(getStore)?.setItem(
        storageKey,
        JSON.stringify(Object.fromEntries(memory)),
      );
    } catch {
      // Best-effort only; memory map stays authoritative.
    }
  };

  return {
    acquire(intentKey: string): string {
      const records = ensureLoaded();
      const existing = records.get(intentKey);
      if (existing) return existing;
      const id = makeId();
      records.set(intentKey, id);
      persist();
      return id;
    },
    peek(intentKey: string): string | null {
      return ensureLoaded().get(intentKey) ?? null;
    },
    release(intentKey: string): void {
      const records = ensureLoaded();
      if (records.delete(intentKey)) {
        persist();
      }
    },
    resetMemory(): void {
      memory.clear();
      loaded = false;
      loadedStore = null;
    },
  };
}

function safeGetStore(getStore: () => KeyValueStore | null): KeyValueStore | null {
  try {
    return getStore();
  } catch {
    return null;
  }
}

function sessionStore(): KeyValueStore | null {
  try {
    return typeof window === "undefined" ? null : window.sessionStorage;
  } catch {
    return null;
  }
}

export const watchBotCreateIntents = createIntentKeyStore(WATCH_BOT_CREATE_STORAGE_KEY);
export const agentsWatchJobIntents = createIntentKeyStore(AGENTS_WATCH_JOB_STORAGE_KEY);
