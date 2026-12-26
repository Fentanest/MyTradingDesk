import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

import { executeStrategy } from "../api/strategies";
import * as algorithmGraphAdapter from "./algorithmGraph";
import * as constantsAdapter from "./constants";
import { ensureAlgorithmState } from "./algorithmGraph";
import { getIndicatorById } from "./constants";
import * as movingAverageValidationAdapter from "./movingAverageValidation";
import { movingAverageValidationErrors } from "./movingAverageValidation";
import * as resolveParamRefAdapter from "./resolveParamRef";
import * as riskValidationAdapter from "./riskValidation";
import { riskManagementErrors } from "./riskValidation";
import * as runtimeSupportAdapter from "./runtimeSupport";
import { graphHasLiveOnlyTrigger } from "./runtimeSupport";
import * as yamlImporterAdapter from "./yamlImporter";
import { parseYamlToBuilderState } from "./yamlImporter";
import * as yamlNormalizationAdapter from "./yamlNormalization";
import * as yamlSerializerAdapter from "./yamlSerializer";
import { buildYamlStrategy, buildYamlString } from "./yamlSerializer";
import * as indexAdapter from "./index";

import * as algorithmGraphCanonical from "@/generated/frontend-shared/strategy/algorithmGraph";
import * as constantsCanonical from "@/generated/frontend-shared/strategy/constants";
import * as movingAverageValidationCanonical from "@/generated/frontend-shared/strategy/movingAverageValidation";
import * as resolveParamRefCanonical from "@/generated/frontend-shared/strategy/resolveParamRef";
import * as riskValidationCanonical from "@/generated/frontend-shared/strategy/riskValidation";
import * as runtimeSupportCanonical from "@/generated/frontend-shared/strategy/runtimeSupport";
import * as yamlImporterCanonical from "@/generated/frontend-shared/strategy/yamlImporter";
import * as yamlNormalizationCanonical from "@/generated/frontend-shared/strategy/yamlNormalization";
import * as yamlSerializerCanonical from "@/generated/frontend-shared/strategy/yamlSerializer";

const runtimeExports = (module: object): Record<string, unknown> => module as Record<string, unknown>;

const ADAPTERS: Array<[string, object, object]> = [
  ["algorithmGraph", algorithmGraphAdapter, algorithmGraphCanonical],
  ["constants", constantsAdapter, constantsCanonical],
  ["movingAverageValidation", movingAverageValidationAdapter, movingAverageValidationCanonical],
  ["resolveParamRef", resolveParamRefAdapter, resolveParamRefCanonical],
  ["riskValidation", riskValidationAdapter, riskValidationCanonical],
  ["runtimeSupport", runtimeSupportAdapter, runtimeSupportCanonical],
  ["yamlImporter", yamlImporterAdapter, yamlImporterCanonical],
  ["yamlNormalization", yamlNormalizationAdapter, yamlNormalizationCanonical],
  ["yamlSerializer", yamlSerializerAdapter, yamlSerializerCanonical],
];

test("builder distribution adapters re-export canonical frontend-shared strategy symbols", () => {
  for (const [name, adapter, canonical] of ADAPTERS) {
    const adapterExports = runtimeExports(adapter);
    const canonicalExports = runtimeExports(canonical);
    assert.deepEqual(
      Object.keys(adapterExports).sort(),
      Object.keys(canonicalExports).sort(),
      `${name}: export surface`,
    );
    for (const key of Object.keys(canonicalExports)) {
      assert.strictEqual(adapterExports[key], canonicalExports[key], `${name}.${key}`);
    }
  }
  for (const [name, canonical] of [
    ["constants", constantsCanonical],
    ["yamlImporter", yamlImporterCanonical],
    ["yamlSerializer", yamlSerializerCanonical],
  ] as const) {
    const canonicalExports = runtimeExports(canonical);
    for (const key of Object.keys(canonicalExports)) {
      assert.strictEqual(runtimeExports(indexAdapter)[key], canonicalExports[key], `index.${name}.${key}`);
    }
  }
});

const SMOKE_YAML = `version: '1.0'
metadata: {name: Builder Shared Smoke}
strategy: {id: builder_shared_smoke, indicators: [{id: sma, alias: average, params: {period: 20}}], entry: {logic: AND, conditions: [{indicator: close, operator: greater_than, compare_to: average}]}, exit: {logic: AND, conditions: [{indicator: average, operator: less_than, compare_to: 0}]}}
`;

