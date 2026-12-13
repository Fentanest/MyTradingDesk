import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import type { WatchBotStock } from "@/types/watch-bot";
import type { RealtimeKeysResponse } from "@/lib/api/realtime-keys";

import {
  MAX_WATCH_BOT_STOCKS_PER_JOB,
  computeSlotAdvice,
  mergeImportedStocks,
  parseUniverseCsv,
  parseUniverseInput,
  parseUniverseSnapshotJson,
} from "./universe-import";

const kr = (code: string): WatchBotStock => ({ code, name: code, exchange: "kospi" });
const us = (code: string): WatchBotStock => ({ code, name: code, exchange: "nas" });
const many = (n: number) => Array.from({ length: n }, (_, i) => kr(String(100000 + i)));

function snapshot(overrides: Record<string, unknown> = {}) {
  return JSON.stringify({
    schema_version: "1.0", id: "u1", name: "테스트", market: "kr", kind: "current_snapshot",
    created_at: "2026-12-13T00:00:00Z", symbols: [{ code: "005930", name: "삼성전자", exchange: "KOSPI" }],
    ...overrides,
  });
}

test("max constant is 50", () => assert.equal(MAX_WATCH_BOT_STOCKS_PER_JOB, 50));

test("snapshot JSON: valid parses, schema errors reject", () => {
  const ok = parseUniverseSnapshotJson(snapshot());
  assert.equal(ok.ok && ok.market, "kr");
  assert.equal(ok.ok && ok.stocks[0].exchange, "kospi");
  assert.equal(parseUniverseSnapshotJson(snapshot({ schema_version: "2.0" })).ok, false);
  assert.equal(parseUniverseSnapshotJson(snapshot({ market: "jp" })).ok, false);
  assert.equal(parseUniverseSnapshotJson(snapshot({ symbols: [] })).ok, false);
  assert.equal(parseUniverseSnapshotJson(snapshot({ extra: 1 })).ok, false);
  assert.equal(parseUniverseSnapshotJson("{nope").ok, false);
});

test("CSV parses with and without header", () => {
  const withHeader = parseUniverseCsv("code,name,exchange\n005930,삼성전자,kospi\nAAPL,Apple,nas");
  assert.equal(withHeader.ok && withHeader.stocks.length, 2);
  const bare = parseUniverseInput("005930,삼성전자,kospi");
  assert.equal(bare.ok && bare.stocks[0].code, "005930");
  assert.equal(parseUniverseInput("  ").ok, false);
});

test("merge: dedup and other-market filter for watchlist input", () => {
  const result = mergeImportedStocks([kr("005930")], [kr("005930"), kr("000660"), us("AAPL")]);
  assert.equal(result.applied, true);
  assert.equal(result.added, 1);
  assert.equal(result.duplicates, 1);
  assert.equal(result.skippedOtherMarket, 1);
  assert.deepEqual(result.stocks.map((s) => s.code), ["005930", "000660"]);
});

test("merge: declared market mismatch rejects without change", () => {
  const result = mergeImportedStocks([us("AAPL")], [kr("005930")], { declaredMarket: "kr" });
  assert.equal(result.applied, false);
  assert.match(result.error ?? "", /달라/);
  assert.equal(result.stocks.length, 1);
});

test("merge: 50 allowed, 51 rejected and never truncated", () => {
  assert.equal(mergeImportedStocks([], many(50)).applied, true);
  const over = mergeImportedStocks(many(1), many(51).slice(1).concat(kr("999999")).slice(0, 50));
  assert.equal(over.applied, false);
  assert.match(over.error ?? "", /최대 50종목/);
  assert.equal(over.stocks.length, 1);
});

test("slot advice: free slots per provider and warning when over", () => {
  const response = {
    keys: [{ id: "ls:0", provider: "ls", name: "k", active: true, session_limit: 1, session_subscription_budget: 10, sessions_used: 0, sessions: [] }],
    assignments: {}, demand: {}, apply: "",
  } as unknown as RealtimeKeysResponse;
  const advice = computeSlotAdvice(response, 6, "kr");
  assert.equal(advice.providers[0].freeSlots, 10);
  assert.equal(advice.warnings.length, 1);
  assert.match(advice.warnings[0], /6종목 × 2 = 12칸/);
  assert.equal(computeSlotAdvice(response, 5, "kr").warnings.length, 0);
  assert.equal(computeSlotAdvice(response, 51, "kr").overCap, true);
  assert.equal(computeSlotAdvice(null, 3, "kr").providers.length, 0);
});

test("merge: empty job with mixed KR/US CSV is rejected", () => {
  const parsed = parseUniverseCsv("005930,삼성전자,kospi\nAAPL,Apple,nas");
  assert.ok(parsed.ok);
  const result = mergeImportedStocks([], parsed.ok ? parsed.stocks : []);
  assert.equal(result.applied, false);
  assert.match(result.error ?? "", /섞여/);
  assert.equal(result.stocks.length, 0);
});
