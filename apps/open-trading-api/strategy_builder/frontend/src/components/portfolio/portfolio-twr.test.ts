import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import ts from "typescript";
import { NativeCashValue } from "./NativeCashValue";
import { PortfolioRevaluationScheduler, portfolioProjectionScope } from "./portfolio-revaluation-scheduler";
import type { PortfolioPageData, PortfolioPublicPerformance, PortfolioTWRPoint } from "@/lib/api/portfolio";
import { PortfolioProjectionStale, type PortfolioProjection } from "@/lib/api/pricing";
import { PortfolioTossWebSummary } from "./TossWebAssets";
import { unavailableTossWeb } from "@/lib/api/toss-web";
import { decodePortfolioPage, unavailableNative } from "@/lib/api/portfolio-contract";
import { formatKstTimestamp } from "@/lib/markets/shared/desk-format";
import * as nativeDisplay from "./native-display";
import { captureSummaryLabel, performanceRecordLabel, performanceSummaryLabel, nativeTotalCoverageLabel, decimalMoney, decimalPercent, decimalDirection, decimalSubtract, nativeMetricDisplay, portfolioStateLabel, publicPerformanceLabel } from "./native-display";
import { projectionCostDisplay, projectionCostReason, projectionKey, projectionPriceLabel } from "./projection-state";
import { periodPercentage } from "./portfolio-display";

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
const fn = (name: string) => find(node => ts.isFunctionDeclaration(node) && node.name?.text === name).getText(source);
const declaration = (name: string) => `const ${find(node => ts.isVariableDeclaration(node) && node.name.getText(source) === name).getText(source)};`;
const effect = (text: string) => find(node => ts.isCallExpression(node) && node.expression.getText(source) === "useEffect" && node.getText(source).includes(text)).getText(source);
const constants = { RETRY_MS: 30_000, REFRESH_MIN_MS: 60_000, REFRESH_MAX_MS: 600_000 };
const functions = ["finitePoints", "twrChartPoints", "defaultTwrAccount", "ReturnCurve", "ReturnFact", "TwrChart", "relativePercentage", "PublicReturnChart"].map(fn).join("\n");
const keepLast = source.text.includes("function keepLastPerformance") ? execute<(previous: PortfolioPageData | null, fresh: PortfolioPageData) => PortfolioPageData>(`${fn("keepLastPerformance")}; return keepLastPerformance;`) : (_: unknown, fresh: PortfolioPageData) => fresh;
const defaultAccount = execute<(data: PortfolioPageData) => string>(`${functions}; return defaultTwrAccount;`);
const applyPage = source.text.includes("function applyPortfolioPage") ? execute<unknown>(`${["finitePoints", "twrChartPoints", "defaultTwrAccount", "autoTwrAccount", "keepLastPerformance", "applyPortfolioPage"].map(fn).join("\n")}; return applyPortfolioPage;`) : undefined;
const Chart = execute<React.ComponentType<{ points: PortfolioTWRPoint[]; readFailed?: boolean }>>(`${functions}; return TwrChart;`);
function fixture(): PortfolioPageData {
  return decodePortfolioPage(JSON.parse(readFileSync(new URL("../../../../../../../tests/fixtures/n13-stage3/page-v3.json", import.meta.url), "utf8")));
}
const point = (value: number | null, date = "2026-10-18"): PortfolioTWRPoint => ({ date, cumulative_return_pct: value, daily_return_pct: null, status: "complete", adjusted: false, reason: "" });
function page(values: (number | null)[][]): PortfolioPageData {
  const data = fixture();
  data.valuations = values.map((_, index) => ({ ...data.valuations[0], account_ref: `fixture_${index}` }));
  data.twr = values.map((points, index) => ({ broker: "kis", account_ref: `fixture_${index}`, points: points.map(value => point(value)) }));
  return data;
}
const regressionCases: { name: string; run: () => void | Promise<void> }[] = [];
const regression = (name: string, run: () => void | Promise<void>) => { regressionCases.push({ name, run }); };
const tick = () => new Promise<void>(resolve => setImmediate(resolve));

/** Runs the actual page/performance load effect with fake reads and a manual timer. */
function load(reads: { snapshots: () => Promise<PortfolioPageData>; overview: () => Promise<PortfolioPageData>; performance?: () => Promise<PortfolioPublicPerformance> }) {
  const state = { data: null as PortfolioPageData | null, error: "", busy: true, selected: "", publicPerformance: null as PortfolioPublicPerformance | null, publicFailed: false, publicBusy: true, timers: [] as { delay: number; callback: () => void }[], cleanup: undefined as (() => void) | undefined };
  const setSelectedAccount = (update: string | ((current: string) => string)) => { state.selected = typeof update === "function" ? update(state.selected) : update; };
  const pageOrder = { current: { issued: 0, applied: 0 } };
  const shownPage = { current: null };
  const userSelectedAccount = { current: "" };
  const deps = {
    useEffect: (callback: () => () => void) => { state.cleanup = callback(); }, AbortController, ...constants, reloadSequence: 0, pageOrder,
    getPortfolioSnapshots: reads.snapshots, getPortfolioOverview: reads.overview,
    getPortfolioPublicPerformance: reads.performance ?? (async () => ({ schema_version: 2, as_of_date: "", status: "no_data", curve: [], period_returns_pct: { one_day: null, one_month: null, ytd: null, all: null } })),
    setPageBusy: (value: boolean) => { state.busy = value; }, setError: (message: string) => { state.error = message; },
    setData: (value: PortfolioPageData | ((previous: PortfolioPageData | null) => PortfolioPageData)) => { state.data = typeof value === "function" ? value(state.data) : value; },
    keepLastPerformance: keepLast, applyPortfolioPage: applyPage, shownPage, userSelectedAccount,
    setPublicPerformance: (value: PortfolioPublicPerformance) => { state.publicPerformance = value; },
    setPublicFailed: (value: boolean) => { state.publicFailed = value; }, setPublicBusy: (value: boolean) => { state.publicBusy = value; },
    setTimeout: (callback: () => void, delay: number) => { state.timers.push({ delay, callback }); return state.timers.length; }, clearTimeout() {},
    setSelectedAccount, defaultTwrAccount: defaultAccount, portfolioErrorMessage: (cause: unknown) => cause instanceof Error ? cause.message : "failed",
  };
  execute(effect("const cached = await getPortfolioSnapshots"), deps);
  const onChange = find(node => ts.isJsxAttribute(node) && node.name.getText(source) === "onChange" && node.getText(source).includes("setSelectedAccount")) as ts.JsxAttribute;
  const selectAccount = execute<(event: { target: { value: string } }) => void>(`return ${((onChange.initializer as ts.JsxExpression).expression!).getText(source)};`, deps);
  const fireDelay = (delay: number) => { const due = state.timers.filter(timer => timer.delay === delay); assert.ok(due.length, `timer ${delay}`); state.timers = state.timers.filter(timer => timer.delay !== delay); due.forEach(timer => timer.callback()); };
  return { state, deps, selectAccount: (value: string) => selectAccount({ target: { value } }), fire: () => state.timers.shift()!.callback(), fireDelay };
}

