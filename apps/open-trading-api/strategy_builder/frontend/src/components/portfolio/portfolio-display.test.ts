import { projectionCostReason } from "./projection-state";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import { portfolioDirectionClass, portfolioPurchaseAmount } from "./portfolio-display";
import { NativeCashValue } from "./NativeCashValue";
import { nativeCashDisplay } from "./native-display";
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
    { krw: actual("0", "toss_krw_buying_power"), usd: missing("toss_usd_buying_power"), expected: ["0 KRW", "미조회"] },
    { krw: missing("toss_krw_buying_power"), usd: missing("toss_usd_buying_power"), expected: ["미조회", "미조회"] },
    { krw: actual("250", "toss_krw_buying_power"), usd: actual("12.5", "toss_usd_buying_power"), expected: ["250 KRW", "12.5 USD"] },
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
    for (const display of displays.filter((item) => item.partial)) assert.match(display.reason, /조회 실패/);
    const markup = cash.map((total) => renderToStaticMarkup(createElement(NativeCashValue, {
      cash: total.cash_amount, currency: total.currency,
    })));
    assert.deepEqual(markup.map((row) => row.replace(/<[^>]+>/g, "")), expected);
    for (const row of markup.filter((_, index) => expected[index] === "미조회")) assert.match(row, /title="[^"]*조회 실패/);
  }
});

test("PORTFOLIO-TABLE SSR keeps broker rows, snapshot NAV and projected native values", () => {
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
  const projectedValuations = [{ account_ref: valuations[0].account_ref, broker: "kis",
    native_currency_totals: valuations[0].native_currency_totals.map(total => ({
      ...total, evaluation_amount: { ...total.evaluation_amount, amount: "987654.32" },
    })),
  }];
  const html = renderToStaticMarkup(createElement(PortfolioAccountTable, { valuations, projectedValuations, accountLabels: stableAccountLabels(valuations) }));
  const text = (value: string) => value.replace(/<[^>]+>/g, "");
  const rows = [...html.matchAll(/<tr>(.*?)<\/tr>/g)].map(match => [...match[1].matchAll(/<(?:th|td)\b[^>]*>(.*?)<\/(?:th|td)>/g)].map(cell => text(cell[1])));
  assert.equal((html.match(/<table\b/g) ?? []).length, 1);
  assert.deepEqual(rows[0], ["증권사", "총자산원화 환산 · 현금 포함", "국내 매입가액 (KRW)", "국내 평가금액 (KRW)", "국내 예수금 (KRW)", "해외 매입가액 (USD)", "해외 평가금액 (USD)", "해외 예수금 (USD)", "상태"]);
  assert.equal(rows.length, 5);
  assert.ok(rows.every(row => row.length === 9));
  assert.deepEqual(rows.slice(1).map(row => row[1]), ["1,234,567원", "1,234,568원", "1,234,569원", "1,234,570원 · 일부 미조회"]);
  assert.deepEqual(rows[1].slice(2, 8), ["234,567 KRW", "987,654.32 KRW", "0 KRW", "1,234.56 USD", "987,654.32 USD", "0 USD"]);
  assert.deepEqual(rows[2].slice(2, 8), ["234,567 KRW", "345,678 KRW", "0 KRW", "1,234.56 USD", "2,345.67 USD", "0 USD"]);
  assert.deepEqual(rows.slice(1).map(row => row[7]), ["0 USD", "0 USD", "0 USD", "미조회"]);
  assert.match(rows[1][8], /1종목 · 재평가 확인/);
  assert.match(rows[4][8], /1종목 · 일부 미반영/);
  assert.match(html, /title="D\+2 예수금"/);
  assert.match(html, /title="USD 현금 미조회[^"]*조회 실패"/);
  assert.equal((html.match(/총자산 =/g) ?? []).length, 1);
  assert.equal((html.match(/토스 예수금 =/g) ?? []).length, 1);
  assert.match(html, /class="ds-table-scroll"[^>]*tabindex="0"[^>]*max-width:100%/);
  assert.equal((html.match(/position:sticky;left:0/g) ?? []).length, 5);
});

test("PORTFOLIO-TABLE SSR retains separate same-broker accounts and missing values", () => {
  const valuations = [1, 2].map(index => ({ broker: "kis", broker_label: "한국투자", account_ref: `fixture_${index}`,
    nav_krw: index === 1 ? 1000 : null, status: index === 1 ? "complete" : "partial", holding_count: index,
    return_adjustment: "unavailable",
  }));
  const html = renderToStaticMarkup(createElement(PortfolioAccountTable, { valuations, accountLabels: stableAccountLabels(valuations) }));
  const rows = [...html.matchAll(/<tr>(.*?)<\/tr>/g)].map(row => row[1].replace(/<[^>]+>/g, ""));
  assert.equal(rows.length, 6); // header + two KIS accounts + three unqueried brokers
  assert.match(rows[1], /^한국투자 · 계좌 11,000원/);
  assert.match(rows[2], /^한국투자 · 계좌 2— · 일부 미조회/);
  assert.match(rows[2], /2종목 · 일부 미반영$/);
  assert.match(rows[3], /^키움—.*미조회$/);
  assert.match(html, /<td class="ds-t-right">—<\/td>/);
  assert.match(html, />미조회<\/span>/);
  assert.doesNotMatch(html, /fixture_/);
});


test("PROJECTION-FIX-F1 budget exhaustion uses the existing unconfirmed reason", () => {
  assert.equal(projectionCostReason("time_budget_exhausted"), "계산 시간 초과로 미확정");
});
