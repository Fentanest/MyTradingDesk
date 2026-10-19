import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import ts from "typescript";
import { NativeCashValue } from "./NativeCashValue";
import { PortfolioAccountTable } from "./PortfolioAccountTable";
import { portfolioProjectionScope } from "./portfolio-revaluation-scheduler";
import type { PortfolioPageData, PortfolioTWRPoint } from "@/lib/api/portfolio";
import type { PortfolioProjection } from "@/lib/api/pricing";
import { decodePortfolioPage } from "@/lib/api/portfolio-contract";
import { formatKstTimestamp } from "@/lib/markets/shared/desk-format";
import { performanceRecordLabel, performanceSummaryLabel, nativeTotalCoverageLabel, decimalMoney, decimalPercent, decimalDirection, portfolioStateLabel, publicPerformanceLabel } from "./native-display";

// Execute actual Panel functions/effect/JSX with synthetic responses, following
// p8-f1-status.test.tsx. No browser, network or additional React renderer.
const source = ts.createSourceFile("PortfolioPanel.tsx", readFileSync(new URL("./PortfolioPanel.tsx", import.meta.url), "utf8"), ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
function find(predicate: (node: ts.Node) => boolean): ts.Node {
  let found: ts.Node | undefined;
  const visit = (node: ts.Node) => {
    if (found) return;
    if (predicate(node)) found = node;
    else ts.forEachChild(node, visit);
  };
  visit(source);
  assert.ok(found, "actual Panel source must exist");
  return found;
}
function execute<T>(code: string, deps: Record<string, unknown> = {}): T {
  const js = ts.transpileModule(code, { compilerOptions: {
    target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.React,
  } }).outputText;
  return new Function("React", ...Object.keys(deps), js)(React, ...Object.values(deps)) as T;
}
const functions = ["twrChartPoints", "defaultTwrAccount", "TwrChart"].map(name => find(node => ts.isFunctionDeclaration(node) && node.name?.text === name).getText(source)).join("\n");
const defaultAccount = execute<(data: PortfolioPageData) => string>(`${functions}; return defaultTwrAccount;`);
const Chart = execute<React.ComponentType<{ points: PortfolioTWRPoint[] }>>(`${functions}; return TwrChart;`, { portfolioStateLabel });
function fixture(): PortfolioPageData {
  return decodePortfolioPage(JSON.parse(readFileSync(new URL("../../../../../../../tests/fixtures/n13-stage3/page-v3.json", import.meta.url), "utf8")));
}
const point = (value: number | null): PortfolioTWRPoint => ({ date: "2026-10-18", cumulative_return_pct: value, daily_return_pct: null, status: "complete", adjusted: false, reason: "" });
function page(values: (number | null)[][]): PortfolioPageData {
  const data = fixture();
  data.valuations = values.map((_, index) => ({ ...data.valuations[0], account_ref: `fixture_${index}` }));
  data.twr = values.map((points, index) => ({ broker: "kis", account_ref: `fixture_${index}`, points: points.map(point) }));
  return data;
}
function refresh(cached: PortfolioPageData) {
  let selected = "";
  let data: PortfolioPageData | null = null;
  let deliverFresh!: (value: PortfolioPageData) => void;
  const fresh = new Promise<PortfolioPageData>(resolve => { deliverFresh = resolve; });
  const userSelectedAccount = { current: false };
  const setSelectedAccount = (update: string | ((current: string) => string)) => { selected = typeof update === "function" ? update(selected) : update; };
  const effect = find(node => ts.isCallExpression(node) && node.expression.getText(source) === "useEffect" && node.getText(source).includes("const cached = await getPortfolioSnapshots"));
  execute(effect.getText(source), {
    useEffect: (callback: () => unknown) => callback(), AbortController,
    getPortfolioSnapshots: async () => cached, getPortfolioOverview: () => fresh,
    setPageBusy() {}, setError: (message: string) => { assert.equal(message, ""); },
    setData: (value: PortfolioPageData) => { data = value; },
    setSelectedAccount, userSelectedAccount, defaultTwrAccount: defaultAccount,
    portfolioErrorMessage: String,
  });
  const select = find(node => ts.isJsxElement(node) && node.openingElement.tagName.getText(source) === "select" && node.openingElement.attributes.getText(source).includes('aria-label="TWR 계좌"')) as ts.JsxElement;
  const attr = select.openingElement.attributes.properties.find(node => ts.isJsxAttribute(node) && node.name.getText(source) === "onChange") as ts.JsxAttribute;
  const handler = (attr.initializer as ts.JsxExpression).expression!;
  const choose = execute<(event: { target: { value: string } }) => void>(`return ${handler.getText(source)};`, { userSelectedAccount, setSelectedAccount });
  return { selected: () => selected, data: () => data, deliverFresh, choose: (value: string) => choose({ target: { value } }) };
}
const tick = () => new Promise<void>(resolve => setImmediate(resolve));

function renderNativeCards(data: PortfolioPageData, response: PortfolioProjection | null = null) {
  const scope = portfolioProjectionScope({
    holding_generation: data.holding_generation ?? "", venue_axis: "UN",
    axis_states: [{ market: "us", axis: "regular" }],
  });
  const declarations = ["acceptedBatch", "nativeValuation", "nativeTotals", "nativeValuations"].map(name =>
    `const ${find(node => ts.isVariableDeclaration(node) && node.name.getText(source) === name).getText(source)};`).join("\n");
  const section = find(node => ts.isJsxElement(node) && node.openingElement.attributes.getText(source).includes('aria-label="통화별 전체 보유 합계"'));
  return renderToStaticMarkup(execute<React.ReactElement>(`${declarations}\nreturn ${section.getText(source)};`, {
    data, projectionBatch: response ? { response, scope } : null,
    projectionInput: { scope }, styles: {}, afterCostEnabled: false,
    decimalMoney, decimalPercent, decimalDirection, NativeCashValue, nativeTotalCoverageLabel, formatKstTimestamp,
  }));
}

test("PORTFOLIO-T1 raw two points with only one finite point cannot win default or draw a chart", () => {
  const data = page([[0, null], [0, 1]]);
  assert.equal(defaultAccount(data), "fixture_1");
  assert.equal(defaultAccount(page([[0, Number.NaN], [0, Number.POSITIVE_INFINITY], [0, 2]])), "fixture_2");
  assert.match(renderToStaticMarkup(React.createElement(Chart, { points: data.twr[0].points })), /portfolio-twr-empty/);
  assert.match(renderToStaticMarkup(React.createElement(Chart, { points: data.twr[1].points })), /portfolio-twr-chart/);
});

test("PORTFOLIO-T1 fresh eligible account replaces automatic cached fallback", async () => {
  const run = refresh(page([[0, null], []]));
  await tick();
  assert.equal(run.selected(), "fixture_0");
  const fresh = page([[0, null], [0, 3]]);
  run.deliverFresh(fresh);
  await tick();
  assert.equal(run.data(), fresh);
  assert.equal(run.selected(), "fixture_1");
});

test("PORTFOLIO-T1 user selection between cached and fresh responses is preserved", async () => {
  const run = refresh(page([[0, 1], [], []]));
  await tick();
  run.choose("fixture_2");
  assert.equal(run.selected(), "fixture_2");
  run.deliverFresh(page([[0, 1], [0, 3]]));
  await tick();
  assert.equal(run.selected(), "fixture_2"); // includes currently absent user choice
});

test("PORTFOLIO-T1 no TWR account shows selected valuation and safe currency reasons", () => {
  const data = page([[0, 1], []]);
  data.twr = data.twr.slice(0, 1);
  data.valuations[1].status = "partial";
  data.valuations[1].native_currency_totals![1].cash_amount = { amount: null, status: "partial", as_of: null, basis: "RAW_WARNING_PRIVATE" };
  const declarations = ["activeTWR", "twrValuation"].map(name => `const ${find(node => ts.isVariableDeclaration(node) && node.name.getText(source) === name).getText(source)};`).join("\n");
  const chart = find(node => ts.isJsxSelfClosingElement(node) && node.tagName.getText(source) === "TwrChart");
  const render = () => renderToStaticMarkup(execute<React.ReactElement>(`${functions}\n${declarations}\nreturn ${chart.getText(source)};`, { data, selectedAccount: "fixture_1", portfolioStateLabel }));
  assert.match(render(), /일부 미반영.*USD 평가 확인 · 현금 미조회/);
  assert.doesNotMatch(render(), /RAW_WARNING_PRIVATE|선택 계좌 평가 자료 없음/);
  data.valuations[1].status = "RAW_WARNING_PRIVATE";
  assert.match(render(), /근거 확인 중/);
  assert.doesNotMatch(render(), /RAW_WARNING_PRIVATE/);
});

test("PORTFOLIO-T1 snapshot closure date and single overview title survive SSR", () => {
  const data = fixture();
  data.as_of = "2026-10-19T01:00:00Z";
  data.performance_state = { ...data.performance_state!, logical_date: "2026-10-18", reason: "market_closed" };
  const section = find(node => ts.isJsxElement(node) && node.openingElement.tagName.getText(source) === "section" && node.getText(source).includes('<h1 style='));
  const html = renderToStaticMarkup(execute<React.ReactElement>(`return ${section.getText(source)};`, { data, error: "", formatKstTimestamp, performanceSummaryLabel }));
  assert.match(html, /수익률 기준일 10\/18\(휴장\) 기록/);
  assert.doesNotMatch(html, /양 시장 휴장/);
  assert.match(html, /<h1[^>]*>전체 계좌 잔고·수익률<\/h1>/);
  assert.equal((html.match(/<h1/g) ?? []).length, 1);
  assert.equal(performanceRecordLabel("both_markets_closed", "2026-10-18"), "수익률 기준일 10/18(휴장) 기록");
  assert.equal(performanceRecordLabel("market_closed"), "수익률 기준일 미확인(휴장) 기록");
});

test("TWR-T4 page curve and frozen contributors stay together, with short periods and unadjusted warning", () => {
  const data = fixture();
  data.aggregate_performance = {
    performance: { schema_version: 2, as_of_date: "2026-10-19", status: "available_unadjusted", curve: [{ date: "2026-10-18", cumulative_return_pct: 0 }, { date: "2026-10-19", cumulative_return_pct: 10 }], period_returns_pct: { one_day: 10, one_month: null, ytd: null, all: 10 } },
    included_accounts: [{ broker: "kis", account_ref: "safe_fixture" }], expected_accounts: 4,
  };
  assert.deepEqual(decodePortfolioPage(structuredClone(data)).aggregate_performance, data.aggregate_performance);
  const malformed = structuredClone(data);
  (malformed.aggregate_performance!.performance as unknown as Record<string, unknown>).nav_krw = 100;
  assert.throws(() => decodePortfolioPage(malformed));
  const declarations = ["aggregate", "displayedPerformance", "performanceBusy", "performanceFailed"].map(name => `const ${find(node => ts.isVariableDeclaration(node) && node.name.getText(source) === name).getText(source)};`).join("\n");
  const functions = ["relativePercentage", "PublicReturnChart"].map(name => find(node => ts.isFunctionDeclaration(node) && node.name?.text === name).getText(source)).join("\n");
  const section = find(node => ts.isJsxElement(node) && node.openingElement.tagName.getText(source) === "section" && node.openingElement.attributes.getText(source).includes('aria-label="공개 상대성과"'));
  const html = renderToStaticMarkup(execute<React.ReactElement>(`${functions}\n${declarations}\nreturn ${section.getText(source)};`, {
    data, publicPerformance: { ...data.aggregate_performance.performance, curve: [{ date: "1999-01-01", cumulative_return_pct: 999 }] }, publicBusy: true, publicFailed: true,
    labelsRef: { current: new Map([["safe_fixture", "한투 · 계좌 1"]]) }, publicPerformanceLabel,
  }));
  assert.match(html, /한투 · 계좌 1 \(1\/4\)/);
  assert.match(html, /구간 시작일: 2026-10-18/);
  assert.match(html, /2026-10-19 동결 등록 계좌/);
  assert.match(html, /1개월 <strong>구간 부족/);
  assert.match(html, /연초 이후 <strong>구간 부족/);
  assert.match(html, /미조정\(입출금 미반영\)/);
  assert.match(html, /미조정 성과는 입출금으로 왜곡될 수 있습니다/);
  assert.match(html, /portfolio-public-return-chart/);
  assert.doesNotMatch(html, /1999-01-01|safe_fixture|수익률 조회 실패|불러오는 중/);
});


test("TWR-T1B latest record uses aggregate contributors while capture warnings take precedence", () => {
  const data = fixture();
  data.aggregate_performance = {
    performance: { schema_version: 2, as_of_date: "2026-10-16", status: "available", curve: [{ date: "2026-10-15", cumulative_return_pct: 0 }, { date: "2026-10-16", cumulative_return_pct: 1 }], period_returns_pct: data.period_returns_pct },
    included_accounts: [{ broker: "kiwoom", account_ref: "private_1" }, { broker: "toss", account_ref: "private_2" }], expected_accounts: 4,
  };
  const section = find(node => ts.isJsxElement(node) && node.openingElement.tagName.getText(source) === "section" && node.getText(source).includes('<h1 style='));
  const render = () => renderToStaticMarkup(execute<React.ReactElement>(`return ${section.getText(source)};`, { data, error: "", formatKstTimestamp, performanceSummaryLabel }));
  for (const reason of ["market_closed", "both_markets_closed", "complete", "write_error", "coverage_unverified", "partial", "pending"]) {
    data.performance_state = { ...data.performance_state!, logical_date: "2026-10-18", complete_accounts: 0, expected_accounts: 4, reason };
    const html = render();
    if (["market_closed", "both_markets_closed", "complete"].includes(reason)) {
      assert.match(html, /최근 수익률 기록 10\/16 · 2\/4계좌/);
      assert.doesNotMatch(html, /수익률 기록 0\/4/);
      assert.equal(html.includes("10/18은 기록 없는 날"), reason !== "complete");
    } else {
      assert.match(html, /수익률 기록 0\/4계좌/);
      assert.ok(html.includes(performanceRecordLabel(reason)));
      assert.doesNotMatch(html, /최근 수익률 기록/);
    }
    assert.doesNotMatch(html, /양 시장 휴장|private_/);
  }
  data.performance_state!.reason = "market_closed";
  data.aggregate_performance.performance.curve = [];
  assert.match(render(), /수익률 기록 0\/4계좌 · 수익률 기준일 10\/18\(휴장\) 기록/);
  delete data.aggregate_performance;
  assert.match(render(), /수익률 기록 0\/4계좌 · 수익률 기준일 10\/18\(휴장\) 기록/);
  assert.equal(portfolioStateLabel("market_closed"), "기준일 휴장 · 기록 없음");
});

test("TWR-T1B currency cards explain withheld totals with only affected broker names", () => {
  const data = fixture();
  const total = structuredClone(data.native_currency_totals![1]);
  data.native_currency_totals = [total];
  const render = () => renderNativeCards(data);
  data.valuations = [];
  assert.doesNotMatch(render(), /합계 미확정/);
  for (const status of ["partial", "unavailable"] as const) {
    for (const field of ["purchase_amount", "evaluation_amount", "gross_profit_loss"] as const) total[field] = { ...total[field], amount: null, status };
    assert.match(render(), /합계 미확정 — 잔고 조회 근거 미확인/);
    const account = (broker: string, label: string) => ({ ...fixture().valuations[0], broker, broker_label: label, account_ref: `private_${broker}`, native_currency_totals: [structuredClone(total)] });
    data.valuations = [account("kis", "한국투자증권")];
    assert.match(render(), /합계 미확정 — 해외 잔고 미조회: 한국투자증권/);
    data.valuations.push(account("ls", "LS증권"), account("kis", "한국투자증권"), { ...account("toss", "토스"), native_currency_totals: fixture().native_currency_totals });
    const html = render();
    assert.match(html, /합계 미확정 — 해외 잔고 미조회: 한국투자증권·LS증권/);
    assert.doesNotMatch(html, /private_|한국투자증권·LS증권·한국투자증권|미조회:.*토스/);
    assert.match(html, /<dt>매입가액<\/dt><dd>—<\/dd>/);
    assert.match(html, /<dt>평가액<\/dt><dd[^>]*>—<\/dd>/);
    assert.match(html, /<dt>평가손익<\/dt><dd[^>]*>—<\/dd>/);
    data.valuations = [];
  }
  total.currency = "KRW";
  data.valuations = [{ ...fixture().valuations[0], broker_label: "키움증권", native_currency_totals: [total] }];
  assert.match(render(), /합계 미확정 — 국내 잔고 미조회: 키움증권/);
});

test("TWR-T1B-F1 accepted projection totals and reasons use the same response", () => {
  const data = fixture();
  const available = structuredClone(data.native_currency_totals![1]);
  const partial = structuredClone(available);
  for (const field of ["purchase_amount", "evaluation_amount", "gross_profit_loss"] as const) {
    partial[field] = { ...partial[field], amount: null, status: "partial" };
  }
  const account = (broker: string, broker_label: string, total: typeof available) => ({
    ...data.valuations[0], broker, broker_label, account_ref: `private_${broker}`,
    status: total === partial ? "partial" : "complete", native_currency_totals: [total],
  });
  data.valuations = [account("kis", "한국투자증권", partial), account("toss", "토스", available)];
  data.native_currency_totals = [{ ...partial, cash_amount: { ...available.cash_amount, amount: "777" } }];
  const response: PortfolioProjection = {
    calculated_at: data.as_of, projection_as_of: data.as_of, pricing_revision: "fixture-f1",
    holding_generation: data.holding_generation, projections: [], native_currency_totals: [partial],
    account_valuations: [
      { account_ref: "private_kis", broker: "kis", native_currency_totals: [available] },
      { account_ref: "private_toss", broker: "toss", native_currency_totals: [partial] },
    ],
  };
  const html = renderNativeCards(data, response);
  assert.match(html, /합계 미확정 — 해외 잔고 미조회: 토스/);
  assert.doesNotMatch(html, /미조회:.*한국투자|777 USD|private_/);
  assert.match(html, /<dt>평가액<\/dt><dd[^>]*>—<\/dd>/);
  const table = renderToStaticMarkup(React.createElement(PortfolioAccountTable, {
    valuations: data.valuations, projectedValuations: response.account_valuations, accountLabels: new Map(),
  }));
  const rows = [...table.matchAll(/<tr>(.*?)<\/tr>/g)].map(row => row[1].replace(/<[^>]+>/g, ""));
  assert.match(rows.find(row => row.startsWith("한국투자"))!, /재평가 확인$/);
  assert.match(rows.find(row => row.startsWith("토스"))!, /재평가 일부 미확인$/);
});
