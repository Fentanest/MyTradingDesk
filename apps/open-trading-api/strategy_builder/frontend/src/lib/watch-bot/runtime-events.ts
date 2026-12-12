import { normalizeDomesticStockCode } from "@/lib/domestic-stock-code";
import type { BuilderGraphTrigger } from "@/types/builder";
import type { ExecutionBrokerProvider } from "@/types/execution";
import { executionBrokerLabel } from "@/types/execution";
import type { ExecutionFillKind } from "@/lib/api/execution";
import type { WatchBotStock, WatchBotWorkspaceKind } from "@/types/watch-bot";
import { LIVE_ONLY_SIMULATION_BLOCK_REASON } from "@/lib/builder/runtimeSupport";

export type WatchBotMarket = "kr" | "us" | "mixed" | "unknown";

export interface WatchBotSessionOption {
  value: string;
  label: string;
  description: string;
}

export const WATCH_BOT_SESSION_OPTIONS: Record<"kr" | "us", readonly WatchBotSessionOption[]> = {
  kr: [
    { value: "J", label: "정규장", description: "KRX 정규장" },
    { value: "NX", label: "NXT", description: "NXT 연장시장" },
    { value: "UN", label: "통합", description: "KRX·NXT 통합 시세" },
  ],
  us: [
    { value: "daytime", label: "주간거래", description: "미 동부시간 주간거래" },
    { value: "premarket", label: "프리마켓", description: "미 동부시간 프리마켓" },
    { value: "regular", label: "정규장", description: "미 동부시간 정규장" },
    { value: "after", label: "애프터마켓", description: "미 동부시간 애프터마켓" },
  ],
};

function stockMarket(stock: WatchBotStock): "kr" | "us" | "unknown" {
  const code = stock.code.trim().toUpperCase();
  const exchange = `${stock.exchange ?? ""} ${stock.exchange_name ?? ""}`.toUpperCase();
  if (/\b(NAS|NASD|NASDAQ|NYS|NYSE|AMS|AMEX|ARCA|US)\b/.test(exchange)) {
    return "us";
  }
  const shortCode = code.replace(/^A/, "");
  if (shortCode.length === 6 && normalizeDomesticStockCode(code) === shortCode) {
    return "kr";
  }
  if (/(KOSPI|KOSDAQ|KRX|NXT)/.test(exchange)) {
    return "kr";
  }
  if (code || exchange) {
    return "us";
  }
  return "unknown";
}

export function watchBotMarketForStocks(stocks: readonly WatchBotStock[]): WatchBotMarket {
  const markets = new Set(stocks.map(stockMarket).filter((market) => market !== "unknown"));
  if (markets.size === 0) return "unknown";
  if (markets.size > 1) return "mixed";
  return [...markets][0] as "kr" | "us";
}

export function watchBotSessionOptions(market: WatchBotMarket) {
  return market === "kr" || market === "us" ? WATCH_BOT_SESSION_OPTIONS[market] : [];
}

export const WATCH_BOT_SESSION_REQUIRED_MESSAGE =
  "대상 세션이 없어 실행할 수 없습니다. 2단계 「감시 종목」의 대상 세션에서 선택해 주세요.";

export const WATCH_BOT_SESSION_MISMATCH_MESSAGE =
  "선택한 대상 세션이 감시 종목 시장과 맞지 않습니다. 2단계 「감시 종목」의 대상 세션에서 다시 선택해 주세요.";

export const WATCH_BOT_LEGACY_SESSION_MESSAGE =
  "저장된 대상 세션이 비어 있거나 지원하지 않는 값입니다. 2단계 「감시 종목」의 대상 세션에서 다시 선택해 주세요.";

export function watchBotSessionBlockReason(
  market: WatchBotMarket,
  marketSession: string,
): string | null {
  const session = marketSession.trim();
  if (!session) return WATCH_BOT_SESSION_REQUIRED_MESSAGE;
  const allowed = watchBotSessionOptions(market).map((option) => option.value);
  return allowed.includes(session) ? null : WATCH_BOT_SESSION_MISMATCH_MESSAGE;
}

