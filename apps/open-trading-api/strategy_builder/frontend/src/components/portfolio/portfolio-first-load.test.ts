import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import ts from "typescript";
import { portfolioProjectionScope, portfolioRevaluationIdentity } from "./portfolio-revaluation-scheduler";
import type { PortfolioPageData } from "@/lib/api/portfolio";
import { getPortfolioProjection, PortfolioProjectionStale, portfolioProjectionStale } from "@/lib/api/pricing";

// FIRST-LOAD-PF ①: execute the actual Panel load effect and projection input
// memo. /snapshots returns the previous cache (G0) while a fast refresh runs;
// /overview joins it and returns G1. No projection may be bound to G0.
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
function execute<T>(code: string, deps: Record<string, unknown>): T {
  const js = ts.transpileModule(code, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS } }).outputText;
  return new Function(...Object.keys(deps), js)(...Object.values(deps)) as T;
}
const call = (text: string) => find(node => ts.isCallExpression(node) && ["useEffect", "useMemo"].includes(node.expression.getText(source)) && node.getText(source).includes(text)).getText(source);
const loadEffect = call("const cached = await getPortfolioSnapshots");
const inputMemo = call("const accounts = data.valuations.map");
const page = (generation: string) => ({ holding_generation: generation, valuation_generation: `v-${generation}`, valuations: [{ account_ref: "fixture_0" }] }) as unknown as PortfolioPageData;
const tick = () => new Promise<void>(resolve => setImmediate(resolve));

test("FIRST-LOAD-PF first projection waits for overview and binds the refreshed generation", async () => {
  let data: PortfolioPageData | null = null;
  let pageBusy = true;
  let deliverFresh!: (value: PortfolioPageData) => void;
  execute(loadEffect, {
    useEffect: (callback: () => unknown) => callback(), AbortController,
    getPortfolioSnapshots: async () => page("G0"),
    getPortfolioOverview: () => new Promise<PortfolioPageData>(resolve => { deliverFresh = resolve; }),
    setPageBusy: (value: boolean) => { pageBusy = value; }, setError: (message: string) => assert.equal(message, ""),
    setData: (value: PortfolioPageData | ((previous: PortfolioPageData | null) => PortfolioPageData)) => { data = typeof value === "function" ? value(data) : value; }, setSelectedAccount() {},
    keepLastPerformance: (_: unknown, fresh: PortfolioPageData) => fresh, shownPage: { current: null }, pageOrder: { current: { issued: 0, applied: 0 } },
    applyPortfolioPage: (_: unknown, fresh: PortfolioPageData, set: (value: PortfolioPageData) => void) => set(fresh),
    userSelectedAccount: { current: false }, defaultTwrAccount: () => "", portfolioErrorMessage: String,
    getPortfolioPublicPerformance: () => new Promise(() => {}), setPublicPerformance() {}, setPublicFailed() {}, setPublicBusy() {},
    setTimeout: () => 0, clearTimeout() {}, RETRY_MS: 30_000, REFRESH_MIN_MS: 60_000, REFRESH_MAX_MS: 600_000, reloadSequence: 0,
  });
  const input = () => execute<{ request: { holding_generation: string } } | null>(`return ${inputMemo};`, {
    useMemo: (factory: () => unknown) => factory(), data, pageBusy,
    krQuotes: { byCode: {} }, usAuthority: undefined, krCodes: [], usCodes: [], krSession: "UN",
    effectiveUsSession: "regular", batchPricingRevision: "", pricingChangeSequence: 0, afterCostEnabled: false,
    portfolioRevaluationIdentity, portfolioProjectionScope,
  });
  await tick();
  assert.equal((data as PortfolioPageData | null)?.holding_generation, "G0");
  assert.equal(input(), null, "cached generation must not start a projection while the refresh is pending");
  deliverFresh(page("G1"));
  await tick();
  assert.equal(input()?.request.holding_generation, "G1");
});