test("PORTFOLIO-T1 raw two points with only one finite point cannot win default or draw a chart", () => {
  const data = page([[0, null], [0, 1]]);
  assert.equal(defaultAccount(data), "fixture_1");
  assert.equal(defaultAccount(page([[0, Number.NaN], [0, Number.POSITIVE_INFINITY], [0, 2]])), "fixture_2");
  assert.match(renderToStaticMarkup(React.createElement(Chart, { points: data.twr[0].points })), /portfolio-twr-empty/);
  assert.match(renderToStaticMarkup(React.createElement(Chart, { points: data.twr[1].points })), /portfolio-twr-chart/);
});

test("PORTFOLIO-T1 automatically selects the fresh curve missing from the zero-point cache", async () => {
  let deliverFresh!: (value: PortfolioPageData) => void;
  const run = load({ snapshots: async () => page([[], []]), overview: () => new Promise(resolve => { deliverFresh = resolve; }) });
  await tick();
  assert.equal(run.state.selected, "fixture_0");
  const fresh = page([[], [0, 3]]);
  deliverFresh(fresh);
  await tick();
  assert.equal(run.state.data, fresh);
  assert.equal(run.state.selected, "fixture_1");
});

// SW-INT2 원장 119 (SW-P5 F6 N-7, probe zz-f6-c): an automatically chosen
// balance-only account stays when its curve disappears and no other curve exists,
// and it is not labelled as the user's choice.
test("SW-P5-F6 N-7 auto balance-only account is kept and not called the user's choice", async () => {
  const first = page([[0], [0, 2]]);
  const later = page([[0], []]); later.twr = [later.twr[0]];
  const answers = [first, later];
  const run = load({ snapshots: async () => first, overview: async () => answers.shift() ?? later, performance: () => new Promise(() => {}) });
  await tick(); await tick();
  assert.equal(run.state.selected, "fixture_1");
  run.fireDelay(60_000); await tick(); await tick();
  assert.equal(run.state.selected, "fixture_1");
  const select = find(node => ts.isJsxElement(node) && node.openingElement.tagName.getText(source) === "select" && node.getText(source).includes("수익률 계좌"));
  const html = renderToStaticMarkup(execute<React.ReactElement>(`return ${select.getText(source)};`, {
    ...run.deps, selectedAccount: run.state.selected, accountOptions: later.valuations.filter((item) => item.account_ref !== "fixture_1"),
    labelsRef: { current: new Map() }, styles: {},
  }));
  assert.match(html, /보유 계좌 · 수익률 기록 없음/);
  assert.doesNotMatch(html, /선택한 계좌/);
  run.state.cleanup!();
});

test("SW-P5-F6 N-5 keeps a vanished manual choice with a no-reception option", async () => {
  let deliverFresh!: (value: PortfolioPageData) => void;
  const run = load({ snapshots: async () => page([[0, 1], [], []]), overview: () => new Promise(resolve => { deliverFresh = resolve; }) });
  await tick();
  run.selectAccount("fixture_2");
  const fresh = page([[0, 1], [0, 3]]);
  deliverFresh(fresh);
  await tick();
  assert.equal(run.state.selected, "fixture_2");
  const select = find(node => ts.isJsxElement(node) && node.openingElement.tagName.getText(source) === "select" && node.getText(source).includes("수익률 계좌"));
  const html = renderToStaticMarkup(execute<React.ReactElement>(`return ${select.getText(source)};`, {
    ...run.deps, selectedAccount: run.state.selected, accountOptions: fresh.valuations,
    labelsRef: { current: new Map() }, styles: {},
  }));
  assert.match(html, /<option value="fixture_2" selected="">선택한 계좌 · 현재 수신 없음<\/option>/);
  run.selectAccount("fixture_0");
  assert.equal(run.state.selected, "fixture_0");
  run.state.cleanup!();
});

// D07: a failed cached read no longer blocks the fresh read, and a failed load retries.
test("SW-P5 D07 snapshot failure still loads overview; total failure retries and recovers", async () => {
  const fresh = page([[0, 1]]);
  const first = load({ snapshots: async () => { throw new Error("snapshots 503"); }, overview: async () => fresh });
  await tick(); await tick();
  assert.equal(first.state.data, fresh);
  assert.equal(first.state.error, "");
  assert.equal(first.state.busy, false);
  assert.equal(first.state.timers[0].delay, 60_000); // next_refresh_at in the past → lower bound

  let overviewCalls = 0;
  const failing = load({ snapshots: async () => { throw new Error("snapshots 503"); }, overview: async () => { overviewCalls += 1; if (overviewCalls === 1) throw new Error("overview 503"); return fresh; } });
  await tick(); await tick();
  assert.equal(failing.state.data, null);
  assert.notEqual(failing.state.error, "");
  assert.equal(failing.state.busy, false);
  assert.deepEqual(failing.state.timers.map(timer => timer.delay).sort(), [30_000, 60_000]);
  failing.fireDelay(30_000);
  await tick(); await tick(); await tick();
  assert.equal(failing.state.data, fresh);
  assert.equal(failing.state.error, "");
});

// D30: the relative performance read retries after a failure, keeps its last value, and drops late answers.
test("SW-P5 D30 performance read retries, keeps the last success and ignores an aborted round", async () => {
  const two: PortfolioPublicPerformance = { schema_version: 2, as_of_date: "2026-10-20", status: "available", curve: [{ date: "2026-10-19", cumulative_return_pct: 0 }, { date: "2026-10-20", cumulative_return_pct: 1 }], period_returns_pct: { one_day: 1, one_month: null, ytd: null, all: 1 } };
  let reads = 0;
  const run = load({ snapshots: async () => fixture(), overview: async () => fixture(), performance: async () => { reads += 1; if (reads <= 2) throw new Error("503"); return two; } });
  await tick(); await tick();
  assert.equal(run.state.publicFailed, true);
  assert.equal(run.state.publicPerformance, null);
  run.fireDelay(30_000); await tick(); await tick(); // second failure
  assert.equal(run.state.publicFailed, true);
  run.fireDelay(30_000); await tick(); await tick(); // success
  assert.equal(run.state.publicPerformance, two);
  assert.equal(run.state.publicFailed, false);
  assert.equal(run.state.timers.some(timer => timer.delay === 30_000), false);

  let late!: (value: PortfolioPublicPerformance) => void;
  let lateOverview!: (value: PortfolioPageData) => void;
  const aborted = load({ snapshots: async () => fixture(), overview: () => new Promise(resolve => { lateOverview = resolve; }), performance: () => new Promise(resolve => { late = resolve; }) });
  await tick();
  const shown = aborted.state.data;
  aborted.state.cleanup!();
  late(two); lateOverview(page([[0, 5]]));
  await tick(); await tick();
  assert.equal(aborted.state.publicPerformance, null);
  assert.equal(aborted.state.data, shown);
  assert.equal(aborted.state.timers.length, 0);
});

