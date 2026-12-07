import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { aftermarketSupportMessage, type AftermarketSupport } from "@/lib/api/aftermarket-support";
import { krDeskLiveAdapter } from "./kr";
import { buildTodaySeriesPatch } from "./today-intraday";
import type { DeskDomainPatch, DeskLiveOverlay } from "./types";

// WTS #104: the after-hours notice must not blink every minute. The daily chart
// (daily-candles) is the single owner of overlay.aftermarketSupport; the today
// minute sparkline (minute-candles?window=today) only refreshes overlay.intraday.

const support = (
  reason: AftermarketSupport["reason"],
  tradingDate = "20261207",
): AftermarketSupport => ({
  schema_version: 1,
  scope: "krx_aftermarket_extension",
  fact_revision: "n18-broker-facts-20260919",
  effective_from: "20260914",
  trading_date: tradingDate,
  state: reason === "applied" ? "available" : "unavailable",
  reason,
});

const DAY_START = Date.parse("2026-12-07T09:00:00+09:00") / 1000;
const dailyBody = (asOf: string, after: AftermarketSupport | null) => ({
  venue: "krx", period: "D", stock_code: "005930", source: "fixture", error: "",
  as_of: asOf,
  candles: [{ ts: DAY_START, date: "20261207", o: 70000, h: 71000, l: 69000, c: 70500, v: 10 }],
  aftermarket_support: after,
});
const todayBody = (asOf: string, after: AftermarketSupport | null, candles = [{ ts: DAY_START + 60, o: 70500, h: 70510, l: 70490, c: 70500, v: 3 }]) => ({
  source: "history-cache:KIS", venue: "krx", period: "3m", error: "", stock_code: "005930",
  trading_date: "2026-12-07", as_of: asOf,
  window: { start_ts: DAY_START, end_ts: DAY_START + 23400 },
  execution_windows: [{ venue: "krx", window_ref: "regular", start_ts: DAY_START, end_ts: DAY_START + 22800, emission: "Continuous" }],
  window_status: "available", coverage_status: "partial",
  candles,
  aftermarket_support: after,
});

type Wire = { daily?: unknown; minute?: unknown };

async function desk(t: test.TestContext) {
  const original = globalThis.fetch;
  t.after(() => { globalThis.fetch = original; });
  const wire: Wire = {};
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    const url = String(input);
    return new Response(JSON.stringify(url.includes("/daily-candles/") ? wire.daily : wire.minute));
  }) as typeof fetch;
  // The real adapter patches, merged exactly as useDeskLiveData's polling apply does.
  let overlay: DeskLiveOverlay = {};
  const merge = (patch: DeskDomainPatch) => {
    overlay = { ...overlay, ...patch.overlay };
    return aftermarketSupportMessage("J", overlay.aftermarketSupport);
  };
  return {
    chart: async (asOf: string, after: AftermarketSupport | null) => {
      wire.daily = dailyBody(asOf, after);
      return merge(await krDeskLiveAdapter.fetchCandles!({ code: "005930", session: "J", timeframe: "D" } as never));
    },
    today: async (asOf: string, after: AftermarketSupport | null) => {
      wire.minute = todayBody(asOf, after);
      return merge(await krDeskLiveAdapter.fetchIntraday!({ code: "005930", session: "J", timeframe: "D" } as never));
    },
    get overlay() { return overlay; },
  };
}

test("WTS #104 time-by-time notice: no pre-window blink, no today-minute clobber", async (t) => {
  const live = await desk(t);
  const timeline: [string, string | null][] = [];
  const at = async (label: string, run: () => Promise<string | null>) => { timeline.push([label, await run()]); };

  await at("08:29 daily (prev day complete)", () => live.chart("2026-12-06T23:29:00Z", support("applied", "20261204")));
  await at("08:30:00 daily (no_aftermarket_trades)", () => live.chart("2026-12-06T23:30:00Z", support("no_aftermarket_trades")));
  await at("08:30:53 today-minute (contracts_pending)", () => live.today("2026-12-06T23:30:53Z", support("contracts_pending")));
  await at("08:31:00 daily (no_aftermarket_trades)", () => live.chart("2026-12-06T23:31:00Z", support("no_aftermarket_trades")));
  await at("08:59:53 today-minute", () => live.today("2026-12-06T23:59:53Z", support("contracts_pending")));
  await at("09:00:00 daily", () => live.chart("2026-12-07T00:00:00Z", support("no_aftermarket_trades")));
  await at("09:00:53 today-minute", () => live.today("2026-12-07T00:00:53Z", support("contracts_pending")));
  await at("16:05:00 daily (real data_unavailable)", () => live.chart("2026-12-07T07:05:00Z", support("data_unavailable")));
  await at("16:05:53 today-minute (contracts_pending)", () => live.today("2026-12-07T07:05:53Z", support("contracts_pending")));
  await at("16:06:00 daily (real data_unavailable)", () => live.chart("2026-12-07T07:06:00Z", support("data_unavailable")));
  await at("16:10:00 daily (after-hours trade applied)", () => live.chart("2026-12-07T07:10:00Z", support("applied")));

  assert.deepEqual(timeline, [
    ["08:29 daily (prev day complete)", null],
    ["08:30:00 daily (no_aftermarket_trades)", null],
    ["08:30:53 today-minute (contracts_pending)", null],
    ["08:31:00 daily (no_aftermarket_trades)", null],
    ["08:59:53 today-minute", null],
    ["09:00:00 daily", null],
    ["09:00:53 today-minute", null],
    ["16:05:00 daily (real data_unavailable)", "장후 시간외 시세 조회 실패"],
    ["16:05:53 today-minute (contracts_pending)", "장후 시간외 시세 조회 실패"],
    ["16:06:00 daily (real data_unavailable)", "장후 시간외 시세 조회 실패"],
    ["16:10:00 daily (after-hours trade applied)", null],
  ]);
  // Only the real failure turns the notice on, once: the pre-window minutes and
  // every today-minute reply never toggle it.
  const shown = timeline.map(([, message]) => message !== null);
  assert.deepEqual(shown, [false, false, false, false, false, false, false, true, true, true, false]);
  assert.equal(shown.filter((on, i) => i > 0 && on !== shown[i - 1]).length, 2);
});

test("WTS #104 counterfactual: carrying today-minute contracts_pending would blink", () => {
  // The removed input is what made 16:05:53 drop the daily chart's real failure.
  const before: DeskLiveOverlay = { aftermarketSupport: support("data_unavailable") };
  assert.equal(aftermarketSupportMessage("J", before.aftermarketSupport), "장후 시간외 시세 조회 실패");
  const clobbered = { ...before, ...buildTodaySeriesPatch({ points: [], aftermarketSupport: support("contracts_pending") }).overlay };
  assert.equal(aftermarketSupportMessage("J", clobbered.aftermarketSupport), null);
  // The real adapter's today-minute patch no longer carries the field at all.
  const kept = { ...before, ...buildTodaySeriesPatch({ points: [] }).overlay };
  assert.equal(aftermarketSupportMessage("J", kept.aftermarketSupport), "장후 시간외 시세 조회 실패");
});
