import assert from "node:assert/strict";
import test from "node:test";
import { watchBotAccountMoney, totalProfitLabel, readGapLabel, formatWatchBotTime, watchBotSyncLabel, profitColor, watchBotErrorMessage, watchBotStrategyName, watchBotSearchNotice, watchBotFormMessage, watchBotMessage } from "./workspace-display";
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
  assert.equal(systemStateLabel("waiting_coordinator"), "증권사 연결 대기");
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
  assert.equal(watchBotSearchNotice({ partial: true, stale: true, warning: "upstream timeout" }), "일부 결과만 표시 · 이전 목록");
  assert.equal(watchBotSearchNotice({ warning: "Failed to fetch" }), "조회 실패 · 일부 결과만 표시");
  assert.equal(watchBotSearchNotice({ partial: false, stale: false }), null);
  assert.equal(watchBotSearchNotice({ stale: true, master_fetched_at: "2026-10-20T15:02:00Z" }), "이전 목록 · 기준 2026-10-21 00:02");
  assert.equal(watchBotSearchNotice({ stale: true }), "이전 목록");
});

test("B1: 지표·티커가 섞인 사용자 문장은 보존하고 알려진 용어만 바꾼다", async () => {
  const { watchBotMessage } = await import("./workspace-display");
  assert.equal(watchBotMessage("가상 체결: BUY 10주"), "가상 체결: 매수 10주");
  assert.equal(watchBotMessage("RSI 28 < 30 · AAPL 매수 조건 충족"), "RSI 28 < 30 · AAPL 매수 조건 충족");
  assert.equal(watchBotMessage("주문이 접수되었습니다"), "주문이 접수되었습니다");
});

test("B2: 한국어 서버·검증 사유는 유지하고 망·HTTP·영문 오류는 사용자 문구로 표시한다", () => {
  const reason = "평균: 기간 241 > 240. 일봉은 최근 400일만 받아 이 기간은 계산할 수 없습니다";
  assert.equal(watchBotErrorMessage(new Error(reason), "작업 처리 실패"), reason);
  assert.equal(watchBotErrorMessage("신규 진입 허용 시작 시각은 마감 시각보다 늦을 수 없습니다", "작업 저장 실패"), "신규 진입 허용 시작 시각은 마감 시각보다 늦을 수 없습니다");
  // SW-INT2-F3: 한글 없는 원문·알려진 영문 오류 꼴만 가린다. 「한글: 영문 오류」는 한글 앞부분만.
  assert.equal(watchBotErrorMessage(new Error("코어엔진 조회 실패: connection refused"), "작업 처리 실패"), "코어엔진 조회 실패");
  assert.equal(watchBotMessage("dial tcp 127.0.0.1:8080: connect: connection refused"), "");
  assert.equal(watchBotMessage("BREAK_EVEN"), "본전 청산");
  assert.equal(watchBotErrorMessage("risk.max_position_size: 최대 포지션 비중은 0에서 1 사이여야 합니다", "작업 저장 실패"), "risk.max_position_size: 최대 포지션 비중은 0에서 1 사이여야 합니다");
  assert.equal(watchBotErrorMessage("STATE_SEMANTICS_UNRESOLVED: builder_state.stateScope: 상태 범위는 종목별만 지원합니다", "작업 저장 실패"), "상태 범위는 종목별만 지원합니다");
  for (const message of ["Failed to fetch", "HTTP 503 Service Unavailable", "Invalid period: 241 > 240"]) {
    assert.equal(watchBotErrorMessage(new Error(message), "작업 처리 실패"), "작업 처리 실패");
  }
  assert.equal(watchBotErrorMessage(new Error(`HTTP 400: ${reason}`), "작업 처리 실패"), reason);
});

test("P4: 계좌 미확인과 확인된 0을 구분한다", () => {
  assert.equal(watchBotAccountMoney(null, "KRW"), "—");
  assert.equal(watchBotAccountMoney(0, "KRW"), "0원");
  assert.equal(watchBotAccountMoney(123, "KRW"), "123원");
});

test("SW-INT2-F2 N7: 저장된 옛 승인 방식 문구는 현재 문구로 보인다", () => {
  assert.equal(
    watchBotMessage("레거시 실주문 잡의 기존 자동 의미와 새 수동 기본을 운영자가 확정해야 합니다."),
    "저장된 승인 방식을 사용합니다. 변경은 작업 설정에서 할 수 있습니다.",
  );
});


test("DEGATE: 옛 평가 달력 문구와 실제 조회·주문 안전 사유를 구분한다", () => {
  assert.equal(watchBotMessage("봉 확정 달력 미확인"), "이전 과거 봉 시각 안내");
  assert.equal(watchBotMessage("보호 기준 조회 실패"), "보호 기준 조회 실패");
  assert.equal(watchBotMessage("보호 기준 확인 대기 — 시세 구간 없음"), "보호 기준 확인 대기 — 시세 구간 없음");
  assert.equal(watchBotMessage("실주문 달력 미확인으로 전송 차단"), "실주문 달력 미확인으로 전송 차단");
});
