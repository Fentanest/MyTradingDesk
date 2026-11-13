import { apiGet } from "@/lib/api/client";
import type { TapeRow } from "./stream";
import type { DeskLiveContext } from "./types";

/**
 * 화면 진입 때 한 번 읽는 최근 체결 초기 목록(게이트웨이 → LS t8454/g3102).
 * 주기 조회가 아니다 — 종목·세션 문맥이 바뀔 때만 훅이 부른다.
 * 응답의 time 은 그 시장 현지 벽시계(국장 KST·미장 ET)이며 실시간 체결과 같은 형식이다.
 */
export type RecentTradesResult = { status: "ok" | "unsupported"; rows: TapeRow[] };

export const TAPE_SEED_NOTE = {
  unsupported: "초기 체결 목록 미제공 — 새 체결부터 표시됩니다.",
  failed: "초기 체결 목록 조회 실패 — 새 체결부터 표시됩니다.",
  empty: "조회된 최근 체결이 없습니다 — 새 체결부터 표시됩니다.",
} as const;

type Wire = {
  status: string;
  trades: { time: string; price: number; qty: number }[];
};

export async function fetchDeskRecentTrades(
  ctx: DeskLiveContext,
  market: "kr" | "us",
  code: string,
  exchange?: string,
): Promise<RecentTradesResult> {
  const axis = market === "kr"
    ? ({ J: "krx", NX: "nxt", UN: "unified" } as Record<string, string>)[ctx.session]
    : ctx.session === "pre" ? "premarket" : ctx.session || "regular";
  if (!axis) throw new Error("체결 축 미확인");
  const params = new URLSearchParams({ code, market, [market === "kr" ? "venue" : "session"]: axis });
  if (exchange) params.set("exchange", exchange);
  const wire = await apiGet<Wire>(`/api/markets/realtime/recent-trades?${params}`, { signal: ctx.signal });
  if (wire.status === "unsupported") return { status: "unsupported", rows: [] };
  if (wire.status !== "ok" || !Array.isArray(wire.trades)) throw new Error("체결 응답 형식 오류");
  return {
    status: "ok",
    rows: wire.trades.map((t) => ({ price: t.price, qty: t.qty, tradeTime: t.time })),
  };
}
