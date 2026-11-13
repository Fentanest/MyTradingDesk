import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import type { LsRealtimeQuote, SessionQuoteMarket } from "@/lib/api/market";
import { buildLsPriceData, krSnapshotDisplayRate } from "./kr-quotes";

function quote(overrides: Partial<LsRealtimeQuote> = {}): LsRealtimeQuote {
  return {
    code: "005930",
    market: "kospi",
    price: 70_000,
    change: 700,
    change_pct: 1,
    trade_volume: 10,
    acc_volume: 1_000,
    open: 69_500,
    high: 70_100,
    low: 69_000,
    session: "본장",
    recv_ts: 1,
    present: true,
    ...overrides,
  };
}

function marketOf(
  item: Partial<LsRealtimeQuote>,
  fallback: SessionQuoteMarket,
) {
  return buildLsPriceData(quote(item), fallback)?.data.market;
}

test("LS 피드 범위를 신 데스크 시세 세션으로 보존한다", () => {
  assert.equal(marketOf({ feed_mode: "krx" }, "UN"), "J");
  assert.equal(marketOf({ feed_mode: "nxt" }, "J"), "NX");
  assert.equal(marketOf({ feed_mode: "unified" }, "NX"), "UN");
  assert.equal(marketOf({ feed_mode: "unified" }, "UN"), "UN");
});

test("구 LS 프레임의 세션 라벨도 J로 강제하지 않는다", () => {
  assert.equal(marketOf({ session: "프리장" }, "J"), "NX");
  assert.equal(marketOf({ session: "애프터장" }, "J"), "NX");
  assert.equal(marketOf({ session: "본장" }, "NX"), "NX");
});

test("반올림 등락률로 역산하지 않고 LS 절대 등락금액을 보존한다", () => {
  const built = buildLsPriceData(
    quote({
      code: "000660",
      price: 2_522_000,
      change: 140_000,
      change_pct: 5.88,
    }),
    "UN",
  );

  assert.equal(built?.data.change, 140_000);
  assert.equal(built?.data.previous_close, 2_382_000);
});

test("등락률 방향에 맞춰 절대 등락금액 부호를 정규화한다", () => {
  const built = buildLsPriceData(
    quote({
      price: 403_000,
      change: 1_500,
      change_pct: -0.37,
    }),
    "J",
  );

  assert.equal(built?.data.change, -1_500);
  assert.equal(built?.data.previous_close, 404_500);
});


test("P8 UI-007: 비율 없는 snapshot은 같은 가격의 등락률을 지우지 않고 다른 가격과 섞지 않는다", () => {
  assert.equal(krSnapshotDisplayRate({ price: 78600, changeRate: null }, { price: 78600, rate: -6.4 }), -6.4);
  assert.equal(krSnapshotDisplayRate({ price: 78500, changeRate: null }, { price: 78600, rate: -6.4 }), null);
  assert.equal(krSnapshotDisplayRate({ price: 78500, changeRate: -6.5 }, { price: 78600, rate: -6.4 }), -6.5);
});
