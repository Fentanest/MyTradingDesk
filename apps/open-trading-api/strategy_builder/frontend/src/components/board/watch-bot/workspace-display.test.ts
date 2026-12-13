import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { computeWorkspaceRisk } from "@/lib/watch-bot/risk";
import type { WatchBotDashboardData } from "@/types/watch-bot";
import { watchBotAccountMoney, totalProfitLabel, readGapLabel, formatWatchBotTime, watchBotSyncLabel, profitColor, watchBotErrorMessage, watchBotStrategyName, watchBotSearchNotice, watchBotFormMessage, watchBotMessage, watchBotErrorText, formatCycleLatencyMs, watchBotStatusLabel } from "./workspace-display";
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

test("B1: Rust가 실제로 내보내는 상태·이력·이벤트 값은 한국어로 표시한다", async () => {
  const { readFileSync, readdirSync } = await import("node:fs");
  const { resolve } = await import("node:path");
  const { watchBotStatusLabel } = await import("./workspace-display");
  const root = resolve("../../core-engine-rust/src/watch_bot");
  const values = new Set<string>();
  // 문자열 DTO의 생산 지점을 직접 읽는다. 테스트 fixture의 임의 상태는 제외한다.
  for (const file of readdirSync(root).filter((name) => name.endsWith(".rs"))) {
    const raw = readFileSync(resolve(root, file), "utf8");
    // Runtime event source ids also occur in Rust replay fixtures and assignments.
    for (const match of raw.matchAll(/\bsource\s*(?::|=)\s*"((?:kis|toss|broker-fill)-[\w-]+)"/g)) values.add(match[1]);
    for (const match of raw.matchAll(/"(CANCELED|CANCEL_REJECTED)"/g)) values.add(match[1]);
    if (file.includes("test")) continue;
    const source = raw.split(/#\[cfg\(test\)\]\s*mod \w+/)[0];
    const patterns = [
      /(?:last_order_status|runtime\.status|reconciliation_status|current_regime|protection_status)\s*=\s*[^;]+/g,
      /\b(?:phase|status|source|kind|reconciliation_status):\s*(?:Some\()?"[\w-]+"/g,
      /new_event\(\s*"[\w-]+"/g,
      /(?:event_sources\.entry|event_sources\.insert)\(\s*"[\w-]+"/g,
      /"(?:CANCELED|CANCEL_REJECTED)"/g,
      /new_event\(\s*if[^,]+,/g,
      /let kind = if status[^;]+/g,
      /\.set_event_source_status\((?:[^,]+,){6}\s*"[\w-]+"/g,
      /fn default_(?:runtime_status|ownership_(?:status|scope_status|mismatch_status|provenance_source))\(\)[^}]+}/g,
      /decision:\s*"[\w-]+"/g,
      /record_blocked_attempt\(\s*\w+,\s*[^,]+,\s*"[\w-]+"/g,
      /let reason_code = if[^;]+;/g,
      /const (?:OWNERSHIP|PROVENANCE)_\w+: &str = "[\w-]+"/g,
      /fn derive_live_order_status\([^}]+(?:}[^}]+)?}/g,
    ];
    for (const pattern of patterns) for (const match of source.matchAll(pattern)) {
      for (const literal of match[0].matchAll(/"([\w-]+)"/g)) values.add(literal[1]);
    }
  }
  // record_blocked_attempt 사유 코드(evaluation.rs 호출 전수 + n18_order_guard.rs 거부 코드)는 모두 라벨이 있어야 한다.
  for (const code of ["protective_price_unavailable", "account_unconfirmed", "cash_blocked", "buy_halted", "venue_capability", "venue_quality", "orderbook_quality", "stale_quote", "us_exact_route_missing", "us_session_closed", "kis_session_blocked", "overseas_equity_unconfirmed", "limit_blocked", "n18_invalid_order_command", "n18_policy_unavailable"]) values.add(code);
  assert.deepEqual(["account_unconfirmed", "overseas_equity_unconfirmed", "n18_policy_unavailable", "n18_invalid_order_command"].map(watchBotStatusLabel),
    ["계좌 조회 실패", "해외 잔고 조회 실패", "주문 가능 여부를 확인하지 못해 전송을 중단했습니다", "잘못된 주문 명령 · 전송 차단"]);
  assert.ok(values.has("simulated_fill") && values.has("blocked") && values.has("broker_event"));
  for (const value of values) {
    const label = watchBotStatusLabel(value);
    if (value === "unknown") assert.equal(label, "—");
    else assert.match(label, /[가-힣]/, value);
    if (value !== "unknown") assert.notEqual(label, "미확인", value);
  }
  for (const id of ["kis-h0stcni0", "toss-order-history", "broker-fill-kis-reconcile", "CANCELED", "CANCEL_REJECTED"]) assert.ok(values.has(id), id);
  assert.equal(watchBotStatusLabel("simulated_fill"), "모의 체결");
  assert.equal(watchBotStatusLabel("submitted"), "접수");
  assert.equal(watchBotStatusLabel("future_status_v2"), "기타"); // SW-INT2: no raw code on screen
  assert.equal(watchBotStatusLabel(null), "—");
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
  assert.equal(watchBotMessage("TIME_WINDOW_GUARD"), "거래 시간 밖 청산");
  assert.equal(watchBotMessage("TRAILING_STOP"), "추적 손절");
  assert.equal(watchBotErrorMessage("risk.max_position_size: 최대 포지션 비중은 0에서 1 사이여야 합니다", "작업 저장 실패"), "risk.max_position_size: 최대 포지션 비중은 0에서 1 사이여야 합니다");
  assert.equal(watchBotErrorMessage("STATE_SEMANTICS_UNRESOLVED: builder_state.stateScope: 상태 범위는 종목별만 지원합니다", "작업 저장 실패"), "상태 범위는 종목별만 지원합니다");
  for (const message of ["Failed to fetch", "HTTP 503 Service Unavailable", "Invalid period: 241 > 240"]) {
    assert.equal(watchBotErrorMessage(new Error(message), "작업 처리 실패"), "작업 처리 실패");
  }
  assert.equal(watchBotErrorMessage(new Error(`HTTP 400: ${reason}`), "작업 처리 실패"), reason);
});

test("W#51 작업 0개 대시보드의 가용 현금은 미확인과 확인된 금액을 구분한다", () => {
  const dashboard: WatchBotDashboardData = {
    user_id: "fixture", mode: "prod", workspace_kind: "live-order",
    currency: "KRW", money_scale: 1, kill_switch: false,
    settings: { paper_starting_cash: 0 },
    account: {
      source: "", basis: "", available_cash: null, total_equity: null,
      deposit: null, purchase_amount: null, eval_amount: null, total_eval: null,
    },
    account_sources: [], portfolio_positions: [],
    performance: {
      initial_capital: 0, current_equity: 0, cash_balance: 0, position_value: 0,
      realized_pnl: 0, unrealized_pnl: 0, total_pnl: 0,
      closed_trades: 0, winning_trades: 0, losing_trades: 0,
    },
    jobs: [], stocks: [],
  };
  const cashView = (input: WatchBotDashboardData) => ({
    label: watchBotAccountMoney(input.account.available_cash, input.currency),
    cash: computeWorkspaceRisk(input).exposure.cash,
  });
  assert.deepEqual(cashView(dashboard), { label: "—", cash: null });
  assert.equal(computeWorkspaceRisk(dashboard).exposure.exposurePct, null);
  for (const [cash, label] of [[0, "0원"], [125_000, "125,000원"]] as const) {
    const confirmed = { ...dashboard, account: { ...dashboard.account, source: "fixture", available_cash: cash } };
    assert.deepEqual(cashView(confirmed), { label, cash });
  }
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

test("formatCycleLatencyMs formats microseconds and rejects non-finite input", () => {
  assert.equal(formatCycleLatencyMs(12_340), "12.3 ms");
  assert.equal(formatCycleLatencyMs(1_230_000), "1.23 s");
  assert.equal(formatCycleLatencyMs(null), "—");
  assert.equal(formatCycleLatencyMs(Number.NaN), "—");
});

test("new block status codes never leak as raw English", () => {
  for (const code of ["stale_candles", "stale_quote", "buy_halted", "cash_blocked", "limit_blocked", "overseas_equity_unconfirmed", "cost_unconfirmed", "account_unconfirmed", "rejected", "not_sent", "submission_unknown", "broker_stop_protection_gap", "broker_stop_rejected"]) {
    assert.notEqual(watchBotStatusLabel(code), "기타", code);
  }
});

test("English-only last_error never renders blank", () => {
  assert.equal(watchBotErrorText("dial tcp 10.0.0.1: connection refused"), "실행 오류가 발생했습니다");
  assert.equal(watchBotErrorText(null), "실행 오류가 발생했습니다");
  assert.equal(watchBotErrorText("낡은 봉이라 주문을 보류했습니다"), "낡은 봉이라 주문을 보류했습니다");
});
