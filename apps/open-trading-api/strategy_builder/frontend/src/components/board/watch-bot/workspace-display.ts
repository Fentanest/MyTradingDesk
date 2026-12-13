import { formatKstTimestamp, formatNumber, formatPercent } from "../../../lib/markets/shared/desk-format";
import { formatMoney, formatSignedMoney } from "../../../lib/watch-bot/format";
import { koreanOnlyText } from "../../../lib/api/client";

export function totalProfitLabel(pnl: number | null | undefined, percent: number | null | undefined, currency: string): string {
  if (currency === "MIXED") return "통화별 합산 불가";
  return `${formatSignedMoney(pnl, currency)}${percent != null && Number.isFinite(percent) ? ` (${formatPercent(percent)})` : ""}`;
}
export function readGapLabel(microseconds: number | string | null | undefined): string {
  if (microseconds == null || String(microseconds).trim() === "") return "—";
  const value = Number(microseconds);
  return Number.isFinite(value) && value >= 0 ? `${formatNumber(value / 1_000_000, 1)}초` : "—";
}

/** 정수 마이크로초 → 읽기 쉬운 소요 시간. */
export function formatCycleLatencyMs(micros?: number | null): string {
  if (micros == null || !Number.isFinite(micros)) return "—";
  const ms = micros / 1000;
  return ms >= 1000 ? `${(ms / 1000).toFixed(2)} s` : `${ms.toFixed(1)} ms`;
}

export function formatWatchBotTime(value?: string | number | null): string {
  if (value == null || value === "") return "—";
  const text = typeof value === "number" ? new Date(value).toISOString() : value;
  return formatKstTimestamp(text, { date: true, seconds: true });
}

export function watchBotSyncLabel(phase: string, stale: boolean, syncedAt: number | null): string {
  if (stale) return `조회 실패 · 마지막 조회 ${formatWatchBotTime(syncedAt)}`;
  if (phase === "failed") return "조회 실패";
  if (phase === "pending") return "조회 중";
  return `마지막 조회 ${formatWatchBotTime(syncedAt)}`;
}

// 사용자용 거부 사유는 보존한다. 망/HTTP/영문 오류만 작업별 문구로 표시한다.
export function watchBotErrorMessage(error: unknown, fallback: string): string {
  const message = typeof error === "string" ? error
    : error instanceof Error ? error.message : "";
  const reason = message.replace(/^(?:HTTP\s+\d{3}(?:\s+[A-Za-z ]+)?|Error)\s*[:：-]\s*/i, "").trim();
  const shown = watchBotMessage(reason);
  return shown === WATCH_BOT_MESSAGE_OMITTED || shown === "—" ? fallback : shown;
}

export function profitColor(value: number | null | undefined): string {
  return value != null && value > 0 ? "var(--ds-up)"
    : value != null && value < 0 ? "var(--ds-down)" : "var(--ds-ink)";
}

