import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import { load } from "js-yaml";
import { parseYamlToBuilderState } from "./yamlImporter";
import { analyzePrimitiveStructure } from "./primitiveRecommendations";
import { resolveParamForDisplay, strategyCategoryLabel } from "../../components/board/builder/builder-workspace-model";

type TemplateDoc = {
  metadata: { name: string; description: string; author?: string; tags?: string[] };
  strategy: { category: string; params: Record<string, unknown>; indicators: { id: string }[]; entry: { conditions: unknown[] }; exit: { conditions: unknown[] } };
};
const DIR = new URL("../../../../../backtester/templates/", import.meta.url);
const templates = fs.readdirSync(DIR).filter((name) => name.endsWith(".kis.yaml"))
  .map((name) => ({ name, text: fs.readFileSync(new URL(name, DIR), "utf8") }));

function analysis(text: string) {
  const { state } = parseYamlToBuilderState(text);
  return analyzePrimitiveStructure({
    goal: [state.metadata.name, state.metadata.description, ...state.metadata.tags].join(" "),
    entry: state.entry, trading: state.trading, exit: state.exit, graph: state.algorithm.graph,
  });
}

// SW-P16-F2 BD-05: 기본 전략 14개 모두 「연결선 누락으로 실행되지 않음」이 떴다 — 원인은 보유 중 조건이 없을 때도
// 그려지는 빈 「보유 중 관리」 동작 칸. 실행 엔진은 stage_builder 문서를 단계에서 다시 만든다(model.rs 2140).
test("default templates are not reported as non-executable", () => {
  assert.ok(templates.length >= 14);
  for (const { name, text } of templates) {
    const ids = analysis(text).recommendations.map((row) => row.id);
    assert.ok(!ids.includes("connect-control-path"), `${name}: false disconnected warning`);
  }
});

test("a trading action left unconnected while trading conditions exist is still reported", () => {
  const result = analyzePrimitiveStructure({
    goal: "",
    entry: { logic: "AND", conditions: [] },
    trading: { logic: "AND", conditions: [{ id: "t", left: { type: "price", priceField: "close" }, operator: "less_than", right: { type: "value", value: 1 } }] },
    exit: { logic: "AND", conditions: [] },
    graph: { entryTrigger: "bar_close", entrypoints: [], edges: [], nodes: [{ id: "action_manage", kind: "action", title: "관리", position: { x: 0, y: 0 } }] },
  });
  assert.ok(result.recommendations.some((row) => row.id === "connect-control-path"));
});

// BD-04·F4: 설명의 매개변수가 조건에 쓰이지 않아 설명과 다르게 동작했다(ma_divergence 등). 선언한 매개변수는
// 모두 지표·조건에서 쓰여야 한다 — risk 위치는 계약상 참조가 해석되지 않으므로 손절·익절 매개변수도 두지 않는다.
test("every declared template parameter drives the strategy", () => {
  for (const { name, text } of templates) {
    const doc = load(text) as TemplateDoc;
    const { params, ...rest } = doc.strategy;
    const body = JSON.stringify(rest);
    for (const param of Object.keys(params ?? {})) {
      assert.ok(body.includes(`"$${param}"`), `${name}: ${param} declared but unused`);
    }
  }
  const ma = (load(templates.find((row) => row.name === "ma_divergence.kis.yaml")!.text) as TemplateDoc).strategy;
  assert.equal(ma.indicators[0].id, "disparity");
  assert.deepEqual(ma.entry.conditions[0], { indicator: "gap", operator: "less_equal", value: "$buy_level" });
  // F4: 변동성 축소(정규화 ATR ≤ 기준) AND 돌파 — 설명의 두 조건이 모두 진입 조건에 있다.
  const vb = (load(templates.find((row) => row.name === "volatility_breakout.kis.yaml")!.text) as TemplateDoc).strategy;
  assert.deepEqual(vb.entry.conditions, [
    { indicator: "natr", operator: "less_equal", value: "$max_natr" },
    { indicator: "daily_return", operator: "greater_than", value: "$breakout_pct" },
  ]);
});

// BD-01~03·D59: 이름·설명·분류·태그에 영문 코드·개발 메모가 없다.
test("default templates use Korean names, descriptions, tags and known categories", () => {
  for (const { name, text } of templates) {
    const doc = load(text) as TemplateDoc;
    assert.notEqual(strategyCategoryLabel(doc.strategy.category), "기타", `${name} category`);
    for (const value of [doc.metadata.name, doc.metadata.description, doc.metadata.author, ...(doc.metadata.tags ?? [])]) {
      assert.doesNotMatch(String(value), /[a-z]{3,}|stage builder|LEAN|Rust|샘플|표본/, `${name}: ${value}`);
    }
  }
});

test("BD-06: parameter references show their default value", () => {
  const params = [{ id: "period", name: "period", defaultValue: 20 }];
  assert.equal(resolveParamForDisplay("$period", params, "strategy.indicators[].params.period"), 20);
  assert.equal(resolveParamForDisplay(14, params, "strategy.indicators[].params.period"), 14);
  assert.equal(resolveParamForDisplay("$missing", params, "strategy.indicators[].params.period"), "$missing");
});
