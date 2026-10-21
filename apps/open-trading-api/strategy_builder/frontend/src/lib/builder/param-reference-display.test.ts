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
  assert.equal(paramInputNumber("$missing", 20, []), undefined);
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

function renderEntry(yaml: string) {
  const { state } = parseYamlToBuilderState(yaml);
  return renderToStaticMarkup(createElement(ConditionBuilder, {
    title: "진입 조건", stage: "entry", conditionGroup: state.entry, indicators: state.indicators,
    onAddCondition: () => {}, onAddIndicator: () => {}, createIndicator: () => null,
    onUpdateCondition: () => {}, onRemoveCondition: () => {}, onReorderConditions: () => {}, onSetLogic: () => {},
    runtimeParams: state.algorithm.runtimeParams,
  }));
}

const crossDoc = (params: string, compareTo: string) => `version: "1.2"
metadata: { name: 참조 비교 }
strategy:
  id: ref_compare
  category: custom
  builder_mode: stage_builder
${params}  indicators:
    - { id: sma, alias: fast, params: { period: 5 } }
    - { id: sma, alias: slow, params: { period: 20 } }
  entry:
    logic: AND
    conditions:
      - { indicator: fast, operator: greater_than, compare_to: ${compareTo} }
  exit:
    logic: AND
    conditions:
      - { indicator: fast, operator: less_than, compare_to: slow }
`;

// SW-P16-F8(Astra r4 반례 1): compare_to: $rhs, rhs 기본값 slow(지표 별칭) — 화면은 숫자 0, 저장은 $rhs 였다.
test("a compare_to reference that defaults to an indicator alias is shown as that indicator, never as 0", () => {
  const html = renderEntry(crossDoc(`  params:\n    rhs: { default: slow, type: string }\n`, "$rhs"));
  const entry = html.slice(0, html.indexOf("조건 2") > 0 ? html.indexOf("조건 2") : html.length);
  assert.match(entry, /<option value="slow" selected="">/, "right operand shows the slow indicator");
  assert.doesNotMatch(entry, /aria-label="오른쪽 숫자 값"/, "no number box for an indicator reference");
  // 대조: 정의가 없는 참조는 0 이 아니라 사실 문구.
  const unresolved = renderEntry(crossDoc("", "$rhs"));
  assert.match(unresolved, /placeholder="참조: \$rhs\(해석 불가\)"/);
  assert.doesNotMatch(unresolved, /aria-label="오른쪽 숫자 값"[^>]*value="0"|value="0"[^>]*aria-label="오른쪽 숫자 값"/);
  // 정상 대조: 참조가 아닌 지표 비교는 그대로.
  assert.match(renderEntry(crossDoc("", "slow")), /<option value="slow" selected="">/);
});

const hammerDoc = (params: string, scope: string) => `version: "1.2"
metadata: { name: 망치형 }
strategy:
  id: hammer_ref
  category: custom
  builder_mode: stage_builder
${params}  candlesticks:
    - { id: hammer, alias: hammer_1 }
  entry:
    logic: AND
    conditions:
      - { candlestick: hammer_1, signal: bullish, ${scope} }
  exit:
    logic: AND
    conditions:
      - { indicator: close, operator: less_than, value: 0 }
`;

// SW-P16-F8(Astra r4 반례 2): 캔들 패턴 카드가 매개변수 목록을 받지 못해 풀 수 있는 참조를 「해석 불가」로 보였다.
test("candlestick cards resolve candle-scope references like ordinary condition cards", () => {
  const html = renderEntry(hammerDoc(
    `  params:\n    tf: { default: 1d, type: string }\n    ref: { default: closed_offset, type: string }\n    offset: { default: 3, type: int }\n`,
    "series_timeframe: $tf, candle_reference: $ref, candle_offset_bars: $offset",
  ));
  assert.doesNotMatch(html, /해석 불가/);
  assert.match(html, /완성 봉 기준 3봉 전/);
  assert.match(html, /aria-label="최근 완성봉 기준 이전 봉 수"[^>]*value="3"|value="3"[^>]*aria-label="최근 완성봉 기준 이전 봉 수"/);
  // 정상 대조: 같은 값을 직접 적은 조건과 같은 표시.
  const literal = renderEntry(hammerDoc("", "series_timeframe: 1d, candle_reference: closed_offset, candle_offset_bars: 3"));
  assert.match(literal, /완성 봉 기준 3봉 전/);
});