// D06: an unavailable session answer schedules another try; a superseded one leaves scheduling to the newer call.
test("SW-P5 D06 US session lookup failure schedules a retry", async () => {
  const runAuthority = async (result: unknown) => {
    const delays: number[] = [];
    let authority: unknown = "unset";
    execute(effect('authorityLifetime.refresh("NAS")'), {
      useEffect: (callback: () => unknown) => callback(), ...constants,
      authorityLifetime: { refresh: async () => result, reset() {} },
      setUsAuthority: (value: unknown) => { authority = value; },
      setTimeout: (_: () => void, delay: number) => { delays.push(delay); return 1; }, clearTimeout() {},
      performance: { now: () => 1_000 },
      document: { visibilityState: "visible", addEventListener() {}, removeEventListener() {} },
    });
    await tick();
    return { delays, authority };
  };
  assert.deepEqual(await runAuthority({ state: "unavailable", reason: "authority_request_failed" }), { delays: [30_000], authority: undefined });
  const available = await runAuthority({ state: "available", authority: { state: "open" }, expiresMono: 6_000 });
  assert.deepEqual(available.delays, [5_000]);
  assert.deepEqual(await runAuthority({ state: "unavailable", reason: "superseded_response" }), { delays: [], authority: "unset" });
});

test("SW-P5 account chart separates read failure, no record and one record", () => {
  const html = (points: PortfolioTWRPoint[], readFailed = false) => renderToStaticMarkup(React.createElement(Chart, { points, readFailed }));
  assert.match(html([], true), /계좌 수익률 조회 실패/);
  assert.doesNotMatch(html([], true), /기록 없음/);
  assert.match(html([point(1), point(2)], true), /계좌 수익률 조회 실패 · 2026-10-18 기준 마지막 기록/);
  assert.match(html([]), /기록 없음/);
  assert.match(html([point(-13.84, "2026-10-19")]), /2026-10-19 · -13.84%/);
  assert.match(html([point(0), point(1, "2026-10-19")]), /portfolio-twr-chart/);
  for (const points of [[], [point(0)]]) assert.doesNotMatch(html(points), /2일치|스냅샷|TWR/);
});

test("LIVE2 Gemini 10: the curve carries value gridlines labelled with the high, low and 0%", () => {
  const html = renderToStaticMarkup(React.createElement(Chart, { points: [point(-1.36, "2026-10-19"), point(2.4, "2026-10-20"), point(-5.21, "2026-10-23")] }));
  for (const label of ["2.40%", "0.00%", "-5.21%"]) assert.ok(html.includes(`>${label}<`), label);
  assert.equal((html.match(/<line /g) ?? []).length, 3);
  assert.doesNotMatch(html, /--ds-line\b/);
});

function renderPerformance(input: { data: PortfolioPageData | null; publicPerformance?: PortfolioPublicPerformance | null; pageBusy?: boolean; publicBusy?: boolean; publicFailed?: boolean }) {
  const declarations = ["aggregate", "pageReadFailed", "pagePerformance", "displayedPerformance", "performanceBusy", "performanceFailed", "performanceStale"].map(declaration).join("\n");
  const section = find(node => ts.isJsxElement(node) && node.openingElement.tagName.getText(source) === "section" && node.openingElement.attributes.getText(source).includes('aria-label="포트폴리오 수익률"'));
  return renderToStaticMarkup(execute<React.ReactElement>(`${functions}\n${declarations}\nreturn ${section.getText(source)};`, {
    data: input.data, publicPerformance: input.publicPerformance ?? null, pageBusy: input.pageBusy ?? false, publicBusy: input.publicBusy ?? false, publicFailed: input.publicFailed ?? false,
    labelsRef: { current: new Map([["safe_fixture", "한국투자증권 · 계좌 1"]]) }, publicPerformanceLabel, periodPercentage, reload() {},
  }));
}
const performance = (status: string, curve: { date: string; cumulative_return_pct: number }[], periods: Partial<PortfolioPublicPerformance["period_returns_pct"]> = {}): PortfolioPublicPerformance =>
  ({ schema_version: 2, as_of_date: curve.at(-1)?.date ?? "", status, curve, period_returns_pct: { one_day: null, one_month: null, ytd: null, all: null, ...periods } });

// D30 (user report 4): each server state is shown as itself; no blanket "2일치" text.
test("SW-P5 D30 relative performance shows two points as a curve, one point as its date and value, and failures as failures", () => {
  const data = fixture();
  const set = (perf: PortfolioPublicPerformance, reason = "partial") => {
    data.aggregate_performance = { performance: perf, included_accounts: [{ broker: "kis", account_ref: "safe_fixture" }], expected_accounts: 4 };
    data.performance_state = { ...data.performance_state!, status: perf.status, reason };
  };
  set(performance("available_unadjusted", [{ date: "2026-10-19", cumulative_return_pct: 0 }, { date: "2026-10-20", cumulative_return_pct: -1.2 }], { one_day: -1.2, all: -1.2 }));
  let html = renderPerformance({ data });
  assert.match(html, /portfolio-public-return-chart/);
  assert.match(html, /포함 계좌 한국투자증권 · 계좌 1 \(1\/4\)/);
  assert.match(html, /1일 <strong>-1.20%/);
  assert.match(html, /1개월 <strong>기간 미달/); // SW-INT2 N8: short history is not a blank
  assert.match(html, /전체 <strong>-1.20%/);
  assert.match(html, /입출금 미반영 수익률/);

  set(performance("insufficient_data", [{ date: "2026-10-19", cumulative_return_pct: 0 }]));
  html = renderPerformance({ data });
  assert.match(html, /2026-10-19 · 0.00%/);
  assert.match(html, /첫 기록일/);

  set(performance("no_data", []), "no_records");
  assert.match(renderPerformance({ data }), /기록 없음/);

  set(performance("unavailable", []), "read_failed");
  html = renderPerformance({ data, publicFailed: true });
  assert.match(html, /수익률 조회 실패/);
  assert.match(html, /다시 조회/);
  assert.doesNotMatch(html, /0\/0|\(0\/4\)/);

  // Page read failed but the separate read still answered: its value is shown.
  html = renderPerformance({ data, publicPerformance: performance("available", [{ date: "2026-10-19", cumulative_return_pct: 0 }, { date: "2026-10-20", cumulative_return_pct: 2 }]) });
  assert.match(html, /portfolio-public-return-chart/);

  assert.match(renderPerformance({ data: null, pageBusy: true, publicBusy: true }), /불러오는 중/);
  for (const value of [renderPerformance({ data }), renderPerformance({ data: null, pageBusy: true })]) assert.doesNotMatch(value, /2일치|스냅샷|구간 부족|동결|분모|왜곡/);
});

