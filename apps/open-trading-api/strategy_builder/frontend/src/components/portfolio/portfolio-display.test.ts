import "@/test-support/network-isolation";
import { projectionCostReason } from "./projection-state";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import { periodPercentage, portfolioDirectionClass, portfolioPurchaseAmount } from "./portfolio-display";
import { NativeCashValue } from "./NativeCashValue";
import { nativeCashDisplay, nativeMetricDisplay } from "./native-display";
import { decodePortfolioPage } from "@/lib/api/portfolio-contract";
import { PortfolioAccountTable } from "./PortfolioAccountTable";
import { stableAccountLabels } from "./native-display";

test("N13 U2 방향색은 상승·하락·보합만 분류하고 비수치는 무색이다", () => {
  assert.equal(portfolioDirectionClass(1), "ds-up");
  assert.equal(portfolioDirectionClass(-0.01), "ds-down");
  assert.equal(portfolioDirectionClass(0), "ds-flat");
  assert.equal(portfolioDirectionClass(-0), "ds-flat");
  assert.equal(portfolioDirectionClass(null), "");
  assert.equal(portfolioDirectionClass(undefined), "");
  assert.equal(portfolioDirectionClass(Number.NaN), "");
  assert.equal(portfolioDirectionClass(Number.POSITIVE_INFINITY), "");
  assert.equal(portfolioDirectionClass(Number.NEGATIVE_INFINITY), "");
});

test("N13 U2-보강 매입가액은 수량×평균매입가이며 원값 부재는 표시하지 않는다", () => {
  assert.equal(portfolioPurchaseAmount(10, 70_000), 700_000);
  assert.equal(portfolioPurchaseAmount(2, 200), 400);
  assert.equal(portfolioPurchaseAmount(0, 70_000), null);
  assert.equal(portfolioPurchaseAmount(2, null), null);
  assert.equal(portfolioPurchaseAmount(2, undefined), null);
  assert.equal(portfolioPurchaseAmount(Number.NaN, 100), null);
  assert.equal(portfolioPurchaseAmount(2, Number.POSITIVE_INFINITY), null);
});

test("OPS-5 통화별 현금 성공·미조회 조합은 확인된 0과 실패를 구분한다", () => {
  const actual = (amount: string, basis: string) => ({ amount, status: "available" as const, basis });
  const missing = (basis: string) => ({ amount: null, status: "partial" as const, basis });
  const cases = [
    { krw: actual("0", "toss_krw_buying_power"), usd: missing("toss_usd_buying_power"), expected: ["0원", "미조회"] },
    { krw: missing("toss_krw_buying_power"), usd: missing("toss_usd_buying_power"), expected: ["미조회", "미조회"] },
    { krw: actual("250", "toss_krw_buying_power"), usd: actual("12.5", "toss_usd_buying_power"), expected: ["250원", "12.50 USD"] },
  ];
  for (const { krw, usd, expected } of cases) {
    const gatewayPayload = JSON.parse(readFileSync(new URL("../../../../../../../tests/fixtures/n13-stage3/page-v3.json", import.meta.url), "utf8"));
    for (const totals of [gatewayPayload.native_currency_totals, gatewayPayload.valuations[0].native_currency_totals]) {
      totals[0].cash_amount = { ...totals[0].cash_amount, ...krw };
      totals[1].cash_amount = { ...totals[1].cash_amount, ...usd };
    }
    const page = decodePortfolioPage(gatewayPayload);
    const cash = page.valuations[0].native_currency_totals ?? [];
    assert.equal(cash.length, 2);
    const displays = cash.map((total) => nativeCashDisplay(total.cash_amount, total.currency));
    assert.deepEqual(displays.map((display) => display.value), expected);
    assert.deepEqual(displays.map((display) => display.partial), expected.map((value) => value === "미조회"));
    for (const display of displays.filter((item) => item.partial)) assert.match(display.reason, /현금 미조회/);
    const markup = cash.map((total) => renderToStaticMarkup(createElement(NativeCashValue, {
      cash: total.cash_amount, currency: total.currency,
    })));
    assert.deepEqual(markup.map((row) => row.replace(/<[^>]+>/g, "")), expected);
    for (const row of markup.filter((_, index) => expected[index] === "미조회")) assert.match(row, /title="[^"]*현금 미조회/);
  }
});

