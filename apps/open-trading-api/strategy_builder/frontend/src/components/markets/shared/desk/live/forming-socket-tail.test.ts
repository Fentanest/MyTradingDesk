import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { formingSocketTail, rebaseFormingSocketTail } from "./forming-socket-tail";
import { chartTicksForBatch } from "./chart-tick-batch";
import { expireSessionForming, reconcileSessionForming } from "./session-forming";
import type { DeskSessionFormingBar } from "./types";
import type { DeskLiveQuoteFrame } from "./types";
import { deskFormingRender, type DeskLiveSample } from "./forming-render";

const forming = {
  state: "available", kind: "own_feed_aggregate", connection: "ok", priceBasis: "raw",
  symbol: "AAPL", identityKey: "pre:2026-09-09", evidenceGeneration: "api:20",
  session: "premarket", apiAuthorityBefore: 600, sessionStartTs: 300, nextBoundaryTs: 1200,
  bar: { time: 0, open: 100, high: 102, low: 99, close: 101, volume: 10 },
} as DeskSessionFormingBar;
const sample = (tradeTs: number, price = 103, tradeVolume = 2): DeskLiveSample => ({
  code: "AAPL", axis: "premarket", priceBasis: "raw", tradeTs, tsSec: tradeTs,
  price, tradeVolume,
});

test("UC-4 D today cell joins only G3 socket tail without changing completion", () => {
  assert.equal(formingSocketTail(forming, null, sample(599), "AAPL"), null);
  assert.equal(formingSocketTail(forming, null, { ...sample(601), axis: "regular" }, "AAPL"), null);
  const first = formingSocketTail(forming, null, sample(601), "AAPL");
  assert.ok(first);
  assert.equal(first.volume, 12);
  assert.equal(first.high, 103);
  assert.equal(formingSocketTail(forming, first, sample(601), "AAPL"), null);
  assert.equal(formingSocketTail(forming, first, sample(600), "AAPL"), null);
  const next = formingSocketTail(forming, first, sample(662, 98, 3), "AAPL");
  assert.equal(next?.volume, 15);
  assert.equal(next?.low, 98);
  assert.equal(formingSocketTail({ ...forming, state: "unavailable" }, next, sample(700), "AAPL"), null);
  assert.equal(formingSocketTail({ ...forming, state: "supply_paused" }, next, sample(700), "AAPL"), null);
  assert.equal(formingSocketTail(forming, next, sample(1200), "AAPL"), null);
});

test("UC-4 new API boundary resets held socket volume and rejects late frames", () => {
  const held = formingSocketTail(forming, null, sample(601), "AAPL");
  const corrected = { ...forming, evidenceGeneration: "api:30", apiAuthorityBefore: 660,
    bar: { ...forming.bar!, close: 104, volume: 20 } };
  assert.equal(formingSocketTail(corrected, held, sample(601), "AAPL"), null);
  const next = formingSocketTail(corrected, held, sample(662, 105, 4), "AAPL");
  assert.equal(next?.volume, 24);
  assert.equal(next?.close, 105);
});

test("UC-4 repeated lifetime renewals preserve the same D socket accumulation", () => {
  let held = formingSocketTail(forming, null, sample(601), "AAPL");
  assert.equal(held?.volume, 12);
  for (const [asOf, tradeTs, expected] of [[620, 622, 15], [640, 642, 18], [660, 662, 21]] as const) {
    const renewed = { ...forming, validUntil: asOf + 30 };
    const next = formingSocketTail(renewed, held, sample(tradeTs, 104, 3), "AAPL");
    assert.equal(next?.formingTailKey, held?.formingTailKey);
    assert.equal(next?.volume, expected);
    held = next;
  }
});

test("UC-4 in-flight correction retains post-boundary trades and removes pre-boundary trades", () => {
  const frame = (tradeTs: number, price: number, tradeVolume: number): DeskLiveQuoteFrame => ({
    code: "AAPL", price, tradeVolume, change: 0, changeRate: 0,
    accVolume: null, open: null, high: null, low: null, strength: null,
    tradeTime: "04:00:00", ts: tradeTs * 1000, axis: "premarket",
    tradeTs, tradingDate: "2026-09-09", priceBasis: "raw",
  });
  const ticks = chartTicksForBatch([frame(611, 80, 3), frame(662, 120, 4)], "D", "request:1", true);
  let held = null;
  for (const tick of ticks) {
    held = formingSocketTail(forming, held, {
      code: tick.code, axis: tick.axis, priceBasis: tick.priceBasis,
      tradeTs: tick.tradeTs, tsSec: Math.floor(tick.ts / 1000),
      price: tick.price, tradeVolume: tick.tradeVolume,
    }, "AAPL") ?? held;
  }
  assert.equal(held?.volume, 17);
  const corrected = { ...forming, evidenceGeneration: "api:30", apiAuthorityBefore: 660,
    bar: { ...forming.bar!, high: 105, low: 95, volume: 20 } };
  const rebased = rebaseFormingSocketTail(corrected, held);
  assert.equal(rebased?.volume, 24);
  assert.equal(rebased?.high, 120);
  assert.equal(rebased?.low, 95);
  assert.deepEqual(rebased?.formingTailTrades.map(trade => trade.ts), [662]);
  assert.equal(formingSocketTail(corrected, rebased, sample(662, 120, 4), "AAPL"), null);
  assert.equal(formingSocketTail(corrected, rebased, sample(611, 80, 3), "AAPL"), null);
  const next = formingSocketTail(corrected, rebased, sample(675, 105, 1), "AAPL");
  assert.equal(next?.volume, 25);
  assert.equal(next?.high, 120);
  assert.equal(next?.low, 95);
  assert.equal(next?.close, 105);
});