test("builder shared adapter smoke: import/export, algorithm, risk, runtime and MA validation", () => {
  const { state } = parseYamlToBuilderState(SMOKE_YAML);
  assert.equal(getIndicatorById(state.indicators[0].indicatorId)?.category, "moving_average");
  const algorithm = ensureAlgorithmState(state);
  assert.ok(algorithm.graph.nodes.some((node) => node.kind === "indicator"));
  const exported = buildYamlString(state);
  assert.equal(parseYamlToBuilderState(exported).state.indicators[0].alias, "average");
  assert.deepEqual(riskManagementErrors(state.risk, buildYamlStrategy(state).risk), []);
  assert.equal(graphHasLiveOnlyTrigger(algorithm.graph.entrypoints), false);
  assert.deepEqual(movingAverageValidationErrors(state, "1d"), []);
});

function mockFetch(t: { after(fn: () => void): void }) {
  const oldFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = oldFetch; });
  let current = "";
  let methods: string[] = [];
  globalThis.fetch = async (_url, init) => {
    const method = init?.method ?? "GET";
    methods.push(method);
    return new Response(JSON.stringify(method === "GET"
      ? { success: true, data: { yaml: current } }
      : { status: "success", results: [] }), { status: 200 });
  };
  return (yaml: string) => {
    current = yaml;
    methods = [];
    return methods;
  };
}

const flowYaml = (period: string, timeframe = "context") => `version: '1.0'
metadata: {name: Period limit}
strategy: {id: period_limit, indicators: [{id: sma, alias: average, params: {period: ${period}}}], entry: {logic: AND, conditions: [{indicator: close, operator: greater_than, compare_to: average, series_timeframe: ${timeframe}}]}, exit: {logic: AND, conditions: [{indicator: average, operator: less_than, compare_to: 0, series_timeframe: ${timeframe}}]}}
`;

const refYaml = () => `version: '1.0'
metadata: {name: Period limit}
strategy: {id: period_limit, params: {kind: {default: sma}, period: {default: 20}}, indicators: [{id: $kind, alias: average, params: {period: $period}}], entry: {logic: AND, conditions: [{indicator: close, operator: greater_than, compare_to: average}]}, exit: {logic: AND, conditions: [{indicator: average, operator: less_than, compare_to: 0}]}}
`;

const scopeCounterexample = readFileSync(new URL("./fixtures/scope-counterexample.yaml", import.meta.url), "utf8");

test("B4: executeStrategy fetches scope YAML then POSTs", async (t) => {
  const serve = mockFetch(t);
  const methods = serve(scopeCounterexample);
  await executeStrategy("server_demo", ["SYNTHETIC"], {}, undefined, "1d");
  assert.deepEqual(methods, ["GET", "POST"]);
});

test("B2: executeStrategy rejects noncanonical daily alias before POST", async (t) => {
  const serve = mockFetch(t);
  const methods = serve(flowYaml("241", "d"));
  await assert.rejects(executeStrategy("server_demo", ["005930"], {}, undefined, "15m"), /TIMEFRAME_UNSUPPORTED/);
  assert.deepEqual(methods, ["GET"]);
});

test("P6: executeStrategy posts after resolving $kind/$period overrides", async (t) => {
  const serve = mockFetch(t);
  const methods = serve(refYaml());
  await executeStrategy("server_demo", ["SYNTHETIC"], { period: 241 }, undefined, "1d");
  assert.deepEqual(methods, ["GET", "POST"]);
});

test("SW-INT1-F2: executeStrategy rejects bogus periods before POST and posts normal 20", async (t) => {
  const serve = mockFetch(t);
  for (const period of ['"bogus"', "$missing"]) {
    const methods = serve(flowYaml(period));
    await assert.rejects(executeStrategy("server_demo", ["SYNTHETIC"], {}, undefined, "1d"), /기간은 1 이상의 정수/);
    assert.deepEqual(methods, ["GET"], `${period}: execute POST 0`);
  }
  const methods = serve(flowYaml("20"));
  await executeStrategy("server_demo", ["SYNTHETIC"], {}, undefined, "1d");
  assert.deepEqual(methods, ["GET", "POST"]);
});
