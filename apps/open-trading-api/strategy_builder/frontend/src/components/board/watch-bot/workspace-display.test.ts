import assert from "node:assert/strict";
import test from "node:test";
import { totalProfitLabel, readGapLabel } from "./workspace-display";
import { formatKstTimestamp } from "../../../lib/markets/shared/desk-format";
import { systemStateLabel } from "../../system/status-display";

test("UI-085 total P/L omits absent return but retains known zero and currency boundaries", () => {
  assert.equal(totalProfitLabel(0, null, "KRW"), "0원");
  assert.equal(totalProfitLabel(0, 0, "KRW"), "0원 (0.00%)");
  assert.equal(totalProfitLabel(10, 1, "MIXED"), "통화별 합산 불가");
});
test("UI-071/086/087/088 feed strings use seconds and actual KST date rollover", () => {
  assert.equal(readGapLabel("10106497"), "10.1초");
  assert.equal(readGapLabel(null), "—");
  assert.equal(readGapLabel("invalid"), "—");
  assert.equal(formatKstTimestamp("2026-10-12T15:40:03.904692232Z", {date: true}), "2026-10-13 00:40 KST");
  assert.equal(formatKstTimestamp("2026-10-13T02:38:48.074122267Z", {date: true}), "2026-10-13 11:38 KST");
  assert.equal(systemStateLabel("streaming"), "실시간 수신 중");
  assert.equal(systemStateLabel("unavailable"), "확인 불가");
});

test("UI-077/087 probe errors and stopped feed cannot appear to be a normal wait", () => {
  assert.equal(systemStateLabel("config_error"), "설정 오류");
  assert.equal(systemStateLabel("invalid_response"), "응답 오류");
  assert.equal(systemStateLabel("not_configured"), "설정 누락 · 점검 필요");
  assert.equal(systemStateLabel("invalid_configuration"), "설정 오류");
  assert.equal(systemStateLabel("future_unknown_state"), "상태 점검 필요");
  assert.equal(systemStateLabel("stopped"), "중지됨");
  assert.equal(systemStateLabel("initializing"), "초기화 중");
  assert.equal(systemStateLabel("waiting_coordinator"), "증권사 연결 관리 서비스 대기");
  assert.equal(systemStateLabel("healthy"), "정상");
});
