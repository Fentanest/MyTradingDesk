import "@/test-support/network-isolation";
import { mergeSearchResults } from "@/lib/api/desk-symbols";
import { searchWithPartialRetry } from "@/lib/api/search-results";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import ts from "typescript";
import { watchBotDailyBarContext } from "./daily-bar-context";
import { watchBotErrorMessage } from "./workspace-display";
import { US_CHART_HTTP_TIMEOUT_MS, withDeskRequestTimeout } from "@/components/markets/shared/desk/live/request-timeout";

// Execute real request closures with deferred reads; no DOM, network or order calls.
// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Value = any;
function source(file: string) {
  return ts.createSourceFile(file, readFileSync(new URL(`./${file}`, import.meta.url), "utf8"), ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
}
function variable(file: string, name: string) {
  const tree = source(file);
  let found: ts.VariableDeclaration | undefined;
  function visit(node: ts.Node) {
    if (ts.isVariableDeclaration(node) && node.name.getText(tree) === name) found = node;
    ts.forEachChild(node, visit);
  }
  visit(tree);
  assert.ok(found?.initializer, `${file}:${name}`);
  return found.initializer.getText(tree);
}
function compile(code: string, context: Record<string, Value>) {
  const js = ts.transpileModule(code, { compilerOptions: { target: ts.ScriptTarget.ES2022 } }).outputText;
  return new Function(...Object.keys(context), js)(...Object.values(context));
}
function deferred() {
  let resolve!: (value: Value) => void;
  const promise = new Promise<Value>((yes) => { resolve = yes; });
  return { promise, resolve };
}
const flush = async () => { for (let i = 0; i < 12; i++) await Promise.resolve(); };
test("종목 차트의 끝나지 않는 요청은 실패 표시로 끝나고 화면 이탈 시 취소된다", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const tree = source("WatchBotStockChart.tsx");
  let effect = "";
  function visit(node: ts.Node) {
    if (ts.isCallExpression(node) && node.expression.getText(tree) === "useEffect"
      && node.arguments[0]?.getText(tree).includes("setLoading(true)")) effect = node.arguments[0].getText(tree);
    ts.forEachChild(node, visit);
  }
  visit(tree);
  assert.ok(effect);
  let loading = false, error: string | null = null, signal: AbortSignal | undefined;
  const pending = deferred();
  const run = compile(`return ${effect};`, {
    AbortController, withDeskRequestTimeout, US_CHART_HTTP_TIMEOUT_MS,
    code: "005930", market: "kr", exchange: undefined, venue: "J", period: "D", theme: "light",
    setLoading: (value: boolean) => { loading = value; }, setError: (value: string | null) => { error = value; },
    getDeskHistorySeries: (_args: Value, options: { signal: AbortSignal }) => { signal = options.signal; return pending.promise; },
    candlesRef: { current: [] }, candleRef: { current: null }, volumeRef: { current: null }, chartRef: { current: null },
    directionColors: () => ({}), applyMarkers() {}, applyCandles: (rows: unknown[]) => rows.length,
  });
  const cleanup = run();
  assert.equal(loading, true);
  t.mock.timers.tick(US_CHART_HTTP_TIMEOUT_MS);
  await flush();
  assert.equal(signal?.aborted, true);
  assert.equal(loading, false);
  assert.equal(error, "차트를 불러오지 못했습니다.");
  cleanup();
  const leave = run();
  leave();
  assert.equal(signal?.aborted, true);
  pending.resolve({ candles: [] });
  await flush();
  assert.equal(error, null, "이전 요청과 화면 이탈 뒤 응답은 상태를 바꾸지 않는다");
});
test("기준선 토글은 차트 조회 effect를 다시 돌리지 않는다", () => {
  const text = source("WatchBotStockChart.tsx").getText();
  const load = /\}, \[(applyCandles[^\]]*)\]\);/.exec(text);
  assert.ok(load && !load[1].includes("showLines"));
  assert.match(text, /\}, \[market, theme\]\);\n\n  \/\*\* Filters/);
  assert.match(text, /showLinesRef\.current = showLines;/);
});
function controller(initialJobId: string, read: () => Promise<Value>) {
  const tree = source("useWatchBotWorkspaceController.ts");
  const reducer = tree.statements.filter((node) => ts.isFunctionDeclaration(node) && ["reducer", "initialState"].includes(node.name?.text ?? "")).map(node => node.getText(tree)).join("\n");
  const reduce = compile(`${reducer}\nreturn { reducer, initialState };`, {});
  let state = reduce.initialState("dry-run", initialJobId);
  const requested: string[] = [];
  const refresh = compile(`return ${variable("useWatchBotWorkspaceController.ts", "refresh")};`, {
    useCallback: (fn: Value) => fn, kind: "dry-run", initialJobId,
    refreshPromiseRef: { current: null }, requestVersionRef: { current: 0 }, mountedRef: { current: true }, selectedRef: { current: initialJobId },
    dispatch: (action: Value) => { state = reduce.reducer(state, action); },
    getWatchBotDashboard: async () => ({ jobs: [{ id: "known" }] }),
    getWatchBotJob: (_kind: string, id: string) => { requested.push(id); return read(); }, errorMessage: watchBotErrorMessage,
  });
  return { refresh, requested, state: () => state };
}
test("D09: 15초 폴링이 느린 종목 상세 응답을 무효화하지 않는다", async () => {
  const pending = deferred();
  let calls = 0, detail: Value, synced = 0;
  const refresh = compile(`return ${variable("WatchBotStockPage.tsx", "refresh")};`, {
    useCallback: (fn: Value) => fn, jobId: "known", stockCode: "AAPL", WATCH_BOT_WORKSPACE_KIND: "dry-run",
    inFlight: { current: null }, requestVersion: { current: 0 }, mounted: { current: true }, detailRef: { current: null },
    setPhase() {}, setStale() {}, setError() {}, setDetail: (next: Value) => { detail = next; }, setSyncedAt: () => { synced++; },
    getWatchBotStockDetail: () => { calls++; return pending.promise; }, watchBotErrorMessage,
  });
  const first = refresh(false); await flush();
  assert.equal(refresh(true), first);
  pending.resolve({ stock: { code: "AAPL" } }); await first;
  assert.equal(calls, 1); assert.equal(detail.stock.code, "AAPL"); assert.equal(synced, 1);
  await refresh(true); assert.equal(calls, 2);
});
test("D10: 없는 잡 URL은 다른 잡으로 대체하지 않고 정상 잡은 조회한다", async () => {
  const missing = controller("missing", async () => ({ config: { id: "known" } }));
  await missing.refresh();
  assert.deepEqual(missing.requested, []); assert.equal(missing.state().selectedJobId, "missing"); assert.deepEqual(missing.state().details, {});
  const normal = controller("known", async () => ({ config: { id: "known" } }));
  await normal.refresh();
  assert.deepEqual(normal.requested, ["known"]); assert.equal(normal.state().details.known.config.id, "known");
});
test("D11: 상세 실패는 이전 값·시각을 유지하며 실패 표시 후 재조회로 회복한다", async () => {
  let fail = false;
  const c = controller("known", async () => {
    if (fail) throw new Error("Failed to fetch");
    return { config: { id: "known" }, value: 7 };
  });
  await c.refresh(); const before = c.state(); fail = true; await c.refresh(true);
  assert.equal(c.state().stale, true); assert.equal(c.state().syncedAt, before.syncedAt);
  assert.equal(c.state().details.known, before.details.known); assert.equal(c.state().error, "워치봇 조회 실패");
  fail = false; await c.refresh(); assert.equal(c.state().stale, false); assert.equal(c.state().error, null);
});
function searchHarness(responses: Value[]) {
  const tree = source("WatchBotJobForm.tsx");
  const component = tree.statements.find((node) => ts.isFunctionDeclaration(node) && node.name?.text === "WatchBotStockField")!;
  let effect: ts.CallExpression | undefined;
  function visit(node: ts.Node) {
    if (ts.isCallExpression(node) && node.expression.getText(tree) === "useEffect") effect = node;
    ts.forEachChild(node, visit);
  }
  visit(component); assert.ok(effect);
  const version = { current: 0 }, calls: string[] = [];
  let results: Value[] = [], notice: string | null = null;
  const run = compile(`return ${effect.arguments[0].getText(tree)};`, {
    query: "AAPL", searchVersion: version,
    window: { setTimeout: (fn: () => void) => { fn(); return 1; }, clearTimeout() {} },
    setResults: (value: Value[]) => { results = value; }, setSearchNotice: (value: string | null) => { notice = value; }, setLoading() {},
    mergeSearchResults,
    searchDeskSymbols: (market: string, query: string, _limit: number, lifecycle: Value) =>
      searchWithPartialRetry(async () => {
        if (market === "kr") return { items: [] };
        calls.push(query);
        const response = await responses.shift();
        return { ...response, items: response.entries.map((entry: Value) => ({ market: 'us', code: entry.symbol, name: entry.name, exchange: entry.exchange })) };
      }, lifecycle, async () => {}),
  });
  return { run, calls, results: () => results, notice: () => notice };
}
test("N8: partial은 한 번 재조회하고 재조회 partial 표시를 유지하며 늦은 응답은 버린다", async () => {
  const partial = { partial: true, entries: [{ symbol: "AAPL", name: "애플", exchange: "NAS" }] };
  const normal = searchHarness([{ ...partial, partial: false }]); normal.run(); await flush();
  assert.deepEqual(normal.calls, ["AAPL"]); assert.equal(normal.notice(), null);
  const retry = searchHarness([partial, partial]); retry.run(); await flush();
  assert.deepEqual(retry.calls, ["AAPL", "AAPL"]); assert.equal(retry.notice(), "일부 결과만 표시");
  const pending = deferred();
  const late = searchHarness([partial, pending.promise]); const cleanup = late.run(); await flush();
  assert.equal(late.results()[0].code, "AAPL"); cleanup();
  pending.resolve({ entries: [{ symbol: "OLD", exchange: "NAS" }], partial: false }); await flush();
  assert.equal(late.results()[0].code, "AAPL"); assert.match(late.notice()!, /일부 결과만 표시/);
});
test("N6: 확인 전·취소 때 무호출이며 확인 때만 한 번 호출한다", () => {
  let confirmation: Value = null, calls = 0, opened = false;
  const context = {
    viewportMode: "desktop", setConfirmation: (value: Value) => { confirmation = value; },
    confirmationSheet: { openSheet: () => { opened = true; }, closeSheet: () => { opened = false; } },
  };
  const request = compile(`return ${variable("useWatchBotConfirmation.ts", "requestConfirmation")};`, context);
  request({ action: () => calls++ }); assert.equal(calls, 0); assert.equal(opened, true);
  context.confirmationSheet.closeSheet(); assert.equal(calls, 0);
  request({ action: () => calls++ });
  compile(`return ${variable("useWatchBotConfirmation.ts", "acceptConfirmation")};`, { ...context, confirmation })();
  assert.equal(calls, 1); assert.equal(opened, false); assert.equal(confirmation, null);
});

