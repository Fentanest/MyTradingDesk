import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { promoteDryJobToLive, upsertWatchBotJob } from "@/lib/api/watch-bot";
import {
  agentsWatchJobIntentKey,
  agentsWatchJobIntents,
  createIntentKeyStore,
  watchBotCreateIntents,
} from "./create-intent";
import type { UpsertWatchBotJobRequest } from "@/types/watch-bot";

function makeMemoryStorage() {
  const map = new Map<string, string>();
  return {
    map,
    api: {
      getItem: (key: string) => map.get(key) ?? null,
      setItem: (key: string, value: string) => {
        map.set(key, value);
      },
    },
  };
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json" },
  });
}

const persistedJob = {
  config: {
    id: "job-1",
    name: "테스트 잡",
    created_at: "2026-12-10T00:00:00Z",
    updated_at: "2026-12-10T00:00:00Z",
    execution_provider: "kis",
    execution_profile: "prod",
    builder_state: null,
  },
};

const baseCreateRequest: UpsertWatchBotJobRequest = {
  id: "",
  name: "신규 모의 작업",
  strategy_id: "sma",
  strategy_name: "SMA",
  strategy_kind: "yaml",
  params: {},
  stocks: [{ code: "005930", name: "삼성전자" }],
  interval_seconds: 60,
  signal_timeframe: "1d",
  position_limit_basis: "evaluation",
  paper_starting_cash: 10_000_000,
  dry_run: true,
  auto_sell: true,
  enabled: false,
  cooldown_seconds: 60,
};

test("upsertWatchBotJob reuses client_request_id across uncertain failure & reload, mints new after success, and omits on edit", async (t) => {
  const originalFetch = globalThis.fetch;
  const g = globalThis as unknown as { window?: unknown };
  const previousWindow = g.window;
  const session = makeMemoryStorage();
  const local = makeMemoryStorage();
  g.window = { sessionStorage: session.api, localStorage: local.api };
  watchBotCreateIntents.resetMemory();
  t.after(() => {
    globalThis.fetch = originalFetch;
    g.window = previousWindow;
    watchBotCreateIntents.resetMemory();
  });

  const sentIds: Array<string | undefined> = [];
  let attempt = 0;
  globalThis.fetch = async (_input, init) => {
    const body = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
    sentIds.push(body.client_request_id as string | undefined);
    attempt += 1;
    if (attempt === 1) throw new TypeError("Failed to fetch");
    if (attempt === 2) return jsonResponse({ status: "error", message: "gateway timeout" }, 504);
    return jsonResponse({ status: "success", data: persistedJob }, 200);
  };

  await assert.rejects(() => upsertWatchBotJob("dry-run", baseCreateRequest));
  // Simulate full page reload: clear in-memory cache while preserving sessionStorage.
  watchBotCreateIntents.resetMemory();
  await assert.rejects(() => upsertWatchBotJob("dry-run", baseCreateRequest));
  watchBotCreateIntents.resetMemory();
  await upsertWatchBotJob("dry-run", baseCreateRequest);

  assert.equal(sentIds.length, 3);
  assert.ok(typeof sentIds[0] === "string" && sentIds[0].length > 0);
  assert.equal(sentIds[1], sentIds[0], "504 retry after reload must reuse exact client_request_id");
  assert.equal(sentIds[2], sentIds[0], "final retry after 504 must reuse exact client_request_id");
  assert.equal(local.map.size, 0, "localStorage must never be written");

  // After confirmed success, a fresh create with the same inputs mints a new client_request_id.
  await upsertWatchBotJob("dry-run", baseCreateRequest);
  assert.equal(sentIds.length, 4);
  assert.ok(typeof sentIds[3] === "string" && sentIds[3] !== sentIds[0]);

  // Confirmed 400 rejection clears the key so the next attempt gets a fresh ID.
  globalThis.fetch = async (_input, init) => {
    const body = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
    sentIds.push(body.client_request_id as string | undefined);
    if (sentIds.length === 5) {
      return jsonResponse({ status: "error", message: "작업 이름을 입력해야 합니다" }, 400);
    }
    return jsonResponse({ status: "success", data: persistedJob }, 200);
  };
  await assert.rejects(() => upsertWatchBotJob("dry-run", baseCreateRequest));
  await upsertWatchBotJob("dry-run", baseCreateRequest);
  assert.notEqual(sentIds[5], sentIds[4], "confirmed 400 rejection must clear pending key");

  // Editing an existing job (non-empty id) must NOT send client_request_id.
  await upsertWatchBotJob("dry-run", { ...baseCreateRequest, id: "job-1", client_request_id: "should-strip" });
  assert.equal(sentIds[6], undefined, "existing job edit must omit client_request_id");
});

