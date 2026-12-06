import { apiGet } from "@/lib/api/client";
import { normalizeDomesticStockCode } from "@/lib/domestic-stock-code";
import type { TapeRow } from "./stream";
import type { DeskLiveContext } from "./types";

/**
 * 화면 진입 때 한 번 읽는 최근 체결 초기 목록(게이트웨이 → LS t8454/g3102).
 * 주기 조회가 아니다 — 종목·세션 문맥이 바뀔 때만 훅이 부른다.
 * 응답의 time 은 그 시장 현지 벽시계(국장 KST·미장 ET)이며 실시간 체결과 같은 형식이다.
 */
/**
 * incomplete 의 사유: 증권사가 이전 체결이 더 있다고 알림(more_available) / 연속 여부를 알 수 없음
 * (continuation_unknown — 헤더 누락·예상 밖 값). 어느 쪽도 「체결 없음」이 아니며, 얻은 행은 그대로 보인다.
 */
export type RecentTradesIncompleteReason = "more_available" | "continuation_unknown" | "regular_session_unverified" | "trade_venue_unverified" | "regular_trades_missing";
export type RecentTradesResult =
  | { status: "ok" | "empty" | "unsupported"; rows: TapeRow[] }
  | { status: "incomplete"; reason: RecentTradesIncompleteReason; rows: TapeRow[] };

/** 서로 다른 상태의 고정 문구 — 빈 목록을 정상처럼 두지 않는다. */
export const TAPE_SEED_NOTE = {
  unsupported: "초기 체결 목록 미제공 — 새 체결부터 표시됩니다.",
  failed: "초기 체결 목록 조회 실패 — 새 체결부터 표시됩니다.",
  empty: "조회된 최근 체결이 없습니다 — 새 체결부터 표시됩니다.",
  // 획득 범위(2026-11-13 총괄 판정): 진입당 증권사 조회 1회로 얻은 범위까지만 채우고 그 뒤는 실시간 체결이 채운다.
  more_available: "초기 체결 목록은 한 번의 조회 범위까지입니다 — 증권사가 이전 체결이 더 있다고 알렸습니다. 이후는 새 체결로 이어집니다.",
  continuation_unknown: "증권사 응답의 연속 여부를 확인할 수 없어 초기 체결 목록이 전부인지 알 수 없습니다 — 이전 체결이 더 있을 수 있습니다. 이후는 새 체결로 이어집니다.",
  regular_session_unverified: "정규장 시간을 확인할 수 없어 초기 체결 목록이 불완전합니다.",
  trade_venue_unverified: "거래소를 확인할 수 없는 체결이 있어 초기 목록이 불완전합니다.",
  regular_trades_missing: "첫 조회에서 정규장 체결을 확보하지 못했습니다. 초기 목록이 불완전합니다.",
} as const;

/**
 * 체결 패널 안내. 종류가 표시 양식을 정한다 — notice(정상 결과의 중립 안내)와 failed(조회 실패, 데스크
 * 공용 실패 양식)는 문구가 아니어도 구별된다. 문구는 위 고정 문구만 쓴다.
 */
export type TapeNote = { kind: "notice" | "failed"; text: string };
export const TAPE_SEED_FAILED: TapeNote = { kind: "failed", text: TAPE_SEED_NOTE.failed };

/** 초기 목록 결과의 고정 안내(ok 는 없음). 성공한 조회의 결과는 모두 정상 안내다. 훅과 화면 시험이 같은 규칙을 쓴다. */
export function tapeSeedNote(result: RecentTradesResult): TapeNote | null {
  if (result.status === "ok") return null;
  return { kind: "notice", text: result.status === "incomplete" ? TAPE_SEED_NOTE[result.reason] : TAPE_SEED_NOTE[result.status] };
}

type Wire = {
  status: string;
  reason?: string;
  /** 응답이 밝힌 종목코드(구형 응답은 생략). */
  code?: string;
  trades: { time: string; price: number; qty: number; trading_date?: string }[];
};

const INCOMPLETE_REASONS: readonly string[] = ["more_available", "continuation_unknown", "regular_session_unverified", "trade_venue_unverified", "regular_trades_missing"];

/**
 * 종목·세션 문맥 진입마다 초기 목록을 읽을지 정하는 순수 규칙. 문맥이 바뀌면(이전 문맥의
 * 조회가 끝났든 아니든) 리듀서를 새로 만들고 다시 읽는다. 같은 문맥에서 효과가 다시 돌 때만
 * (이미 읽었다면) 건너뛴다 — 완료 표시는 현재 리듀서와 같은 수명이다.
 */
/**
 * 문맥 키(거래소:종목:축)별 마지막 초기 목록 안내. 화면은 현재 키의 안내를 렌더 시점에 고르므로 같은 종목·축으로
 * 다시 들어온 첫 렌더부터 그 키의 안내가 보이고(비는 프레임 없음), 다른 키의 안내는 보이지 않는다.
 */
export type TapeNotes = Record<string, TapeNote | null>;
export const tapeNoteOf = (notes: TapeNotes, key: string): TapeNote | null => notes[key] ?? null;
export const withTapeNote = (notes: TapeNotes, key: string, note: TapeNote | null): TapeNotes => ({ ...notes, [key]: note });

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
  // 응답이 요청과 다른 종목을 밝히면 그 체결을 이 종목의 목록으로 쓰지 않는다(필드 생략은 허용).
  const wireCode = typeof wire.code === "string" ? wire.code.trim() : "";
  if (wireCode !== "") {
    const mismatch = market === "kr"
      ? normalizeDomesticStockCode(wireCode) !== normalizeDomesticStockCode(code)
      : wireCode.toUpperCase() !== code.trim().toUpperCase();
    if (mismatch) throw new Error("체결 응답 종목 불일치");
  }
  if (wire.status === "unsupported") return { status: "unsupported", rows: [] };
  if (!["ok", "empty", "incomplete"].includes(wire.status) || !Array.isArray(wire.trades)) throw new Error("체결 응답 형식 오류");
  if (wire.status === "empty") return { status: "empty", rows: [] };
  const rows = wire.trades.map((t) => ({ price: t.price, qty: t.qty, tradeTime: t.time, tradingDate: t.trading_date ?? null }));
  if (wire.status === "incomplete") {
    // 사유 없는 incomplete 는 무엇이 불완전한지 알 수 없다 — 추정하지 않고 형식 오류(조회 실패)로 둔다.
    if (!INCOMPLETE_REASONS.includes(wire.reason ?? "")) throw new Error("체결 응답 형식 오류");
    return { status: "incomplete", reason: wire.reason as RecentTradesIncompleteReason, rows };
  }
  if (rows.length === 0) throw new Error("체결 응답 형식 오류"); // ok 인데 행이 없는 응답은 빈 성공이 아니다
  return { status: "ok", rows };
}
