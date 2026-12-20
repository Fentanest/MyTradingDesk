import type { SystemSocketReservations } from "@/lib/api/system-status";
import { formatKstTimestamp } from "@/lib/markets/shared/desk-format";

export function systemStateLabel(state?: string | null): string {
  // Feed startup states and gateway probes, including downstream readiness.
  // An unknown state cannot be treated as a normal startup wait.
  const labels = new Map<string, string>([
    ["healthy", "정상"], ["fresh", "최신"], ["success", "정상"],
    ["ready", "준비 완료"], ["ok", "정상"], ["live", "정상"],
    ["streaming", "실시간 수신 중"],
    ["idle", "대기"], ["waiting", "대기"], ["initializing", "초기화 중"],
    ["starting", "연결 시작 중"], ["connecting", "연결 중"],
    ["reconnecting", "재연결 중"], ["waiting_coordinator", "증권사 연결 대기"],
    ["stopped", "중지됨"],
    ["config_error", "설정 오류"], ["not_configured", "설정 누락 · 점검 필요"],
    ["invalid_configuration", "설정 오류"], ["invalid_response", "응답 오류"],
    ["not_ready", "서비스 준비 실패 · 점검 필요"],
    ["degraded", "일부 연결 불안정"], ["unavailable", "확인 불가"],
    ["unreachable", "연결 안 됨"], ["unhealthy", "점검 필요"],
    ["timeout", "응답 지연"], ["stale", "갱신 지연"],
  ]);
  return labels.get(state ?? "") ?? "상태 점검 필요";
}
export function systemServiceLabel(name: string): string {
  return ({"core-engine":"거래 서비스","api-gateway":"서비스 연결","market-feed":"시세 연결","context-service":"종목 정보", "ls-coordinator":"증권사 연결 관리", "ls-market-feed":"실시간 시세", redis:"실시간 데이터 저장",tradingagents:"AI 분석", "trading-agents":"AI 분석"} as Record<string,string>)[name] ?? "연결 서비스";
}

// SW-P16 D47: 자격증명 최근 결과는 내부 분류 코드 대신 사용자 문구로 낸다.
const CREDENTIAL_RESULT_LABELS: Record<string, string> = {
  success: "정상",
  http_5xx_failure: "서버 오류",
  http_4xx_failure: "요청 거부",
  http_failure: "응답 오류",
  throttle_failure: "호출 한도 초과",
  rate_limit_failure: "호출 한도 초과",
  empty_failure: "빈 응답",
  broker_rejected_failure: "증권사 거부",
  provider_failure: "공급자 오류",
  transport_failure: "연결 실패",
  transport_error_failure: "연결 실패",
  read_failure: "응답 읽기 실패",
  decode_failure: "응답 형식 오류",
  schema_failure: "응답 형식 오류",
  broker_failure: "증권사 오류",
};

export function credentialResultLabel(result?: string | null): string {
  if (!result) return "—";
  return CREDENTIAL_RESULT_LABELS[result] ?? (result.endsWith("_failure") ? "실패" : "확인 필요");
}

export function credentialOperationLabel(operation?: string | null): string {
  if (!operation) return "—";
  return ({ business: "업무 호출", token: "토큰 발급", credential_validation: "수동 검증" } as Record<string, string>)[operation] ?? "기타 호출";
}

type CredentialLike = {
  configured: boolean;
  last_result_class: string;
  last_observed_at?: string | null;
  last_failure_at?: string | null;
};

/** 마지막 관측이 이 기간보다 오래된 실패는 「최근 실패」가 아니라 「오래된 실패」로 센다(그 뒤 쓰이지 않은 자격증명이 경고를 영구히 붙잡지 않게). */
export const CREDENTIAL_STALE_FAILURE_MS = 7 * 24 * 60 * 60 * 1000;

function isFailure(item: CredentialLike): boolean {
  return item.configured && !!item.last_result_class && item.last_result_class !== "success";
}

function credentialFailureTimestamp(item: CredentialLike): string | null | undefined {
  return item.last_observed_at || item.last_failure_at;
}

