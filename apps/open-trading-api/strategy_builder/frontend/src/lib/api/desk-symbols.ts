import { apiGet } from './client';
import { searchSymbols } from './symbols';
import { searchWithPartialRetry, type SearchState, type SearchLifecycle } from './search-results';
import type { Symbol } from '@/types/symbols';
import { createOverseasWatchlistEntry, type OverseasWatchlistEntry } from '@/lib/overseas-stocks';
import type { MarketId } from '@/components/markets/shared/desk/types';

export type DeskSymbol = { code: string; name: string; exchange: string | null; exchange_name: string } & (
  { market: 'kr'; symbol: Symbol } | { market: 'us'; entry: OverseasWatchlistEntry }
);
export type DeskSymbolSearch = SearchState & { items: DeskSymbol[] };

type OverseasSearchResponse = SearchState & {
  items?: Array<{
    symbol?: string;
    code?: string;
    name?: string;
    korean_name?: string;
    english_name?: string;
    exchange?: string;
    sector?: string;
    industry?: string;
  }>;
};

function rankOverseasEntry(entry: OverseasWatchlistEntry, keyword: string): number {
  const symbol = entry.symbol.toLowerCase();
  const name = entry.name.toLowerCase();
  if (symbol === keyword) return 0;
  if (name === keyword) return 1;
  if (symbol.startsWith(keyword)) return 2;
  if (name.startsWith(keyword)) return 3;
  if (symbol.includes(keyword)) return 4;
  if (name.includes(keyword)) return 5;
  return 6;
}

/** Provider decoding stays at the boundary; all consumers receive the same rows. */
export async function searchDeskSymbols(
  market: MarketId, query: string, limit = 10, lifecycle: SearchLifecycle<DeskSymbolSearch> = {},
): Promise<DeskSymbolSearch> {
  if (market === 'kr') {
    const map = (result: Awaited<ReturnType<typeof searchSymbols>>): DeskSymbolSearch => ({
      ...result, items: result.items.map(symbol => ({ ...symbol, market: 'kr', symbol })),
    });
    return map(await searchSymbols(query, limit, undefined, {
      isCancelled: lifecycle.isCancelled,
      onResult: result => lifecycle.onResult?.(map(result)),
    }));
  }
  return searchWithPartialRetry(async () => {
    const keyword = query.trim();
    if (!keyword) return { items: [], partial: false, stale: false };

    try {
      const params = new URLSearchParams({ market: 'us', q: keyword, limit: '30', exchange: 'all' });
      const { items = [], partial, warning, stale, master_fetched_at } =
        await apiGet<OverseasSearchResponse>(`/api/symbols/search?${params}`);
      const entries = new Map<string, OverseasWatchlistEntry>();
      const unconfirmed: string[] = [];
      for (const item of items) {
        const symbol = item.symbol ?? item.code ?? '';
        if (!symbol.trim()) continue;
        const entry = createOverseasWatchlistEntry({
          symbol,
          name: item.name || item.korean_name || item.english_name || symbol,
          exchange: item.exchange,
          sector: item.sector || item.industry,
        });
        if (entry) entries.set(entry.symbol, entry);
        else unconfirmed.push(symbol.trim().toUpperCase());
      }
      const lowerKeyword = keyword.toLowerCase();
      const ranked = [...entries.values()].sort((left, right) =>
        rankOverseasEntry(left, lowerKeyword) - rankOverseasEntry(right, lowerKeyword) ||
        left.symbol.localeCompare(right.symbol, 'en'));
      // Listings whose venue LS has not confirmed cannot be shown; that is not "no result".
      const hidden = unconfirmed.length > 0;
      const hiddenWarning = hidden
        ? `거래소 미확인 종목(${unconfirmed.slice(0, 3).join(', ')}${unconfirmed.length > 3 ? ' 등' : ''} ${unconfirmed.length}건) — 티커로 검색해 주세요`
        : undefined;
      return { partial: partial === true || hidden, warning: warning || hiddenWarning, stale: stale === true, master_fetched_at,
        items: ranked.slice(0, limit).map(entry => ({
          market: 'us' as const, entry, code: entry.symbol, name: entry.name,
          exchange: entry.exchange, exchange_name: entry.exchange,
        })),
      };
    } catch {
      return { items: [], partial: true, warning: '종목 목록을 불러오지 못했습니다 — 일부 결과만 표시', stale: false };
    }
  }, lifecycle);
}

export function mergeSearchResults(results: DeskSymbolSearch[], limit = 12): DeskSymbol[] {
  const rows = new Map<string, DeskSymbol>();
  for (const result of results) for (const row of result.items) {
    rows.set(`${row.market}:${row.exchange ?? ''}:${row.code}`, row);
  }
  return [...rows.values()].slice(0, limit);
}
