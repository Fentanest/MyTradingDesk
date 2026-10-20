import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import ts from "typescript";
import { portfolioProjectionScope, portfolioRevaluationIdentity } from "./portfolio-revaluation-scheduler";
import type { PortfolioPageData } from "@/lib/api/portfolio";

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
