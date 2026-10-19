import test from "node:test";
import assert from "node:assert/strict";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { TossWebAssets } from "./TossWebAssets";
import { webRealized, webTotal, type TossWebDisplay } from "@/lib/api/toss-web";
const data: TossWebDisplay = {
 source: "토스 웹", status: "partial", expires_at: "2026-10-20T01:00:00Z", expiring: true,
 bonds: { status: "timeout", as_of: "2026-10-19T12:00:00Z", data: { evaluatedAmount: { krw: 140000, usd: 100 }, items: [{ productCode: "BOND-FIX", productName: "합성 국채", maturityDate: "2030-01-01", quantity: 2, type: "BOND", evaluatedAmount: { krw: 140000, usd: 100 }, profitLossAmount: { krw: 1400, usd: 1 } }] } },
 realized: { status: "ok", as_of: "2026-10-19T12:00:00Z", data: { month: "2026-10", total: { krw: 1400, usd: 1 }, items: [{ baseDate: "2026-10-03", productCode: "STOCK-FIX", productName: "합성 주식", symbol: "FIX", quantity: 1, profitLossAmount: { krw: 1400, usd: 1 }, commission: { krw: 14, usd: 0.01 }, tax: { krw: 0, usd: 0 } }] } },
};
test("Toss display keeps last value, currency, source, as-of and missing distinct from zero", () => {
 const html = renderToStaticMarkup(<TossWebAssets data={data} stockUSD={1000} stockKRW={0} />);
 for (const text of ["마지막 값", "토스 웹", "2026-10-19 21:00:00 KST", "1,100 USD", "24시간 미만", "2030-01-01", "수수료", "세금", "응답 시간 초과"]) assert.ok(html.includes(text), text);
 assert.doesNotMatch(html, /2주|주문가능|BOND-FIX/);
 const missing = renderToStaticMarkup(<TossWebAssets data={null} stockUSD={1000} />);
 assert.match(missing, /채권·실현손익: 토스 웹 로그인 필요/);
 assert.match(missing, /기간 합계: 미조회/);
 assert.equal(webTotal(1000, null), null);
 assert.equal(webRealized(null, "usd").realized, null);
 assert.equal(webRealized(data, "usd").realized, 1);
 assert.equal(webRealized(data, "krw").realized, 1400);
});