function renderHeader(data: PortfolioPageData, error = "") {
  const section = find(node => ts.isJsxElement(node) && node.openingElement.tagName.getText(source) === "section" && node.getText(source).includes('<h1 style='));
  return renderToStaticMarkup(execute<React.ReactElement>(`return ${section.getText(source)};`, { data, error, formatKstTimestamp, performanceSummaryLabel, captureSummaryLabel, reload() {} }));
}

test("PORTFOLIO-T1 snapshot closure date and single overview title survive SSR", () => {
  const data = fixture();
  data.as_of = "2026-10-19T01:00:00Z";
  data.performance_state = { ...data.performance_state!, logical_date: "2026-10-18", reason: "market_closed" };
  const html = renderHeader(data);
  assert.match(html, /수익률 기준일 10\/18\(휴장\) 기록/);
  assert.doesNotMatch(html, /양 시장 휴장/);
  assert.match(html, /<h1[^>]*>전체 계좌 잔고·수익률<\/h1>/);
  assert.equal((html.match(/<h1/g) ?? []).length, 1);
  assert.equal(performanceRecordLabel("both_markets_closed", "2026-10-18"), "수익률 기준일 10/18(휴장) 기록");
  assert.equal(performanceRecordLabel("market_closed"), "수익률 기준일 —(휴장) 기록");
});

// PF-18: the header counts the same unread state the table shows; no "조회 실패 0개" beside an unread account.
test("SW-P5 PF-18 header names the unread account and part, and failures only when they exist", () => {
  const data = fixture();
  const account = (broker: string, broker_label: string, usd: "available" | "partial") => ({ ...data.valuations[0], broker, broker_label, account_ref: `private_${broker}`, status: usd === "available" ? "complete" : "partial",
    native_currency_totals: data.valuations[0].native_currency_totals!.map(total => total.currency === "USD" ? { ...total, evaluation_amount: { ...total.evaluation_amount, amount: usd === "available" ? total.evaluation_amount.amount : null, status: usd } } : total) });
  data.valuations = [account("kis", "한국투자증권", "available"), account("ls", "LS증권", "partial")];
  data.broker_errors = [];
  let html = renderHeader(data);
  assert.match(html, /조회 완료 1계좌 · 일부 미조회 1계좌\(LS증권 해외 잔고 미조회\)/);
  assert.doesNotMatch(html, /조회 실패 0|private_/);
  data.broker_errors = [{ broker: "kiwoom", error_class: "refresh_unavailable" }];
  html = renderHeader(data);
  assert.match(html, /조회 실패 1곳\(키움증권\)/);
  assert.doesNotMatch(html, /refresh_unavailable/);
  data.performance_state = { ...data.performance_state!, status: "unavailable", reason: "read_failed", expected_accounts: 0, complete_accounts: 0 };
  html = renderHeader(data);
  assert.match(html, /수익률 기록 조회 실패/);
  assert.doesNotMatch(html, /0\/0계좌/);
  assert.match(renderHeader(data, "overview 503"), /잔고 갱신 실패 · 이전 조회 표시 중/);
});

test("TWR-T1B latest record uses aggregate contributors while capture warnings take precedence", () => {
  const data = fixture();
  data.aggregate_performance = {
    performance: { schema_version: 2, as_of_date: "2026-10-16", status: "available", curve: [{ date: "2026-10-15", cumulative_return_pct: 0 }, { date: "2026-10-16", cumulative_return_pct: 1 }], period_returns_pct: data.period_returns_pct },
    included_accounts: [{ broker: "kiwoom", account_ref: "private_1" }, { broker: "toss", account_ref: "private_2" }], expected_accounts: 4,
  };
  for (const reason of ["market_closed", "both_markets_closed", "complete", "write_error", "coverage_unverified", "partial", "pending"]) {
    data.performance_state = { ...data.performance_state!, logical_date: "2026-10-18", complete_accounts: 0, expected_accounts: 4, reason };
    const html = renderHeader(data);
    if (["market_closed", "both_markets_closed", "complete"].includes(reason)) {
      assert.match(html, /최근 수익률 기록 10\/16 · 2\/4계좌/);
      assert.doesNotMatch(html, /수익률 기록 0\/4/);
      assert.equal(html.includes("10/18 기록 없음"), reason !== "complete");
    } else {
      assert.match(html, /수익률 기록 0\/4계좌/);
      assert.ok(html.includes(performanceRecordLabel(reason)));
      assert.doesNotMatch(html, /최근 수익률 기록/);
    }
    assert.doesNotMatch(html, /양 시장 휴장|private_/);
  }
  data.performance_state!.reason = "market_closed";
  data.aggregate_performance.performance.curve = [];
  assert.match(renderHeader(data), /수익률 기록 0\/4계좌 · 수익률 기준일 10\/18\(휴장\) 기록/);
  delete data.aggregate_performance;
  assert.match(renderHeader(data), /수익률 기록 0\/4계좌 · 수익률 기준일 10\/18\(휴장\) 기록/);
  assert.equal(portfolioStateLabel("market_closed"), "기준일 휴장 · 기록 없음");
});

function renderNativeCards(data: PortfolioPageData, response: PortfolioProjection | null = null, afterCostEnabled = false) {
  const scope = portfolioProjectionScope({
    holding_generation: data.holding_generation ?? "", venue_axis: "UN",
    axis_states: [{ market: "us", axis: "regular" }],
  });
  const declarations = ["acceptedBatch", "nativeValuation", "nativeTotals", "nativeValuations"].map(declaration).join("\n");
  const section = find(node => ts.isJsxElement(node) && node.openingElement.attributes.getText(source).includes('aria-label="통화별 전체 보유 합계"'));
  return renderToStaticMarkup(execute<React.ReactElement>(`${declarations}\nreturn ${section.getText(source)};`, {
    data, projectionBatch: response ? { response, scope } : null,
    projectionInput: { scope }, styles: {}, afterCostEnabled,
    decimalMoney, decimalPercent, decimalDirection, decimalSubtract, nativeMetricDisplay, NativeCashValue, nativeTotalCoverageLabel, formatKstTimestamp,
    metricScopeLabel: (nativeDisplay as Record<string, unknown>).metricScopeLabel, excludedAccounts: (nativeDisplay as Record<string, unknown>).excludedAccounts,
  }));
}

