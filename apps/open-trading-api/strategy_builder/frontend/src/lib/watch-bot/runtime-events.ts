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
    { value: "J", label: "정규장", description: "KRX 정규장(J) 축" },
    { value: "NX", label: "NXT", description: "NXT 연장시장(NX) 축" },
    { value: "UN", label: "통합", description: "KRX+NXT 통합(UN) 축" },
  ],
  us: [
    { value: "daytime", label: "주간거래", description: "미 동부시간 주간거래 축" },
    { value: "premarket", label: "프리마켓", description: "미 동부시간 프리마켓 축" },
    { value: "regular", label: "정규장", description: "미 동부시간 정규장 축" },
    { value: "after", label: "애프터마켓", description: "미 동부시간 애프터마켓 축" },
  ],
};

function stockMarket(stock: WatchBotStock): "kr" | "us" | "unknown" {
  const code = stock.code.trim().toUpperCase();
  const exchange = `${stock.exchange ?? ""} ${stock.exchange_name ?? ""}`.toUpperCase();
  if (/^\d{6}$/.test(code)) {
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
  "market_session이 없어 실행할 수 없습니다. 저장된 시장 세션을 명시적으로 선택해 주세요.";

export const WATCH_BOT_SESSION_MISMATCH_MESSAGE =
  "선택한 market_session이 감시 종목 시장과 일치하지 않습니다. 국장과 미장 세션 어휘를 확인한 뒤 수정해 주세요.";

export const WATCH_BOT_LEGACY_SESSION_MESSAGE =
  "저장된 market_session이 비어 있거나 지원하지 않는 값입니다. 설정에서 시장 세션을 명시적으로 다시 선택해 주세요.";

export function watchBotSessionBlockReason(
  market: WatchBotMarket,
  marketSession: string,
): string | null {
  const session = marketSession.trim();
  if (!session) return WATCH_BOT_SESSION_REQUIRED_MESSAGE;
  const allowed = watchBotSessionOptions(market).map((option) => option.value);
  return allowed.includes(session) ? null : WATCH_BOT_SESSION_MISMATCH_MESSAGE;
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
    const axis = market === "kr" ? `국장 ${session || "세션 미선택"}` : market === "us" ? `미장 ${session || "세션 미선택"}` : "시장 미확정";
    descriptions.push(`실시간 시세 갱신 · LS Redis SSE · ${axis} 축의 실제 체결 틱 · 스트림 도착 즉시`);
  }
  if (triggers.includes("order_fill") || triggers.includes("position_closed")) {
    const broker = executionBrokerLabel(provider);
    if (fillKind === "native") {
      descriptions.push(`${broker} 체결 · 네이티브 실시간 통보 + 15초 주문이력 공백 대사`);
    } else if (fillKind === "reconciled") {
      descriptions.push(`${broker} 체결 · OPEN/CLOSED 주문이력 REST 대사 · 약 15초 지연 가능`);
    } else if (fillKind === "none") {
      descriptions.push(`${broker} 체결 · 현재 provider capability에서 지원하지 않음`);
    } else {
      descriptions.push(`${broker} 체결 · provider capability 확인 중`);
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
    reasons.push("국장과 미장 종목은 한 잡에서 함께 실행할 수 없습니다. 시장별로 잡을 나누세요.");
  }
  const sessionBlockReason = watchBotSessionBlockReason(market, marketSession);
  if (sessionBlockReason) reasons.push(sessionBlockReason);
  if (liveOnly.length > 0 && kind === "live-order") {
    if (credentialError) {
      reasons.push(`브로커 자격증명 구성을 확인하지 못했습니다: ${credentialError}`);
    } else if (configuredProviders == null) {
      reasons.push("브로커 자격증명 구성을 확인하는 중입니다.");
    } else {
      if (triggers.includes("quote_tick") && !configuredProviders.includes("ls")) {
        reasons.push("실시간 시세 갱신에 필요한 LS 시세 자격증명이 없습니다. LS 실전 계정 환경변수를 구성하세요.");
      }
      if (
        (triggers.includes("order_fill") || triggers.includes("position_closed")) &&
        !configuredProviders.includes(provider)
      ) {
        reasons.push(`${executionBrokerLabel(provider)} 체결 소스 자격증명이 없습니다. 실행 브로커 계정을 먼저 구성하세요.`);
      } else if (
        (triggers.includes("order_fill") || triggers.includes("position_closed")) &&
        fillKind === "none"
      ) {
        reasons.push(`${executionBrokerLabel(provider)}는 현재 fill 사건을 지원하지 않습니다.`);
      } else if (
        (triggers.includes("order_fill") || triggers.includes("position_closed")) &&
        fillKind == null
      ) {
        reasons.push(`${executionBrokerLabel(provider)}의 fill capability를 확인하지 못했습니다.`);
      }
    }
  }
  return reasons;
}

export function eventSourceDisplayName(source: string): string {
  if (source === "ls-redis-sse") return "시세 스트림";
  if (source === "runtime-event-queue") return "사건 처리 큐";
  if (source.endsWith("-native")) return "체결통보";
  if (source.endsWith("-reconcile")) return "체결이력 대사";
  return source;
}
