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
    assert.equal(r.foreign_value + r.institution_value + otherInvestorValue(r), r.net_value);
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
