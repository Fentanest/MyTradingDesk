import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { planChartRequest, planFirstChartWindow } from "./chart-request";

test("first and previous-page requests preserve market inputs and explicit bounds", () => {
  for (const market of ["kr", "us"] as const) {
    const first = planChartRequest({ market, timeframe: "60m", limit: 20_000 });
    assert.equal(first.limit, market === "kr" ? 359 : 20000);
    assert.equal(planChartRequest({ market, timeframe: "3m", limit: 3000 }).limit, market === "kr" ? 720 : 2160);
    const page = planChartRequest({ market, timeframe: "60m", limit: 2000,
      before: Date.parse("2026-11-02T01:00:00Z") / 1000, tradingDate: "2026-11-02" });
    assert.deepEqual(page, { minute: true, limit: 2000,
      range: { from: "2026-10-31", to: "2026-11-02", days: 2 } });
  }
  const boundary = Date.parse("2026-11-02T01:00:00Z") / 1000;
  assert.equal(planChartRequest({ market: "us", timeframe: "1m", limit: 2000, before: boundary }).range?.to, "2026-11-01");
  assert.equal(planChartRequest({ market: "kr", timeframe: "1m", limit: 2000, before: boundary }).range?.to, "2026-11-02");
});


test("first window uses period, lookback and width with canonical device-independent inputs", () => {
  for (const market of ["kr", "us"] as const) {
    for (const width of [393, 1440]) {
      assert.equal(planChartRequest({market, timeframe:"1m", width, limit:20000}).limit, 1680);
      assert.equal(planChartRequest({market, timeframe:"3m", width, limit:20000}).limit, market === "kr" ? 720 : 2160);
    }
    assert.equal(planChartRequest({market, timeframe:"D", width:393, limit:20000}).limit, 20000);
  }
  assert.deepEqual(planFirstChartWindow({timeframe:"3m", width:1920, lookback:600}),
    {visibleBars:320, warmupBars:599, limit:919});
});

test("first visible indicators retain exact RSI session seed and agree after history prepend", async () => {
  const { projectChartIndicators } = await import("./chart-projection");
  for (const minutes of [1, 3]) {
    const plan = planFirstChartWindow({timeframe:`${minutes}m`});
    // An earlier, very different segment catches accidental RSI seeding across
    // the overnight gap. A full 23h session is the longest US minute segment.
    const rows = Array.from({length:6000}, (_, i) => {
      const perSession = Math.floor(23 * 60 / minutes);
      const time = Math.floor(i / perSession) * 86400 + i % perSession * minutes * 60;
      const close = 1000 + (i % 67) * 3 + Math.sin(i) * 20;
      return {time, open:close, high:close+1, low:close-1, close, volume:100};
    });
    const compact = rows.slice(-plan.limit);
    const full = projectChartIndicators(rows, rows, minutes);
    const first = projectChartIndicators(compact, compact, minutes);
    for (const key of Object.keys(full) as (keyof typeof full)[]) {
      // SMA uses a running sum: allow only floating point addition roundoff.
      const expected = full[key].slice(-plan.visibleBars);
      first[key].slice(-plan.visibleBars).forEach((value, i) => {
        if (value == null || expected[i] == null) assert.equal(value, expected[i]);
        else assert.ok(Math.abs(value - expected[i]!) < 1e-9, `${minutes}m ${key} ${i}`);
      });
      assert.deepEqual(first.rsi14.slice(-plan.visibleBars), full.rsi14.slice(-plan.visibleBars));
    }
  }
});