function isStaleFailure(item: CredentialLike, now: number): boolean {
  const stamp = credentialFailureTimestamp(item);
  const observed = stamp ? Date.parse(stamp) : NaN;
  return isFailure(item) && Number.isFinite(observed) && now - observed > CREDENTIAL_STALE_FAILURE_MS;
}

/** 요약 카드용 — 설정된 자격증명 중 최근 결과가 실패인 수(7일 넘은 실패 제외). 상세 표와 같은 기준이다. */
export function credentialFailureCount(credentials: readonly CredentialLike[] | null | undefined, now: number = Date.now()): number {
  return (credentials ?? []).filter((item) => isFailure(item) && !isStaleFailure(item, now)).length;
}

export function credentialStaleFailureCount(credentials: readonly CredentialLike[] | null | undefined, now: number = Date.now()): number {
  return (credentials ?? []).filter((item) => isStaleFailure(item, now)).length;
}

const KST_DATE_PARTS = new Intl.DateTimeFormat("en", {
  timeZone: "Asia/Seoul",
  year: "numeric",
  month: "2-digit",
  day: "2-digit",
});

/** 7일을 넘긴 실패가 일어난 KST 날짜(YYYY-MM-DD)를 중복 없이 최신순으로 모은다. */
function credentialStaleFailureDates(credentials: readonly CredentialLike[] | null | undefined, now: number = Date.now()): string[] {
  const dates = new Set<string>();
  for (const item of credentials ?? []) {
    if (!isStaleFailure(item, now)) continue;
    const stamp = credentialFailureTimestamp(item);
    const parsed = stamp ? Date.parse(stamp) : NaN;
    if (!Number.isFinite(parsed)) continue;
    const parts = KST_DATE_PARTS.formatToParts(new Date(parsed));
    const year = parts.find((part) => part.type === "year")?.value;
    const month = parts.find((part) => part.type === "month")?.value;
    const day = parts.find((part) => part.type === "day")?.value;
    if (year && month && day) dates.add(`${year}-${month}-${day}`);
  }
  return [...dates].sort().reverse();
}

/**
 * SW-P16-F1 SY-01: 시세 연결 요약 상태. 피드 전체가 healthy 여도 연결(소켓) 하나가
 * 오류·끊김이면 요약을 「일부 연결 불안정」(degraded)으로 낮춘다 — 원문 진단과 어긋나지 않게.
 */
export function feedSummaryState(feed: { status?: string; sockets?: readonly { status?: string; connected?: boolean }[] } | null | undefined): string | undefined {
  if (!feed?.status) return undefined;
  const healthy = ["healthy", "ok", "live", "streaming"].includes(feed.status);
  const brokenSocket = (feed.sockets ?? []).some((socket) => socket.connected === false || (socket.status !== undefined && socket.status !== "ok"));
  return healthy && brokenSocket ? "degraded" : feed.status;
}

const API_PROVIDER_LABELS: Record<string, string> = {
  kis: "한국투자증권", kiwoom: "키움증권", ls: "LS증권", toss: "토스증권",
  finnhub: "Finnhub", "alpha-vantage": "Alpha Vantage", opendart: "전자공시(OpenDART)", sec: "미국 SEC",
};

export function apiProviderLabel(id: string): string {
  return API_PROVIDER_LABELS[id] ?? id;
}

/** 설정은 됐지만 관측 결과가 아직 없는 자격증명 수 — 「정상」이 아니라 「미확인」이다(SW-P16-F3). */
export function credentialUnobservedCount(credentials: readonly { configured: boolean; last_result_class: string }[] | null | undefined): number {
  return (credentials ?? []).filter((item) => item.configured && !item.last_result_class).length;
}