// FIRST-LOAD-PF-F1: a generation/revision race is a 200 stale signal, not 409.
test("FIRST-LOAD-PF-F1 stale projection signal is decoded and malformed signals fail", async (t) => {
  assert.equal(portfolioProjectionStale({ schema_version: 2, projections: [] }), null);
  assert.throws(() => portfolioProjectionStale({ schema_version: 2, stale: "other", holding_generation: "G1" }));
  const originalFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = originalFetch; });
  globalThis.fetch = async () => new Response(JSON.stringify({ status: "success", data: { schema_version: 2, stale: "holding_generation", holding_generation: "G1" } }), { status: 200, headers: { "content-type": "application/json" } });
  await assert.rejects(getPortfolioProjection({ venue_axis: "UN", holding_generation: "G0", accounts: [] }), (cause: unknown) =>
    cause instanceof PortfolioProjectionStale && cause.stale === "holding_generation" && cause.holdingGeneration === "G1");
});

const executeProjection = find(node => ts.isArrowFunction(node) && node.parameters[0]?.name.getText(source) === "signal" && node.getText(source).includes("response = await getPortfolioProjection(projectionInput.request, signal)")).getText(source);
// A previously accepted R0 batch (12.34%) is on screen when the stale signal arrives.
const acceptedBatchDeclaration = find(node => ts.isVariableDeclaration(node) && node.name.getText(source) === "acceptedBatch").getText(source);
const scope = "scope-G0";
const shownBatch = (batch: unknown) => execute<unknown>(`const ${acceptedBatchDeclaration}; return acceptedBatch;`, { projectionBatch: batch, projectionInput: { scope } });
const r0 = { response: { pricing_revision: "R0", projections: [{ projected_after_cost_return_pct: "12.34" }] }, scope };
function runStale(kind: "holding_generation" | "pricing_revision", overviewFails = false) {
  const calls: string[] = [];
  let data: PortfolioPageData | null = page("G0");
  let sequence = 0;
  let batch: unknown = r0;
  const run = execute<(signal: AbortSignal) => Promise<unknown>>(`return (${executeProjection});`, {
    projectionInput: { request: {} }, data, PortfolioProjectionStale,
    getPortfolioProjection: async () => { throw new PortfolioProjectionStale(kind, "G1"); },
    getPortfolioOverview: async () => { calls.push("overview"); if (overviewFails) throw new Error("overview failed"); return page("G1"); },
    getPortfolioSnapshots: async () => { calls.push("snapshots"); return page("G1"); },
    setData: (value: PortfolioPageData | ((previous: PortfolioPageData | null) => PortfolioPageData)) => { data = typeof value === "function" ? value(data) : value; },
    keepLastPerformance: (_: unknown, fresh: PortfolioPageData) => fresh, shownPage: { current: null }, pageOrder: { current: { issued: 0, applied: 0 } }, setSelectedAccount() {}, userSelectedAccount: { current: false },
    applyPortfolioPage: (_: unknown, fresh: PortfolioPageData, set: (value: PortfolioPageData) => void) => set(fresh),
    setPricingChangeSequence: (update: (current: number) => number) => { sequence = update(sequence); },
    setProjectionBatch: (value: unknown) => { batch = value; },
  });
  return { run, calls, data: () => data, sequence: () => sequence, shown: () => shownBatch(batch) };
}

test("FIRST-LOAD-PF-F1 stale holding generation reloads through overview, never snapshots", async () => {
  const state = runStale("holding_generation");
  await assert.rejects(state.run(new AbortController().signal), PortfolioProjectionStale);
  assert.deepEqual(state.calls, ["overview"]);
  assert.equal(state.data()?.holding_generation, "G1");
});

test("FIRST-LOAD-PF-F1 stale pricing revision reruns without a page reload", async () => {
  const state = runStale("pricing_revision");
  await assert.rejects(state.run(new AbortController().signal), PortfolioProjectionStale);
  assert.deepEqual(state.calls, []);
  assert.equal(state.sequence(), 1);
});