export function watchBotStatusLabel(value?: string | null): string {
  const labels: Record<string, string> = {
    manual: "수동 승인", automatic: "자동 승인",
    normal: "일반", supercycle: "장기 상승 추세", reduce_owned: "작업 보유 수량 축소",
    reserved: "예약됨", released: "예약 해제",
    hold: "보유 유지", exit: "청산", evidence_unavailable: "확인 불가",
    estimated_fill: "체결 확인 전", uninitialized: "초기화 전", protection_not_required: "보호 주문 불필요",
    quote_not_observed: "시세 미수신",
    PROTECTIVE_SELL: "보호 매도", FORCE_SELL: "강제 청산", PROTECT_TRAIL: "추적 손절", PROTECT_PROFIT: "이익 보호 매도",
    CANCELED: "취소", CANCEL_REJECTED: "취소 거부",
    "kis-h0stcni0": "한국투자증권 체결 알림",
    "toss-order-history": "토스증권 주문 내역",
    "broker-fill-kis-reconcile": "한국투자증권 체결 내역 확인",
    "blocked": "차단됨",
    "simulated_fill": "모의 체결",
    "approval_pending": "승인 대기",
    "approval_policy_admission_required": "이전 승인 방식 안내",
    "submission_unknown": "주문 접수 결과를 확인하지 못했습니다",
    "retry_ready": "재시도 가능",
    "broker_stop_cancel_unconfirmed": "보호 주문 취소 결과를 확인하지 못했습니다",
    "intent": "주문 준비",
    "intent_persisted": "주문 준비 기록 완료",
    "broker_submit": "증권사 주문 접수",
    "broker_event": "증권사 주문 알림",
    "reconciliation": "주문 내역 확인",
    "partial": "일부 체결",
    "partial_cancelled": "일부 체결 후 취소",
    "watch_bot_submission_journal": "워치봇 주문 준비 기록",
    "broker_order_binding": "증권사 주문 번호 확인",
    "broker_history_or_fill_notice": "증권사 주문 내역·체결 알림",
    "watch_bot_event_ledger": "워치봇 활동 기록",
    "cycle": "평가 주기",
    "approval_policy": "승인 방식",
    "approval": "주문 승인",
    "operator": "사용자 조작",
    "ownership": "보유 귀속",
    "state": "상태 변경",
    "ownership_orphan_recovered": "보유 귀속 복구",
    "protective_price_unavailable": "보호 주문 가격 확인 불가",
    "buy_halted": "매수 중단",
    "cash_blocked": "가용 현금 부족",
    "kis_session_blocked": "한국투자증권 거래 시간 제한",
    "limit_blocked": "한도 초과",
    "account_unconfirmed": "계좌 조회 실패",
    "cost_unconfirmed": "비용을 계산할 수 없어 매수를 보류했습니다",
    "overseas_equity_unconfirmed": "해외 잔고 조회 실패",
    "n18_policy_unavailable": "주문 가능 여부를 확인하지 못해 전송을 중단했습니다",
    "n18_invalid_order_command": "잘못된 주문 명령 · 전송 차단",
    "orderbook_quality": "호가 확인 필요",
    "stale_quote": "시세 지연",
    "stale_candles": "봉이 낡아 주문 보류",
    "not_sent": "주문이 전송되지 않았습니다",
    "orderbook_session_blocked": "호가 세션 제한",
    "order_capability_blocked": "주문 지원 확인 필요",
    "broker_stop_reconciliation_blocked": "보호 주문 내역 확인 중단",
    "broker_stop_protection_gap": "보호 주문 공백",
    "broker_stop_type_mismatch": "보호 주문 유형 불일치",
    "broker_stop_rejected": "보호 주문 거절",
    "broker_stop_not_sent": "보호 주문 전송 안 됨",
    "broker_stop_submission_unknown": "보호 주문 접수 결과 미확인",
    "broker_stop_submission_pending": "보호 주문 접수 확인 중",
    "us_exact_route_missing": "미국 주문 거래소를 확인해 주세요",
    "us_session_closed": "미국 거래 시간 아님",
    "venue_capability": "거래소 주문 지원 확인 필요",
    "venue_quality": "거래소 시세 확인 필요",
    "accepted": "접수됨",
    "ready": "준비 완료",
    "admission_required": "보유 귀속 확인 필요",
    "fill": "체결 기록",
    "operator_confirmed": "사용자 확인",
    "config_inferred": "설정값 기준",
    "authoritative": "확인 완료",
    "scope_unknown": "계좌를 확인해 주세요",
    "scope_unavailable": "계좌 범위 조회 불가",
    "scope_mismatch": "계좌 범위 불일치",
    "clear": "불일치 없음",
    "suspected": "불일치 의심",
    "ownership_scope": "보유 계좌 범위",
    "ownership_scope_recovered": "보유 계좌 범위 복구",
    "ownership_mismatch": "보유 수량 불일치",
    "ownership_mismatch_recovered": "보유 수량 불일치 해소",
    "ownership_scope_unknown": "보유 계좌를 확인해 주세요",
    "ownership_scope_unavailable": "보유 계좌 범위 조회 불가",
    "execution_scope_mismatch": "실행 계좌 범위 불일치",
    "ownership_quantity_mismatch": "작업 보유 수량 불일치",
    "operator_adjustment": "사용자 수량 조정",
    "connected": "연결됨",
    "connecting": "연결 중",
    "reconnecting": "재연결 중",
    "reconciling": "주문 내역 확인 중",
    "degraded": "일부 기능 지연",
    "unconfirmed": "확인되지 않음",
    "watching": "감시 중",
    "completed": "완료",
    "consumed": "사용 완료",
    "expired": "만료",
    "processed": "처리 완료",
    "quote_tick": "시세 갱신",
    "order_fill": "주문 체결",
    "position_closed": "전량 청산",
    "polling": "주기 조회",
    "virtual": "모의 계좌",
    "gateway": "증권사 계좌",
    "validated_exact_axis_1m": "거래 시간 확인된 1분봉",
    "validated_exact_axis_quote_tick": "거래 시간 확인된 시세",
    "LONG_HORIZON_SELL": "보유 기한 매도",
    "STOP_LOSS": "손절",
    "TAKE_PROFIT": "익절",
    "TRAILING_STOP": "추적 손절",
    "FORCE_EXIT": "종료 시각 청산",
    "BREAK_EVEN": "본전 청산",
    "TIME_STOP": "보유 시간 청산",
    "TIME_WINDOW_GUARD": "거래 시간 밖 청산",
    "entry_quote_unavailable": "진입 시세 없음",
    "evaluation-contention": "평가 처리 경합",
    "kis": "한국투자증권",
    "ls": "LS증권",
    "kiwoom": "키움증권",
    "toss": "토스증권",
    "paper": "모의",
    "prod": "실전",
    "live": "실전",
    "dry-run": "모의",
    "live-order": "실전",
    "roe": "자기자본이익률",
    "operating_margin": "영업이익률",
    "high": "높음",
    "neutral": "중립",
    "ls-redis-sse": "LS증권 실시간 시세",
    "runtime-event-contention": "실시간 처리 경합",
    "runtime-event-queue": "실시간 처리 대기",
    BUY: "매수", SELL: "매도", HOLD: "대기", buy: "매수", sell: "매도",
    running: "실행 중", recovering: "복구 중", stopped: "정지", idle: "대기",
    paused: "일시 정지", error: "오류", failed: "실패", pending: "대기",
    submitted: "접수", filled: "체결", partially_filled: "일부 체결",
    cancelled: "취소", canceled: "취소", rejected: "거부", approved: "승인",
    info: "안내", warning: "주의", critical: "위험", system: "시스템",
    signal: "매매 신호", order: "주문", execution: "실행", risk: "위험 관리",
    owned: "작업 보유", not_owned: "작업 보유 아님",
    confirmed: "확인 완료", unknown: "—", bullish: "상승", bearish: "하락",
    active: "활성", inactive: "비활성", healthy: "정상", stale: "이전 자료",
    unavailable: "확인 불가",
  };
  // An unlabelled code is not shown raw (SW-INT2 SW-TXT).
  return value ? (Object.hasOwn(labels, value) ? labels[value] : "기타") : "—";
}

