import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { watchBotDailyBarHint } from "./daily-bar-context";
import { movingAverageValidationErrors } from "../../../lib/builder/movingAverageValidation";
import { movingAverageRuntimeParamLimits, parseYamlToBuilderState } from "../../../lib/builder/yamlImporter";
import { watchBotErrorMessage } from "./workspace-display";

const yaml = `version: '1.0'
metadata:
  name: 일봉
strategy:
  id: daily
  params:
    length:
      default: 241
  indicators:
    - id: sma
      alias: average
      params:
        period: $length
  entry:
    logic: AND
    conditions:
      - indicator: close
        operator: greater_than
        compare_to: average
        series_timeframe: 1d
`;

test("P17: 미확인·확보 0·확보 N의 검증과 파라미터 상한을 구분한다", () => {
  const { state } = parseYamlToBuilderState(yaml);
  assert.deepEqual(movingAverageValidationErrors(state, "1d", {}, "server_yaml"), []);
  assert.deepEqual(movingAverageRuntimeParamLimits(yaml, {}, "1d"), {});
  assert.equal(watchBotDailyBarHint(), "실행 시 확보 봉 수로 판정");
  const zero = { average: 0 };
  assert.match(movingAverageValidationErrors(state, "1d", {}, "server_yaml", zero)[0], /봉 부족\(확보 0봉\)/);
  assert.deepEqual(movingAverageRuntimeParamLimits(yaml, {}, "1d", zero), { length: 0 });
  assert.equal(watchBotDailyBarHint(0), "확보 0봉 · 상한 0");
  const enough = { average: 300 };
  assert.deepEqual(movingAverageValidationErrors(state, "1d", {}, "server_yaml", enough), []);
  assert.deepEqual(movingAverageRuntimeParamLimits(yaml, {}, "1d", enough), { length: 300 });
  assert.equal(watchBotDailyBarHint(300), "확보 300봉 · 상한 300");
  assert.equal(watchBotErrorMessage(new Error("평균: 봉 부족(확보 12봉)"), "신호 미리보기 조회 실패"), "평균: 봉 부족(확보 12봉)");
  const node = state.algorithm.graph.nodes.find((node) => node.kind === "indicator")!;
  assert.match(movingAverageValidationErrors(state, "1d", {}, "builder_state", { [node.id]: 0 })[0], /봉 부족/);
});
