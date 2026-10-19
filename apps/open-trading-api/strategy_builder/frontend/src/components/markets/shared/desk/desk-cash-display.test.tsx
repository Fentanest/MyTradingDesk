import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import { DeskAccountPanel } from "./DeskAccountPanel";
import type { DeskAccount, MarketPresentation } from "./types";

const presentation = { price: (amount: number) => `${amount.toLocaleString("ko-KR")}원` } as MarketPresentation;
const base: DeskAccount = {
  id: "fixture", broker: "토스", label: "토스", mode: "모의", accountNo: "***",
  cash: 0, cashLabel: "주문가능 현금", cashState: "actual", totalEvalStatus: "complete",
  buyAmount: 100, evalAmount: 150, totalEval: 150, unrealized: 50, unrealizedRate: 50, realized: 0,
};

test("OPS-5 계좌 카드에서 조회 실패와 실제 0원을 구별하고 부분 총액을 알린다", () => {
  const actual = renderToStaticMarkup(createElement(DeskAccountPanel, { presentation, account: base, holdings: [] }));
  assert.match(actual, /주문가능 현금<\/span><span[^>]*>0원<\/span>/);
  assert.match(actual, /총 평가<\/span>/);

  const missing = renderToStaticMarkup(createElement(DeskAccountPanel, {
    presentation,
    account: { ...base, cash: null, cashState: "unavailable", cashReason: "KRW buying power request failed", totalEvalStatus: "partial" },
    holdings: [],
  }));
  assert.match(missing, /주문가능 현금 조회 실패|KRW buying power request failed/);
  assert.match(missing, /주문가능 현금<\/span><span[^>]*>미조회<\/span>/);
  assert.match(missing, /총 평가 · 일부 미조회/);
  assert.doesNotMatch(missing, /주문가능 현금<\/span><span[^>]*>0원<\/span>/);
});

test("TOSS-DESK-1 미장 토스 계좌에만 공식 API 표시 한계를 알린다", () => {
  const note = "채권·실현손익 미포함(토스 공식 API 한계)";
  const render = (id: "us" | "kr", broker: string) => renderToStaticMarkup(createElement(DeskAccountPanel, {
    presentation: { ...presentation, id }, account: { ...base, broker }, holdings: [],
  }));
  assert.ok(render("us", "토스증권").includes(note));
  assert.ok(render("us", "토스").includes(note));
  assert.ok(!render("us", "한국투자증권").includes(note));
  assert.ok(!render("kr", "토스증권").includes(note));
});
