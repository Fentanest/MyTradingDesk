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

test("TOSS-DESK-1 토스 계좌에만 공식 값과 웹 채권·실현손익 보강 경계를 알린다", () => {
  const render = (id: "us" | "kr", broker: string) => renderToStaticMarkup(createElement(DeskAccountPanel, {
    presentation: { ...presentation, id }, account: { ...base, broker }, holdings: [],
  }));
  // TOSSWEB supplements both desks; official totals still exclude the separate
  // web bonds, and realized P&L now has an explicit monthly web source.
  const notes = ["공식 총평가(현금 포함)", "토스 웹 · 채권·실현손익", "이번 달 실현손익(전 시장)", "NAV/TWR에는 미반영"];
  for (const html of [render("us", "토스증권"), render("us", "토스"), render("kr", "토스증권")]) {
    for (const note of notes) assert.ok(html.includes(note), note);
    assert.match(html, /채권 평가 합계: 미조회/);
    assert.match(html, /기간 합계: 미조회/);
    assert.doesNotMatch(html, /채권·실현손익 미포함\(토스 공식 API 한계\)/);
  }
  const otherBroker = render("us", "한국투자증권");
  for (const note of notes) assert.ok(!otherBroker.includes(note), note);
});
