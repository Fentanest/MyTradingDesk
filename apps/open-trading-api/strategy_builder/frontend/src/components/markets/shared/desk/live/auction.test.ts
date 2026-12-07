import "@/test-support/network-isolation";
import test from "node:test";
import assert from "node:assert/strict";
import type { AuctionIndication } from "@/lib/api/market";
import { auctionPresentation, createAuctionReceiver, decodeAuction } from "./auction";
const sample = (extra: Partial<AuctionIndication> = {}): AuctionIndication => ({
  schema_version: 1, symbol: "005930", venue: "krx", state: "available", reason: null,
  phase: "opening_auction", source_time: "2026-09-25T08:50:00+09:00", recv_ts: 1790293800000,
  activation_id: "boot:7:1:1", expected_price: "72400", expected_volume: "0",
  change_sign: null, change: null, change_rate: null, expected_ask: null, expected_bid: null,
  expected_ask_qty: null, expected_bid_qty: null, ...extra,
});
test("U10 opening and closing copy uses only server phase; zero volume is valid", () => {
  assert.deepEqual(auctionPresentation(sample(), "005930", "J"), { expectedPrice: 72400, expectedVolume: 0, auctionNote: "시가 단일가 접수 중" });
  assert.equal(auctionPresentation(sample({ phase: "closing_auction" }), "005930", "J").auctionNote, "종가 단일가 접수 중");
  assert.equal(auctionPresentation(sample({ phase: null }), "005930", "J").auctionNote, null);
  assert.equal(auctionPresentation(sample(), "005930", "UN").expectedPrice, null);
  // Common path: the client no longer special-cases NXT; the server decides.
  assert.deepEqual(auctionPresentation(sample({ venue: "nxt" }), "005930", "NX"), { expectedPrice: 72400, expectedVolume: 0, auctionNote: "시가 단일가 접수 중" });
});
test("U10 NXT pre and unified non-auction never display an expected execution", () => {
  for (const { market, venue } of [{ market: "NX", venue: "nxt" as const }, { market: "UN", venue: "unified" as const }]) {
    for (const state of ["invalidated", "ended"] as const) {
      const out = auctionPresentation(sample({ venue, state }), "005930", market);
      assert.equal(out.expectedPrice, null, `${venue}/${state} price`);
      assert.equal(out.expectedVolume, null, `${venue}/${state} volume`);
      assert.equal(out.auctionNote, null, `${venue}/${state} note`);
    }
  }
});
test("U10 every nonavailable state clears displayed values (em dash input)", () => {
  for (const state of ["pending", "unavailable", "unconfirmed", "stale", "ended", "invalidated"] as const) {
    assert.equal(auctionPresentation(sample({ state }), "005930", "J").expectedPrice, null);
    assert.equal(auctionPresentation(sample({ state }), "005930", "J").expectedVolume, null);
  }
  for (const expected_volume of [null, "", "NaN", "-1"]) assert.equal(auctionPresentation(sample({ expected_volume }), "005930", "J").expectedPrice, null);
  assert.equal(auctionPresentation(sample({ expected_price: "0" }), "005930", "J").expectedVolume, null);
});
test("U10 reconnect clears the old value until new capability and snapshot", () => {
  const rows: Array<AuctionIndication | null> = [];
  const receiver = createAuctionReceiver("005930", "J", (row) => rows.push(row));
  receiver.auction(JSON.stringify(sample())); assert.equal(rows.length, 0);
  receiver.axis('{"tick_serving":false,"capabilities":["auction_indication_v1"]}');
  receiver.auction(JSON.stringify(sample())); assert.equal(rows.at(-1)?.expected_price, "72400");
  receiver.reset(); assert.equal(rows.at(-1), null);
  receiver.auction(JSON.stringify(sample())); assert.equal(rows.at(-1), null);
  receiver.axis('{"capabilities":["auction_indication_v1"]}');
  assert.equal(rows.at(-1), null);
  receiver.auction(JSON.stringify(sample({ state: "pending", expected_price: null }))); assert.equal(rows.at(-1)?.state, "pending");
  receiver.axis('{}'); receiver.auction(JSON.stringify(sample())); assert.equal(rows.at(-1), null);
});
test("U10 wrong symbol, wrong axis and malformed DTO never fill selection", () => {
  assert.equal(decodeAuction(sample({ symbol: "000660" }), "005930", "J"), null);
  assert.equal(decodeAuction(sample({ venue: "unified" }), "005930", "J"), null);
  assert.equal(decodeAuction(sample({ activation_id: null }), "005930", "J"), null);
  assert.equal(decodeAuction({}, "005930", "J"), null);
});
