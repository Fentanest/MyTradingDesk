import { formatKstTimestamp, formatNumber, formatPercent } from "../../../lib/markets/shared/desk-format";
import { formatSignedMoney } from "../../../lib/watch-bot/format";

export function totalProfitLabel(pnl: number | null | undefined, percent: number | null | undefined, currency: string): string {
  if (currency === "MIXED") return "통화별 합산 불가";
  return `${formatSignedMoney(pnl, currency)}${percent != null && Number.isFinite(percent) ? ` (${formatPercent(percent)})` : ""}`;
}
export function readGapLabel(microseconds: number | string | null | undefined): string {
  if (microseconds == null || String(microseconds).trim() === "") return "—";
  const value = Number(microseconds);
  return Number.isFinite(value) && value >= 0 ? `${formatNumber(value / 1_000_000, 1)}초` : "—";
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

// 서버 오류 원문은 API 오류에 보존하고, 화면에는 수행한 작업의 실패만 표시한다.
export function watchBotErrorMessage(_error: unknown, fallback: string): string {
  return fallback;
}

export function profitColor(value: number | null | undefined): string {
  return value != null && value > 0 ? "var(--ds-up)"
    : value != null && value < 0 ? "var(--ds-down)" : "var(--ds-ink)";
}

export function watchBotStatusLabel(value?: string | null): string {
  const labels: Record<string, string> = {
    BUY: "매수", SELL: "매도", HOLD: "대기", buy: "매수", sell: "매도",
    running: "실행 중", recovering: "복구 중", stopped: "정지", idle: "대기",
    paused: "일시 정지", error: "오류", failed: "실패", pending: "대기",
    submitted: "접수", filled: "체결", partially_filled: "일부 체결",
    cancelled: "취소", canceled: "취소", rejected: "거부", approved: "승인",
    info: "안내", warning: "주의", critical: "위험", system: "시스템",
    signal: "매매 신호", order: "주문", execution: "실행", risk: "위험 관리",
    owned: "작업 보유", not_owned: "작업 보유 아님",
    confirmed: "확인 완료", unknown: "미확인", bullish: "상승", bearish: "하락",
    active: "활성", inactive: "비활성", healthy: "정상", stale: "이전 자료",
  };
  return value ? labels[value] ?? "미확인" : "—";
}

export function watchBotStrategyName(name: string): string {
  return name.replace(/\s*\([^)]*[a-zA-Z][^)]*\)/g, "").replace(/\bSMA\b/g, "단순이동평균");
}

export function watchBotMessage(message?: string | null): string {
  if (!message) return "—";
  return /[a-zA-Z]|계약|원장|캐시|폴백|가드/.test(message) ? "상세 미확인" : message;
}

export function watchBotSearchNotice(result: { partial?: boolean; stale?: boolean; warning?: string | null }): string | null {
  return [
    result.partial ? "종목 목록을 불러오는 중 — 일부 결과만 표시" : null,
    result.stale ? "이전 목록" : null,
    !result.partial && !result.stale && result.warning ? "종목 목록 조회 실패" : null,
  ].filter(Boolean).join(" · ") || null;
}

export function watchBotFormMessage(message: string): string {
  return message.replace(/\bmarket_session\b/g, "거래 시간")
    .replace(/\bdry-run\b/g, "모의").replace(/\blive-order\b/g, "실전");
}
