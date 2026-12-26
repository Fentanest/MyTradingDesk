import { normalizeSymbol } from "@/lib/symbol-normalize";
export interface OverseasWatchlistEntry {
  symbol: string;
  name: string;
  exchange: "NAS" | "NYS" | "AMS";
  daytimeExchange: "BAQ" | "BAY" | "BAA";
  orderExchange: string;
  productTypeCode: string;
  sector: string;
  realtimeKey: string;
  daytimeRealtimeKey: string;
}

type OverseasWatchlistExchange = OverseasWatchlistEntry["exchange"];

/** UI identity only; the saved symbol/exchange fields keep their existing format. */
export function overseasWatchlistKey(entry: Pick<OverseasWatchlistEntry, "symbol" | "exchange">): string {
  return `${entry.exchange}|${entry.symbol}`;
}


function normalizeTickerSymbol(value: string) {
  return normalizeSymbol(value);
}

/** 거래소 표기를 해석한다. 빈 값·모르는 값은 NAS 로 추측하지 않고 null("거래소 확인 필요"). */
export function normalizeOverseasExchangeCode(
  value?: string | null,
): OverseasWatchlistExchange | null {
  return recognizeOverseasExchange(value);
}

export function daytimeExchangeForOverseasMarket(
  exchange: OverseasWatchlistExchange,
): OverseasWatchlistEntry["daytimeExchange"] {
  switch (exchange) {
    case "NYS":
      return "BAY";
    case "AMS":
      return "BAA";
    default:
      return "BAQ";
  }
}

export function orderExchangeForOverseasMarket(
  exchange: OverseasWatchlistExchange,
) {
  switch (exchange) {
    case "NYS":
      return "NYSE";
    case "AMS":
      return "AMEX";
    default:
      return "NASD";
  }
}

export function productTypeForOverseasMarket(
  exchange: OverseasWatchlistExchange,
) {
  switch (exchange) {
    case "NYS":
      return "513";
    case "AMS":
      return "529";
    default:
      return "512";
  }
}

function inferOverseasSector(symbol: string, name: string) {
  const haystack = `${symbol} ${name}`.toUpperCase();
  if (haystack.includes("ETF")) {
    return "ETF";
  }
  return "기타";
}

/** 알려진 거래소 표기만 돌려준다. 빈 값·모르는 값은 NAS 로 추측하지 않고 null. */
export function recognizeOverseasExchange(
  value?: string | null,
): OverseasWatchlistExchange | null {
  switch ((value ?? "").trim().toUpperCase()) {
    case "NAS":
    case "NASD":
    case "BAQ":
      return "NAS";
    case "NYS":
    case "NYSE":
    case "BAY":
      return "NYS";
    case "AMS":
    case "AMEX":
    case "BAA":
      return "AMS";
    default:
      return null;
  }
}

/** 거래소를 알 수 없으면 null — 구독 목록에는 추측한 거래소를 넣지 않는다. */
export function createOverseasWatchlistEntry(input: {
  symbol: string;
  name?: string | null;
  exchange?: string | null;
  sector?: string | null;
}): OverseasWatchlistEntry | null {
  const symbol = normalizeTickerSymbol(input.symbol);
  const exchange = recognizeOverseasExchange(input.exchange);
  if (!exchange) {
    return null;
  }
  const name = (input.name ?? "").trim() || symbol;
  const sector =
    (input.sector ?? "").trim() || inferOverseasSector(symbol, name);
  return createOverseasEntry(exchange, symbol, name, sector);
}

export function coerceOverseasWatchlistEntry(
  value: unknown,
): OverseasWatchlistEntry | null {
  if (!value || typeof value !== "object") {
    return null;
  }
  const row = value as Record<string, unknown>;
  const symbol = typeof row.symbol === "string" ? row.symbol : "";
  if (!symbol.trim()) {
    return null;
  }
  const fallback = findOverseasWatchlistEntry(symbol);
  return createOverseasWatchlistEntry({
    symbol,
    name:
      typeof row.name === "string" && row.name.trim()
        ? row.name
        : fallback?.name,
    exchange: typeof row.exchange === "string" ? row.exchange : null,
    sector:
      typeof row.sector === "string" && row.sector.trim()
        ? row.sector
        : fallback?.sector,
  });
}

export interface OverseasIndustryGroup {
  key: string;
  label: string;
  order: number;
}

function regularRealtimeKey(
  exchange: OverseasWatchlistEntry["exchange"],
  symbol: string,
) {
  return `D${exchange}${symbol}`;
}

function daytimeRealtimeKey(
  daytimeExchange: OverseasWatchlistEntry["daytimeExchange"],
  symbol: string,
) {
  return `R${daytimeExchange}${symbol}`;
}

