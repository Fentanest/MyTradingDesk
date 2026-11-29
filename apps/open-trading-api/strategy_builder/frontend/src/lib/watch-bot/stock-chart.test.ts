import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { getDeskHistorySeries } from "@/lib/api/desk-history";
import { WATCH_BOT_CHART_INPUTS, watchBotFillMarkers, watchBotMarket } from "./stock-chart";
import type { DeskCandle } from "@/components/markets/shared/desk/types";
import type { WatchBotFill } from "@/types/watch-bot";

const candle = (day: string): DeskCandle => ({ time: Date.parse(`${day}T00:00:00Z`) / 1000, open: 190, high: 195, low: 189, close: 192.1234, volume: 100 });
const fill = { timestamp: "2026-11-04T00:30:00Z", side: "BUY", price: 192.1234 } as WatchBotFill;

test("chart inputs retain market precision and align fill dates/periods in the market zone", () => {
  assert.equal(watchBotMarket("USD"), "us");
  assert.equal(watchBotMarket("KRW"), "kr");
  assert.equal(WATCH_BOT_CHART_INPUTS.us.sessions.length, 0);
  assert.deepEqual(watchBotFillMarkers([fill], [candle("2026-11-03"), candle("2026-11-04")], "us", "D"),
    [{ time: "2026-11-03", buy: true, text: "매수 192.1234" }]);
  assert.equal(watchBotFillMarkers([fill], [candle("2026-11-04")], "kr", "D")[0].text, "매수 192");
  assert.equal(watchBotFillMarkers([fill], [candle("2026-11-02")], "us", "W")[0].time, "2026-11-02");
  assert.equal(watchBotFillMarkers([fill], [candle("2026-11-01")], "us", "M")[0].time, "2026-11-01");
  assert.deepEqual(watchBotFillMarkers([fill], [candle("2026-10-01")], "us", "D"), []);
});

test("the shared history input routes KR scope and US exchange without domestic ticker requests", async () => {
  const original = globalThis.fetch;
  const urls: URL[] = [];
  globalThis.fetch = async input => {
    const url = new URL(String(input), "http://local");
    urls.push(url);
    return new Response(JSON.stringify({ venue: "nxt", period: "W", candles: [{ ts: candle("2026-11-03").time, o: 190, h: 195, l: 189, c: 192.1234, v: 100 }] }));
  };
  try {
    const common = { timeframe: "W", before: Date.parse("2026-11-05T00:00:00Z") / 1000 };
    const kr = await getDeskHistorySeries({ ...common, code: "005930", market: "kr", session: "NX" });
    const us = await getDeskHistorySeries({ ...common, code: "AAPL", market: "us", exchange: "NAS", session: "regular" });
    assert.equal(kr.candles.length, 1);
    assert.equal(us.candles[0].close, 192.1234);
    assert.match(urls[0].pathname, /daily-candles\/005930$/);
    assert.equal(urls[0].searchParams.get("market"), "NX");
    assert.match(urls[1].pathname, /overseas\/candles\/AAPL$/);
    assert.equal(urls[1].searchParams.get("exchange"), "NAS");
    assert.equal(urls[1].searchParams.get("period"), "W");
  } finally { globalThis.fetch = original; }
});