// PF-02/D51: an unread account no longer blanks the confirmed accounts' total.
test("SW-P5 PF-02 currency card keeps the confirmed-account partial total and names what it excludes", () => {
  const data = fixture();
  const usd = structuredClone(data.native_currency_totals![1]);
  const missing = structuredClone(usd);
  for (const field of ["purchase_amount", "evaluation_amount", "gross_profit_loss", "cash_amount"] as const) missing[field] = { ...missing[field], amount: null, status: "partial" };
  missing.gross_return_pct = { ...missing.gross_return_pct, value_pct: null, status: "partial" };
  const account = (broker: string, broker_label: string, total: typeof usd) => ({ ...data.valuations[0], broker, broker_label, account_ref: `private_${broker}`, native_currency_totals: [total] });
  data.valuations = [account("toss", "토스", usd), account("ls", "LS증권", missing)];
  const partial = structuredClone(usd);
  for (const field of ["purchase_amount", "evaluation_amount", "gross_profit_loss", "cash_amount"] as const) partial[field] = { ...partial[field], status: "partial" };
  partial.gross_return_pct = { ...partial.gross_return_pct, status: "partial" };
  data.native_currency_totals = [partial];
  let html = renderNativeCards(data);
  assert.match(html, /<dt>평가액<\/dt><dd[^>]*>100.00 USD<small> · LS증권 제외<\/small>/);
  assert.match(html, /<dt>현금<\/dt><dd[^>]*>25.00 USD<small> · LS증권 제외<\/small>/);
  assert.match(html, /일부 계좌 제외/);
  assert.doesNotMatch(html, /토스증권 제외|전 계좌 반영|private_|합계 미확정/);
  // Nothing confirmed: no number, and the excluded account is named.
  data.native_currency_totals = [missing];
  html = renderNativeCards(data);
  assert.match(html, /<dt>평가액<\/dt><dd[^>]*>미조회/);
  assert.match(html, /미조회 — 해외 잔고: LS증권/);
  data.native_currency_totals = [usd];
  data.valuations = [account("toss", "토스", usd)];
  assert.match(renderNativeCards(data), /전 계좌 반영/);
});

// PF-03/D61: with costs on, the card shows the cost amount and the after-cost profit that matches the after-cost return.
test("SW-P5 D61 cost toggle shows the cost amount and the after-cost profit, and partial costs as 일부 미확정", () => {
  const data = fixture();
  const usd = structuredClone(data.native_currency_totals![1]);
  usd.projected_liquidation_cost = { ...usd.projected_liquidation_cost, amount: "1.25", status: "available" };
  usd.projected_after_cost_return_pct = { ...usd.projected_after_cost_return_pct, value_pct: "-1.241124112411", status: "available" };
  const response: PortfolioProjection = {
    calculated_at: data.as_of, projection_as_of: data.as_of, pricing_revision: "fixture", holding_generation: data.holding_generation,
    projections: [], native_currency_totals: [usd], account_valuations: [],
  };
  let html = renderNativeCards(data, response, true);
  assert.match(html, /<dt>제세금<\/dt><dd>1.25 USD<\/dd>/);
  assert.match(html, /<dt>제세금 반영 손익<\/dt><dd[^>]*>-1.24 USD/); // 0.009 - 1.25
  assert.match(html, /<dt>제세금 반영 수익률<\/dt><dd[^>]*>-1.24%/);
  assert.equal(decimalSubtract("0.009", "1.25"), "-1.241");
  assert.match(renderNativeCards(data, response, false), /<dt>평가손익<\/dt><dd[^>]*>0.01 USD/);
  // P22 partial cost: amount unknown, return null — never a complete after-cost figure.
  usd.projected_liquidation_cost = { ...usd.projected_liquidation_cost, amount: null, status: "partial" };
  usd.projected_after_cost_return_pct = { ...usd.projected_after_cost_return_pct, value_pct: null, status: "partial" };
  html = renderNativeCards(data, response, true);
  assert.match(html, /<dt>제세금<\/dt><dd>미확정<small> · 일부 미확정<\/small>/);
  assert.match(html, /<dt>제세금 반영 손익<\/dt><dd[^>]*>—/);
  assert.match(html, /<dt>제세금 반영 수익률<\/dt><dd[^>]*>—/);
  // A partial cost sum of other accounts is never subtracted from a total of a different scope.
  usd.projected_liquidation_cost = { ...usd.projected_liquidation_cost, amount: "1.00", status: "partial" };
  html = renderNativeCards(data, response, true);
  assert.match(html, /<dt>제세금<\/dt><dd>1.00 USD<small> · 일부 미확정<\/small>/);
  assert.match(html, /<dt>제세금 반영 손익<\/dt><dd[^>]*>—/);
});

test("SW-P5 D61 holding row keeps fee components and computes after-cost profit only for a complete cost", () => {
  const data = fixture();
  const holding = data.holdings[0];
  const metric = (amount: string | null, status: "available" | "partial" | "unavailable") => ({ amount, status, as_of: data.as_of, basis: "fixture" });
  const projection = (status: string, cost: ReturnType<typeof metric>, components: PortfolioProjection["projections"][number]["components"], reason?: string) => ({
    account_ref: holding.account_ref, broker: holding.broker, market: holding.market, symbol: holding.symbol, currency: holding.currency,
    projection_price: "10", projected_after_cost_return_pct: status === "available" ? "-1.24" : null, status, reason, conservative_venue_assumption: false,
    components, native: { ...unavailableNative(), gross_profit_loss: metric("0.009", "available") }, liquidation_cost: cost, source: "daily_close", price_date: "2026-10-20", day_change_direction: "unknown",
  });
  const rows = (p: ReturnType<typeof projection>) => execute<{ netProfitLoss: string | null; cost: ReturnType<typeof projectionCostDisplay>; reason: string; priceLabel: string }[]>(`${declaration("rows")}\nreturn rows;`, {
    useMemo: (factory: () => unknown) => factory(), data, acceptedBatch: { projections: [p] }, krQuotes: { byCode: {} }, usQuotes: { byCode: {} }, projectionError: "",
    projectionKey, unavailableNative, projectionCostReason, projectionCostDisplay, projectionPriceLabel, decimalSubtract,
  })[0];
  const complete = rows(projection("available", metric("1.25", "available"), [{ component_id: "broker_commission", amount: "1.25", currency: "USD", status: "available", source: "default" }]));
  assert.equal(complete.netProfitLoss, "-1.241");
  assert.deepEqual(complete.cost, { amount: "1.25 USD", state: "available", parts: ["매매 수수료 1.25 USD"] });
  assert.equal(complete.priceLabel, "종가 · 10/20");
  const partial = rows(projection("partial", metric(null, "partial"), [{ component_id: "broker_commission", amount: "1500", currency: "KRW", status: "available", source: "default" }, { component_id: "kr_fund_tax", amount: null, currency: "KRW", status: "unavailable", source: null }], "fund_tax_type_unavailable"));
  assert.equal(partial.netProfitLoss, null);
  assert.deepEqual(partial.cost, { amount: null, state: "partial", parts: ["매매 수수료 1,500원", "세금 계산 불가"] });
  assert.equal(partial.reason, "세금 계산 불가");
  const account = rows(projection("unavailable", metric(null, "unavailable"), [], "kis_account_type_required"));
  assert.equal(account.reason, "수수료 계산 불가");
});

