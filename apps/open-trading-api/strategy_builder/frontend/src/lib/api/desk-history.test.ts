import assert from "node:assert/strict";
import test from "node:test";
import { getDeskHistory, DESK_HISTORY_CALENDAR_NOTICE } from "./desk-history";
import { readFileSync } from "node:fs";

test("LIVE2 F6 explicit NX history distinguishes calendar admission from query failure", async () => {
  const original = globalThis.fetch;
  let response: Record<string, unknown> = { candles: [], venue: "nxt", cache_reason: "calendar_unverified", empty_kind: "query_failed" };
  const urls: string[] = [];
  globalThis.fetch = async input => { urls.push(String(input)); return new Response(JSON.stringify(response), { headers: { "Content-Type": "application/json" } }); };
  const args = { code: "005930", market: "kr" as const, session: "NX", timeframe: "D", before: Date.parse("2025-03-05T00:00:00Z") / 1000 };
  try {
    await assert.rejects(getDeskHistory(args), { message: DESK_HISTORY_CALENDAR_NOTICE });
    assert.match(urls[0], /from=2024-09-05.*to=2025-03-04/);
    assert.equal(urls.length, 1, "no retry or wider-axis fallback");
    response = { candles: [], venue: "nxt", error: "조회 실패", empty_kind: "fetch_failed" };
    await assert.rejects(getDeskHistory(args), { message: "과거 시세 조회 실패" });
    response = { candles: [], venue: "nxt", empty_kind: "window" };
    assert.deepEqual(await getDeskHistory(args), []);
    const panel = readFileSync(new URL("../../components/markets/shared/desk/DeskChartPanel.tsx", import.meta.url), "utf8");
    assert.match(panel, /error.message === DESK_HISTORY_CALENDAR_NOTICE \? "calendar" : "failed"/);
    assert.match(panel, /history.state === "calendar" \? DESK_HISTORY_CALENDAR_NOTICE/);
  } finally { globalThis.fetch = original; }
});

test("LIVE3 R1 actual HTTP error envelope keeps calendar admission distinct", async () => {
  const original = globalThis.fetch;
  const args = { code: "005930", market: "kr" as const, session: "NX", timeframe: "M", before: Date.parse("2025-04-30T00:00:00Z") / 1000 };
  let details: Record<string, unknown> = { candles: [], venue: "nxt", provider_error_message: "calendar_unverified", empty_kind: "query_failed", empty_reason: "장 달력 확인 중" };
  let calls = 0;
  globalThis.fetch = async () => { calls++; return new Response(JSON.stringify({ code: "upstream_error", message: "조회 실패", details }), { status: 502 }); };
  try {
    await assert.rejects(getDeskHistory(args), { message: DESK_HISTORY_CALENDAR_NOTICE });
    assert.equal(calls, 1, "calendar failure must not retry or change axes");
    details = { error: "조회 실패", provider_error_message: "", empty_kind: "query_failed", aftermarket_support: { reason: "calendar_unverified" } };
    await assert.rejects(getDeskHistory(args), error => error instanceof Error && error.message !== DESK_HISTORY_CALENDAR_NOTICE && (error as { statusCode?: number }).statusCode === 502);
    const abort = new DOMException("cancelled", "AbortError");
    globalThis.fetch = async () => { throw abort; };
    await assert.rejects(getDeskHistory(args), error => error === abort);
  } finally { globalThis.fetch = original; }
});
