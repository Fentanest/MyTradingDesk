import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { importedStrategyBadges, strategyYamlPreview } from "./import-status";
import { parseYamlToBuilderState } from "./yamlImporter";
import { setGraphTriggers } from "./runtimeSupport";
import { readFileSync } from "node:fs";

const state = parseYamlToBuilderState(
  readFileSync(new URL("./fixtures/w6-desktop.kis.yaml", import.meta.url), "utf8"),
).state;

test("R4-P2-4 가져온 전략 배지는 저장 상태·런타임 지원에서 계산한다", () => {
  const stateWithIndicator = { ...state, signalTimeframe: "5m" };
  const badges = importedStrategyBadges(stateWithIndicator);
  assert.ok(badges.some(badge => badge.label === "검증됨"));
  assert.ok(badges.some(badge => badge.label === `지표 ${stateWithIndicator.indicators.length}개`));
  assert.ok(badges.some(badge => badge.label === "타임프레임 5m"));
  assert.ok(badges.some(badge => badge.label === "모의 실행 가능"));

  const liveOnlyState = {
    ...state,
    algorithm: {
      ...state.algorithm,
      graph: setGraphTriggers(state.algorithm.graph, ["bar_close", "order_fill"]),
    },
  };
  const liveBadges = importedStrategyBadges(liveOnlyState);
  assert.ok(liveBadges.some(badge => badge.label === "실전 전용 트리거 포함"));
  assert.ok(!liveBadges.some(badge => badge.label === "모의 실행 가능"));
});

test("R4-P2-4 YAML 미리보기는 저장된 전략을 기존 직렬화기로 만든다", () => {
  const yaml = strategyYamlPreview(state);
  assert.match(yaml, /^version:/m);
  assert.match(yaml, /metadata:/);
  assert.ok(yaml.includes(state.metadata.name));
});