// §6: no developer notes, excuses, internal terms or raw English on the portfolio screen.
test("SW-P5 portfolio screen text has no developer notes, excuses or internal terms", () => {
  const files = ["PortfolioPanel.tsx", "PortfolioAccountTable.tsx", "NativeCashValue.tsx", "TossWebAssets.tsx", "native-display.ts", "projection-state.ts", "../settings/pricing-display.ts", "../../lib/api/toss-web.ts", "../../lib/api/portfolio.ts", "../../lib/markets/shared/desk-format.ts"];
  const forbidden = /통화별 증거금 조회|세션 파일|웹 보강|HTTP|근거|미상|단일|요율 유형|다를 수|계산에서 제외|설정에서 지정|보수적|가정|스냅샷|2일치|TWR|NAV|운영자|토큰|scripts\/|게이트웨이|피드|캐시|축 |분모|동결|반올림|유관기관|1센트|미게시|왜곡|공식 일봉|재평가|구간 부족|추정 ·|좁은 화면/;
  for (const file of files) {
    const text = readFileSync(new URL(`./${file}`, import.meta.url), "utf8");
    const unit = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true, file.endsWith("x") ? ts.ScriptKind.TSX : ts.ScriptKind.TS);
    const shown: string[] = [];
    // TossWebAssets.tsx also holds the desk component; only the portfolio summary is this screen.
    const roots = file === "TossWebAssets.tsx" ? unit.statements.filter(node => ts.isFunctionDeclaration(node) && ["PortfolioTossWebSummary", "PortfolioTossWeb", "money"].includes(node.name?.text ?? "")) : file === "../settings/pricing-display.ts" ? unit.statements.filter(node => ts.isVariableStatement(node) && node.declarationList.declarations.some(d => ["components", "pricingComponentLabel"].includes(d.name.getText(unit)))) : file === "../../lib/api/portfolio.ts" ? unit.statements.filter(node => ts.isFunctionDeclaration(node) && node.name?.text === "portfolioErrorMessage") : [unit];
    if (file === "TossWebAssets.tsx") assert.equal(roots.length, 3);
    const visit = (node: ts.Node) => {
      if (ts.isJsxText(node) || ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node) || ts.isTemplateHead(node) || ts.isTemplateMiddle(node) || ts.isTemplateTail(node)) {
        const value = ts.isJsxText(node) ? node.getText(unit) : (node as ts.LiteralLikeNode).text;
        if (/[가-힣]/.test(value)) shown.push(value);
      }
      ts.forEachChild(node, visit);
    };
    roots.forEach(visit);
    for (const value of shown) assert.doesNotMatch(value, forbidden, `${file}: ${value}`);
  }
});

// Astra r1 B1: each metric names what its partial number leaves out; the caption never says every account.
regression("SW-P5-F2 B1 partial scope is shown per metric, not for the whole card", () => {
  const data = fixture();
  const usd = structuredClone(data.native_currency_totals![1]);
  const account = (broker: string, broker_label: string, total: typeof usd) => ({ ...data.valuations[0], broker, broker_label, account_ref: `private_${broker}`, native_currency_totals: [total] });
  // Toss cash unread; purchase and evaluation complete.
  const tossCash = structuredClone(usd); tossCash.cash_amount = { ...tossCash.cash_amount, amount: null, status: "partial" };
  data.valuations = [account("kis", "한국투자", usd), account("toss", "토스", tossCash)];
  const cashPartial = structuredClone(usd); cashPartial.cash_amount = { ...cashPartial.cash_amount, status: "partial" };
  data.native_currency_totals = [cashPartial];
  let html = renderNativeCards(data);
  assert.match(html, /<dt>현금<\/dt><dd[^>]*>25.00 USD<small> · 토스증권 제외<\/small>/);
  assert.match(html, /<dt>평가액<\/dt><dd[^>]*>100.00 USD<\/dd>/);
  assert.doesNotMatch(html, /전 계좌 반영/);
  assert.match(html, /일부 계좌 제외/);
  // Toss purchase unread, its evaluation included: only purchase (and the derived profit) leave Toss out.
  const tossPurchase = structuredClone(usd); tossPurchase.purchase_amount = { ...tossPurchase.purchase_amount, amount: null, status: "partial" };
  data.valuations = [account("kis", "한국투자", usd), account("toss", "토스", tossPurchase)];
  const purchasePartial = structuredClone(usd); purchasePartial.purchase_amount = { ...purchasePartial.purchase_amount, status: "partial" };
  purchasePartial.gross_profit_loss = { ...purchasePartial.gross_profit_loss, amount: null, status: "partial" };
  purchasePartial.gross_return_pct = { ...purchasePartial.gross_return_pct, value_pct: null, status: "partial" };
  data.native_currency_totals = [purchasePartial];
  html = renderNativeCards(data);
  assert.match(html, /<dt>매입가액<\/dt><dd>99.99 USD<small> · 토스증권 제외<\/small>/);
  assert.match(html, /<dt>평가액<\/dt><dd[^>]*>100.00 USD<\/dd>/);
  assert.doesNotMatch(html, /해외 잔고 제외/);
  // Normal control: every account confirmed.
  data.valuations = [account("kis", "한국투자", usd), account("toss", "토스", usd)];
  data.native_currency_totals = [usd];
  html = renderNativeCards(data);
  assert.match(html, /전 계좌 반영/);
  assert.doesNotMatch(html, /<small>/);
});

// Astra r1 B2: a performance read failure keeps the last successful curves with the failure and their date.
regression("SW-P5-F2 B2 read_failed keeps the last account curve and aggregate", async () => {
  const good = page([[0, 1.5]]);
  good.twr[0].points[1].date = "2026-10-19";
  good.aggregate_performance = { performance: { schema_version: 2, as_of_date: "2026-10-19", status: "available", curve: [{ date: "2026-10-18", cumulative_return_pct: 0 }, { date: "2026-10-19", cumulative_return_pct: 2 }], period_returns_pct: { one_day: 2, one_month: null, ytd: null, all: 2 } }, included_accounts: [], expected_accounts: 1 };
  const failed = page([]);
  failed.twr = []; failed.twr_status = "read_failed";
  failed.performance_state = { ...failed.performance_state!, status: "unavailable", reason: "read_failed" };
  failed.aggregate_performance = { performance: { ...good.aggregate_performance.performance, status: "unavailable", curve: [], as_of_date: "" }, included_accounts: [], expected_accounts: 0 };
  const answers = [good, failed];
  const run = load({ snapshots: async () => { throw new Error("cached 503"); }, overview: async () => answers.shift() ?? good });
  await tick(); await tick();
  run.fireDelay(60_000); await tick(); await tick(); await tick();
  assert.equal(run.state.data!.twr_status, "read_failed");
  assert.equal(run.state.data!.twr[0].points.length, 2);
  const chart = renderToStaticMarkup(React.createElement(Chart, { points: run.state.data!.twr[0].points, readFailed: true }));
  assert.match(chart, /portfolio-twr-chart/);
  assert.match(chart, /조회 실패 · 2026-10-19 기준 마지막 기록/);
  const performance = renderPerformance({ data: run.state.data });
  assert.match(performance, /portfolio-public-return-chart/);
  assert.match(performance, /갱신 실패/);
  // Normal control: the next successful page replaces the kept curve.
  run.fireDelay(60_000); await tick(); await tick(); await tick();
  assert.notEqual(run.state.data!.twr_status, "read_failed");
  assert.equal(run.state.data!.twr, good.twr);
});

