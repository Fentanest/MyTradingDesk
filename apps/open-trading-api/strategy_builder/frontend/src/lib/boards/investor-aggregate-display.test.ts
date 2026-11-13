import "@/test-support/network-isolation";
import test from "node:test";
import assert from "node:assert/strict";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  aggregate0441Metric,
  aggregate0441Net,
  otherInvestorValue,
} from "../../app/markets/investor-aggregates/investor-aggregate-display";
import { MarketNetBuyCard } from "../../app/markets/investor-aggregates/market-net-buy-card";

// 10/21 01:04 운영 GET(코스피·수량·순매수상위) 원값 — 화면에 「외국인 -5.7, 기관계 +0.2 → 순매수량 +6.9」로 보였던 행.
const hyundaiGf = { foreign_value: -57000, institution_value: 2000, other_value: 124000, national_local_value: 0, net_value: 69000 };
const onTide = { foreign_value: -85000, institution_value: 0, other_value: 153000, national_local_value: 0, net_value: 68000 };

test("INV-01: the row total is foreign + institution + other corp/org, shown as its own column", () => {
  for (const r of [hyundaiGf, onTide]) {
    assert.notEqual(r.foreign_value + r.institution_value, r.net_value, "fixture is the reported mismatch");
    assert.equal(r.foreign_value + r.institution_value + (otherInvestorValue(r) ?? Number.NaN), r.net_value);
  }
  assert.equal(otherInvestorValue({ other_value: 18000, national_local_value: 5000 }), 23000);
});

test("INV-03: institution top tables follow the amount view and never relabel quantities as amounts", () => {
  const row = { net_qty: 236000, net_amount: 7_481_000_000 };
  assert.equal(aggregate0441Metric({ metric: "amount" }), "amount");
  assert.equal(aggregate0441Net(row, "amount"), 7_481_000_000);
  assert.equal(aggregate0441Net(row, "qty"), 236000);
  // 구버전 응답(metric 없음·net_amount 없음)은 수량으로 두고, 금액 값이 없으면 null(「—」).
  assert.equal(aggregate0441Metric({}), "qty");
  assert.equal(aggregate0441Net({ net_qty: 1 }, "amount"), null);
});

test("INV-05/08: net-buy card titles the chosen scope and keeps institution details in their own group", () => {
  const html = renderToStaticMarkup(createElement(MarketNetBuyCard, {
    scope: "코스피200",
    data: { scope: "KOSPI200", basisDate: "20261020", stats: [
      { label: "개인", amountEok: 6884 },
      { label: "기관계", amountEok: -10068 },
      { label: "금융투자", amountEok: -2919, sub: true },
    ] },
  }));
  assert.match(html, /코스피200 투자자별 순매수/);
  assert.doesNotMatch(html, /시장 전체 순매수|실데이터/);
  const group = html.indexOf('aria-label="기관계 세부"');
  assert.ok(group > html.indexOf(">기관계<"), "details group must follow the main grid");
  assert.ok(html.indexOf("금융투자") > group, "sub item rendered outside its group");
});

// SW-P16-F3: 0441 매도 쪽만 실패(rows:null) — 화면 전체가 「Cannot read properties of null」로 멈췄다.
test("one failed 0441 table does not take down the other", async () => {
  const { aggregate0441TableRows } = await import("../../app/markets/investor-aggregates/investor-aggregate-display");
  const section = { available: true };
  const buy = { available: true, rows: [{ code: "316140" }] };
  assert.deepEqual(aggregate0441TableRows(section, buy), [{ code: "316140" }]);
  assert.equal(aggregate0441TableRows(section, { available: false, rows: [] }), "failed");
  // 구버전 게이트웨이: 표 상태 없이 rows 만 null.
  assert.equal(aggregate0441TableRows(section, { rows: null }), "failed");
  assert.equal(aggregate0441TableRows(null, buy), null, "no response yet is not a failure");
  // 결측 금액은 0 이 아니라 null(「—」).
  assert.equal(otherInvestorValue({ other_value: null, national_local_value: 0 }), null);
  assert.equal(aggregate0441Net({ net_qty: 236000, net_amount: null }, "amount"), null);
});
