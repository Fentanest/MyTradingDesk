import assert from "node:assert/strict";
import test from "node:test";
import { totalProfitLabel, readGapLabel, formatWatchBotTime, watchBotSyncLabel, profitColor, watchBotErrorMessage, watchBotStrategyName, watchBotSearchNotice, watchBotFormMessage } from "./workspace-display";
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

test("WB-04/06: 0은 중립이며 장 종료와 날짜 전환 시각은 같은 KST 형식이다", () => {
  assert.equal(profitColor(0), "var(--ds-ink)");
  assert.equal(profitColor(1), "var(--ds-up)");
  assert.equal(profitColor(-1), "var(--ds-down)");
  assert.equal(formatWatchBotTime("2026-10-20T14:00:00Z"), "2026-10-20 23:00:00 KST");
  assert.equal(formatWatchBotTime("2026-10-20T15:00:00Z"), "2026-10-21 00:00:00 KST");
  const at = Date.parse("2026-10-20T14:00:00Z");
  assert.equal(watchBotSyncLabel("ready", true, at), "조회 실패 · 마지막 조회 2026-10-20 23:00:00 KST");
  assert.equal(watchBotSyncLabel("ready", false, at), "마지막 조회 2026-10-20 23:00:00 KST");
});

test("D43/D57: 오류 원문은 사용자 문구로, 기본 전략 이름은 한국어로 표시한다", () => {
  assert.equal(watchBotErrorMessage(new Error("Failed to fetch"), "조회 실패"), "조회 실패");
  assert.equal(watchBotStrategyName("연속 상승/하락 (Consecutive Moves)"), "연속 상승/하락");
  assert.equal(watchBotStrategyName("거래량 돌파"), "거래량 돌파");
  assert.equal(watchBotFormMessage("market_session이 없어 실행할 수 없습니다."), "거래 시간이 없어 실행할 수 없습니다.");
  assert.equal(watchBotFormMessage("작업 이름을 입력해주세요."), "작업 이름을 입력해주세요.");
});

test("P8 검색: 부분·이전 목록은 보존하고 영문 경고를 노출하지 않는다", () => {
  assert.equal(watchBotSearchNotice({ partial: true, stale: true, warning: "upstream timeout" }), "종목 목록을 불러오는 중 — 일부 결과만 표시 · 이전 목록");
  assert.equal(watchBotSearchNotice({ warning: "Failed to fetch" }), "종목 목록 조회 실패");
  assert.equal(watchBotSearchNotice({ partial: false, stale: false }), null);
});
