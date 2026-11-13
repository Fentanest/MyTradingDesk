/**
 * 호가 잔량 막대 폭 — 표시된 사다리의 최대 잔량 대비 백분율.
 *
 * 고정 상수(`depthScale`) 기준을 상대 기준으로 바꾼 변경의 회귀 시험이다.
 * 고정 기준에서는 종목에 따라 20행이 전부 100% 이거나 전부 실오라기였다.
 */
import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { test } from "node:test";
import {
  deriveOrderbookStrength,
  formatOrderbookSpread,
  ladderBarWidth,
  ladderPeakQty,
  ladderSpread,
} from "./orderbook";
import type { DeskLevel } from "../types";

const level = (px: number, qty: number): DeskLevel => ({ px, qty });

test("표시된 최대 잔량이 기준이 된다 — 100/250/500/1,000 → 10/25/50/100%", () => {
  const asks = [level(1_000, 100), level(999, 250)];
  const bids = [level(998, 500), level(997, 1_000)];
  const peak = ladderPeakQty(asks, bids);
  assert.equal(peak, 1_000);
  assert.equal(ladderBarWidth(100, peak), "10%");
  assert.equal(ladderBarWidth(250, peak), "25%");
  assert.equal(ladderBarWidth(500, peak), "50%");
  assert.equal(ladderBarWidth(1_000, peak), "100%");
});

test("최대값은 매도·매수 양쪽을 통틀어 잡는다", () => {
  // 매수 쪽에만 큰 물량이 있으면 매도 막대가 전부 짧아야 한다 —
  // 한쪽만 보면 매도 사다리가 혼자 100% 로 붙어 분포가 거짓이 된다.
  assert.equal(ladderPeakQty([level(10, 40)], [level(9, 400)]), 400);
  assert.equal(ladderBarWidth(40, 400), "10%");
});

test("잔량 0 은 0% — 호출부가 막대를 렌더하지 않는다", () => {
  // CSS `min-width: 2px` 가 0 을 2px 로 부풀리면 '없음'과 '아주 적음'이
  // 같아 보인다. 그래서 0 행은 요소 자체를 그리지 않는다.
  assert.equal(ladderBarWidth(0, 1_000), "0%");
});

test("사다리가 전부 0 이어도 나눗셈이 깨지지 않는다", () => {
  const peak = ladderPeakQty([level(10, 0)], [level(9, 0)]);
  assert.equal(peak, 1);
  assert.equal(ladderBarWidth(0, peak), "0%");
});

test("기준을 넘는 잔량은 100% 로 자른다", () => {
  assert.equal(ladderBarWidth(5_000, 1_000), "100%");
});

test("빈 사다리에서도 기준은 1 이다", () => {
  assert.equal(ladderPeakQty([], []), 1);
});

test("스프레드는 미수신/locked/crossed/정상 네 상태를 보존해 렌더한다", () => {
  const price = (value: number) => `${value.toFixed(2)}원`;
  const cases = [
    { name: "미수신", asks: [], bids: [level(100, 1)], spread: null, rendered: "―" },
    { name: "locked", asks: [level(100, 1)], bids: [level(100, 1)], spread: 0, rendered: "0.00원" },
    { name: "crossed", asks: [level(99, 1)], bids: [level(100, 1)], spread: -1, rendered: "-1.00원" },
    { name: "정상", asks: [level(101, 1)], bids: [level(100, 1)], spread: 1, rendered: "1.00원" },
  ] as const;
  for (const fixture of cases) {
    const spread = ladderSpread([...fixture.asks], [...fixture.bids]);
    assert.equal(spread, fixture.spread, fixture.name);
    assert.equal(formatOrderbookSpread(spread, price), fixture.rendered, fixture.name);
  }
});

test("strength does not replace an absent sell denominator with one share", () => {
  assert.equal(deriveOrderbookStrength(200, 0), null);
  assert.equal(deriveOrderbookStrength(0, 100), 0);
  assert.equal(deriveOrderbookStrength(200, 100), 200);
});