test("UC-4 expiry withdraws F while same-observation renewal restores its held socket tail", () => {
  const first = formingSocketTail(forming, null, sample(611, 120, 4), "AAPL");
  const expired = expireSessionForming(forming);
  assert.equal(expired.bar, null);
  assert.equal(formingSocketTail(expired, first, sample(640), "AAPL"), null);
  const kept = rebaseFormingSocketTail(expired, first);
  assert.equal(kept, first);
  const renewed = reconcileSessionForming(expired,
    { ...forming, requestGeneration: 2, asOf: 650, validUntil: 700, deadlineMonoMs: 2000,
      hasServerLifetime: true }, { symbol: "AAPL", timeframe: "D" }, 1100);
  const restored = rebaseFormingSocketTail(renewed, kept);
  assert.equal(restored, first);
  const next = formingSocketTail(renewed, restored, sample(651, 105, 1), "AAPL");
  assert.equal(next?.volume, 15);
  assert.equal(next?.high, 120);
});

test("UC-4 identity change discards held trades even when evidence and boundary match", () => {
  const held = formingSocketTail(forming, null, sample(662, 120, 4), "AAPL");
  const nextSession = { ...forming, identityKey: "day:2026-09-09", session: "daytime" as const };
  assert.equal(rebaseFormingSocketTail(nextSession, held), null);
  assert.equal(rebaseFormingSocketTail({ ...forming, symbol: "MSFT" }, held), null);
  assert.equal(rebaseFormingSocketTail(null, held), null);
  const fresh = formingSocketTail(nextSession, held,
    { ...sample(675, 105, 1), axis: "daytime" }, "AAPL");
  assert.equal(fresh?.volume, 11);
  assert.equal(fresh?.high, 105);
});

test("UC-4 real D batch path rejects pre-boundary and replay trades before OHLCV accumulation", () => {
  const frame = (tradeTs: number, price: number, tradeVolume: number): DeskLiveQuoteFrame => ({
    code: "AAPL", price, tradeVolume, change: 0, changeRate: 0,
    accVolume: null, open: null, high: null, low: null, strength: null,
    tradeTime: "04:00:00", ts: tradeTs * 1000, axis: "premarket",
    tradeTs, tradingDate: "2026-09-09", priceBasis: "raw",
  });
  const frames = [frame(599, 140, 3), frame(601, 120, 2), frame(602, 90, 4),
    frame(602, 90, 4), frame(603, 101, 1)];
  const ticks = chartTicksForBatch(frames, "D", "request:1", true);
  assert.equal(ticks.length, frames.length);
  let held = null;
  for (const tick of ticks) {
    const next = formingSocketTail(forming, held, {
      code: tick.code, axis: tick.axis, priceBasis: tick.priceBasis,
      tradeTs: tick.tradeTs, tsSec: Math.floor(tick.ts / 1000),
      price: tick.price, tradeVolume: tick.tradeVolume,
    }, "AAPL");
    if (next) held = next;
  }
  assert.equal(held?.volume, 17);
  assert.equal(held?.high, 120);
  assert.equal(held?.low, 90);
  assert.equal(held?.close, 101);
});


test("same eligible today input paints both market presentations without entering official rows or indicators", () => {
  const tail = formingSocketTail(forming, null, sample(601), "AAPL")!;
  const rows = [{time:-86400, open:90, high:92, low:89, close:91, volume:5}];
  for (const market of ["kr", "us"] as const) {
    const rendered = deskFormingRender({rows, forming:{...forming, bar:tail}, timeframe:"D", theme:"light", market});
    assert.equal(rendered.slot.status, "appended");
    assert.equal(rendered.candles.at(-1)?.close, 103);
    assert.equal(rendered.volumes.at(-1)?.value, 12);
    assert.equal(rows.length, 1);
    assert.equal(deskFormingRender({rows, forming:{...forming, bar:tail}, timeframe:"W", theme:"light", market}).slot.status, "none");
  }
});
