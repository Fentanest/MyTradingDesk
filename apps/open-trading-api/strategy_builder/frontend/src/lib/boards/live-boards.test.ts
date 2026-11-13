import "@/test-support/network-isolation";
import test from "node:test";
import assert from "node:assert/strict";
import { liveBoardView } from "./live-boards";

// SW-P16 D33: 코스피 전체 → 코스닥 전체로 바꾼 뒤 새 응답 전(또는 실패)에는 코스피 숫자를 내보내지 않는다.
test("live board hides the previous key's data after a key change and on its failure", () => {
  const syncedAt = new Date("2026-10-20T06:00:00Z");
  const kospi = { key: "KOSPI|qty|buy|prod", data: { scope: "KOSPI" }, syncedAt };
  // 키 변경 직후 첫 렌더 — 이전 회차 loading=false 가 남아 있어도 「불러오는 중」이어야 한다(실패 문구 깜빡임 금지).
  const loading = liveBoardView("KOSDAQ|qty|buy|prod", kospi, { key: kospi.key, ok: true, error: null }, false);
  assert.deepEqual(loading, { data: null, syncedAt: null, ok: false, error: null, loading: true });
  const failed = liveBoardView("KOSDAQ|qty|buy|prod", kospi, { key: "KOSDAQ|qty|buy|prod", ok: false, error: "매매동향 조회 실패" }, false);
  assert.equal(failed.data, null, "previous market data shown under the new selection");
  assert.equal(failed.error, "매매동향 조회 실패");
  assert.equal(failed.loading, false, "a finished failure must not stay 'loading'");
});

test("live board keeps the last success of the same key through a failed refresh", () => {
  const syncedAt = new Date("2026-10-20T06:00:00Z");
  const kospi = { key: "KOSPI|qty|buy|prod", data: { scope: "KOSPI" }, syncedAt };
  const view = liveBoardView(kospi.key, kospi, { key: kospi.key, ok: false, error: "매매동향 조회 실패" }, false);
  assert.deepEqual(view.data, { scope: "KOSPI" });
  assert.equal(view.syncedAt, syncedAt);
  assert.equal(view.ok, false);
});
