import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import { portfolioDirectionClass, portfolioPurchaseAmount } from "./portfolio-display";
import { NativeCashValue } from "./NativeCashValue";
import { nativeCashDisplay } from "./native-display";
import { decodePortfolioPage } from "@/lib/api/portfolio-contract";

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
