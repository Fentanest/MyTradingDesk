import { searchSymbols } from './symbols';
import { searchOverseasWatchlistEntries } from './overseas-market';
import { searchWithPartialRetry, type SearchState, type SearchLifecycle } from './search-results';
import type { Symbol } from '@/types/symbols';
import type { OverseasWatchlistEntry } from '@/lib/overseas-stocks';
import type { MarketId } from '@/components/markets/shared/desk/types';

export type DeskSymbol = { code: string; name: string; exchange: string | null; exchange_name: string } & (
  { market: 'kr'; symbol: Symbol } | { market: 'us'; entry: OverseasWatchlistEntry }
);
export type DeskSymbolSearch = SearchState & { items: DeskSymbol[] };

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
    const result = await searchOverseasWatchlistEntries(query);
    return { ...result, items: result.entries.slice(0, limit).map(entry => ({
      market: 'us' as const, entry, code: entry.symbol, name: entry.name,
      exchange: entry.exchange, exchange_name: entry.exchange,
    })) };
  }, lifecycle);
}

export function mergeSearchResults(results: DeskSymbolSearch[], limit = 12): DeskSymbol[] {
  const rows = new Map<string, DeskSymbol>();
  for (const result of results) for (const row of result.items) {
    rows.set(`${row.market}:${row.exchange ?? ''}:${row.code}`, row);
  }
  return [...rows.values()].slice(0, limit);
}
