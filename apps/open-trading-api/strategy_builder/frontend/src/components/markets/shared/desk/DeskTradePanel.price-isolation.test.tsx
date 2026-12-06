import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { parseOrderPrice } from "./DeskOrderNumberInput";
import {
  orderInstrumentKey,
  resetOrderStateForInstrument,
  scopedOrderState,
} from "./DeskTradePanel";

type StoredState = Parameters<typeof resetOrderStateForInstrument>[0];

const UN_000660 = orderInstrumentKey("kr", "000660", undefined, "UN");
const J_000660 = orderInstrumentKey("kr", "000660", undefined, "J");
const UN_009150 = orderInstrumentKey("kr", "009150", undefined, "UN");

/** 전환 직전(000660·통합) 프레임의 저장 상태 — 이전 가격·조회·확인 상태가 모두 살아 있다. */
function previousFrame(): StoredState {
  return {
    instrumentKey: UN_000660,
    orderCapabilityKey: "cap-000660",
    orderCapability: { stock_code: "000660" } as never,
    panelVenue: { fingerprint: "old", venue: "SOR" },
    venueManual: true,
    venueInvalid: false,
    confirmation: { title: "신규 주문 확인", name: "SK하이닉스", code: "000660", side: "BUY", quantity: 1, price: 1190000, amount: 1190000 } as never,
    skipConfirmation: true,
    side: "SELL",
    priceType: "market",
    quantity: "7",
    price: "1190000",
    dryRun: true,
    confirmLive: true,
    lsVenue: "KRX",
    submitting: false,
    actionBusy: null,
    message: "이전 안내",
    error: "이전 오류",
    buyable: { amount: 10_000_000, quantity: 8 },
    buyableKey: "buyable-000660",
    buyableDisplay: { key: "display-000660", value: { amount: 10_000_000, quantity: 8 } },
    buyableLoading: true,
    buyableError: "이전 조회 실패",
    buyableErrorKey: "display-000660",
    buyableRetry: 3,
    referenceRetry: 2,
    quantityTouched: true,
    orderInputTouched: true,
    clockMs: 1_700_000_000_000,
    usReference: { key: "ref", daytimeSupported: true, holiday: false, note: null },
    usCapability: { key: "cap", value: null, error: null },
  } as unknown as StoredState;
}

test("주문 대상 키는 시장·종목·거래소·세션을 모두 구분한다", () => {
  assert.equal(orderInstrumentKey("kr", "000660", undefined, "UN"), UN_000660);
  assert.notEqual(UN_000660, J_000660, "같은 종목이라도 세션이 다르면 다른 주문 대상");
  assert.notEqual(UN_000660, UN_009150, "종목이 다르면 다른 주문 대상");
  assert.notEqual(
    orderInstrumentKey("us", "AAPL", "NAS", "regular"),
    orderInstrumentKey("us", "AAPL", "NYS", "regular"),
    "거래소가 다르면 다른 주문 대상",
  );
  assert.equal(
    orderInstrumentKey("us", "AAPL", undefined, "regular"),
    orderInstrumentKey("us", "AAPL", "", "regular"),
    "거래소 미지정과 빈 문자열은 같은 문맥",
  );
});

test("종목 전환 초기화는 이전 가격을 절대 복사하지 않고 환경 설정만 유지한다", () => {
  const next = resetOrderStateForInstrument(previousFrame(), UN_009150);
  assert.equal(next.instrumentKey, UN_009150);
  assert.equal(next.price, "", "이전 종목 가격(1190000)은 새 종목의 정답이 아니다");
  assert.equal(parseOrderPrice(next.price, "kr"), 0);
  // 종목·세션 종속 입력·조회·확인 상태는 전부 초기화.
  assert.equal(next.side, "BUY");
  assert.equal(next.priceType, "limit");
  assert.equal(next.quantity, "1");
  assert.equal(next.quantityTouched, false);
  assert.equal(next.orderInputTouched, false);
  assert.equal(next.confirmation, null);
  assert.equal(next.skipConfirmation, false);
  assert.equal(next.buyable, null);
  assert.equal(next.buyableKey, undefined);
  assert.equal(next.buyableDisplay, undefined);
  assert.equal(next.buyableLoading, false);
  assert.equal(next.buyableError, null);
  assert.equal(next.buyableErrorKey, undefined);
  assert.equal(next.panelVenue, null);
  assert.equal(next.error, null);
  assert.equal(next.message, null);
  assert.equal(next.usReference, null);
  assert.equal(next.usCapability, null);
  assert.equal(next.orderCapability, null);
  assert.equal(next.orderCapabilityKey, undefined);
  // 사용자 환경 설정은 유지.
  assert.equal(next.dryRun, true);
  assert.equal(next.confirmLive, true);
  assert.equal(next.lsVenue, "KRX");
  assert.equal(next.venueManual, true);
  assert.equal(next.venueInvalid, false);
  assert.equal(next.clockMs, 1_700_000_000_000);
});

test("전환 첫 렌더 프레임부터 가격은 빈칸이고 이전 정책은 쓰이지 않는다", () => {
  // effect 정리 전 첫 렌더: 저장 상태는 아직 000660 이지만 현재 대상은 009150.
  const state = scopedOrderState(previousFrame(), UN_009150, "cap-009150");
  assert.equal(state.instrumentKey, UN_009150);
  assert.equal(state.price, "", "첫 렌더 프레임부터 이전 종목 가격이 남으면 안 된다");
  assert.equal(state.orderCapability, null, "이전 종목 capability 는 렌더에서 제외");
  const effectivePrice = parseOrderPrice(state.price, "kr");
  assert.equal(effectivePrice, 0, "가격이 없으면 매수 가능 조회·미리보기·제출 가격은 0");
  assert.ok(!(effectivePrice > 0), "매수 가능 조회 조건(buyablePrice > 0)을 만족하지 않는다");

  // 세션·거래소만 바뀐 경우에도 같은 불변식이 적용된다.
  for (const key of [
    orderInstrumentKey("kr", "000660", undefined, "J"),
    orderInstrumentKey("us", "AAPL", "NYS", "regular"),
    orderInstrumentKey("us", "AAPL", "NAS", "after"),
  ]) {
    const switched = scopedOrderState(previousFrame(), key, "cap-new");
    assert.equal(switched.price, "", `${key} 전환 첫 프레임`);
    assert.equal(switched.instrumentKey, key);
  }

  // 이미 현재 대상이면 저장값과 현재 capability 키의 정책은 그대로 쓴다.
  const current = scopedOrderState(previousFrame(), UN_000660, "cap-000660");
  assert.equal(current.price, "1190000");
  assert.deepEqual(current.orderCapability, { stock_code: "000660" });
});