test("promoteDryJobToLive reuses client_request_id across uncertain failure & reload and mints new after success", async (t) => {
  const originalFetch = globalThis.fetch;
  const g = globalThis as unknown as { window?: unknown };
  const previousWindow = g.window;
  const session = makeMemoryStorage();
  const local = makeMemoryStorage();
  g.window = { sessionStorage: session.api, localStorage: local.api };
  watchBotCreateIntents.resetMemory();
  t.after(() => {
    globalThis.fetch = originalFetch;
    g.window = previousWindow;
    watchBotCreateIntents.resetMemory();
  });

  const promotePostIds: Array<string | undefined> = [];
  let postAttempt = 0;
  globalThis.fetch = async (input, init) => {
    const url = new URL(String(input));
    if ((init?.method ?? "GET") === "GET") {
      return jsonResponse({ status: "success", data: persistedJob }, 200);
    }
    assert.equal(url.pathname, "/api/auto-trading/live-order/jobs");
    const body = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
    promotePostIds.push(body.client_request_id as string | undefined);
    postAttempt += 1;
    if (postAttempt === 1) {
      return jsonResponse({ status: "error", message: "bad gateway" }, 502);
    }
    return jsonResponse({ status: "success", data: persistedJob }, 200);
  };

  await assert.rejects(() => promoteDryJobToLive("dry-run", "live-order", "dry-job-7"));
  watchBotCreateIntents.resetMemory();
  await promoteDryJobToLive("dry-run", "live-order", "dry-job-7");
  await promoteDryJobToLive("dry-run", "live-order", "dry-job-7");

  assert.equal(promotePostIds.length, 3);
  assert.ok(typeof promotePostIds[0] === "string" && promotePostIds[0].length > 0);
  assert.equal(promotePostIds[1], promotePostIds[0], "retry after 502 + reload must reuse exact key");
  assert.notEqual(promotePostIds[2], promotePostIds[0], "after success, next promote mints new key");
  assert.equal(local.map.size, 0, "localStorage must never be written");
});

test("agentsWatchJobIntents persists across reload in sessionStorage only and falls back safely without storage", (t) => {
  const g = globalThis as unknown as { window?: unknown };
  const previousWindow = g.window;
  const session = makeMemoryStorage();
  const local = makeMemoryStorage();
  g.window = { sessionStorage: session.api, localStorage: local.api };
  agentsWatchJobIntents.resetMemory();
  t.after(() => {
    g.window = previousWindow;
    agentsWatchJobIntents.resetMemory();
  });

  const key = agentsWatchJobIntentKey("run-42", {
    targets: ["live", "dry"],
    execution_provider: "kis",
    quantity_per_trade: 2,
  });
  const sameOrderKey = agentsWatchJobIntentKey("run-42", {
    targets: ["dry", "live"],
    execution_provider: "kis",
    quantity_per_trade: 2,
  });
  assert.equal(key, sameOrderKey);

  const firstId = agentsWatchJobIntents.acquire(key);
  assert.equal(local.map.size, 0, "localStorage must never be written");
  // Simulate reload.
  agentsWatchJobIntents.resetMemory();
  assert.equal(agentsWatchJobIntents.acquire(key), firstId);
  agentsWatchJobIntents.release(key);
  agentsWatchJobIntents.resetMemory();
  assert.notEqual(agentsWatchJobIntents.acquire(key), firstId);
  agentsWatchJobIntents.release(key);

  // SSR / private-mode fallback when storage throws.
  let seq = 0;
  const fallbackStore = createIntentKeyStore(
    "test-fallback",
    () => {
      throw new Error("SecurityError");
    },
    () => `mem-${++seq}`,
  );
  assert.equal(fallbackStore.acquire("k"), "mem-1");
  assert.equal(fallbackStore.acquire("k"), "mem-1");
  fallbackStore.release("k");
  assert.equal(fallbackStore.acquire("k"), "mem-2");
});
