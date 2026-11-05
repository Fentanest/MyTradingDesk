import { apiGet } from "@/lib/api/client";
import { krAgentTicker, parseAgentTicker } from "./agents-display";

/**
 * 분석 화면 종목 확인 — 기존 종목 마스터 조회(GET)만 쓴다.
 * found / not_found / failed 를 구분해 조회 실패를 「없는 종목」으로 바꾸지 않는다.
 */
export type AgentTickerLookup =
  | { status: "found"; ticker: string; name: string; market: "코스피" | "코스닥" | null }
  | { status: "not_found" }
  | { status: "failed" };

type GetJson = <T>(path: string) => Promise<T>;

function statusCode(error: unknown): unknown {
  return typeof error === "object" && error !== null ? (error as { statusCode?: unknown }).statusCode : undefined;
}

export async function lookupAgentTicker(input: string, get: GetJson = apiGet): Promise<AgentTickerLookup> {
  const parsed = parseAgentTicker(input);
  if (!parsed) return { status: "not_found" };
  try {
    if (parsed.kind === "kr") {
      const response = await get<{ data?: { code?: string; name?: string; exchange?: string } | null }>(
        `/api/symbols/${encodeURIComponent(parsed.code)}`,
      );
      const data = response?.data;
      if (!data?.name) return { status: "not_found" };
      const exchange = String(data.exchange ?? "").toLowerCase();
      // 시장을 모르면 접미사를 짐작하지 않는다 — 입력한 티커 그대로 둔다.
      if (exchange !== "kospi" && exchange !== "kosdaq") {
        return { status: "found", ticker: parsed.suffix ? `${parsed.code}.${parsed.suffix}` : parsed.code, name: data.name, market: null };
      }
      return {
        status: "found",
        ticker: krAgentTicker(parsed.code, exchange),
        name: data.name,
        market: exchange === "kosdaq" ? "코스닥" : "코스피",
      };
    }
    const params = new URLSearchParams({ q: parsed.symbol, limit: "5", exchange: "all" });
    const response = await get<{ items?: Array<{ symbol?: string; code?: string; name?: string; korean_name?: string }> }>(
      `/api/symbols/overseas/search?${params.toString()}`,
    );
    const match = (response?.items ?? []).find(
      (item) => (item.symbol ?? item.code ?? "").toUpperCase() === parsed.symbol,
    );
    const name = match?.korean_name || match?.name;
    return name ? { status: "found", ticker: parsed.symbol, name, market: null } : { status: "not_found" };
  } catch (error) {
    return statusCode(error) === 404 ? { status: "not_found" } : { status: "failed" };
  }
}

/**
 * 종목 이름 조회 묶음 — 이름을 받았거나(찾음·없음) 조회 중인 종목은 다시 묻지 않는다.
 * 조회 실패는 기억하지 않아 다음 호출(목록 갱신·즉시 갱신)에서 다시 묻는다.
 */
export function createNameLookups(lookup: (ticker: string) => Promise<AgentTickerLookup> = lookupAgentTicker) {
  const settled = new Set<string>();
  const inflight = new Set<string>();
  return (tickers: string[], onName: (ticker: string, name: string | null) => void) => {
    for (const ticker of tickers) {
      if (settled.has(ticker) || inflight.has(ticker)) continue;
      inflight.add(ticker);
      void lookup(ticker).then((result) => {
        inflight.delete(ticker);
        if (result.status === "failed") return;
        settled.add(ticker);
        onName(ticker, result.status === "found" ? result.name : null);
      });
    }
  };
}

/** Registration requires a resolved symbol for every market. */
export function agentTickerRegistrationError(result: AgentTickerLookup | null | undefined): string | null {
  if (result?.status === "found") return null;
  return result?.status === "not_found" ? "종목을 찾지 못했습니다. 코드나 기호를 확인하세요."
    : "종목을 확인하지 못했습니다. 잠시 후 다시 시도하세요.";
}