function createOverseasEntry(
  exchange: OverseasWatchlistExchange,
  symbol: string,
  name: string,
  sector: string,
): OverseasWatchlistEntry {
  const daytimeExchange = daytimeExchangeForOverseasMarket(exchange);
  return {
    symbol,
    name,
    exchange,
    daytimeExchange,
    orderExchange: orderExchangeForOverseasMarket(exchange),
    productTypeCode: productTypeForOverseasMarket(exchange),
    sector,
    realtimeKey: regularRealtimeKey(exchange, symbol),
    daytimeRealtimeKey: daytimeRealtimeKey(daytimeExchange, symbol),
  };
}

// 데스크 이름·거래소 보정용 이름표다. 구독 목록·검색 결과·기본 관심종목으로 쓰지 않는다.
const OVERSEAS_NAME_TABLE: OverseasWatchlistEntry[] = [
  createOverseasEntry("NAS", "AAPL", "Apple", "빅테크"),
  createOverseasEntry("NAS", "NVDA", "NVIDIA", "반도체"),
  createOverseasEntry("NAS", "MSFT", "Microsoft", "빅테크"),
  createOverseasEntry("NAS", "AMZN", "Amazon", "플랫폼"),
  createOverseasEntry("NAS", "META", "Meta", "플랫폼"),
  createOverseasEntry("NAS", "GOOGL", "Alphabet", "빅테크"),
  createOverseasEntry("NAS", "AVGO", "Broadcom", "반도체"),
  createOverseasEntry("NAS", "AMD", "AMD", "반도체"),
  createOverseasEntry("NAS", "TSLA", "Tesla", "자동차"),
  createOverseasEntry("NAS", "PLTR", "Palantir", "소프트웨어"),
  createOverseasEntry("NAS", "QQQ", "Invesco QQQ", "ETF"),
  createOverseasEntry("NAS", "SOXX", "iShares Semiconductor ETF", "ETF"),
  createOverseasEntry("NYS", "KO", "Coca-Cola", "소비재"),
  createOverseasEntry("NYS", "JPM", "JPMorgan Chase", "금융"),
  createOverseasEntry("NYS", "XOM", "Exxon Mobil", "에너지"),
  createOverseasEntry("NAS", "WMT", "Walmart", "소비재"),
  createOverseasEntry("NYS", "LLY", "Eli Lilly", "헬스케어"),
  createOverseasEntry("AMS", "SPY", "SPDR S&P 500 ETF", "ETF"),
  createOverseasEntry("AMS", "DIA", "SPDR Dow Jones ETF", "ETF"),
  createOverseasEntry("AMS", "IWM", "iShares Russell 2000 ETF", "ETF"),
];

export function getSessionAwareOverseasExchange(
  entry: OverseasWatchlistEntry,
  sessionCode:
    | "daytime"
    | "premarket"
    | "regular"
    | "after"
    | "after-extended"
    | "closed",
) {
  return sessionCode === "daytime" ? entry.daytimeExchange : entry.exchange;
}

export function getSessionAwareOverseasRealtimeKey(
  entry: OverseasWatchlistEntry,
  sessionCode:
    | "daytime"
    | "premarket"
    | "regular"
    | "after"
    | "after-extended"
    | "closed",
) {
  return sessionCode === "daytime"
    ? entry.daytimeRealtimeKey
    : entry.realtimeKey;
}

export function getLsOverseasRealtimeKey(entry: OverseasWatchlistEntry) {
  const exchangePrefix = entry.exchange === "NAS" ? "82" : "81";
  return `${exchangePrefix}${entry.symbol}`;
}

export function getOverseasIndustryGroup(
  sector: string,
): OverseasIndustryGroup {
  if (sector === "반도체") {
    return { key: "semiconductor", label: "반도체", order: 0 };
  }
  if (sector === "빅테크") {
    return { key: "big-tech", label: "빅테크", order: 1 };
  }
  if (sector === "플랫폼") {
    return { key: "platform", label: "플랫폼", order: 2 };
  }
  if (sector === "자동차") {
    return { key: "auto", label: "자동차", order: 3 };
  }
  if (sector === "소프트웨어") {
    return { key: "software", label: "소프트웨어", order: 4 };
  }
  if (sector === "금융") {
    return { key: "finance", label: "금융", order: 5 };
  }
  if (sector === "에너지") {
    return { key: "energy", label: "에너지", order: 6 };
  }
  if (sector === "소비재") {
    return { key: "consumer", label: "소비재", order: 7 };
  }
  if (sector === "헬스케어") {
    return { key: "healthcare", label: "헬스케어", order: 8 };
  }
  if (sector === "ETF") {
    return { key: "etf", label: "ETF", order: 9 };
  }
  return { key: sector || "other", label: sector || "기타", order: 10 };
}

export function findOverseasWatchlistEntry(
  symbol: string,
  entries: OverseasWatchlistEntry[] = OVERSEAS_NAME_TABLE,
) {
  const normalizedSymbol = normalizeTickerSymbol(symbol);
  return entries.find((entry) => entry.symbol === normalizedSymbol);
}
