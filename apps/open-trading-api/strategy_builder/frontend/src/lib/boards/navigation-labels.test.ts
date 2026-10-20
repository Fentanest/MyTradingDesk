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
