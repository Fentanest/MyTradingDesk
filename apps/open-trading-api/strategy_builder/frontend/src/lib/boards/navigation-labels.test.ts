import "@/test-support/network-isolation";
import test from "node:test";
import assert from "node:assert/strict";
import { GLOBAL_NAVIGATION } from "../../generated/frontend-shared/nav/services";

// SW-P16-F1 DESK-45: 왼쪽 메뉴의 영문 모드 이름(DRY·LIVE) 대신 한국어.
test("global navigation short labels are Korean (AI is the only abbreviation)", () => {
  const labels = GLOBAL_NAVIGATION.map((item) => item.shortLabel);
  assert.ok(labels.includes("모의") && labels.includes("실전"));
  for (const label of labels.filter((value) => value !== "AI")) {
    assert.doesNotMatch(label, /[A-Za-z]/, label);
  }
});

// SW-P16-F5: 전역 메뉴 이름·설명에 영문 제품명(TradingAgents)·「LLM」을 내지 않는다.
test("AI analysis menu entry uses Korean label and description", () => {
  const agents = GLOBAL_NAVIGATION.find((item) => item.id === "agents");
  assert.equal(agents?.label, "AI 분석");
  assert.doesNotMatch(`${agents?.label} ${agents?.description}`, /TradingAgents|LLM/);
});
