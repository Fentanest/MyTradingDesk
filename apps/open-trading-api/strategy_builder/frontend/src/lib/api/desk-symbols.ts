import { apiGet } from './client';
import { searchSymbols } from './symbols';
import { searchWithPartialRetry, type SearchState, type SearchLifecycle } from './search-results';
import type { Symbol } from '@/types/symbols';
import type { DeskProductType } from './product-info';
import { createOverseasWatchlistEntry, type OverseasWatchlistEntry } from '@/lib/overseas-stocks';
import type { MarketId } from '@/components/markets/shared/desk/types';

/** 데스크 통합 검색 상품군 필터 — 국장·미장 공용. */
export type DeskSearchProductFilter = 'all' | 'stock' | 'etf_etn' | 'domestic_bond' | 'domestic_fo' | 'elw' | 'overseas_fo';

/** API 매핑: `etf_etn` → `etf,etn`. 생략(undefined)이면 쿼리를 붙이지 않는다. */
const PRODUCT_FILTER_QUERY: Record<DeskSearchProductFilter, string> = {
  all: 'all',
  stock: 'stock',
  etf_etn: 'etf,etn',
  domestic_bond: 'domestic_bond',
  domestic_fo: 'domestic_fo',
  elw: 'elw',
  overseas_fo: 'overseas_fo',
};

const DESK_PRODUCT_TYPES: ReadonlySet<string> = new Set([
  'stock',
  'etf',
  'etn',
  'domestic_bond',
  'domestic_fo',
  'elw',
  'overseas_fo',
]);

function asDeskProductType(value: unknown): DeskProductType | undefined {
  return typeof value === 'string' && DESK_PRODUCT_TYPES.has(value)
    ? (value as DeskProductType)
    : undefined;
}

export type DeskSymbol = {
  code: string;
  name: string;
  exchange: string | null;
  exchange_name: string;
  /** 통합 검색이 상품군 필터를 명시했을 때만 채워진다. */
  productType?: DeskProductType;
  productLabel?: string;
} & ({ market: 'kr'; symbol: Symbol } | { market: 'us'; entry?: OverseasWatchlistEntry });
export type DeskSymbolSearch = SearchState & { items: DeskSymbol[] };

type OverseasSearchResponse = SearchState & {
  items?: Array<{
    symbol?: string;
    code?: string;
    name?: string;
    korean_name?: string;
    english_name?: string;
    exchange?: string;
    exchange_name?: string;
    sector?: string;
    industry?: string;
    product_type?: string;
    product_label?: string;
  }>;
};

function rankOverseasRow(row: { symbol: string; name: string }, keyword: string): number {
  const symbol = row.symbol.toLowerCase();
  const name = row.name.toLowerCase();
  if (symbol === keyword) return 0;
  if (name === keyword) return 1;
  if (symbol.startsWith(keyword)) return 2;
  if (name.startsWith(keyword)) return 3;
  if (symbol.includes(keyword)) return 4;
  if (name.includes(keyword)) return 5;
  return 6;
}

function normalizeKrExchange(value?: unknown): Symbol['exchange'] {
  if (typeof value !== 'string') return null;
  const normalized = value.trim().toLowerCase();
  return normalized === 'kospi' || normalized === 'kosdaq' ? normalized : null;
}

/** 국장 통합 검색 행 — 상품군 필터 쿼리를 붙일 때 서버가 product_type/label 을 준다. */
function toKrDeskSymbol(raw: Record<string, unknown>): DeskSymbol {
  const exchange = normalizeKrExchange(raw.exchange ?? raw.market);
  const code = String(raw.code ?? '');
  const name = String(raw.name ?? '');
  const symbol: Symbol = {
    code,
    name,
    exchange,
    exchange_name: exchange === 'kosdaq' ? 'KOSDAQ' : exchange === 'kospi' ? 'KOSPI' : '',
  };
  const productType = asDeskProductType(raw.product_type);
  const productLabel = typeof raw.product_label === 'string' ? raw.product_label : undefined;
  return {
    code,
    name,
    exchange,
    exchange_name: symbol.exchange_name,
    market: 'kr',
    symbol,
    ...(productType ? { productType } : {}),
    ...(productLabel ? { productLabel } : {}),
  };
}

/** 상품군 필터가 명시된 국장 검색 — 기존 호출자(`searchSymbols`)는 건드리지 않는다. */
async function searchKrDeskProducts(
  query: string,
  limit: number,
  productFilter: DeskSearchProductFilter,
): Promise<DeskSymbolSearch> {
  const params = new URLSearchParams({ q: query, limit: String(limit) });
  params.set('product_type', PRODUCT_FILTER_QUERY[productFilter]);
  const response = await apiGet<Record<string, unknown>>(`/api/symbols/search?${params}`);
  const itemsRaw = Array.isArray(response.items)
    ? response.items
    : Array.isArray(response.symbols)
      ? response.symbols
      : [];
  return {
    items: itemsRaw
      .filter((item): item is Record<string, unknown> => !!item && typeof item === 'object')
      .map(toKrDeskSymbol),
    partial: response.partial === true,
    stale: response.stale === true,
    ...(typeof response.warning === 'string' ? { warning: response.warning } : {}),
    ...(typeof response.partial_reason === 'string' ? { partial_reason: response.partial_reason } : {}),
    ...(typeof response.master_fetched_at === 'string' ? { master_fetched_at: response.master_fetched_at } : {}),
  };
}

