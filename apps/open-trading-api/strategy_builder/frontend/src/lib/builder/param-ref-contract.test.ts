import test from "node:test";
import assert from "node:assert/strict";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import yaml from "js-yaml";
import { resolveParamRef } from "./resolveParamRef";
import cases from "./param-ref-cases.json";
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
  assert.deepEqual(failures, []);
});
