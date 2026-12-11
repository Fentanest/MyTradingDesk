import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { mergeOrderRows } from "./live/domain-factories";
import {
  cancelBlockReason,
  canModifyOrder,
  deskOrderRowKey,
  isOrderProvenUnfilled,
  modifyQuantityBlockReason,
  orderAmendCancelContract,
} from "./orderQtyContract";
import type { DeskOrder } from "./types";

const order = (patch: Partial<DeskOrder>): DeskOrder => ({
  time: "09:00:00", side: "매수", priceType: "지정가", price: 100, qty: 10, openQty: 10, status: "접수",
  orderNo: "0001", orderDate: "2026-12-11", code: "005930", ...patch,
});

test("#48 mergeOrderRows keeps both KRX and NXT legs of a SOR split order", () => {
  const rows = mergeOrderRows<DeskOrder, DeskOrder>(
    null,
    [order({ orderVenue: "KRX", openQty: 4, splitVenues: true }), order({ orderVenue: "NXT", openQty: 6, splitVenues: true })],
    (r) => r,
    (r) => r,
  );
  assert.deepEqual(rows.map((r) => r.orderVenue).sort(), ["KRX", "NXT"]);
  assert.notEqual(deskOrderRowKey(rows[0]), deskOrderRowKey(rows[1]));
});

test("#48 a history row is replaced, not duplicated, by the split-venue pending legs; non-split venue naming differences still merge", () => {
  const split = mergeOrderRows<DeskOrder, DeskOrder>(
    [order({ status: "체결" })],
    [order({ orderVenue: "KRX", splitVenues: true }), order({ orderVenue: "NXT", splitVenues: true })],
    (r) => r,
    (r) => r,
  );
  assert.deepEqual(split.map((r) => r.orderVenue).sort(), ["KRX", "NXT"]);
  const rows = mergeOrderRows<DeskOrder, DeskOrder>(
    [order({ status: "체결", orderVenue: "KRX" })],
    [order({ orderVenue: "NXT" })],
    (r) => r,
    (r) => r,
  );
  assert.equal(rows.length, 1);
  assert.equal(rows[0].orderVenue, "NXT");
});

test("#48 contract table: unconfirmed remaining quantity cancel is blocked where the spec has no whole-remainder semantics", () => {
  const unknown = order({ openQty: null });
  for (const [market, provider] of [["kr", "ls"], ["us", "kis"], ["us", "ls"]] as const) {
    assert.ok(cancelBlockReason(unknown, orderAmendCancelContract(market, provider)), `${market}:${provider}`);
  }
  for (const [market, provider] of [["kr", "kis"], ["kr", "kiwoom"], ["kr", "toss"], ["us", "kiwoom"], ["us", "toss"]] as const) {
    assert.equal(cancelBlockReason(unknown, orderAmendCancelContract(market, provider)), null, `${market}:${provider}`);
  }
  assert.ok(cancelBlockReason(order({ openQty: 0 }), orderAmendCancelContract("kr", "kis")));
});

test("#48 contract table: partial-fill modify is blocked where the spec does not define the quantity basis", () => {
  const partial = order({ qty: 10, openQty: 4, status: "부분체결" });
  const fresh = order({});
  for (const [market, provider] of [["kr", "ls"], ["kr", "toss"], ["us", "kis"]] as const) {
    const contract = orderAmendCancelContract(market, provider);
    assert.equal(canModifyOrder(partial, contract), false, `${market}:${provider}`);
    assert.equal(canModifyOrder(fresh, contract), true, `${market}:${provider}`);
  }
  assert.equal(canModifyOrder(partial, orderAmendCancelContract("kr", "kis")), true);
  assert.equal(isOrderProvenUnfilled(order({ qty: null })), false);
});

test("#48 contract table: US price-only brokers refuse a quantity change", () => {
  const o = order({ qty: 10, openQty: 10 });
  for (const provider of ["ls", "kiwoom", "toss"]) {
    assert.ok(modifyQuantityBlockReason(o, 5, orderAmendCancelContract("us", provider)), provider);
    assert.equal(modifyQuantityBlockReason(o, 10, orderAmendCancelContract("us", provider)), null, provider);
  }
  assert.equal(modifyQuantityBlockReason(o, 5, orderAmendCancelContract("us", "kis")), null);
});
