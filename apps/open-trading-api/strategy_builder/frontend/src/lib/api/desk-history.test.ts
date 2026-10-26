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
