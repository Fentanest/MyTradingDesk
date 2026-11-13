import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import type { CollectResult } from "@/types/symbols";
import { masterCollectSummary } from "./DeskSettingsModal";

const domesticOk: PromiseFulfilledResult<CollectResult> = {
  status: "fulfilled",
  value: { success: true, kospi_count: 950, kosdaq_count: 1800, total_count: 2750, errors: [] },
};

// QA-W-FIX-A-F1: 국내 성공·미국 실패는 국내 결과를 남기고 미국 실패만 따로 알린다.
test("마스터 갱신 결과는 시장별로 성공·실패를 나눠 보인다", () => {
  const partial = masterCollectSummary(domesticOk, { status: "rejected", reason: new Error('{"success":false}') });
  assert.equal(partial.message, "갱신 완료 · 국내 KOSPI 950 / KOSDAQ 1,800");
  assert.equal(partial.error, "미국 갱신 실패 · 기존 목록을 유지합니다.");

  const both = masterCollectSummary(domesticOk, { status: "fulfilled", value: { success: true, total_count: 12228 } });
  assert.equal(both.message, "갱신 완료 · 국내 KOSPI 950 / KOSDAQ 1,800 · 미국 12,228종목");
  assert.equal(both.error, null);
});
