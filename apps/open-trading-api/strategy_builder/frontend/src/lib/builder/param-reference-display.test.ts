import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { parseYamlToBuilderState } from "./yamlImporter";
import { getIndicatorById } from "./constants";
import { paramInputNumber } from "../../components/board/builder/builder-workspace-model";
import { ConditionBuilder } from "../../components/board/builder/editors/ConditionBuilder";

const template = (id: string) => parseYamlToBuilderState(
  fs.readFileSync(new URL(`../../../../../backtester/templates/${id}.kis.yaml`, import.meta.url), "utf8"),
).state;

// SW-P16-F6(Astra r2 SSR 반례): 펼친 지표 입력이 참조 대신 지표 자체 기본값을 보였다 — 변동성 10→14, 단기 반전 5→20, 52주 252→20.
test("indicator inputs show the strategy parameter default for $references", () => {
  for (const [id, alias, param, expected] of [
    ["volatility_breakout", "natr", "period", 10],
    ["short_term_reversal", "gap", "period", 5],
    ["week52_high", "high52", "lookback_bars", 252],
  ] as const) {
    const state = template(id);
    const indicator = state.indicators.find((row) => row.alias === alias)!;
    assert.match(String(indicator.params[param]), /^\$/, `${id}: stored value keeps the reference`);
    const catalogDefault = getIndicatorById(indicator.indicatorId)?.params.find((row) => row.name === param)?.default as number;
    assert.notEqual(catalogDefault, expected, `${id}: fixture must differ from the indicator default`);
    assert.equal(paramInputNumber(indicator.params[param], catalogDefault, state.algorithm.runtimeParams), expected, id);
  }
  // 대조: 숫자 값은 그대로, 풀 수 없는 참조는 지표 기본값.
  assert.equal(paramInputNumber(14, 20, []), 14);
  assert.equal(paramInputNumber("$missing", 20, []), 20);
});

// 조건의 숫자 칸: `$buy_level`·`$up_days`·`$max_natr` 가 숫자 칸에 그대로 들어가 빈칸/0 으로 보였다.
test("condition number inputs show the strategy parameter default for $references", () => {
  for (const [id, expected] of [["ma_divergence", "90"], ["consecutive_moves", "5"], ["volatility_breakout", "3"]] as const) {
    const state = template(id);
    const html = renderToStaticMarkup(createElement(ConditionBuilder, {
      title: "진입 조건", stage: "entry", conditionGroup: state.entry, indicators: state.indicators,
      onAddCondition: () => {}, onAddIndicator: () => {}, createIndicator: () => null,
      onUpdateCondition: () => {}, onRemoveCondition: () => {}, onReorderConditions: () => {}, onSetLogic: () => {},
      runtimeParams: state.algorithm.runtimeParams,
    }));
    assert.match(html, new RegExp(`aria-label="오른쪽 숫자 값"[^>]*value="${expected}"|value="${expected}"[^>]*aria-label="오른쪽 숫자 값"`), id);
    assert.doesNotMatch(html, /value="\$/, `${id}: a $reference leaked into an input`);
  }
});

// SW-P16-F7(Astra r3 반례): 지표 종류가 참조($kospi_ma_type 등)인 지표 카드가 사라졌다 — 8개 중 7개.
test("indicator cards with $type references are shown, resolved or stated as unresolved", async () => {
  const { IndicatorSelector } = await import("../../components/board/builder/editors/IndicatorSelector");
  const state = template("kospi_daily_breakout_15m_scale_in");
  assert.equal(state.indicators.length, 8);
  assert.equal(state.indicators.filter((row) => row.indicatorId.startsWith("$")).length, 7, "fixture: 7 type references");
  const render = (runtimeParams: typeof state.algorithm.runtimeParams) => renderToStaticMarkup(createElement(IndicatorSelector, {
    signalTimeframe: state.signalTimeframe, selectedIndicators: state.indicators,
    onAddIndicator: () => {}, onUpdateIndicator: () => {}, onRemoveIndicator: () => {}, createIndicator: () => null,
    strategyGoal: "", entry: state.entry, trading: state.trading, exit: state.exit, graph: state.algorithm.graph,
    onOpenStage: () => {}, runtimeParams,
  }));
  const resolved = render(state.algorithm.runtimeParams);
  assert.equal(resolved.match(/지표 삭제"/g)?.length, 8, "every indicator card is rendered");
  assert.doesNotMatch(resolved, /해석 불가/);
  // 대조: 매개변수 정의가 없으면 숨기지 않고 「참조: $이름(해석 불가)」로 보인다.
  const unresolved = render([]);
  assert.equal(unresolved.match(/지표 삭제"/g)?.length, 8);
  assert.match(unresolved, /참조: \$kospi_ma_type\(해석 불가\)/);
});
