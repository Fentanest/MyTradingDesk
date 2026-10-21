import test from "node:test";
import assert from "node:assert/strict";
import {
  loadPresetTemplates,
  presetLoadIssueText,
  strategyCategoryLabel,
} from "../../components/board/builder/builder-workspace-model";
import type { StrategyTemplateDetailResponse, StrategyTemplatesResponse } from "../api/strategies";
import type { BuilderState } from "../../types/builder";

const parse = (yaml: string) => ({ state: { yaml } as unknown as BuilderState });
const detail = async (id: string) => {
  if (id === "broken") throw new Error("HTTP 500");
  return { success: true, data: { id, name: id, yaml: id } } as StrategyTemplateDetailResponse;
};
const listOf = (...ids: string[]) => async () => ({
  success: true, total: ids.length, data: [],
  templates: ids.map((id) => ({ id, name: id, description: "", category: "momentum" })),
}) as StrategyTemplatesResponse;

// SW-P16 D37: 목록 조회 실패가 catch 로 삼켜져 「전략이 없습니다」(0개)로 보였다.
test("template list failure and partial detail failure are reported, not shown as zero", async () => {
  const listFailed = await loadPresetTemplates(async () => { throw new TypeError("Failed to fetch"); }, detail, parse);
  assert.equal(listFailed.listFailed, true);
  assert.equal(presetLoadIssueText(listFailed), "기본 전략 목록을 불러오지 못했습니다.");
  const partial = await loadPresetTemplates(listOf("momentum", "broken"), detail, parse);
  assert.deepEqual(partial.presets.map((p) => p.id), ["momentum"]);
  assert.equal(presetLoadIssueText(partial), "기본 전략 2개 중 1개를 불러오지 못했습니다.");
});

test("complete template load reports no issue and categories show Korean names", async () => {
  const ok = await loadPresetTemplates(listOf("momentum", "trend"), detail, parse);
  assert.equal(presetLoadIssueText(ok), null);
  assert.equal(ok.presets.length, 2);
  const empty = await loadPresetTemplates(listOf(), detail, parse);
  assert.equal(presetLoadIssueText(empty), null, "a real empty list is not a failure");
  // D48: 운영 화면에 나온 영문 분류 코드 5종.
  for (const code of ["momentum", "trend", "intraday", "mean_reversion", "composite"]) {
    assert.doesNotMatch(strategyCategoryLabel(code), /[a-z]/, code);
  }
  assert.equal(strategyCategoryLabel("intraday"), "장중");
  assert.equal(strategyCategoryLabel("unknown_code"), "기타");
});
