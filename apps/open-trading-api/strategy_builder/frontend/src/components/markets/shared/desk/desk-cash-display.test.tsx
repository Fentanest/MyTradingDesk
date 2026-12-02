import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import { DeskAccountPanel, DeskTossWebSummary } from "./DeskAccountPanel";
import { unavailableTossWeb, webStateLabel } from "@/lib/api/toss-web";
import type { DeskAccount, MarketPresentation } from "./types";

const presentation = { price: (amount: number) => `${amount.toLocaleString("ko-KR")}원` } as MarketPresentation;
const base: DeskAccount = {
  id: "fixture", broker: "토스", label: "토스", mode: "모의", accountNo: "***",
  cash: 0, cashLabel: "주문가능 현금", cashState: "actual", totalEvalStatus: "complete",
  buyAmount: 100, evalAmount: 150, totalEval: 150, unrealized: 50, unrealizedRate: 50, realized: 0,
};

test("W#51 계좌 카드에서 양수, 실제 0원, 미조회와 부분 총액을 구별한다", () => {
  const positive = renderToStaticMarkup(createElement(DeskAccountPanel, {
    presentation,
    account: { ...base, cash: 125_000 },
    holdings: [],
  }));
  assert.match(positive, /주문가능 현금<\/span><span[^>]*>125,000원<\/span>/);

  const actual = renderToStaticMarkup(createElement(DeskAccountPanel, { presentation, account: base, holdings: [] }));
  assert.match(actual, /주문가능 현금<\/span><span[^>]*>0원<\/span>/);
  assert.match(actual, /총 평가<\/span>/);

  const missing = renderToStaticMarkup(createElement(DeskAccountPanel, {
    presentation,
    account: { ...base, cash: null, cashState: "unavailable", cashReason: "KRW buying power request failed", totalEvalStatus: "partial" },
    holdings: [],
  }));
  assert.match(missing, /title="현금 미조회"/);
  assert.match(missing, /주문가능 현금<\/span><span[^>]*>— · 일부 미조회<\/span>/);
  assert.match(missing, /총 평가 · 일부 미조회/);
  assert.doesNotMatch(missing, /주문가능 현금<\/span><span[^>]*>0원<\/span>/);
});

test("TOSS-DESK-1 토스 계좌에만 금액·조회 상태만 표시한다", () => {
  const render = (id: "us" | "kr", broker: string) => renderToStaticMarkup(createElement(DeskAccountPanel, {
    presentation: { ...presentation, id }, account: { ...base, broker }, holdings: [],
  }));
  // TOSSWEB supplements both desks; official totals still exclude the separate
  // web bonds, and realized P&L now has an explicit monthly web source.
  const notes = ["토스 채권·실현손익", "이번 달 실현손익(전 시장)"];
  for (const html of [render("us", "토스증권"), render("us", "토스"), render("kr", "토스증권")]) {
    for (const note of notes) assert.ok(html.includes(note), note);
    assert.match(html, /채권 평가 합계: 미조회/);
    assert.match(html, /이번 달 실현손익\(전 시장\): 미조회/);
    assert.doesNotMatch(html, /운영자|토큰|scripts\/|NAV\/TWR|type="password"/);
    assert.doesNotMatch(html, /채권·실현손익 미포함\(토스 공식 API 한계\)/);
  }
  const otherBroker = render("us", "한국투자증권");
  for (const note of notes) assert.ok(!otherBroker.includes(note), note);
});


test("F3 P5: summary retains zero, last values and KST time without operator controls", () => {
  const data = unavailableTossWeb("network_error");
  data.bonds = { status: "network_error", as_of: "2026-10-20T15:30:00Z", data: { evaluatedAmount: { krw: 1000, usd: 0 } } };
  const html = renderToStaticMarkup(createElement(DeskTossWebSummary, { data, officialUSD: 100 }));
  assert.match(html, /마지막 값/); assert.match(html, /0 USD/);
  assert.match(html, /100 USD/); assert.match(html, /2026-10-21 00:30:00 KST/);
  assert.doesNotMatch(html, /운영자|토큰|scripts\/|NAV\/TWR|<input|<form/);
  const empty = renderToStaticMarkup(createElement(DeskTossWebSummary, { data: unavailableTossWeb("operator_auth_required") }));
  assert.ok(empty.includes(webStateLabel("operator_auth_required"))); assert.match(empty, /채권 평가 합계: 미조회/);
  assert.doesNotMatch(empty, /0 USD|<input|<form/);
});