export function watchBotStrategyName(name: string): string {
  return name.replace(/\s*\([^)]*[a-zA-Z][^)]*\)/g, "").replace(/\bSMA\b/g, "단순이동평균");
}

/** Shown when a stored message has no Korean text or is a raw transport error. */
export const WATCH_BOT_MESSAGE_OMITTED = "";

export function watchBotMessage(message?: string | null): string {
  if (!message) return "—";
  // 사유 코드 하나만 온 경우(STOP_LOSS·entry_quote_unavailable 등)는 라벨로 보인다.
  if (/^[A-Za-z][A-Za-z0-9_-]*$/.test(message)) {
    const label = watchBotStatusLabel(message);
    if (label !== "기타") return label;
  }
  const replaced = message.replace(/\b(?:BUY|SELL|HOLD|market_session|dry-run|live-order|roe|operating_margin)\b/g,
    (term) => term === "market_session" ? "거래 시간" : watchBotStatusLabel(term))
    // 이미 저장된 옛 사건·점검 문구도 현재 문구로 보인다(SW-INT2-F2 N7).
    .replace(/레거시 실주문 잡의 기존 자동 의미와 새 수동 기본을 운영자가 확정해야 합니다\./g, "저장된 승인 방식을 사용합니다. 변경은 작업 설정에서 할 수 있습니다.")
    .replace(/봉 확정 달력 미확인/g, "이전 과거 봉 시각 안내")
    .replace(/주문이력 대사/g, "주문 내역 확인")
    .replace(/원장/g, "거래 기록").replace(/캐시/g, "임시 저장 자료")
    .replace(/폴백/g, "대체 처리").replace(/가드/g, "보호 조건");
  // 한글 없는 원문과 알려진 영문 오류 꼴만 가린다(「한글: dial tcp …」는 한글 앞부분만).
  return koreanOnlyText(replaced) ?? WATCH_BOT_MESSAGE_OMITTED;
}

export const WATCH_BOT_ERROR_FALLBACK = "실행 오류가 발생했습니다";

/** Korean-only error text; an English-only raw error becomes a fixed notice, never blank. */
export function watchBotErrorText(raw?: string | null): string {
  const shown = watchBotMessage(raw);
  return shown === WATCH_BOT_MESSAGE_OMITTED || shown === "—" ? WATCH_BOT_ERROR_FALLBACK : shown;
}

export { searchResultNotice as watchBotSearchNotice } from "@/lib/api/search-results";

export function watchBotFormMessage(message: string): string {
  return message.replace(/\bmarket_session\b/g, "거래 시간")
    .replace(/\bdry-run\b/g, "모의").replace(/\blive-order\b/g, "실전");
}

// 계좌 금액은 null=미확인, 0=확인된 0. 관측 시각은 금액과 별도로 표시한다.
export function watchBotAccountMoney(value: number | null | undefined, currency: string): string {
  return value == null ? "—" : formatMoney(value, currency);
}