const WATCH_BOT_US_CHRONOLOGICAL_MINUTE_NOTICE =
  "미장 분봉 지표는 프리·정규·애프터 시간순(주간거래 제외)으로 계산하며, 선택한 세션은 주문·진입 허용 시간대와 session.* 기준입니다. 경계 교차 봉(예: 09:20 15분)은 시작 시각 세션에 귀속되며, 선택 세션 밖 무거래로 봉이 비면 신선도 미확인으로 신규 주문이 차단될 수 있습니다.";

const WATCH_BOT_US_DAYTIME_MINUTE_NOTICE =
  "주간거래 세션은 백테스트·주간 분봉 정합 완료 전까지 주간거래 시간대(ET 20:00~04:00)에 신규 판단 주문을 내지 않으며 session.*·ORB 지표가 비어 있습니다. 기존 보호 손절 복원 예외는 유지됩니다.";

/** 미장 분봉 전략의 입력·세션 규칙 고정 안내. 국장과 일봉 이상은 안내가 없다(null). */
export function watchBotMinuteInputNotice(
  market: WatchBotMarket,
  timeframe: string,
  marketSession: string,
): string | null {
  if (market !== "us" || !/^\d+m$/.test(timeframe.trim().toLowerCase())) return null;
  switch (marketSession.trim()) {
    case "premarket":
    case "regular":
    case "after":
      return WATCH_BOT_US_CHRONOLOGICAL_MINUTE_NOTICE;
    case "daytime":
      return WATCH_BOT_US_DAYTIME_MINUTE_NOTICE;
    default:
      return null;
  }
}

/** 저장된 작업(목록·상세)용: 주간거래 미장 분봉 작업일 때만 고정 안내, 그 밖은 null. */
export function watchBotDaytimeMinuteNotice(
  marketSession: string | null | undefined,
  timeframe: string | null | undefined,
): string | null {
  const session = marketSession?.trim() ?? "";
  // `daytime` 은 미장에만 있는 세션이다.
  return session === "daytime"
    ? watchBotMinuteInputNotice("us", timeframe ?? "", session)
    : null;
}

export function watchBotPersistedSessionBlockReason(
  marketSession: string | null | undefined,
): string | null {
  const session = marketSession?.trim() ?? "";
  const allowed = Object.values(WATCH_BOT_SESSION_OPTIONS).flatMap((options) =>
    options.map((option) => option.value),
  );
  return session && allowed.includes(session)
    ? null
    : WATCH_BOT_LEGACY_SESSION_MESSAGE;
}

export function watchBotEventSourceDescriptions(
  triggers: readonly BuilderGraphTrigger[],
  provider: ExecutionBrokerProvider,
  market: WatchBotMarket,
  session: string,
  fillKind: ExecutionFillKind | null,
): string[] {
  const descriptions: string[] = [];
  if (triggers.includes("quote_tick")) {
    const sessionLabel = watchBotSessionOptions(market).find(option => option.value === session)?.label ?? "세션 확인 필요";
    const axis = market === "kr" ? `국내 주식 ${sessionLabel}` : market === "us" ? `미국 주식 ${sessionLabel}` : "시장 미확정";
    descriptions.push(`실시간 시세 갱신 · LS증권 실시간 시세 · ${axis} 실제 체결 · 스트림 도착 즉시`);
  }
  if (triggers.includes("order_fill") || triggers.includes("position_closed")) {
    const broker = executionBrokerLabel(provider);
    if (fillKind === "native") {
      descriptions.push(`${broker} 체결 · 실시간 체결 알림 + 15초마다 주문 내역 확인`);
    } else if (fillKind === "reconciled") {
      descriptions.push(`${broker} 체결 · 미체결·완료 주문 내역 확인 · 약 15초 지연 가능`);
    } else if (fillKind === "none") {
      descriptions.push(`${broker} 체결 · 현재 증권사에서 지원하지 않음`);
    } else {
      descriptions.push(`${broker} 체결 · 증권사 지원 여부 확인 중`);
    }
  }
  if (triggers.includes("position_closed")) {
    descriptions.push("포지션 전량 청산 · 이 잡의 실제 매도 체결로 전략 수량이 양수→0이 된 뒤 파생");
  }
  return descriptions;
}

