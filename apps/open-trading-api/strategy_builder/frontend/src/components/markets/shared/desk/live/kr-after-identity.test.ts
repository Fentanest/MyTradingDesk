import assert from "node:assert/strict";
import test from "node:test";
import { sharedKrDailyRequest } from "./kr-daily-request";
import type { KrDailyDisplay } from "./kr-daily-display";
import { getDeskHistorySeries } from "@/lib/api/desk-history";
import { getKrDailyDisplayRange } from "@/lib/api/market";
import { clearWebSessionCaches } from "@/lib/api/web-session";

// AC6 for every request that carries after-hours displays (Astra 60f80b65 counterexamples):
// the shared poll, history pages and the visible-range request check the same answer identity.
const A = "a".repeat(32), T = Date.parse("2026-11-13T00:00:00Z") / 1000;
const V = (close: number, ver: number): KrDailyDisplay => ({ after_high: close + 5, after_low: 85, after_close: close, reason: "", query_as_of: "2026-11-13T08:00:00Z", quoted_at: null, answer_version: ver, after_obs: { high: close + 5, low: 85, close, quoted_at: null } });
const bar = (ts: number, close: number) => ({ ts, date: "", o: 300, h: 310, l: 290, c: 300, v: 100, unsettled: false, daily_display: V(close, 9) });
const body = (stock: string, candles = [bar(T, 900)], extra: Record<string, unknown> = {}) =>
  ({ source: "synthetic", stock_code: stock, venue: "krx", period: "D", after_display_protocol: 2, boot_id: A, current_bar_state: "not_expected", candles, ...extra });
function serve(t: { after: (fn: () => void) => void }, answer: () => Response | Promise<Response>) {
  const original = globalThis.fetch;
  clearWebSessionCaches();
  t.after(() => { globalThis.fetch = original; clearWebSessionCaches(); });
  globalThis.fetch = (async () => answer()) as typeof fetch;
}

test("AC6: another stock's answer is refused by the poll, history and range paths alike", async (t) => {
  serve(t, () => Response.json(body("000660")));
  await assert.rejects(sharedKrDailyRequest("005930", "J", "D"));
  await assert.rejects(getDeskHistorySeries({ code: "005930", market: "kr", session: "J", timeframe: "D", before: T + 86400 }));
  await assert.rejects(getKrDailyDisplayRange("005930", "20261113", "20261113"));
});

test("AC6: a history page uses displays only inside the dates it asked for", async (t) => {
  const far = T - 4000 * 86400;
  serve(t, () => Response.json(body("005930", [bar(far, 900), bar(T, 150)])));
  const page = await getDeskHistorySeries({ code: "005930", market: "kr", session: "J", timeframe: "D", before: T + 86400 });
  assert.equal(page.officialCandles.find(row => row.time === T)?.dailyDisplay?.after_close, 150);
  assert.equal(page.officialCandles.find(row => row.time === far)?.dailyDisplay, undefined);
});