test("PORTFOLIO-TABLE SSR keeps broker rows and shows NAV with the same snapshot's native values", () => {
  const page = decodePortfolioPage(JSON.parse(readFileSync(new URL("../../../../../../../tests/fixtures/n13-stage3/page-v3.json", import.meta.url), "utf8")));
  const valuations = ["kis", "kiwoom", "ls", "toss"].map((broker, index) => ({
    ...page.valuations[0], broker, broker_label: broker, account_ref: `fixture_${broker}`,
    nav_krw: 1234567 + index, status: index === 3 ? "partial" : "complete",
    native_currency_totals: page.valuations[0].native_currency_totals!.map(total => ({
      ...total,
      purchase_amount: { ...total.purchase_amount, amount: total.currency === "KRW" ? "234567" : "1234.56" },
      evaluation_amount: { ...total.evaluation_amount, amount: total.currency === "KRW" ? "345678" : "2345.67" },
      cash_amount: { ...total.cash_amount,
        amount: index === 3 && total.currency === "USD" ? null : "0",
        status: index === 3 && total.currency === "USD" ? "partial" as const : "available" as const,
        basis: index === 3 ? `toss_${total.currency.toLowerCase()}_buying_power` : "kiwoom_krw_d2",
      },
    })),
  }));
  const html = renderToStaticMarkup(createElement(PortfolioAccountTable, { valuations, accountLabels: stableAccountLabels(valuations), asOf: "2026-10-20T15:32:00Z" }));
  const text = (value: string) => value.replace(/<[^>]+>/g, "");
  const rows = [...html.matchAll(/<tr>(.*?)<\/tr>/g)].map(match => [...match[1].matchAll(/<(?:th|td)\b[^>]*>(.*?)<\/(?:th|td)>/g)].map(cell => text(cell[1])));
  assert.equal((html.match(/<table\b/g) ?? []).length, 1);
  assert.deepEqual(rows[0], ["증권사", "총자산(원화 환산)", "국내 매입가액", "국내 평가금액", "국내 예수금", "해외 매입가액", "해외 평가금액", "해외 예수금", "상태"]);
  assert.equal(rows.length, 5);
  assert.ok(rows.every(row => row.length === 9));
  assert.deepEqual(rows.slice(1).map(row => row[1]), ["1,234,567원", "1,234,568원", "1,234,569원", "1,234,570원 · 일부 미조회"]);
  assert.deepEqual(rows[1].slice(2, 8), ["234,567원", "345,678원", "0원", "1,234.56 USD", "2,345.67 USD", "0.00 USD"]);
  assert.deepEqual(rows.slice(1).map(row => row[7]), ["0.00 USD", "0.00 USD", "0.00 USD", "미조회"]);
  assert.equal(rows[1][8], "1종목 · 조회 완료");
  assert.equal(rows[4][8], "1종목 · 해외 잔고 미조회");
  assert.match(html, /title="D\+2 예수금"/);
  assert.match(html, /title="USD 현금 미조회"/);
  assert.match(html, /잔고 기준 2026-10-21 00:32 KST/);
  assert.match(html, /class="ds-table-scroll"[^>]*tabindex="0"/);
  assert.doesNotMatch(html, /재평가|KRW\)/);
});