/** 자격증명 요약 카드 — 실패 > 미확인 > 정상 순으로 사실만. */
export function credentialSummary(credentials: readonly CredentialLike[] | null | undefined, now: number = Date.now()): { text: string; tone: "negative" | "muted" | "positive" } {
  const failures = credentialFailureCount(credentials, now);
  if (failures > 0) return { text: `최근 실패 ${failures}건`, tone: "negative" };
  const unobserved = credentialUnobservedCount(credentials);
  if (unobserved > 0) return { text: "—", tone: "muted" };
  const stale = credentialStaleFailureCount(credentials, now);
  if (stale > 0) return { text: "—", tone: "muted" };
  return { text: "정상", tone: "positive" };
}

/** 요약 카드 표시용 — 최근 7일 실패와 7일을 넘긴 과거 실패 기록을 기간·날짜로 구분하되 사실은 숨기지 않는다(정상으로 승격 금지). */
export function formatCredentialSummaryDisplay(
  credentials: readonly CredentialLike[] | null | undefined,
  now: number = Date.now(),
): { text: string; tone: "negative" | "muted" | "positive" } {
  const failures = credentialFailureCount(credentials, now);
  const unobserved = credentialUnobservedCount(credentials);
  const stale = credentialStaleFailureCount(credentials, now);
  const dates = credentialStaleFailureDates(credentials, now);
  const staleText = `과거 실패 기록 ${stale}건${dates.length ? ` (${dates.join(" · ")})` : ""}`;
  if (failures > 0) {
    return {
      text: stale > 0 ? `최근 7일 실패 ${failures}건 · ${staleText}` : `최근 7일 실패 ${failures}건`,
      tone: "negative",
    };
  }
  if (unobserved > 0 && stale > 0) {
    return { text: `최근 실패 없음 · 미확인 ${unobserved}건 · ${staleText}`, tone: "muted" };
  }
  if (unobserved > 0) return { text: `최근 실패 없음 · 미확인 ${unobserved}건`, tone: "muted" };
  if (stale > 0) return { text: staleText, tone: "muted" };
  return { text: "정상", tone: "positive" };
}

/** 소켓 마지막 시세 셀 — 연결됐지만 체결 수신이 아직 없으면 휴장·장외 대기로 표시한다. */
export function formatSocketLastTick(lastTickAt: string | null | undefined, connected: boolean): string {
  if (lastTickAt) return formatKstTimestamp(lastTickAt, { date: true, seconds: true });
  return connected ? "수신 대기" : "—";
}

/**
 * 머리줄 종합 상태 — 서비스가 healthy 여도 시세 연결 일부 오류는 「일부 연결 불안정」,
 * 자격증명 최근 실패는 「점검 필요」로 낮춘다. 요약 카드와 같은 사실을 쓴다(SW-P16-F3 D47).
 */
export function systemHeaderState(
  status: string | undefined,
  feedState: string | undefined,
  credentials: readonly CredentialLike[] | null | undefined,
  now: number = Date.now(),
): string | undefined {
  if (status !== "healthy") return status;
  if (credentialFailureCount(credentials, now) > 0) return "unhealthy";
  if (feedState === "degraded") return "degraded";
  return status;
}


/** Stable reservation facts: wall-clock age and the enclosing probe time do not alter this line. */
export function socketReservationSummary(value?: SystemSocketReservations): string {
  if (!value || value.state === "unconfirmed") return "LS 연결 예약 상태 미확인";
  const last = value.last_observed;
  const count = last?.complete ? `${last.occupied}/${last.limit}` : "수 미확인";
  const phase: Record<string, string> = {
    boot_unconfirmed: "기동 확인 대기", registered: "예약 전", reserve_pending: "예약 확인 대기",
    reserved: "사용 중", released: "반환 확인", release_pending: "반환 미확인",
    close_unconfirmed: "종료 확인 대기", unavailable: "새 예약 불가",
  };
  const label = !last?.complete && !["release_pending", "close_unconfirmed", "unavailable"].includes(value.state)
    ? "기동 확인 대기" : phase[value.state] ?? "상태 미확인";
  const observed = last?.observed_at ? formatKstTimestamp(last.observed_at, { date: true, seconds: true }) : "—";
  return `LS 연결 예약 ${count} · ${label} · 마지막 관측 ${observed}`;
}
