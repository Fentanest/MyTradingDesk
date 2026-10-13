import assert from "node:assert/strict";
import test from "node:test";

import {
  domesticVenueFor,
  overseasOrderExchangeForRoute,
} from "./DeskTradePanel";

test("국장 주문 거래소는 세션과 브로커 능력으로 결정한다", () => {
  assert.equal(domesticVenueFor("sor_supported", "J", "NXT"), "KRX");
  assert.equal(domesticVenueFor("sor_supported", "NX", "KRX"), "NXT");
  assert.equal(domesticVenueFor("sor_supported", "UN", "KRX"), "SOR");
  assert.equal(domesticVenueFor("sor_supported", "UN", "KRX"), "SOR");
  assert.equal(domesticVenueFor("explicit_exchange", "UN", "KRX"), "KRX");
  assert.equal(domesticVenueFor("explicit_exchange", "UN", "NXT"), "NXT");
  assert.equal(domesticVenueFor("account_level", "UN", "KRX"), undefined);
  assert.equal(domesticVenueFor("account_level", "J", "KRX"), undefined);
  assert.equal(domesticVenueFor("account_level", "NX", "KRX"), undefined);
});

test("미장 신규·정정·취소 주문은 세션과 무관하게 KIS 주문 거래소 코드를 쓴다", () => {
  assert.equal(overseasOrderExchangeForRoute("NAS", "daytime-order"), "NASD");
  assert.equal(overseasOrderExchangeForRoute("NYS", "daytime-order"), "NYSE");
  assert.equal(overseasOrderExchangeForRoute("AMS", "daytime-order"), "AMEX");
  assert.equal(overseasOrderExchangeForRoute("BAQ", "daytime-order"), "NASD");
  assert.equal(overseasOrderExchangeForRoute("BAY", "daytime-order"), "NYSE");
  assert.equal(overseasOrderExchangeForRoute("BAA", "daytime-order"), "AMEX");
  assert.equal(overseasOrderExchangeForRoute("NAS", "order"), "NASD");
  assert.equal(overseasOrderExchangeForRoute("NYS", "order-resv"), "NYSE");
  assert.equal(overseasOrderExchangeForRoute("AMS", "order"), "AMEX");
});