// Astra r1 B3: a pending performance read must not stop the holdings retry.
regression("SW-P5-F2 B3 a pending performance read does not block the page retry", async () => {
  const run = load({ snapshots: async () => { throw new Error("503"); }, overview: async () => { throw new Error("503"); }, performance: () => new Promise(() => {}) });
  await tick(); await tick(); await tick();
  assert.deepEqual(run.state.timers.map(timer => timer.delay), [30_000]);
});

// Astra r2 B1: the chart the user sees goes through the real selection path; a read failure keeps the account and its curve.
regression("SW-P5-F3 B1 read_failed keeps the automatically selected account and its curve", async () => {
  const good = page([[0], [0, 1.5]]); // fixture_0 one point, fixture_1 two points
  good.twr[1].points[1].date = "2026-10-19";
  const failed = page([[], []]);
  failed.twr = []; failed.twr_status = "read_failed";
  failed.performance_state = { ...failed.performance_state!, status: "unavailable", reason: "read_failed" };
  const answers = [good, failed];
  const run = load({ snapshots: async () => { throw new Error("cached 503"); }, overview: async () => answers.shift() ?? good });
  await tick(); await tick();
  assert.equal(run.state.selected, "fixture_1");
  run.fireDelay(60_000); await tick(); await tick(); await tick();
  assert.equal(run.state.selected, "fixture_1");
  const declarations = ["activeTWR", "twrValuation"].map(declaration).join("\n");
  const chart = find(node => ts.isJsxSelfClosingElement(node) && node.tagName.getText(source) === "TwrChart" && node.getText(source).includes("activeTWR"));
  const html = renderToStaticMarkup(execute<React.ReactElement>(`${functions}\n${declarations}\nreturn ${chart.getText(source)};`, { data: run.state.data, selectedAccount: run.state.selected }));
  assert.match(html, /portfolio-twr-chart/);
  assert.match(html, /조회 실패 · 2026-10-19 기준 마지막 기록/);
  // A later page where an earlier account also becomes drawable keeps the account on screen.
  const both = load({ snapshots: async () => page([[0], [0, 1]]), overview: async () => page([[0, 3], [0, 1]]) });
  await tick(); await tick(); await tick();
  assert.equal(both.state.selected, "fixture_1");
  // T1: an automatic single-point choice moves when another account gains a curve.
  const fallback = load({ snapshots: async () => page([[0], []]), overview: async () => page([[0], [0, 2]]) });
  await tick(); await tick(); await tick();
  assert.equal(fallback.state.selected, "fixture_1");
  // N-5: without a two-point candidate, a vanished automatic choice uses the default account.
  const noCurve = page([[]]); noCurve.valuations[0].account_ref = "other"; noCurve.twr = [];
  noCurve.holdings = noCurve.holdings.map(holding => ({ ...holding, account_ref: "other" }));
  const unchanged = load({ snapshots: async () => page([[]]), overview: async () => noCurve });
  await tick();
  assert.equal(unchanged.state.selected, "other");
  unchanged.state.cleanup!();
});

// Astra r2 B2: a refresh joins the performance read in flight; its late answer is used.
regression("SW-P5-F3 B2 a page refresh joins a slow performance read instead of cancelling it", async () => {
  const two: PortfolioPublicPerformance = { schema_version: 2, as_of_date: "2026-10-20", status: "available", curve: [{ date: "2026-10-19", cumulative_return_pct: 0 }, { date: "2026-10-20", cumulative_return_pct: 1 }], period_returns_pct: { one_day: 1, one_month: null, ytd: null, all: 1 } };
  let reads = 0; let answer!: (value: PortfolioPublicPerformance) => void;
  const run = load({ snapshots: async () => fixture(), overview: async () => fixture(), performance: () => { reads += 1; return new Promise(resolve => { answer = resolve; }); } });
  await tick(); await tick();
  run.fireDelay(60_000); await tick(); await tick(); // scheduled page refresh while the first read is pending
  assert.equal(reads, 1);
  answer(two); await tick(); await tick();
  assert.equal(run.state.publicPerformance, two);
  // Normal control: once it completed, the next scheduled refresh reads again.
  run.fireDelay(60_000); await tick(); await tick();
  assert.equal(reads, 2);
});

test("SW-P5-F3 US session lookup joins a lookup in flight when the tab returns", async () => {
  let calls = 0; let release!: (value: unknown) => void; let onVisibility!: () => void;
  execute(effect('authorityLifetime.refresh("NAS")'), {
    useEffect: (callback: () => unknown) => callback(), ...constants,
    authorityLifetime: { refresh: () => { calls += 1; return new Promise(resolve => { release = resolve; }); }, reset() {} },
    setUsAuthority() {}, setTimeout: () => 1, clearTimeout() {}, performance: { now: () => 1_000 },
    document: { visibilityState: "visible", addEventListener: (_: string, handler: () => void) => { onVisibility = handler; }, removeEventListener() {} },
  });
  onVisibility(); onVisibility();
  assert.equal(calls, 1);
  release({ state: "unavailable", reason: "authority_request_failed" }); await tick();
  onVisibility();
  assert.equal(calls, 2);
});

// r3 B1 uses the actual recovery callback and scheduler, alongside the normal load effect.
regression("r3 B1 rule 1: a late projection recovery cannot roll G2 back to G1", async () => {
  const initial = page([[0, 1]]); initial.holding_generation = "G0";
  const latest = page([[0, 2]]); latest.holding_generation = "G2";
  const old = page([[0, 1]]); old.holding_generation = "G1";
  let release!: (value: PortfolioPageData) => void;
  let reads = 0;
  const run = load({ snapshots: async () => initial, overview: () => {
    reads++;
    return reads === 2 ? new Promise(resolve => { release = resolve; }) : Promise.resolve(reads === 1 ? initial : latest);
  } });
  await tick();
  const callback = find(node => ts.isArrowFunction(node) && node.parameters[0]?.name.getText(source) === "signal" && node.getText(source).includes("response = await getPortfolioProjection(projectionInput.request, signal)"));
  const recover = execute<(signal: AbortSignal) => Promise<never>>(`return (${callback.getText(source)});`, {
    ...run.deps, projectionInput: { request: {} }, data: initial, PortfolioProjectionStale,
    getPortfolioProjection: async () => { throw new PortfolioProjectionStale("holding_generation", "G1"); },
    setProjectionBatch() {}, setPricingChangeSequence() {},
  });
  const timers: (() => void)[] = [];
  const scheduler = new PortfolioRevaluationScheduler(() => 0, callback => { timers.push(callback); return 0 as unknown as ReturnType<typeof setTimeout>; }, () => {});
  scheduler.configure("G0", recover, () => {}, () => {});
  timers.shift()!(); await tick();
  run.fireDelay(60_000); await tick(); // public or page timer: run both due timers
  if (reads < 3) { run.fireDelay(60_000); await tick(); }
  assert.equal(run.state.data?.holding_generation, "G2");
  scheduler.configure("G2", recover, () => {}, () => {});
  release(old); await tick();
  assert.equal(run.state.data?.holding_generation, "G2");
  assert.equal(run.state.data?.twr[0].points[1].cumulative_return_pct, 2);
  scheduler.dispose(); run.state.cleanup!();
});

