import assert from "node:assert/strict";
import test from "node:test";
import { krDeskLiveAdapter } from "./kr";
import { mergeDeskOrderbook } from "./orderbook";
import type { DeskLiveBookSnapshot } from "./types";

const stream: DeskLiveBookSnapshot = {
  code: "005930", asks: [{ px: 72500, qty: 5 }], bids: [{ px: 72400, qty: 4 }],
  orderbookStrength: 80, tradeStrength: 120, spread: 100,
  syncedAt: "09:48:00", ts: 1792360080000,
};
const connection = { connected: true, disconnectNote: null, axis: "UN" as const };

test("OB-AXIS-BADGE stream meta keeps the requested axis before and after REST", () => {
  const initial = mergeDeskOrderbook(stream, {}, connection);
  assert.equal(initial.meta?.axis, "UN");
  assert.equal(initial.meta?.axisNote, null);
  const polled = { asks: stream.asks, bids: stream.bids, orderbookMeta: {
    ...initial.meta!, ts: stream.ts + 1, axis: "UN" as const,
  } };
  const rest = mergeDeskOrderbook(stream, polled, connection);
  const resumed = mergeDeskOrderbook({ ...stream, ts: stream.ts + 2 }, polled, connection);
  assert.deepEqual([rest.meta?.axis, resumed.meta?.axis], ["UN", "UN"]);
  assert.equal(resumed.meta?.axisNote, null);
});

test("OB-AXIS-BADGE a stream gap keeps the newer ladder by source recv_ts", async () => {
  const original = globalThis.fetch;
  let recvTs = stream.ts - 139000; // REST queried at 09:48 still holds a 09:45:41 book.
  globalThis.fetch = async (input) => {
    const path = String(input);
    if (path.includes("/orderbook?")) return Response.json({ orderbooks: [{
      stock_code: stream.code, present: true, recv_ts: recvTs, hotime: "094541",
      ask_prices: [72300], ask_volumes: [9], bid_prices: [72200], bid_volumes: [6],
      total_ask_volume: 9, total_bid_volume: 6,
    }] });
    if (path.includes("/prices?")) return Response.json({ quotes: [] });
    throw new Error(`Unexpected request ${path}`);
  };
  try {
    const ctx = { code: stream.code, session: "UN", timeframe: "D" };
    const older = (await krDeskLiveAdapter.fetchOrderbook(ctx)).overlay;
    assert.equal(older.orderbookMeta?.ts, recvTs);
    // No 2-second freshness flag participates in selecting a retained stream book.
    const retained = mergeDeskOrderbook(stream, older, { ...connection, connected: false });
    assert.equal(retained.asks, stream.asks);
    assert.equal(retained.bids, stream.bids);
    assert.equal(retained.meta?.ts, stream.ts);
    assert.equal(retained.meta?.connected, false);
    recvTs = stream.ts + 1000;
    const newer = (await krDeskLiveAdapter.fetchOrderbook(ctx)).overlay;
    const refreshed = mergeDeskOrderbook(stream, newer, connection);
    assert.equal(refreshed.asks, newer.asks);
    assert.equal(refreshed.bids, newer.bids);
    assert.equal(refreshed.meta?.ts, recvTs);
    assert.equal(refreshed.meta?.orderbookStrength, newer.orderbookMeta?.orderbookStrength);
  } finally { globalThis.fetch = original; }
});
