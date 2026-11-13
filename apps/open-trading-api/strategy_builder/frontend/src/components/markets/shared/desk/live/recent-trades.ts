import { apiGet } from "@/lib/api/client";
import type { TapeRow } from "./stream";
import type { DeskLiveContext } from "./types";

/**
 * 화면 진입 때 한 번 읽는 최근 체결 초기 목록(게이트웨이 → LS t8454/g3102).
 * 주기 조회가 아니다 — 종목·세션 문맥이 바뀔 때만 훅이 부른다.
 * 응답의 time 은 그 시장 현지 벽시계(국장 KST·미장 ET)이며 실시간 체결과 같은 형식이다.
 */
export type RecentTradesResult = { status: "ok" | "empty" | "incomplete" | "unsupported"; rows: TapeRow[] };

/** 서로 다른 네 상태의 고정 문구 — 빈 목록을 정상처럼 두지 않는다. */
export const TAPE_SEED_NOTE = {
  unsupported: "초기 체결 목록 미제공 — 새 체결부터 표시됩니다.",
  failed: "초기 체결 목록 조회 실패 — 새 체결부터 표시됩니다.",
  empty: "조회된 최근 체결이 없습니다 — 새 체결부터 표시됩니다.",
  incomplete: "초기 체결 목록을 한 번의 조회로 확인하지 못했습니다 — 새 체결부터 표시됩니다.",
} as const;

type Wire = {
  status: string;
  trades: { time: string; price: number; qty: number; trading_date?: string }[];
};

/**
 * 종목·세션 문맥 진입마다 초기 목록을 읽을지 정하는 순수 규칙. 문맥이 바뀌면(이전 문맥의
 * 조회가 끝났든 아니든) 리듀서를 새로 만들고 다시 읽는다. 같은 문맥에서 효과가 다시 돌 때만
 * (이미 읽었다면) 건너뛴다 — 완료 표시는 현재 리듀서와 같은 수명이다.
 */
export function enterTapeContext<R>(
  store: { key: string; seededKey: string; reducer: R },
  key: string,
  makeReducer: () => R,
): "reset-and-fetch" | "fetch" | "skip" {
  if (store.key !== key) {
    store.key = key;
    store.seededKey = "";
    store.reducer = makeReducer();
    return "reset-and-fetch";
  }
  return store.seededKey === key ? "skip" : "fetch";
}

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
  if (wire.status === "unsupported" || wire.status === "incomplete") return { status: wire.status, rows: [] };
  if ((wire.status !== "ok" && wire.status !== "empty") || !Array.isArray(wire.trades)) throw new Error("체결 응답 형식 오류");
  if (wire.status === "empty") return { status: "empty", rows: [] };
  if (wire.trades.length === 0) throw new Error("체결 응답 형식 오류"); // ok 인데 행이 없는 응답은 빈 성공이 아니다
  return {
    status: "ok",
    rows: wire.trades.map((t) => ({ price: t.price, qty: t.qty, tradeTime: t.time, tradingDate: t.trading_date ?? null })),
  };
}
