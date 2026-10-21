import test from "node:test";
import assert from "node:assert/strict";
import React, { createElement } from "react";
import { getIndicatorById } from "./constants";
import { renderToStaticMarkup } from "react-dom/server";
import yaml from "js-yaml";
import { resolveParamRef } from "./resolveParamRef";
import allCases from "./param-ref-cases.json";
import { f10Cases, referenceDocument } from "./param-ref-fixture";
import type { ParamValue } from "@/types/file";
import { deriveAlgorithmGraphFromLegacy } from "./algorithmGraph";
import { movingAverageValidationErrors } from "./movingAverageValidation";
import { movingAverageRuntimeParamLimits } from "./yamlImporter";
const cases = allCases.filter(row => !('f10' in row)) as { id: string; location: string; default: ParamValue; status: string; kind: string; left: string; right?: ParamValue; output?: string; noIndicators?: boolean; expectedValue?: ParamValue }[];
import { parseYamlToBuilderState } from "./yamlImporter";
import { buildYamlStrategy } from "./yamlSerializer";
import { ConditionBuilder } from "../../components/board/builder/editors/ConditionBuilder";
import { IndicatorSelector } from "../../components/board/builder/editors/IndicatorSelector";

// One shared table: r5's nine rows, output preservation, three scope summaries, controls.
// Rust consumes this exact JSON too. Keep every failure in the before/after log.
test("SW-P16-F9 shared reference table: display and document round-trip", () => {
  const failures: string[] = [];
  for (const row of cases) {
    try {
      const path = row.location === "id" || row.location.startsWith("params.")
        ? `strategy.indicators[].${row.location}` : `strategy.entry.conditions[].${row.location}`;
      const resolved = resolveParamRef(path, "$r", row.default === null ? [] : [{ name: "r", defaultValue: row.default }],
        { indicatorAliases: [{ alias: "bands" }], textEventField: row.left === "event.order_id" ? "order_id" : undefined });
      assert.equal(resolved.status, row.status, "binding acceptance");
      assert.equal(resolved.kind, row.kind, "binding kind");
      if (row.status === "resolved") assert.equal(resolved.value, row.expectedValue ??
        (["fundamental", "session", "event"].includes(row.kind) ? String(row.default).split(".")[1] : row.default), "binding value");
      const cond: Record<string, unknown> = { indicator: row.left, operator: "equals", compare_to: row.right ?? 20 };
      const ind: Record<string, unknown> = { id: "bollinger", alias: "bands", params: { period: 20, std: 2 }, output: "middle" };
      if (row.location === "id") { ind.id = "$r"; ind.output = "value"; }
      else if (row.location === "params.period") ind.params = { period: "$r", std: 2 };
      else cond[row.location] = "$r";
      if (row.output) cond.compare_output = row.output;
      if (row.location === "candle_offset_bars") cond.candle_reference = "closed_offset";
      const doc = { version: "1.2", metadata: { name: "F9" }, strategy: {
        id: "f9", builder_mode: "stage_builder", params: row.default === null ? {} : { r: { default: row.default } },
        indicators: row.noIndicators ? [] : [ind], entry: { logic: "AND", conditions: [cond] },
      } };
      const { state } = parseYamlToBuilderState(yaml.dump(doc));
      const stored = buildYamlStrategy(state);
      if (row.location === "id" || row.location === "params.period") {
        assert.equal(row.location === "id" ? stored.strategy.indicators[0].id : stored.strategy.indicators[0].params.period, "$r");
      } else {
        const saved = stored.strategy.entry.conditions[0] as unknown as Record<string, unknown>;
        assert.equal(saved[row.location], "$r", "reference preserved");
        if (row.output) assert.equal(saved.compare_output, row.output, "compare_output preserved");
      }
      const common = { onAddIndicator: () => {}, createIndicator: () => null, runtimeParams: state.algorithm.runtimeParams };
      const html = row.location === "id" || row.location === "params.period"
        ? renderToStaticMarkup(createElement(IndicatorSelector, { ...common, selectedIndicators: state.indicators,
          onUpdateIndicator: () => {}, onRemoveIndicator: () => {}, strategyGoal: "", entry: state.entry,
          trading: state.trading, exit: state.exit, graph: state.algorithm.graph, onOpenStage: () => {} }))
        : renderToStaticMarkup(createElement(ConditionBuilder, { ...common, title: "진입", stage: "entry", conditionGroup: state.entry,
          indicators: state.indicators, onAddCondition: () => {}, onUpdateCondition: () => {}, onRemoveCondition: () => {},
          onReorderConditions: () => {}, onSetLogic: () => {} }));
      if (row.status === "resolved") assert.doesNotMatch(html, /실행 시 거부|해석 불가/, "accepted value is not labelled rejected");
      if (row.status === "unresolved") assert.match(html, /참조: \$r\(해석 불가\)/);
      else if (row.status === "rejected") assert.match(html, /참조: \$r = .*\(실행 시 거부\)/);
      else if (row.kind === "price") assert.match(html, new RegExp(`aria-label="오른쪽 가격 필드"[^>]*>[\\s\\S]*?<option value="${row.default}" selected="">`));
      else if (row.kind === "fundamental" || row.kind === "session" || row.kind === "event") {
        assert.match(html, new RegExp(`<option value="${String(row.default).split('.')[1]}" selected="">`));
        if (row.right) assert.match(html, /<option value="BUY" selected="">/);
      } else if (row.kind === "string" && row.left === "event.order_id") assert.match(html, /aria-label="오른쪽 주문번호"[^>]*value="high"/);
      else if (row.kind === "indicator_id") assert.doesNotMatch(html, /확인 불가|해석 불가/);
      else if (row.output) assert.match(html, /<option value="bands::upper" selected="">/);
      if (row.location.startsWith("candle_") || row.location === "series_target") {
        const summary = html.match(/<summary[\s\S]*?<\/summary>/)?.[0] ?? "";
        if (row.status !== "resolved") assert.match(summary, /참조: \$r.*\((해석 불가|실행 시 거부)\)/);
        else assert.match(summary, /outside/);
      }
      console.log(`${row.id}: PASS`);
    } catch (error) { failures.push(row.id); console.log(`${row.id}: FAIL ${String(error)}`); }
  }
  for (const row of f10Cases) {
    try {
      const doc = referenceDocument(row);
      const text = yaml.dump(doc);
      const { state } = parseYamlToBuilderState(text);
      const stage = row.stage ?? "entry";
      const group = state[stage]!;
      const stored = buildYamlStrategy(state);
      const saved = stored.strategy[stage]!.conditions[0] as unknown as Record<string, unknown>;
      if (row.location === "indicator_output") assert.equal(stored.strategy.indicators[0].output, row.raw);
      else if (row.location === "id" || row.location.startsWith("params.")) {
        assert.deepEqual(row.location === "id" ? stored.strategy.indicators[0].id : stored.strategy.indicators[0].params[row.location.slice(7)], row.raw, "raw indicator binding preserved");
      } else assert.deepEqual(saved[row.location], row.raw, "raw condition value preserved");
      for (const key of row.omitKeys ?? []) assert.equal(saved[key], undefined, `${key} not inserted`);
      const path = row.location === "id" || row.location.startsWith("params.") ? `strategy.indicators[].${row.location}` : `strategy.${stage}.conditions[].${row.location}`;
      if (!["output", "compare_output", "indicator_output"].includes(row.location)) {
        const result = resolveParamRef(path, row.raw, state.algorithm.runtimeParams, {
          indicatorAliases: state.indicators, textEventField: row.condition?.indicator === "event.side" ? "side" : undefined,
        });
        assert.equal(result.status, row.status, "engine acceptance");
        assert.equal(result.kind, row.kind, "engine kind");
        if (row.expectedValue !== undefined) assert.equal(result.value, row.expectedValue, "engine value");
      }
      const common = { onAddIndicator: () => {}, createIndicator: () => null, runtimeParams: state.algorithm.runtimeParams };
      // Exercise the existing free-text branch with an expanded card. The current
      // catalog supplies options for source; omit those only in this widget probe.
      const definition = row.inputPlaceholder ? getIndicatorById("maximum")!.params.find(p => p.name === "source")! : undefined;
      const options = definition?.options;
      const useState = React.useState;
      let hook = 0;
      if (definition) {
        delete definition.options;
      }
      if (definition || row.expand) {
        React.useState = ((initial: unknown) => ++hook === 2 ? [state.indicators[0].id, () => {}] : useState(initial)) as typeof useState;
      }
      let html: string;
      try { html = row.location === "id" || row.location === "indicator_output" || row.location.startsWith("params.")
        ? renderToStaticMarkup(createElement(IndicatorSelector, { ...common, selectedIndicators: state.indicators, onUpdateIndicator: () => {}, onRemoveIndicator: () => {}, strategyGoal: "", entry: state.entry, trading: state.trading, exit: state.exit, graph: state.algorithm.graph, onOpenStage: () => {} }))
        : renderToStaticMarkup(createElement(ConditionBuilder, { ...common, title: stage, stage, conditionGroup: group, indicators: state.indicators, onAddCondition: () => {}, onUpdateCondition: () => {}, onRemoveCondition: () => {}, onReorderConditions: () => {}, onSetLogic: () => {} }));
      } finally { React.useState = useState; if (definition) definition.options = options; }
      if (row.status === "resolved") assert.doesNotMatch(html, /실행 시 거부|해석 불가/);
      else assert.match(html, /실행 시 거부/);
      if (row.select) {
        const select = html.match(new RegExp(`aria-label="${row.select.label}"[^>]*>([\\s\\S]*?)</select>`))?.[1] ?? "";
        const selected = [...select.matchAll(/<option value="([^"]*)" selected="">([\s\S]*?)<\/option>/g)];
        assert.equal(selected.length, 1, "one selected option");
        assert.equal(selected[0][1], row.select.value);
        assert.ok(selected[0][2].includes(row.select.text), selected[0][2]);
      }
      if (row.summary) assert.ok((html.match(/<summary[\s\S]*?<\/summary>/)?.[0] ?? "").includes(row.summary), "scope summary");
      if (row.inputLabel) assert.match(html, new RegExp(`placeholder="[^"]*실행 시 거부[^>]*aria-label="${row.inputLabel}"[^>]*value=""`));
      if (row.inputPlaceholder) {
        assert.doesNotMatch(html, /value="[^"]*실행 시 거부/);
        assert.match(html, /placeholder="[^"]*실행 시 거부/);
      }
      if (row.id === "f10-hidden-offset") {
        const graph = deriveAlgorithmGraphFromLegacy({ ...state, entry: { ...state.entry, conditions: [{ ...group.conditions[0], isCandlestick: true, candlestickAlias: "doji" }] } });
        assert.equal(graph.nodes.find(n => n.kind === "condition" && n.data?.mode === "condition")?.data?.candle_offset_bars, "$r", "candlestick graph preserves rejected offset binding");
      }
      if (row.validation) {
        // P17 계약: 해석 불가·거부된 기간은 건너뛰지 않고 사전 거부한다(표시는 별개).
        assert.match(movingAverageValidationErrors(state, "1d")[0] ?? "", /기간은 1 이상의 정수/, "graph MA validation rejects the invalid binding");
        assert.match(movingAverageValidationErrors(state, "1d", {}, "server_yaml")[0] ?? "", /기간은 1 이상의 정수/, "invalid period rejected for server yaml");
        assert.deepEqual(movingAverageRuntimeParamLimits(text, {}, "1d"), {}, "invalid binding not offered an MA limit");
      }
      console.log(`${row.id}: PASS`);
    } catch (error) { failures.push(row.id); console.log(`${row.id}: FAIL ${String(error)}`); }
  }
  assert.deepEqual(failures, []);
});
