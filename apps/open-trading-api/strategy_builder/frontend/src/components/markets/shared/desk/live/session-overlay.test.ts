import assert from "node:assert/strict";
import test from "node:test";
import { KR_RULES, US_RULES } from "./market-rules";
import { resetOverlayForSessionChange } from "./session-overlay";
import type { DeskLiveOverlay } from "./types";

// Every populated field is compared in the complete result, including account and
// order fields that must survive a session switch.
const before = {
  asks: [{ price: 101 }],
  bids: [{ price: 99 }],
  orderbookMeta: { spread: 2 },
  tape: [{ px: 100 }],
  tiles: [{ label: "open" }],
  hero: { price: 100 },
  watchlist: [{ code: "005930", price: 100, rate: 2, name: "삼성전자" }],
  watchlistStatus: { status: "success" },
  aftermarketSupport: { supported: true },
  intraday: { points: [{ ts: 1 }] },
  intradayHistory: { phase: "live" },
  candleEvidence: { source: "candle" },
  intradayEvidence: { source: "intraday" },
  sessionFormingBar: { displayOnly: true },
  candles: [{ ts: 1, c: 100 }],
  indicators: { sma: [100] },
  candleAxis: "UN",
  candleAuthority: { state: "ready" },
  liveBarPolicy: "off",
  persistenceCoverage: { state: "complete" },
  deskChart: { bars: [] },
  rsSeries: [{ ts: 1, value: 2 }],
  rsNote: "retained",
  technical: { rating: "hold" },
  flow: { summary: "retained" },
  peers: [{ code: "000660" }],
  news: [{ title: "retained" }],
  community: { items: [] },
  stockInfo: { name: "retained" },
  financials5y: { years: [] },
  financials: { years: [] },
  agentReports: [{ title: "retained" }],
  account: { balance: 1000 },
  holdings: [{ code: "005930", qty: 1 }],
  myPosition: { code: "005930", qty: 1 },
  orders: [{ orderNo: "1" }],
  orderMeta: { noticeConnected: true },
  orderHistory: { phase: "live" },
} as unknown as DeskLiveOverlay;

const commonAfter = {
  watchlist: [{ code: "005930", price: null, rate: null, name: "삼성전자" }],
  watchlistStatus: { status: "success" },
  aftermarketSupport: null,
  candles: [{ ts: 1, c: 100 }],
  indicators: { sma: [100] },
  candleAxis: "UN",
  candleAuthority: { state: "ready" },
  liveBarPolicy: "off",
  persistenceCoverage: { state: "complete" },
  deskChart: { bars: [] },
  rsSeries: [{ ts: 1, value: 2 }],
  rsNote: "retained",
  technical: { rating: "hold" },
  flow: { summary: "retained" },
  peers: [{ code: "000660" }],
  news: [{ title: "retained" }],
  community: { items: [] },
  stockInfo: { name: "retained" },
  financials5y: { years: [] },
  financials: { years: [] },
  agentReports: [{ title: "retained" }],
  account: { balance: 1000 },
  holdings: [{ code: "005930", qty: 1 }],
  myPosition: { code: "005930", qty: 1 },
  orders: [{ orderNo: "1" }],
  orderMeta: { noticeConnected: true },
  orderHistory: { phase: "live" },
};

test("KR session reset matches the complete fixture and leaves input untouched", () => {
  const original = structuredClone(before);
  const after = resetOverlayForSessionChange(before, KR_RULES);
  assert.deepEqual(after, { ...commonAfter, sessionFormingBar: { displayOnly: true } });
  assert.deepEqual(before, original);
  assert.notEqual(after, before);
  assert.notEqual(after.watchlist, before.watchlist);
});

test("US session reset preserves all-session history and evidence in the complete fixture", () => {
  const original = structuredClone(before);
  const after = resetOverlayForSessionChange(before, US_RULES);
  assert.deepEqual(after, {
    ...commonAfter,
    intraday: { points: [{ ts: 1 }] },
    intradayHistory: { phase: "live" },
    candleEvidence: { source: "candle" },
    intradayEvidence: { source: "intraday" },
  });
  assert.deepEqual(before, original);
  assert.notEqual(after, before);
  assert.notEqual(after.watchlist, before.watchlist);
});

test("absent watchlist stays absent while explicit null fields retain their meaning", () => {
  const input = { myPosition: null, candleAxis: null, aftermarketSupport: null };
  assert.deepEqual(resetOverlayForSessionChange(input, KR_RULES), input);
  assert.deepEqual(resetOverlayForSessionChange(input, US_RULES), input);
});
