/**
 * 구독목록(관심종목) 정규화 — 국장/미장 공통. 목록의 정본은 게이트웨이 config 이고
 * 브라우저에는 캐시를 두지 않는다.
 */

import { normalizeDomesticStockCodeWithPrefix } from "@/lib/domestic-stock-code";
import type { WatchlistEntrySeed } from "@/lib/subscribed-stocks";
import {
  coerceOverseasWatchlistEntry,
  overseasWatchlistKey,
  type OverseasWatchlistEntry,
} from "@/lib/overseas-stocks";

export const WATCHLIST_SYMBOL_UNCONFIRMED = "종목 확인 필요";

/** 국장 엔트리 정규화 — 코드는 `A`+6자리, 거래소는 kospi/kosdaq(모르면 null), 표시명은 KOSPI/KOSDAQ(모르면 빈 값). */
export function normalizeWatchlistEntry(entry: WatchlistEntrySeed): WatchlistEntrySeed {
  const exchange = entry.exchange === "kosdaq" || entry.exchange === "kospi" ? entry.exchange : null;
  return {
    code: normalizeDomesticStockCodeWithPrefix(entry.code),
    name: entry.name.trim(),
    symbol_verified: entry.symbol_verified,
    exchange,
    exchange_name: exchange === "kosdaq" ? "KOSDAQ" : exchange === "kospi" ? "KOSPI" : "",
  };
}

/** 국장 목록 정규화 — 빈 코드/이름 제거 + 코드 기준 선착순 중복 제거. */
export function normalizeWatchlistEntries(entries: WatchlistEntrySeed[]) {
  const seen = new Set<string>();
  return entries.reduce<WatchlistEntrySeed[]>((accumulator, entry) => {
    if (!entry?.code || !entry?.name) {
      return accumulator;
    }
    const normalized = normalizeWatchlistEntry(entry);
    if (!normalized.code || seen.has(normalized.code)) {
      return accumulator;
    }
    seen.add(normalized.code);
    accumulator.push(normalized);
    return accumulator;
  }, []);
}

/**
 * 미장 목록 정규화 — `coerceOverseasWatchlistEntry` 로 거래소/주간거래/실시간키까지
 * 복원한다. GET 응답이 symbol/name/exchange/sector 4필드만 주기 때문에 필요하다.
 * 인식 가능한 거래소가 없는 항목은 추측하지 않고 뺀다.
 */
export function normalizeOverseasWatchlistEntries(values: unknown[]) {
  const seen = new Set<string>();
  return values.reduce<OverseasWatchlistEntry[]>((accumulator, value) => {
    const entry = coerceOverseasWatchlistEntry(value);
    if (!entry || seen.has(overseasWatchlistKey(entry))) {
      return accumulator;
    }
    seen.add(overseasWatchlistKey(entry));
    accumulator.push(entry);
    return accumulator;
  }, []);
}
