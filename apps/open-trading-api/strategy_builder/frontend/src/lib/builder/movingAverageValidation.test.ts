import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { DAILY_MOVING_AVERAGE_MAX_PERIOD } from "./constants";
import { movingAveragePeriodMax, movingAverageValidationErrors } from "./movingAverageValidation";
import { movingAverageRuntimeParamLimits, parseYamlToBuilderState } from "./yamlImporter";
import { buildYamlString } from "./yamlSerializer";
import { executeStrategy } from "../api/strategies";

function source(period: number, timeframe = "context"): string {
  return `version: '1.0'
metadata:
  name: Period limit
strategy:
  id: period_limit
  indicators:
    - id: sma
      alias: average
      params:
        period: ${period}
  entry:
    logic: AND
    conditions:
      - indicator: close
        operator: greater_than
        compare_to: average
        series_timeframe: ${timeframe}
  exit:
    logic: AND
    conditions:
      - indicator: average
        operator: less_than
        compare_to: 0
        series_timeframe: ${timeframe}
`;
}

const scopeCounterexample = readFileSync(new URL("./fixtures/scope-counterexample.yaml", import.meta.url), "utf8");

test("B4: server YAML merges omitted scope with explicit 15m and allows SMA241 before execute POST", async (t) => {
  const state = parseYamlToBuilderState(scopeCounterexample).state;
  assert.equal(state.entry.conditions[0].candleScope, undefined);
  assert.equal(state.exit.conditions[0].candleScope?.timeframe, "15m");
  assert.equal(movingAveragePeriodMax(state.indicators[0], state, "1d", "server_yaml"), 500);
  assert.deepEqual(movingAverageValidationErrors(state, "1d", {}, "server_yaml"), []);
  // The imported local graph still has a context indicator (r1 B1).
  assert.match(movingAverageValidationErrors(state, "1d")[0], /period 241 > 240/);
  const oldFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = oldFetch; });
  const methods: string[] = [];
  globalThis.fetch = async (_url, init) => {
    const method = init?.method ?? "GET";
    methods.push(method);
    return new Response(JSON.stringify(method === "GET"
      ? { success: true, data: { yaml: scopeCounterexample } }
      : { status: "success", results: [] }), { status: 200 });
  };
  await executeStrategy("server_demo", ["SYNTHETIC"], {}, undefined, "1d");
  assert.deepEqual(methods, ["GET", "POST"]);
});

test("server YAML skips omitted timeframe with other metadata but rejects explicit context conflicts", () => {
  const omitted = parseYamlToBuilderState(scopeCounterexample.replace(
    "        compare_to: average\n", "        compare_to: average\n        series_target: self\n",
  )).state;
  assert.equal(omitted.entry.conditions[0].candleScope?.timeframe, "context");
  assert.equal(omitted.entry.conditions[0].sourceSeriesTimeframe, "");
  assert.deepEqual(movingAverageValidationErrors(omitted, "1d", {}, "server_yaml"), []);
  const explicit = parseYamlToBuilderState(scopeCounterexample.replace(
    "        compare_to: average\n", "        compare_to: average\n        series_timeframe: context\n",
  )).state;
  assert.throws(() => movingAverageValidationErrors(explicit, "1d", {}, "server_yaml"),
    /conflicting series_timeframe: `context` vs `15m`/);
});

test("B1: stage builder validates the transmitted context indicator graph on a daily base", async () => {
  const state = parseYamlToBuilderState(source(DAILY_MOVING_AVERAGE_MAX_PERIOD + 1, "15m")).state;
  assert.equal(movingAveragePeriodMax(state.indicators[0], state, "1d"), DAILY_MOVING_AVERAGE_MAX_PERIOD);
  assert.match(movingAverageValidationErrors(state, "1d")[0], /400일/);
  await assert.rejects(executeStrategy("local_demo", ["005930"], {}, state, "1d"), /period 241 > 240/);
});

test("daily conditions do not block a minute indicator graph (500 retained)", () => {
  const state = parseYamlToBuilderState(source(DAILY_MOVING_AVERAGE_MAX_PERIOD + 1, "1d")).state;
  const node = state.algorithm.graph.nodes.find((node) => node.kind === "indicator")!;
  node.data!.series_timeframe = "15m";
  assert.equal(movingAveragePeriodMax(state.indicators[0], state, "1d"), 500);
  assert.deepEqual(movingAverageValidationErrors(state, "1d"), []);
});

test("B2: P6 rejects noncanonical daily alias before execute POST", async (t) => {
  const yaml = source(DAILY_MOVING_AVERAGE_MAX_PERIOD + 1, "d");
  assert.throws(() => parseYamlToBuilderState(yaml), /TIMEFRAME_UNSUPPORTED/);
  const oldFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = oldFetch; });
  const methods: string[] = [];
  globalThis.fetch = async (_url, init) => {
    methods.push(init?.method ?? "GET");
    return new Response(JSON.stringify({ success: true, data: { yaml } }), { status: 200 });
  };
  await assert.rejects(executeStrategy("server_demo", ["005930"], {}, undefined, "15m"), /TIMEFRAME_UNSUPPORTED/);
  assert.deepEqual(methods, ["GET"]);
});

test("P6 preserves MA references while WTS validates server overrides before POST", async (t) => {
  const yaml = source(20).replace("  indicators:", "  params:\n    kind: {default: sma}\n    period: {default: 20}\n  indicators:")
    .replace("id: sma", "id: $kind").replace("period: 20", "period: $period");
  const params = { period: DAILY_MOVING_AVERAGE_MAX_PERIOD + 1 };
  const { state } = parseYamlToBuilderState(yaml, params);
  assert.equal(state.indicators[0].indicatorId, "$kind");
  assert.equal(state.indicators[0].params.period, "$period");
  assert.deepEqual(movingAverageRuntimeParamLimits(yaml, params, "1d"), { period: DAILY_MOVING_AVERAGE_MAX_PERIOD });
  assert.match(movingAverageValidationErrors(state, "1d", params, "server_yaml")[0], /period 241 > 240/);
  const oldFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = oldFetch; });
  const methods: string[] = [];
  globalThis.fetch = async (_url, init) => {
    methods.push(init?.method ?? "GET");
    return new Response(JSON.stringify({ success: true, data: { yaml } }), { status: 200 });
  };
  await assert.rejects(executeStrategy("server_demo", ["SYNTHETIC"], params, undefined, "1d"), /period 241 > 240/);
  assert.deepEqual(methods, ["GET"]);
});

test("YAML import exposes validation errors without reducing the original period", () => {
  const result = parseYamlToBuilderState(source(DAILY_MOVING_AVERAGE_MAX_PERIOD + 1));
  assert.equal(result.state.indicators[0].params.period, DAILY_MOVING_AVERAGE_MAX_PERIOD + 1);
  assert.equal(result.validationErrors.length, 1);
  assert.match(result.validationErrors[0], /period 241 > 240/);
});

test("YAML at the daily limit round-trips byte for byte", () => {
  const state = parseYamlToBuilderState(source(DAILY_MOVING_AVERAGE_MAX_PERIOD)).state;
  // Full graph YAML retains its stable node IDs/positions on import. Legacy
  // stage YAML rebuilds those UI details independently of period validation.
  state.algorithm.builderMode = "algorithm_graph";
  const original = buildYamlString(state);
  const restored = parseYamlToBuilderState(original);
  assert.deepEqual(restored.validationErrors, []);
  assert.equal(buildYamlString(restored.state), original);
});