export interface WatchBotRuntimeBlockInput {
  kind: WatchBotWorkspaceKind;
  triggers: readonly BuilderGraphTrigger[];
  provider: ExecutionBrokerProvider;
  market: WatchBotMarket;
  marketSession: string;
  configuredProviders: readonly string[] | null;
  fillKind: ExecutionFillKind | null;
  credentialError?: string | null;
  hasPersistedPendingOrder?: boolean;
}

export function watchBotFillOnlyDeadStart(
  triggers: readonly BuilderGraphTrigger[],
  hasPersistedPendingOrder: boolean,
): boolean {
  return (
    triggers.length > 0 &&
    triggers.every((trigger) =>
      ["order_fill", "position_closed"].includes(trigger),
    ) &&
    !hasPersistedPendingOrder
  );
}

export function watchBotRuntimeBlockReasons({
  kind,
  triggers,
  provider,
  market,
  marketSession,
  configuredProviders,
  fillKind,
  credentialError,
  hasPersistedPendingOrder = false,
}: WatchBotRuntimeBlockInput): string[] {
  const reasons: string[] = [];
  const liveOnly = triggers.filter((trigger) =>
    ["quote_tick", "order_fill", "position_closed"].includes(trigger),
  );
  if (watchBotFillOnlyDeadStart(triggers, hasPersistedPendingOrder)) {
    reasons.push("체결 사건만으로는 이 잡의 최초 주문을 만들 수 없습니다. 봉 마감·실시간 시세 갱신·세션 시작·세션 종료 중 하나를 함께 선택하세요.");
  }
  if (kind === "dry-run" && liveOnly.length > 0) {
    reasons.push(LIVE_ONLY_SIMULATION_BLOCK_REASON);
  }
  if (market === "mixed") {
    reasons.push("국내 주식과 미국 주식 종목은 한 잡에서 함께 실행할 수 없습니다. 시장별로 잡을 나누세요.");
  }
  const sessionBlockReason = watchBotSessionBlockReason(market, marketSession);
  if (sessionBlockReason) reasons.push(sessionBlockReason);
  if (liveOnly.length > 0 && kind === "live-order") {
    if (credentialError) {
      reasons.push(`증권사 자격증명 구성을 확인하지 못했습니다: ${credentialError}`);
    } else if (configuredProviders == null) {
      reasons.push("증권사 자격증명 구성을 확인하는 중입니다.");
    } else {
      if (triggers.includes("quote_tick") && !configuredProviders.includes("ls")) {
        reasons.push("LS증권 실시간 시세 키 미설정");
      }
      if (
        (triggers.includes("order_fill") || triggers.includes("position_closed")) &&
        !configuredProviders.includes(provider)
      ) {
        reasons.push(`${executionBrokerLabel(provider)} 체결 알림 키 미설정`);
      } else if (
        (triggers.includes("order_fill") || triggers.includes("position_closed")) &&
        fillKind === "none"
      ) {
        reasons.push(`${executionBrokerLabel(provider)}는 체결 알림을 지원하지 않습니다.`);
      } else if (
        (triggers.includes("order_fill") || triggers.includes("position_closed")) &&
        fillKind == null
      ) {
        reasons.push(`${executionBrokerLabel(provider)}의 체결 알림 지원 여부 확인 실패`);
      }
    }
  }
  return reasons;
}

export function eventSourceDisplayName(source: string): string {
  if (source === "ls-redis-sse") return "시세 스트림";
  if (source === "runtime-event-queue") return "사건 처리 큐";
  if (source.endsWith("-native")) return "체결통보";
  if (source.endsWith("-reconcile")) return "체결 내역 확인";
  return source;
}
