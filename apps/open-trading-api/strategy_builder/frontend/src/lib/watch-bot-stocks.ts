import type { WatchBotStock } from "@/types/watch-bot";
import { formatKrw } from "@/lib/markets/shared/desk-format";

type LegacyStockLimitDefaults = {
  position_limit_amount?: number | null;
  position_limit_ratio_pct?: number | null;
};

function sanitizeAmount(value?: number | null) {
  if (value == null || Number.isNaN(value)) {
    return null;
  }
  const rounded = Math.max(0, Math.round(value));
  return rounded > 0 ? rounded : null;
}

function sanitizeRatio(value?: number | null) {
  if (value == null || Number.isNaN(value)) {
    return null;
  }
  const clamped = Math.max(0, Math.min(100, value));
  return clamped > 0 ? clamped : null;
}

export function normalizeWatchBotStocksForEditor(
  stocks: WatchBotStock[],
  legacyDefaults?: LegacyStockLimitDefaults,
) {
  const deduped: WatchBotStock[] = [];
  const seen = new Set<string>();

  for (const stock of stocks) {
    const code = stock.code.trim().toUpperCase();
    if (!code || seen.has(code)) {
      continue;
    }
    seen.add(code);
    deduped.push({
      ...stock,
      code,
      name: stock.name?.trim() || code,
      exchange: stock.exchange?.trim() || undefined,
      exchange_name: stock.exchange_name?.trim() || undefined,
      position_limit_amount: sanitizeAmount(
        stock.position_limit_amount ?? legacyDefaults?.position_limit_amount,
      ),
      position_limit_ratio_pct: sanitizeRatio(
        stock.position_limit_ratio_pct ??
          legacyDefaults?.position_limit_ratio_pct,
      ),
    });
  }

  // A single-stock job has no use for a ratio cap (use the amount or full cash).
  if (deduped.length <= 1) {
    return deduped.map((stock) => ({
      ...stock,
      position_limit_ratio_pct: null,
    }));
  }

  return deduped;
}

export function countConfiguredStockLimitAmounts(stocks: WatchBotStock[]) {
  return stocks.filter((stock) => (stock.position_limit_amount ?? 0) > 0).length;
}

export function countConfiguredStockLimitRatios(stocks: WatchBotStock[]) {
  if (stocks.length <= 1) {
    return 0;
  }
  return stocks.filter((stock) => (stock.position_limit_ratio_pct ?? 0) > 0).length;
}

export function formatStockLimitAmountSummary(stocks: WatchBotStock[]) {
  const configuredCount = countConfiguredStockLimitAmounts(stocks);
  if (configuredCount === 0) {
    return "미설정";
  }
  const first = stocks[0]?.position_limit_amount ?? null;
  const allSame =
    first != null &&
    stocks.length > 0 &&
    stocks.every((stock) => (stock.position_limit_amount ?? null) === first);
  if (allSame) {
    return formatKrw(first);
  }
  return `${configuredCount}/${stocks.length}개 종목별`;
}

export function formatStockLimitRatioSummary(stocks: WatchBotStock[]) {
  if (stocks.length <= 1) {
    return "단일 종목 비활성화";
  }
  const configuredCount = countConfiguredStockLimitRatios(stocks);
  if (configuredCount === 0) {
    return "미설정";
  }
  const first = stocks[0]?.position_limit_ratio_pct ?? null;
  const allSame =
    first != null &&
    stocks.length > 0 &&
    stocks.every((stock) => (stock.position_limit_ratio_pct ?? null) === first);
  if (allSame) {
    const digits = first % 1 === 0 ? 0 : 2;
    return `${first.toLocaleString("ko-KR", {
      minimumFractionDigits: digits,
      maximumFractionDigits: 2,
    })}%`;
  }
  return `${configuredCount}/${stocks.length}개 종목별`;
}