test("P17: 전략·종목·세션 변경과 원래 선택 복귀 뒤에도 이전 봉 수를 버린다", () => {
  const tree = source("WatchBotJobForm.tsx");
  const component = tree.statements.find((node) => ts.isFunctionDeclaration(node) && node.name?.text === "WatchBotJobForm") as ts.FunctionDeclaration;
  const statements = component.body!.statements;
  const start = statements.findIndex((node) => node.getText(tree).startsWith("const dailyBarContext ="));
  const end = statements.findIndex((node) => node.getText(tree).startsWith("const availableDailyBars ="));
  const code = statements.slice(start, end + 1).map((node) => node.getText(tree)).join("\n") + "\nreturn availableDailyBars;";
  let saved: Value;
  const strategy = { id: "first" }, params = {};
  const form = { stocks: [{ code: "AAPL" }], marketSession: "regular", signalTimeframe: "1d" };
  const observation = { contextKey: watchBotDailyBarContext(strategy, form.stocks, form.marketSession, form.signalTimeframe, params), counts: { average: 0 } };
  const render = (nextStrategy = strategy, nextForm: { stocks: ReadonlyArray<{ code: string }>; marketSession: string; signalTimeframe: string } = form, nextObservation = observation) => compile(code, {
    strategy: nextStrategy, form: nextForm, params, dailyBarObservation: nextObservation, watchBotDailyBarContext,
    useState: (initial: Value) => [saved ??= initial, (next: Value) => { saved = next; }],
  });
  assert.deepEqual(render(), { average: 0 });
  for (const [changedStrategy, changedForm] of [
    [{ id: "second" }, form], [strategy, { ...form, stocks: [{ code: "MSFT" }] }], [strategy, { ...form, marketSession: "after" }],
  ] as const) {
    assert.equal(render(changedStrategy, changedForm), undefined);
    assert.equal(render(), undefined);
    assert.equal(render(), undefined);
    // A newly delivered observation can be used; the invalidated object cannot.
    assert.deepEqual(render(strategy, form, { ...observation }), { average: 0 });
  }
});