// PF-01: the row total and its detail columns come from one snapshot, so total = evaluation + cash.
test("SW-P5 PF-01 account total equals the same row's evaluation plus cash", () => {
  const metric = (amount: string) => ({ amount, status: "available" as const, as_of: "2026-10-20T06:30:00Z", basis: "fixture" });
  const totals = [{ currency: "KRW" as const, purchase_amount: metric("900"), display_purchase_amount: metric("900"), evaluation_amount: metric("700"), gross_profit_loss: metric("-200"), gross_return_pct: { value_pct: "-22.2", status: "available" as const, as_of: null, basis: "fixture" }, cash_amount: metric("300"), projected_liquidation_cost: { amount: null, status: "unavailable" as const, as_of: null, basis: "fixture" }, projected_after_cost_return_pct: { value_pct: null, status: "unavailable" as const, as_of: null, basis: "fixture" } },
    { currency: "USD" as const, purchase_amount: metric("0"), display_purchase_amount: metric("0"), evaluation_amount: metric("0"), gross_profit_loss: metric("0"), gross_return_pct: { value_pct: null, status: "unavailable" as const, as_of: null, basis: "fixture" }, cash_amount: metric("0"), projected_liquidation_cost: { amount: null, status: "unavailable" as const, as_of: null, basis: "fixture" }, projected_after_cost_return_pct: { value_pct: null, status: "unavailable" as const, as_of: null, basis: "fixture" } }];
  const valuations = [{ broker: "kiwoom", broker_label: "키움", account_ref: "fixture_k", nav_krw: 1000, status: "complete", holding_count: 1, return_adjustment: "unavailable", native_currency_totals: totals }];
  const html = renderToStaticMarkup(createElement(PortfolioAccountTable, { valuations, accountLabels: new Map() }));
  const row = [...html.matchAll(/<tr>(.*?)<\/tr>/g)][1][1];
  const cells = [...row.matchAll(/<(?:th|td)\b[^>]*>(.*?)<\/(?:th|td)>/g)].map(cell => Number(cell[1].replace(/<[^>]+>/g, "").replace(/[^0-9.-]/g, "")));
  assert.equal(cells[1], cells[3] + cells[4]);
});

test("PORTFOLIO-TABLE SSR retains separate same-broker accounts and missing values", () => {
  const valuations = [1, 2].map(index => ({ broker: "kis", broker_label: "한국투자", account_ref: `fixture_${index}`,
    nav_krw: index === 1 ? 1000 : null, status: index === 1 ? "complete" : "partial", holding_count: index,
    return_adjustment: "unavailable",
  }));
  const html = renderToStaticMarkup(createElement(PortfolioAccountTable, { valuations, accountLabels: stableAccountLabels(valuations) }));
  const rows = [...html.matchAll(/<tr>(.*?)<\/tr>/g)].map(row => row[1].replace(/<[^>]+>/g, ""));
  assert.equal(rows.length, 6); // header + two KIS accounts + three unqueried brokers
  assert.match(rows[1], /^한국투자증권 · 계좌 11,000원/);
  assert.match(rows[2], /^한국투자증권 · 계좌 2미조회/);
  assert.match(rows[2], /2종목 · 일부 미조회$/);
  assert.match(rows[3], /^키움증권미조회.*미조회$/);
  assert.doesNotMatch(html, /fixture_|>—</);
});


test("PROJECTION-FIX-F1 budget exhaustion uses the existing unconfirmed reason", () => {
  assert.equal(projectionCostReason("time_budget_exhausted"), "계산 시간 초과");
});

test("SW-INT2 N8: a period short of history reads 기간 미달, not —", () => {
  assert.equal(periodPercentage(null, 1.25), "기간 미달");
  assert.equal(periodPercentage(null, null), "—");
  assert.equal(periodPercentage(0, 1.25), "0.00%");
});

test("SW-INT2 원장 38: unknown account counts are not shown as 0/0", async () => {
  const { performanceSummaryLabel } = await import("./native-display");
  const label = performanceSummaryLabel({ performance_state: { reason: "pending" } } as unknown as Parameters<typeof performanceSummaryLabel>[0]);
  assert.equal(label, "수익률 기록 · 기록 대기");
  const counted = performanceSummaryLabel({ performance_state: { reason: "partial", complete_accounts: 1, expected_accounts: 2 } } as unknown as Parameters<typeof performanceSummaryLabel>[0]);
  assert.equal(counted, "수익률 기록 1/2계좌 · 일부 계좌 기록 미완료");
});

test("DEGATE partial valuation names the missing holding count", () => {
 assert.deepEqual(nativeMetricDisplay({amount:"256", status:"partial", missing_count:1}, "KRW"), {value:"256원 · 미확인 1", partial:true});
 assert.deepEqual(nativeMetricDisplay({amount:null, status:"partial", missing_count:1}, "KRW"), {value:"미확인 1", partial:true});
});

test("DEGATE monetary fields are validated independently of the schema label", () => {
 const page = JSON.parse(readFileSync(new URL("../../../../../../../tests/fixtures/n13-stage3/page-v3.json", import.meta.url), "utf8"));
 page.schema_version = 99;
 assert.equal(decodePortfolioPage(page).holdings[0].current_price, page.holdings[0].current_price);
 page.native_currency_totals[0].evaluation_amount.amount = "not-money";
 assert.throws(() => decodePortfolioPage(page));
});