regression("r3 B2 rule 2: read_failed retains a single point even without a valuation", async () => {
  const good = page([[0]]);
  const failed = page([[]]); failed.valuations[0].account_ref = "other";
  failed.twr = []; failed.twr_status = "read_failed";
  const answers = [good, failed];
  const run = load({ snapshots: async () => good, overview: async () => answers.shift() ?? failed, performance: () => new Promise(() => {}) });
  await tick(); run.fireDelay(60_000); await tick();
  assert.equal(run.state.selected, "fixture_0");
  const selected = run.state.data!.twr.find(a => a.account_ref === run.state.selected);
  const html = renderToStaticMarkup(React.createElement(Chart, { points: selected?.points ?? [], readFailed: true }));
  assert.match(html, /2026-10-18 · 0.00%/);
  assert.match(html, /마지막 기록/);
  run.state.cleanup!();
});

regression("SW-P5-F6 N-6: manual single-point choice survives read_failed with no balance and another curve", async () => {
  const good = page([[0], [0, 1]]);
  good.holdings = [];
  const failed = page([[], []]);
  failed.valuations = [failed.valuations[1]];
  failed.holdings = [];
  failed.twr = []; failed.twr_status = "read_failed";
  const answers = [good, failed];
  const run = load({ snapshots: async () => good, overview: async () => answers.shift() ?? failed, performance: () => new Promise(() => {}) });
  await tick();
  assert.equal(run.state.selected, "fixture_1");
  run.selectAccount("fixture_0");
  run.fireDelay(60_000); await tick();
  assert.equal(run.state.data?.twr_status, "read_failed");
  assert.deepEqual(run.state.data?.valuations.map(account => account.account_ref), ["fixture_1"]);
  assert.deepEqual(run.state.data?.twr.map(account => account.points.length), [1, 2]);
  assert.equal(run.state.selected, "fixture_0");
  run.state.cleanup!();
});

test("SW-P5-F5 N-1 rejected overview cannot schedule its next refresh after a newer recovery", async () => {
  const initial = page([[0]]);
  const latest = page([[0, 2]]); latest.holding_generation = "G2";
  const old = page([[0, 1]]); old.holding_generation = "G1";
  old.next_refresh_at = new Date(Date.now() + 600_000).toISOString();
  let release!: (value: PortfolioPageData) => void;
  let reads = 0;
  const run = load({ snapshots: async () => initial, overview: () => ++reads === 1
    ? new Promise(resolve => { release = resolve; }) : Promise.resolve(latest), performance: () => new Promise(() => {}) });
  await tick();
  const callback = find(node => ts.isArrowFunction(node) && node.parameters[0]?.name.getText(source) === "signal" && node.getText(source).includes("response = await getPortfolioProjection(projectionInput.request, signal)"));
  const recover = execute<(signal: AbortSignal) => Promise<never>>(`return (${callback.getText(source)});`, {
    ...run.deps, projectionInput: { request: {} }, data: initial, PortfolioProjectionStale,
    getPortfolioProjection: async () => { throw new PortfolioProjectionStale("holding_generation", "G2"); },
    setProjectionBatch() {}, setPricingChangeSequence() {},
  });
  await assert.rejects(recover(new AbortController().signal), PortfolioProjectionStale);
  release(old); await tick();
  assert.equal(run.state.data?.holding_generation, "G2");
  assert.deepEqual(run.state.timers.map(timer => timer.delay), [30_000]);
  run.state.cleanup!();
});

regression("r3 B3 rule 3: public success keeps refreshing while every balance read fails", async () => {
  let publicReads = 0;
  const run = load({ snapshots: async () => { throw Error("503"); }, overview: async () => { throw Error("503"); }, performance: async () => {
    publicReads++; return { schema_version: 2, as_of_date: "", status: "no_data", curve: [], period_returns_pct: { one_day: null, one_month: null, ytd: null, all: null } };
  } });
  await tick();
  run.fireDelay(30_000); await tick();
  run.fireDelay(30_000); await tick();
  run.fireDelay(60_000); await tick();
  assert.equal(publicReads, 2);
  assert.ok(run.state.timers.some(timer => timer.delay === 60_000));
  run.state.cleanup!();
});

regression("r2 B3 / r3 B4 rule 4: rendered status and cash titles use only short facts", () => {
  const cash = { amount: "25", status: "available" as const, as_of: null, basis: "kis_frcr_dncl_amt1" };
  const html = renderToStaticMarkup(React.createElement(NativeCashValue, { cash, currency: "USD" }));
  assert.match(html, /title="외화 예수금"/);
  assert.doesNotMatch(html, /통화별 증거금 조회/);
  for (const status of ["session_file_error", "invalid_session", "ok"]) {
    const summary = renderToStaticMarkup(React.createElement(PortfolioTossWebSummary, { data: unavailableTossWeb(status) }));
    assert.match(summary, status === "ok" ? /조회 완료/ : /조회 실패/);
    assert.doesNotMatch(summary, /세션 파일|session|형식|차단/);
  }
});

regression("normal rule 2: manual balance-only choice is kept when another account has a curve", async () => {
  const good = page([[0, 1], []]);
  let deliver!: (value: PortfolioPageData) => void;
  const run = load({ snapshots: async () => good, overview: () => new Promise(resolve => { deliver = resolve; }) });
  await tick();
  run.selectAccount("fixture_1");
  deliver(good); await tick();
  assert.equal(run.state.selected, "fixture_1");
  run.state.cleanup!();
});

regression("normal rules 1/3: manual reload disposes the old projection before restarting reads", () => {
  const calls: string[] = [];
  const reload = execute<() => void>(`${declaration("reload")} return reload;`, {
    revaluationScheduler: {dispose() { calls.push("dispose"); }},
    setProjectionBatch(value: unknown) { assert.equal(value, null); calls.push("clear"); },
    setPricingChangeSequence(update: (n: number) => number) { assert.equal(update(1), 2); calls.push("projection"); },
    setPageBusy(value: boolean) { assert.equal(value, false); }, data: page([[0]]),
    setReloadSequence(update: (n: number) => number) { assert.equal(update(1), 2); calls.push("reads"); },
  });
  reload();
  assert.deepEqual(calls, ["dispose", "clear", "projection", "reads"]);
});

test("SW-P5-F4 r1–r3 regression table", async t => {
  for (const row of regressionCases) await t.test(row.name, row.run);
});