// FIRST-LOAD-PF-F2: a batch the server declared stale must leave the screen at
// once — before, and regardless of, the recalculation (delayed or failing).
test("FIRST-LOAD-PF-F2 stale pricing revision removes the shown R0 costs while recalculation is pending", async () => {
  const state = runStale("pricing_revision");
  assert.equal(state.shown(), r0.response);
  await assert.rejects(state.run(new AbortController().signal), PortfolioProjectionStale);
  assert.equal(state.shown(), null); // no recalculation has completed
});

test("FIRST-LOAD-PF-F2 stale holding generation removes the shown costs even when reloading fails", async () => {
  const state = runStale("holding_generation", true);
  await assert.rejects(state.run(new AbortController().signal), /overview failed/);
  assert.equal(state.data()?.holding_generation, "G0");
  assert.equal(state.shown(), null);
});

test("FIRST-LOAD-PF-F2 a pricing revision saved on any page removes the shown costs before recalculating", () => {
  let batch: unknown = r0;
  let sequence = 0;
  let notify!: () => void;
  execute(call("subscribePricingRevision("), {
    useEffect: (callback: () => unknown) => callback(),
    subscribePricingRevision: (callback: () => void) => { notify = callback; return () => {}; },
    setProjectionBatch: (value: unknown) => { batch = value; },
    setPricingChangeSequence: (update: (current: number) => number) => { sequence = update(sequence); },
  });
  notify();
  assert.equal(sequence, 1);
  assert.equal(shownBatch(batch), null);
});

// FIRST-LOAD-PF-F2 sweep: a batch past its server revaluation deadline is expired.
const failedCallback = find(node => ts.isArrowFunction(node) && node.parameters[0]?.name.getText(source) === "cause" && node.getText(source).includes("setProjectionError(portfolioErrorMessage(cause))")).getText(source);
function failWith(batch: { response: { next_revaluation_at: string | null } }) {
  let current: unknown = batch;
  execute<(cause: unknown) => void>(`return (${failedCallback});`, {
    setProjectionError() {}, portfolioErrorMessage: String,
    setProjectionBatch: (update: (value: unknown) => unknown) => { current = update(current); },
  })(new Error("refresh failed"));
  return current;
}

test("FIRST-LOAD-PF-F2 a failed refresh drops an expired batch but keeps a still-valid one", () => {
  assert.equal(failWith({ response: { next_revaluation_at: new Date(Date.now() - 1000).toISOString() } }), null);
  const valid = { response: { next_revaluation_at: new Date(Date.now() + 60_000).toISOString() } };
  assert.equal(failWith(valid), valid);
});

// FIRST-LOAD-PF-F2 sweep: pricing settings rows belong to the account the server answered for.
const settingsSource = ts.createSourceFile("PricingSettingsPanel.tsx", readFileSync(new URL("../settings/PricingSettingsPanel.tsx", import.meta.url), "utf8"), ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
function settingsDeclaration(name: string): string {
  let found = "";
  const visit = (node: ts.Node) => {
    if (!found && ts.isVariableDeclaration(node) && node.name.getText(settingsSource) === name) found = node.getText(settingsSource);
    else ts.forEachChild(node, visit);
  };
  visit(settingsSource);
  assert.ok(found, name);
  return found;
}
test("FIRST-LOAD-PF-F2 pricing settings never show account A rows under a newly selected account B", () => {
  const shownRows = (selectedAccount: string) => execute<unknown[]>(`const ${settingsDeclaration("selectedSettings")}; const ${settingsDeclaration("rows")}; return rows;`, {
    useMemo: (factory: () => unknown) => factory(), selectedAccount,
    settings: { selected_account_ref: "acct_A", rows: [{ row_id: "kiwoom.kr.stock.krx" }], warnings: [] },
  });
  assert.equal(shownRows("acct_A").length, 1);
  assert.deepEqual(shownRows("acct_B"), []); // B is loading or its load failed
});
