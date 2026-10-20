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
    setData: (value: PortfolioPageData) => { data = value; }, setSelectedAccount() {},
    userSelectedAccount: { current: false }, defaultTwrAccount: () => "", portfolioErrorMessage: String,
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
function runStale(kind: "holding_generation" | "pricing_revision") {
  const calls: string[] = [];
  let data: PortfolioPageData | null = page("G0");
  let sequence = 0;
  const run = execute<(signal: AbortSignal) => Promise<unknown>>(`return (${executeProjection});`, {
    projectionInput: { request: {} }, data, PortfolioProjectionStale,
    getPortfolioProjection: async () => { throw new PortfolioProjectionStale(kind, "G1"); },
    getPortfolioOverview: async () => { calls.push("overview"); return page("G1"); },
    getPortfolioSnapshots: async () => { calls.push("snapshots"); return page("G1"); },
    setData: (value: PortfolioPageData) => { data = value; },
    setPricingChangeSequence: (update: (current: number) => number) => { sequence = update(sequence); },
  });
  return { run, calls, data: () => data, sequence: () => sequence };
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
