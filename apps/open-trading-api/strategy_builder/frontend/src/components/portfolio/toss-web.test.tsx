import "@/test-support/network-isolation";
import test from "node:test";
import assert from "node:assert/strict";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { PortfolioTossWeb, PortfolioTossWebSummary } from "./TossWebAssets";
import { webRealized, webStateLabel, webTotal, webTimestamp, type TossWebDisplay } from "@/lib/api/toss-web";
const data: TossWebDisplay = {
 source: "토스 웹", status: "partial", expires_at: "2026-10-20T01:00:00Z", expiring: true,
 bonds: { status: "timeout", as_of: "2026-10-19T12:00:00Z", data: { evaluatedAmount: { krw: 140000, usd: 100 }, items: [{ productCode: "BOND-FIX", productName: "합성 국채", maturityDate: "2030-01-01", quantity: 2, type: "BOND", evaluatedAmount: { krw: 140000, usd: 100 }, profitLossAmount: { krw: 1400, usd: 1 } }] } },
 realized: { status: "ok", as_of: "2026-10-19T12:00:00Z", data: { month: "2026-10", total: { krw: 1400, usd: 1 }, items: [{ baseDate: "2026-10-03", productCode: "STOCK-FIX", productName: "합성 주식", symbol: "FIX", quantity: 1, profitLossAmount: { krw: 1400, usd: 1 }, commission: { krw: 14, usd: 0.01 }, tax: { krw: 0, usd: 0 } }] } },
};
test("Toss display values keep missing distinct from zero", () => {
 assert.equal(webTotal(1000, null), null);
 assert.equal(webRealized(null, "usd").realized, null);
 assert.equal(webRealized(data, "usd").realized, 1);
 assert.equal(webRealized(data, "krw").realized, 1400);
});

test("Nullable USD stays unqueried", () => {
 const summary: TossWebDisplay = { ...data, expires_at: undefined,
  bonds: { ...data.bonds, data: { evaluatedAmount: { krw: 140000, usd: null } } },
  realized: { ...data.realized, status: "timeout", data: { month: "2026-10", total: { krw: 1400, usd: null } } },
 };
 assert.equal(webRealized(summary, "usd").realized, null);
 assert.equal(webTimestamp("2026-10-19T23:59:00Z"), "2026-10-20 08:59:00 KST");
});

test("Portfolio official totals include existing native cash before bond enrichment", () => {
 const metric = (amount: string) => ({ amount, status: "available" as const, as_of: "2026-10-19T12:00:00Z", basis: "fixture" });
 const valuations = [{ broker: "toss", account_ref: "fixture-ref", native_currency_totals: [
  { currency: "USD", evaluation_amount: metric("1000"), cash_amount: metric("250") },
  { currency: "KRW", evaluation_amount: metric("10000"), cash_amount: metric("5000") },
 ] }] as unknown as React.ComponentProps<typeof PortfolioTossWeb>["valuations"];
 const html = renderToStaticMarkup(<PortfolioTossWeb valuations={valuations} />);
 assert.match(html, /15,000원 \/ 1,250.00 USD/);
 assert.doesNotMatch(html, /총자산\(현금·채권 포함\)/);
});

// PF-04/PF-13/PF-14: the portfolio shows amounts, states and times only — no operator login, token or script path.
test("SW-P5 portfolio Toss summary has no operator procedure and uses the portfolio units", () => {
 const summary: TossWebDisplay = { ...data, bonds: { ...data.bonds, data: { evaluatedAmount: { krw: 140000, usd: 100 } } }, realized: { ...data.realized, data: { month: "2026-10", total: { krw: 1400, usd: null } } } };
 const html = renderToStaticMarkup(<PortfolioTossWebSummary data={summary} officialKRW={150000} officialUSD={1000} officialAsOf="2026-10-19T12:00:00Z" />);
 assert.doesNotMatch(html, /운영자|토큰|scripts\/|게이트웨이|재생성|상세 조회|좁은 화면|NAV|TWR|<form|<input|<button/);
 assert.match(html, /공식 총평가\(현금 포함\)<\/dt><dd[^>]*>150,000원 \/ 1,000.00 USD/);
 assert.match(html, /USD 총자산\(현금·채권 포함\) · 마지막 채권 값<\/dt><dd[^>]*>1,100.00 USD/);
 assert.match(html, /이번 달 실현손익\(전 시장\) 2026-10<\/dt><dd[^>]*>1,400원 \/ 미조회/);
 assert.match(html, /2026-10-19 21:00:00 KST · 조회 지연/);
 assert.match(html, /24시간 미만/);
 const missing = renderToStaticMarkup(<PortfolioTossWebSummary data={null} />);
 assert.match(missing, /토스 웹 로그인 필요/);
 assert.match(missing, /채권 평가 합계<\/dt><dd[^>]*>미조회/);
});

// Astra r2 B3: handling notes from the shared toss-web labels never reach the portfolio.
test("SW-P5-F3 B3 portfolio Toss summary shows short states for internal statuses", () => {
 for (const status of ["session_file_error", "invalid_session", "blocked", "format_error", "redirect_blocked", "operator_token_unconfigured"]) {
  const html = renderToStaticMarkup(<PortfolioTossWebSummary data={{ ...data, status }} />);
  assert.match(html, /role="status">조회 실패</);
  assert.doesNotMatch(html, /세션 파일|session|403|429|웹 보강|형식|차단/);
 }
 assert.match(renderToStaticMarkup(<PortfolioTossWebSummary data={{ ...data, status: "ok" }} />), /role="status">조회 완료</);
 assert.match(renderToStaticMarkup(<PortfolioTossWebSummary data={null} />), /role="status">토스 웹 로그인 필요</);
});

// The shared state table (single source for portfolio and desk) carries no HTTP code, session file, operator or handling note.
test("SW-P5-F3 toss-web state table is short user states only", () => {
 const codes = ["ok", "not_queried", "web_session_missing", "web_session_expired", "invalid_session", "session_file_error", "operator_auth_required", "operator_token_unconfigured", "blocked", "rate_limited", "timeout", "server_error", "network_error", "format_error", "account_mismatch", "account_unverified", "inconsistent_data", "pagination_error", "partial", "previous_month", "request_blocked", "redirect_blocked", "http_error", "new_code"];
 for (const code of codes) assert.doesNotMatch(webStateLabel(code), /\d{3}|세션|운영자|토큰|형식|보강|재확인|차단|허용|주소|서버|파일|:/, code);
 assert.equal(webStateLabel("timeout"), "조회 지연");
 assert.equal(webStateLabel("web_session_missing"), "토스 웹 로그인 필요");
});