/** Provider decoding stays at the boundary; all consumers receive the same rows. */
export async function searchDeskSymbols(
  market: MarketId, query: string, limit = 10, lifecycle: SearchLifecycle<DeskSymbolSearch> = {},
  productFilter?: DeskSearchProductFilter,
): Promise<DeskSymbolSearch> {
  if (market === 'kr') {
    if (!productFilter) {
      const map = (result: Awaited<ReturnType<typeof searchSymbols>>): DeskSymbolSearch => ({
        ...result, items: result.items.map(symbol => ({ ...symbol, market: 'kr', symbol })),
      });
      return map(await searchSymbols(query, limit, undefined, {
        isCancelled: lifecycle.isCancelled,
        onResult: result => lifecycle.onResult?.(map(result)),
      }));
    }
    if (!query.trim()) return { items: [], partial: false, stale: false };
    return searchWithPartialRetry(
      () => searchKrDeskProducts(query, limit, productFilter),
      lifecycle,
    );
  }
  return searchWithPartialRetry(async () => {
    const keyword = query.trim();
    if (!keyword) return { items: [], partial: false, stale: false };

    try {
      const params = new URLSearchParams({ market: 'us', q: keyword, limit: '30', exchange: 'all' });
      if (productFilter) params.set('product_type', PRODUCT_FILTER_QUERY[productFilter]);
      const { items = [], partial, warning, stale, master_fetched_at, partial_reason } =
        await apiGet<OverseasSearchResponse>(`/api/symbols/search?${params}`);
      type UsRow = {
        symbol: string; name: string; exchange: string; exchangeName: string;
        entry?: OverseasWatchlistEntry; productType?: DeskProductType; productLabel?: string;
      };
      const entries = new Map<string, UsRow>();
      const unconfirmed: string[] = [];
      for (const item of items) {
        const symbol = item.symbol ?? item.code ?? '';
        if (!symbol.trim()) continue;
        const productType = asDeskProductType(item.product_type);
        const productLabel = typeof item.product_label === 'string' ? item.product_label : undefined;
        if (productType === 'overseas_fo') {
          // 해외선물은 NAS/NYS/AMS 주식 항목으로 만들지 않고 원 거래소(CME·HKEX 등)를 그대로 둔다.
          const code = symbol.trim().toUpperCase();
          const exchange = (item.exchange ?? '').trim().toUpperCase();
          entries.set(`${exchange}:${code}`, {
            symbol: code, name: item.name || code, exchange,
            exchangeName: item.exchange_name || exchange,
            productType, productLabel: productLabel || '해외선물',
          });
          continue;
        }
        const entry = createOverseasWatchlistEntry({
          symbol,
          name: item.name || item.korean_name || item.english_name || symbol,
          exchange: item.exchange,
          sector: item.sector || item.industry,
        });
        if (entry) entries.set(entry.symbol, { symbol: entry.symbol, name: entry.name, exchange: entry.exchange, exchangeName: entry.exchange, entry, productType, productLabel });
        else unconfirmed.push(symbol.trim().toUpperCase());
      }
      const lowerKeyword = keyword.toLowerCase();
      const ranked = [...entries.values()].sort((left, right) =>
        rankOverseasRow(left, lowerKeyword) - rankOverseasRow(right, lowerKeyword) ||
        left.symbol.localeCompare(right.symbol, 'en'));
      // Listings whose venue LS has not confirmed cannot be shown; that is not "no result".
      const hidden = unconfirmed.length > 0;
      const hiddenWarning = hidden
        ? `거래소 미확인 종목(${unconfirmed.slice(0, 3).join(', ')}${unconfirmed.length > 3 ? ' 등' : ''} ${unconfirmed.length}건) — 티커로 검색해 주세요`
        : undefined;
      return { partial: partial === true || hidden, warning: warning || hiddenWarning, stale: stale === true, master_fetched_at,
        ...(partial_reason ? { partial_reason } : {}),
        items: ranked.slice(0, limit).map(({ entry, symbol, name, exchange, exchangeName, productType, productLabel }) => ({
          market: 'us' as const, ...(entry ? { entry } : {}), code: symbol, name,
          exchange, exchange_name: exchangeName,
          ...(productType ? { productType } : {}),
          ...(productLabel ? { productLabel } : {}),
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
