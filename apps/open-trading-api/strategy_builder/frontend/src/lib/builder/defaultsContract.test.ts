import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import test from "node:test";
import { DEFAULT_POSITION_SIZING, DEFAULT_RISK_MANAGEMENT } from "@/types/builder";
import {
  POSITION_SIZING_ALIASES, STOP_LOSS_BASIS_ALIASES, STOP_LOSS_BASIS_DEFAULT,
  graphRiskNodeError, positionSizingError, riskBlockRequiredError,
} from "./yamlNormalization";
import { parseYamlToBuilderState } from "./yamlImporter";

const defaults = JSON.parse(
  readFileSync(path.resolve(process.cwd(), "../../../../contracts/strategy/defaults.json"), "utf8"),
);

test("contracts/strategy/defaults.json 과 TS 상수·편집기 시작값이 100% 일치한다", () => {
  assert.equal(STOP_LOSS_BASIS_DEFAULT, defaults.stop_loss_basis_default);
  assert.deepEqual(STOP_LOSS_BASIS_ALIASES, defaults.stop_loss_basis_aliases);
  assert.deepEqual(POSITION_SIZING_ALIASES, defaults.position_sizing_aliases);
  assert.deepEqual(DEFAULT_POSITION_SIZING, defaults.builder_ui_defaults.position_sizing);
  assert.deepEqual(DEFAULT_RISK_MANAGEMENT, defaults.builder_ui_defaults.risk_management);
});

test("position_sizing: 생략·null 만 미지정, 오타·누락·모순은 거절한다", () => {
  assert.equal(positionSizingError({}), null);
  assert.equal(positionSizingError({ position_sizing: null }), null);
  assert.equal(positionSizingError({ position_sizing: { basis: "equity_pct", value: 10 } }), null);
  assert.equal(positionSizingError({ position_sizing: { basis: "capital_pct", value: 10 } }), null);
  assert.equal(positionSizingError({ position_sizing: { fixed_cash: 1000 } }), null);
  assert.match(positionSizingError({ position_sizing: [] })!, /^EXECUTION_TYPE_MISMATCH: strategy\.position_sizing: expected mapping/);
  assert.equal(positionSizingError({ position_sizing: { basis: "equity_percent", value: 10 } }), "POSITION_SIZING_INVALID: strategy.position_sizing.basis");
  assert.equal(positionSizingError({ position_sizing: { basis: "equity_pct", value: 0 } }), "POSITION_SIZING_INVALID: strategy.position_sizing.value");
  assert.equal(positionSizingError({ position_sizing: { basis: "equity_pct" } }), "POSITION_SIZING_INVALID: strategy.position_sizing.value");
  assert.equal(positionSizingError({ position_sizing: { value: 10 } }), "POSITION_SIZING_INVALID: strategy.position_sizing.basis");
  assert.equal(positionSizingError({ position_sizing: {} }), "POSITION_SIZING_INVALID: strategy.position_sizing.basis");
  assert.equal(positionSizingError({ position_sizing: { fixed_cash: -1 } }), "POSITION_SIZING_INVALID: strategy.position_sizing.fixed_cash");
  assert.equal(positionSizingError({ position_sizing: { fixed_cash: 1000, value: 5 } }), "POSITION_SIZING_INVALID: strategy.position_sizing.basis");
});

test("risk 블록: enabled 필수, 켜지면 percent 필수, basis 는 별칭 표 안", () => {
  assert.equal(riskBlockRequiredError({}), null);
  assert.equal(riskBlockRequiredError({ stop_loss: null }), null);
  assert.equal(riskBlockRequiredError({ stop_loss: { enabled: false } }), null);
  assert.equal(riskBlockRequiredError({ stop_loss: { enabled: true, percent: 5, basis: "account_pct" } }), null);
  assert.equal(riskBlockRequiredError({ stop_loss: { percent: 5 } }), "RISK_FIELD_INVALID: risk.stop_loss.enabled");
  assert.equal(riskBlockRequiredError({ take_profit: { enabled: true } }), "RISK_FIELD_INVALID: risk.take_profit.percent");
  assert.equal(riskBlockRequiredError({ stop_loss: { enabled: true, percent: 5, basis: "moon" } }), "RISK_FIELD_INVALID: risk.stop_loss.basis");
});

test("그래프 risk 노드는 짝이 되는 설정이 있어야 한다", () => {
  const doc = (rule: string | undefined, data: object, risk: object) => ({
    strategy: { graph: { nodes: [{ id: "r", kind: "risk", data: { ...(rule ? { rule } : {}), ...data } }], edges: [{ source: "r", target: "sell" }] } },
    risk,
  }) as never;
  assert.match(graphRiskNodeError(doc(undefined, {}, {}))!, /^RISK_NODE_CONFIG_MISSING/);
  assert.match(graphRiskNodeError(doc("bogus", {}, {}))!, /^RISK_NODE_CONFIG_MISSING/);
  assert.match(graphRiskNodeError(doc("stop_loss", {}, {}))!, /^RISK_NODE_CONFIG_MISSING/);
  assert.equal(graphRiskNodeError(doc("stop_loss", {}, { stop_loss: { enabled: true, percent: 5 } })), null);
  assert.match(graphRiskNodeError(doc("break_even", {}, { break_even: { enabled: false } }))!, /^RISK_NODE_CONFIG_MISSING/);
  assert.match(graphRiskNodeError(doc("time_stop", { max_bars: 0 }, {}))!, /^RISK_NODE_CONFIG_MISSING/);
  assert.equal(graphRiskNodeError(doc("time_stop", { max_bars: 3 }, {})), null);
  assert.match(graphRiskNodeError(doc("time_window_guard", {}, {}))!, /^RISK_NODE_CONFIG_MISSING/);
  assert.equal(graphRiskNodeError(doc("time_window_guard", { after: "09:30" }, {})), null);
});

test("나가는 간선이 없는 표시용 risk 노드는 짝 검증 대상이 아니다", () => {
  const doc = { strategy: { graph: { nodes: [{ id: "risk_rules", kind: "risk", data: {} }], edges: [{ source: "sell", target: "risk_rules" }] } }, risk: {} } as never;
  assert.equal(graphRiskNodeError(doc), null);
});

test("가져오기는 position_sizing 오타를 무음 폴백 없이 거절한다", () => {
  const yaml = (sizing: string) => `version: "1.2"
metadata:
  name: t
strategy:
  id: t
  position_sizing:
${sizing}
  entry:
    logic: AND
    conditions:
      - indicator: close
        operator: greater_than
        value: 1
`;
  assert.throws(() => parseYamlToBuilderState(yaml("    basis: equity_percent\n    value: 10")), /POSITION_SIZING_INVALID: strategy\.position_sizing\.basis/);
  assert.equal(parseYamlToBuilderState(yaml("    basis: capital_pct\n    value: 10")).state.positionSizing?.basis, "equity_pct");
});
