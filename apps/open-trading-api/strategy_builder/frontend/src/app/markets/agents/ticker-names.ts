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
      const exchange = String(data.exchange ?? "").toLowerCase() === "kosdaq" ? "kosdaq" : "kospi";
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
