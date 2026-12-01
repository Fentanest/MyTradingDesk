/**
 * 정식 지수·업종 워크벤치 데이터 계층.
 *
 * U9: chart points are numeric epoch seconds; no current-day prefix is
 * asserted by legacy store DTOs. Domestic current-prefix authority is explicit.
 * 국내 대표지수 시세는 LS IJ_와 KIS root quote, 당일 점과 기간
 * 차트는 core history-cache를 쓴다. 업종 가격은 한투 FHPUP02140000의
 * 시장·소속 구분 응답을 사용한다. 표시 전용 봉은 자동 계산용 배열과 분리한다.
 */

import {
  domesticStockQuote,
  type GeneratedApiEnvelope,
} from "@/lib/api/generated";
import { apiGet, buildApiUrl, screenText } from "@/lib/api/client";
import { registerWebSessionCache, reportWebSessionSuspect, webSessionChain, webSessionEnded } from "@/lib/api/web-session";
import { IndexSeriesUnavailable, IndexDataError, dataError, dateEpoch, domesticDateRange, domesticMinuteEpoch, epochSeconds, marketDate, normalizeTimeline, type IndexChartPoint } from "./index-series";
export type { IndexChartPoint } from "./index-series";

import { usSessionAt } from "@/components/markets/shared/us-session";

export const TILE_REFRESH_MS = 15_000;
export const OVERSEAS_TILE_REFRESH_MS = 60_000;
export const SECTOR_REFRESH_MS = 60_000;
export const DAILY_CACHE_MS = 5 * 60_000;

type IndexSeriesCacheEntry = {
  at: number;
  promise: Promise<IndexChartPoint[]>;
};

/**
 * 기간 지수 공용 promise 캐시.
 *
 * 지수 워크벤치와 종목 데스크 RS가 같은 store 기간봉을 각각 읽지 않도록
 * 컴포넌트 수명보다 위인 모듈 계층에 둔다. 실패 promise도 TTL 동안 보존해
 * 장애 중 재렌더/종목 전환이 호출 폭주로 이어지지 않게 한다(규칙 7).
 */
const indexSeriesCache = new Map<string, IndexSeriesCacheEntry>();
registerWebSessionCache(() => indexSeriesCache.clear());

const DOMESTIC_CHART_GRANULARITY = "300";
const DOMESTIC_CATEGORY_SCREEN_CODE = "20214";

/* ── 지수 정의 ─────────────────────────────────────────────────────────── */

export type IndexRegion = "domestic" | "overseas";

export type IndexDef = {
  id: string;
  label: string;
  subtitle: string;
  region: IndexRegion;
  /** 국내: 업종코드(U), 해외: KIS 해외지수 심볼(N) — 실서비스 MAJOR_INDICES(:118) 동일 */
  code: string;
  /**
   * CATEGORICAL_PALETTE 인덱스 — **계열(지수) 고정 배정**.
   * 기본 순번(0,1,2,…)은 인접쌍 CVD 분리·채도 검증에 걸려서, 시스템 팔레트
   * 12색 중 검증을 통과하는 부분수열 [0,1,3,6,8,7]을 지수별로 고정 배정했다.
   * 비교 모드에서 계열 수가 바뀌어도 색은 지수를 따라가고 재배정되지 않는다.
   */
  paletteIdx: number;
};

/** 타일·비교 차트 계열 순서 — 팔레트 인접쌍 검증을 통과한 순서 그대로 둔다. */
export const MAJOR_INDICES: IndexDef[] = [
  {
    id: "kospi",
    label: "KOSPI",
    subtitle: "코스피 종합",
    region: "domestic",
    code: "0001",
    paletteIdx: 0,
  },
  {
    id: "kosdaq",
    label: "KOSDAQ",
    subtitle: "코스닥 종합",
    region: "domestic",
    code: "1001",
    paletteIdx: 1,
  },
  {
    id: "kospi200",
    label: "KOSPI200",
    subtitle: "코스피 200",
    region: "domestic",
    code: "2001",
    paletteIdx: 3,
  },
  {
    id: "spx",
    label: "S&P 500",
    subtitle: "미국 대형주",
    region: "overseas",
    code: "SPX",
    paletteIdx: 6,
  },
  {
    id: "nasdaq",
    label: "NASDAQ",
    subtitle: "나스닥 종합",
    region: "overseas",
    code: "COMP",
    paletteIdx: 8,
  },
  {
    id: "dji",
    label: "Dow Jones",
    subtitle: "다우 산업평균",
    region: "overseas",
    code: ".DJI",
    paletteIdx: 7,
  },
];

export const INDEX_TILE_INPUTS = [
  { definitions: MAJOR_INDICES.filter(def => def.region === "domestic"), refreshMs: TILE_REFRESH_MS, fetchTile: fetchDomesticTile },
  { definitions: MAJOR_INDICES.filter(def => def.region === "overseas"), refreshMs: OVERSEAS_TILE_REFRESH_MS, fetchTile: fetchOverseasTile },
];

/* ── 업종 그룹 — 실서비스 DOMESTIC_CATEGORY_GROUPS(:184) 동일 ──────────── */

export type SectorGroupDef = {
  id: string;
  label: string;
  rootCode: string;
  marketClassCode: string;
  belongingClassCode: string;
};

export const SECTOR_GROUPS: SectorGroupDef[] = [
  {
    id: "kospi-sectors",
    label: "코스피",
    rootCode: "0001",
    marketClassCode: "K",
    belongingClassCode: "3",
  },
  {
    id: "kosdaq-sectors",
    label: "코스닥",
    rootCode: "1001",
    marketClassCode: "Q",
    belongingClassCode: "3",
  },
  {
    id: "kospi200-sectors",
    label: "코스피200",
    rootCode: "2001",
    marketClassCode: "K2",
    belongingClassCode: "0",
  },
];

/* ── 결과 타입 ─────────────────────────────────────────────────────────── */

export type TileSnapshot = {
  price: number;
  change: number | null;
  changePct: number | null;
  unavailableReason?: string;
  spark: number[];
  sparkDailyAsOf?: string;
  points: IndexChartPoint[];
  dataAsOf?: string;
  quoteSource?: "live" | "observed";
  chartDataAsOf?: string;
  chartCurrent?: boolean;
  chartError?: string;
  freshness?: "fresh" | "stale" | "unavailable";
  staleReason?: string;
  chartFreshness?: "fresh" | "stale" | "unavailable";
  chartStaleReason?: string;
};

const krIndexIDs = { "001": "kospi", "101": "kospi200", "301": "kosdaq" } as const;

export type KRIndexLiveTick = {
  event_kind: "snapshot" | "tick";
  upcode: keyof typeof krIndexIDs;
  index_id: (typeof krIndexIDs)[keyof typeof krIndexIDs];
  price: number;
  change: number | null;
  change_pct: number | null;
  received_at?: string;
};

export function parseKRIndexLiveTick(raw: unknown): KRIndexLiveTick | null {
  const row = asRecord(raw);
  const upcode = row?.upcode;
  if (!row || (upcode !== "001" && upcode !== "101" && upcode !== "301")) return null;
  const event_kind = row.event_kind;
  if (event_kind !== "snapshot" && event_kind !== "tick") return null;
  const price = toNumber(row.price);
  if (price === null || price <= 0) return null;
  const received_at = typeof row.received_at === "string" && Number.isFinite(Date.parse(row.received_at))
    ? row.received_at : undefined;
  return {
    event_kind, upcode, index_id: krIndexIDs[upcode], price,
    change: toNumber(row.change), change_pct: toNumber(row.change_pct), received_at,
  };
}

export function applyKRIndexLiveTick(prev: TileSnapshot | null, tick: KRIndexLiveTick): TileSnapshot {
  if (tick.event_kind === "snapshot") {
    return prev ?? {
      price: tick.price, change: tick.change, changePct: tick.change_pct,
      points: [], spark: [], dataAsOf: tick.received_at, quoteSource: "observed",
    };
  }
  const change = Number.isFinite(tick.change) ? tick.change : prev?.change ?? null;
  const changePct = Number.isFinite(tick.change_pct) ? tick.change_pct : prev?.changePct ?? null;
  if (prev?.price === tick.price && prev.change === change && prev.changePct === changePct
    && prev.quoteSource === "live" && prev.freshness === "fresh"
    && prev.staleReason === undefined && prev.unavailableReason === undefined) return prev;
  return {
    ...(prev ?? { points: [], spark: [], dataAsOf: tick.received_at }),
    price: tick.price, change, changePct,
    quoteSource: "live", freshness: "fresh", staleReason: undefined, unavailableReason: undefined,
  };
}

export function realtimeKRIndexStreamUrl(upcodes?: string[]): string {
  const path = "/api/markets/realtime/index-stream";
  const query = upcodes?.length ? new URLSearchParams({ upcodes: upcodes.join(",") }) : null;
  return buildApiUrl(query ? `${path}?${query}` : path);
}

export function openKRIndexStream(
  onTick: (tick: KRIndexLiveTick) => void,
  opts?: { upcodes?: string[] },
): () => void {
  if (typeof EventSource === "undefined" || webSessionEnded()) return () => {};

  let source: EventSource | undefined;
  let retryTimer: number | undefined;
  let backoffMs = 1_000;
  let closed = false;

  const connect = () => {
    if (closed || webSessionEnded()) return;
    const connection = new EventSource(realtimeKRIndexStreamUrl(opts?.upcodes), { withCredentials: true });
    source = connection;
    connection.addEventListener("index", (event: MessageEvent<string>) => {
      if (closed || source !== connection) return;
      let raw: unknown;
      try {
        raw = JSON.parse(event.data);
      } catch {
        return;
      }
      const tick = parseKRIndexLiveTick(raw);
      if (!tick) return;
      backoffMs = 1_000;
      onTick(tick);
    });
    connection.onerror = () => {
      if (closed || source !== connection) return;
      reportWebSessionSuspect();
      if (connection.readyState !== EventSource.CLOSED) return;
      connection.close();
      source = undefined;
      retryTimer = window.setTimeout(connect, backoffMs);
      backoffMs = Math.min(backoffMs * 2, 30_000);
    };
  };

  connect();
  return () => {
    closed = true;
    source?.close();
    if (retryTimer !== undefined) window.clearTimeout(retryTimer);
  };
}

export type IndexTimeframe = "intraday" | "D" | "W" | "M" | "Y";

export type DailyPoint = IndexChartPoint & { date: string };

/**
 * 두 시장이 같은 모양(확정 봉 목록 + 형성 중 봉)으로 이 함수에 들어온다.
 * 형성 중 봉은 forming 으로 표시해 화면에서 확정 봉과 구분하고, 같은 시각의 확정 봉이 있으면 확정 봉이 이긴다.
 */
function joinPeriodSeries(closed: DailyPoint[], forming: DailyPoint[]): DailyPoint[] {
  const closedTs = new Set(closed.map(point => point.timestamp));
  return normalizeTimeline(
    [...closed, ...forming.filter(point => !closedTs.has(point.timestamp)).map(point => ({ ...point, forming: true }))],
    point => point.timestamp,
  );
}

export type SectorRow = {
  code: string;
  name: string;
  price: number;
  change: number | null;
  changePct: number | null;
  volume: number | null;
  issuesUp: number | null;
  issuesDown: number | null;
  issuesFlat: number | null;
};

export type SectorRowsResult = {
  rows: SectorRow[];
  detailPriceStatus: "available" | "unimplemented";
};

/* ── 응답 파싱 헬퍼 — 실서비스와 같은 필드 계약(:208~:461) ─────────────── */

type Row = Record<string, unknown>;

function asRecord(value: unknown): Row | null {
  return typeof value === "object" && value !== null ? (value as Row) : null;
}

function toNumber(value: unknown): number | null {
  if (typeof value === "number") return Number.isFinite(value) ? value : null;
  if (typeof value === "string") {
    const trimmed = value.trim().replaceAll(",", "");
    if (!trimmed) return null;
    const parsed = Number(trimmed);
    return Number.isFinite(parsed) ? parsed : null;
  }
  return null;
}

function unwrapEnvelopeData(response: GeneratedApiEnvelope): Row | null {
  const envelope = asRecord(response);
  if (!envelope) return null;
  if ("data" in envelope && asRecord(envelope.data))
    return asRecord(envelope.data);
  return envelope;
}

function hasEnvelopeError(response: GeneratedApiEnvelope): boolean {
  return asRecord(response)?.status === "error";
}

function envelopeRows(response: GeneratedApiEnvelope, display = false): Row[] {
  const data = unwrapEnvelopeData(response);
  const raw = display && Array.isArray(data?.display_bars) && data.display_bars.length
    ? data.display_bars : data?.output2 ?? data?.output;
  if (!Array.isArray(raw)) throw dataError("차트 배열 없음");
  return raw.map(value => {
    const row = asRecord(value);
    if (!row || Array.isArray(value)) throw dataError("차트 행 형식");
    return row;
  });
}

function periodLookbackYears(period: Exclude<IndexTimeframe, "intraday">) {
  return period === "Y" ? 20 : period === "M" ? 8 : period === "W" ? 3 : 1;
}

function domesticPoint(
  row: Row,
  timestamp: number,
  label = String(timestamp),
): IndexChartPoint {
  const value = toNumber(row.bstp_nmix_prpr);
  if (value === null) throw dataError("국내 지수 종가");
  const field = (key: string) => { const n = toNumber(row[key]); if (n === null) throw dataError(key); return n; };
  return {
    timestamp,
    label,
    value,
    open: field("bstp_nmix_oprc"),
    high: field("bstp_nmix_hgpr"),
    low: field("bstp_nmix_lwpr"),
    close: value,
    // An unknown volume does not invalidate the price bar (G1).
    volume: toNumber(row.cntg_vol === undefined ? row.acml_vol : row.cntg_vol),
  };
}

/* ── 타일: 국내 시간별지수(분) — 실서비스 :505 파라미터 그대로 ─────────── */

type StoreIndexCandle = {
  ts: number;
  open: number;
  high: number;
  low: number;
  close: number;
  volume: number;
};

type StoreIndexSeriesResponse = {
  source?: string;
  candles?: StoreIndexCandle[];
  display_bars?: StoreIndexCandle[];
  /** 기간봉 응답에서 아직 확정되지 않은 봉(candles 에도 들어 있다) — 확정 봉과 구분해 그린다. */
  forming_bars?: StoreIndexCandle[];
  /** 게이트웨이가 마지막으로 확인한 시각(RFC3339). 조회 실패 응답은 이 시각의 봉을 보여 준다. */
  observed_at?: string;
  /** 게이트웨이가 코어에서 받은 캐시 상태. query_failed 이면 갱신이 실패한 채 보여 주는 값이다. */
  cache_health?: string;
  /** 받은 월봉이 모자라 부분값으로 만든 연도들. */
  partial_periods?: string[];
  series_status?: string;
  stale?: boolean;
  stale_reason?: string;
  unavailable?: boolean;
  unavailable_reason?: string;
};

const INDEX_FAILURE_NOTICE = "조회 실패 · 마지막 확인";

async function fetchStoreOverseasIndexSeries(
  code: string,
  timeframe: string,
  count: number,
  window?: { from: string; to: string },
): Promise<{ candles: StoreIndexCandle[]; formingTs: Set<number>; stale: boolean; reason?: string }> {
  const noData = timeframe.endsWith("m") ? "공급사 분봉 미제공 · 일봉을 선택하세요" : "데이터 없음";
  const params = new URLSearchParams({ timeframe, count: String(count) });
  if (window) { params.set("from", window.from); params.set("to", window.to); }
  const response = await apiGet<StoreIndexSeriesResponse>(
    `/api/overseas-stock/quote/index-series/${encodeURIComponent(code)}?${params.toString()}`,
  ).catch((error: unknown) => {
    if (asRecord(asRecord(error)?.payload)?.series_status === "no_data") throw new Error(noData);
    throw error;
  });
  const display = response.stale === true && Array.isArray(response.display_bars) && response.display_bars.length > 0;
  const candles = display ? response.display_bars : response.candles;
  if ((response.unavailable && !display) || !Array.isArray(candles)) {
    throw new Error(
      response.series_status === "no_data" ? noData : response.unavailable_reason || "지수 조회 실패",
    );
  }
  const points = candles.map((raw) => {
    const row = asRecord(raw);
    if (!row) throw dataError("해외 지수 행");
    const ts = epochSeconds(row.ts);
    if (["1d", "1w", "1mo", "1y"].includes(timeframe) && ts % 86400 !== 0) throw dataError("기간봉 UTC 자정");
    const field = (key: string) => { const n = row[key]; if (typeof n !== "number" || !Number.isFinite(n)) throw dataError(key); return n; };
    return { ts, value: field("close"), open: field("open"), high: field("high"), low: field("low"), close: field("close"), volume: field("volume") };
  });
  const formingTs = new Set((Array.isArray(response.forming_bars) ? response.forming_bars : []).map(raw => epochSeconds(asRecord(raw)?.ts)));
  // 공개 상태(마지막 확인 시각·부분값)는 구조화된 필드에서 고정 문구로 만든다 — 서버 원문 사유를 쓰지 않는다.
  const notices: string[] = [];
  if (response.unavailable === true || response.cache_health === "query_failed") {
    // 실패 표시: 마지막 확인 시각을 아는 경우만 그 시각, 모르면 시각 미상(지어내지 않는다).
    const at = typeof response.observed_at === "string" && response.observed_at ? response.observed_at : "시각 미상";
    notices.push(`${INDEX_FAILURE_NOTICE} ${at}`);
  }
  const partial = Array.isArray(response.partial_periods) ? response.partial_periods.filter(year => /^\d{4}$/.test(String(year))) : [];
  if (partial.length) notices.push(`연봉 ${partial.join("·")} 은(는) 받은 월봉만으로 만든 부분값입니다(일부 월 누락)`);
  return {
    candles: normalizeTimeline(points, point => point.ts), formingTs, stale: response.stale === true,
    reason: notices.length ? notices.join(" · ") : response.stale_reason ?? response.unavailable_reason,
  };
}

function storeIntradayIndexPoint(candle: StoreIndexCandle): IndexChartPoint {
  const session = usSessionAt(new Date(candle.ts * 1000));
  return {
    timestamp: candle.ts,
    label: session.etTime.slice(0, 5),
    value: candle.close,
    open: candle.open,
    high: candle.high,
    low: candle.low,
    close: candle.close,
    volume: candle.volume,
  };
}

function storeDailyIndexPoint(candle: StoreIndexCandle, forming = false): DailyPoint {
  const date = new Date(candle.ts * 1000)
    .toISOString()
    .slice(0, 10)
    .replaceAll("-", "");
  return {
    timestamp: candle.ts,
    date,
    label: date,
    value: candle.close,
    open: candle.open,
    high: candle.high,
    low: candle.low,
    close: candle.close,
    volume: candle.volume,
    ...(forming ? { forming: true } : {}),
  };
}

export async function fetchDomesticTile(
  def: IndexDef,
  mode?: string,
): Promise<TileSnapshot> {
  const response = await domesticStockQuote.getInquireIndexTimeprice({
    FID_INPUT_HOUR_1: DOMESTIC_CHART_GRANULARITY,
    FID_INPUT_ISCD: def.code,
    FID_COND_MRKT_DIV_CODE: "U",
    mode,
  });
  if (hasEnvelopeError(response))
    throw new Error("국내 지수 데이터를 가져오지 못했습니다.");
  const metadata = unwrapEnvelopeData(response);
  const liveQuote = asRecord(metadata?.live_quote);
  let points: IndexChartPoint[] = [];
  let chartError: string | undefined;
  let chartDataAsOf: string | undefined;
  try {
    points = normalizeTimeline(envelopeRows(response, true).map(row => {
      const clock = row.bsop_hour ?? row.stck_cntg_hour;
      const time = domesticMinuteEpoch(row.stck_bsop_date, clock);
      return domesticPoint(row, time, `${String(clock).slice(0, 2)}:${String(clock).slice(2, 4)}`);
    }), point => point.timestamp);
    chartDataAsOf = points.length ? marketDate(points.at(-1)!.timestamp, "Asia/Seoul") : undefined;
    if (chartDataAsOf) points = points.filter(point => marketDate(point.timestamp, "Asia/Seoul") === chartDataAsOf);
    if (metadata?.chart_data_as_of !== undefined) {
      dateEpoch(metadata.chart_data_as_of);
      if (chartDataAsOf && chartDataAsOf !== metadata.chart_data_as_of) throw dataError("기준 시각 충돌");
    }
  } catch (error) {
    points = [];
    chartDataAsOf = undefined;
    chartError = screenText(error instanceof Error ? error.message : "", "지수 조회 실패");
  }
  const price = toNumber(liveQuote?.bstp_nmix_prpr);
  if (price === null || price === 0)
    throw new Error("국내 대표지수 한투 현재가가 비어 있습니다.");
  return {
    price,
    change: toNumber(liveQuote?.bstp_nmix_prdy_vrss),
    changePct: toNumber(liveQuote?.bstp_nmix_prdy_ctrt),
    unavailableReason: typeof liveQuote?.unavailable_reason === "string"
      ? liveQuote.unavailable_reason : "한투 업종 현재가 등락·등락률 미제공",
    spark: points.map((point) => point.value),
    quoteSource: "live",
    chartDataAsOf,
    // The server's own freshness and data date, never browser "today". Received
    // points are shown whatever the cache health/verification says.
    chartCurrent: !chartError && points.length > 0
      && metadata?.freshness === "fresh"
      && metadata?.chart_freshness === "fresh"
      && metadata?.chart_expected_data_as_of === chartDataAsOf
      && metadata?.chart_data_as_of === chartDataAsOf,
    chartError,
    points,
    // live 카드에 store의 기준일을 붙이면 다시 지연 종가처럼 보인다. 차트의
    // chart_data_as_of는 서버 응답에 남되 카드 표시용 dataAsOf로 승격하지 않는다.
    dataAsOf: undefined,
    freshness:
      metadata?.freshness === "fresh" ||
      metadata?.freshness === "stale" ||
      metadata?.freshness === "unavailable"
        ? metadata.freshness
        : undefined,
    staleReason:
      typeof metadata?.stale_reason === "string"
        ? metadata.stale_reason
        : undefined,
    chartFreshness:
      metadata?.chart_freshness === "fresh" ||
      metadata?.chart_freshness === "stale" ||
      metadata?.chart_freshness === "unavailable"
        ? metadata.chart_freshness
        : undefined,
    chartStaleReason:
      typeof metadata?.chart_stale_reason === "string"
        ? metadata.chart_stale_reason
        : undefined,
  };
}

/* ── 타일: 해외 지수 분봉 — 실서비스 :539 파라미터 그대로 ──────────────── */

export async function fetchOverseasTile(
  def: IndexDef,
  _mode?: string,
): Promise<TileSnapshot> {
  void _mode;
  // A missing intraday series must not discard the independently available
  // provider quote. t3521 includes its own date and previous-close change.
  const [quoteResult, seriesResult] = await Promise.allSettled([
    apiGet<{ data?: { t3521OutBlock?: Row } }>(
      `/api/overseas-stock/quote/index-quote/${encodeURIComponent(def.code)}`,
    ),
    fetchStoreOverseasIndexSeries(def.code, "15m", 500),
  ]);
  if (quoteResult.status === "rejected") throw quoteResult.reason;
  // Unavailable series may keep the quote, but corrupt timestamps/OHLCV
  // (including conflicting duplicates) must retain the U9 rejection contract.
  if (seriesResult.status === "rejected" && seriesResult.reason instanceof IndexDataError) throw seriesResult.reason;
  const quote = quoteResult.value.data?.t3521OutBlock;
  const price = toNumber(quote?.close);
  const date = String(quote?.date ?? "");
  if (price == null || price <= 0 || !/^\d{8}$/.test(date)) throw dataError("해외 지수 시세");
  dateEpoch(date);
  const sign = String(quote?.sign ?? "");
  const signed = (value: unknown) => {
    const n = toNumber(value);
    return n == null ? null : ["4", "5"].includes(sign) ? -Math.abs(n) : n;
  };
  const stored = seriesResult.status === "fulfilled" ? seriesResult.value : null;
  const candles = stored?.candles ?? [];
  const chartDate = candles.length ? usSessionAt(new Date(candles.at(-1)!.ts * 1000)).etDate : undefined;
  const points = candles.filter(candle => usSessionAt(new Date(candle.ts * 1000)).etDate === chartDate).map(storeIntradayIndexPoint);
  const hasChart = points.length > 0;
  // A daily spark is a labelled history preview, never an intraday replacement.
  const daily = !hasChart
    ? await fetchStoreOverseasIndexSeries(def.code, "1d", 30).catch(() => null)
    : null;
  const dailyBars = daily && !daily.stale ? daily.candles : [];
  const dailyDate = dailyBars.length ? new Date(dailyBars.at(-1)!.ts * 1000).toISOString().slice(0, 10).replaceAll("-", "") : undefined;
  // A newer provider minute is a last observation, never a live quote. Its
  // price/date move together; yesterday's change cannot describe today's price.
  const chartDateLabel = chartDate?.replaceAll("-", "");
  const newerChart = hasChart && !stored?.stale && chartDateLabel! > date;
  return {
    price: newerChart ? points.at(-1)!.close : price,
    // t3521 is a polling observation, not a stored close: NASDAQ changes
    // intraday while SPX/DJI can still report the preceding date. No provider
    // time is present, so a successful HTTP fetch cannot prove live freshness.
    quoteSource: "observed",
    dataAsOf: newerChart ? chartDateLabel : date,
    change: newerChart ? null : signed(quote?.change),
    changePct: newerChart ? null : signed(quote?.diff),
    spark: hasChart ? points.map(point => point.value) : dailyBars.map(bar => bar.close),
    sparkDailyAsOf: dailyDate,
    points,
    chartDataAsOf: chartDateLabel,
    chartFreshness: hasChart ? stored?.stale ? "stale" : "fresh" : "unavailable",
    chartStaleReason: stored?.reason,
    chartError: hasChart ? undefined : seriesResult.status === "rejected" && ["데이터 없음", "공급사 분봉 미제공 · 일봉을 선택하세요"].includes(seriesResult.reason?.message)
      ? seriesResult.reason.message : "지수 시계열을 불러올 수 없습니다. 잠시 후 다시 시도해 주세요.",
  };
}

/* ── 일봉: 국내 기간별 지수차트 — 실서비스 :692 파라미터 그대로 ────────── */

export async function fetchDomesticDailySeries(
  code: string,
  mode?: string,
  period: Exclude<IndexTimeframe, "intraday"> = "D",
): Promise<DailyPoint[]> {
  const [start, end] = domesticDateRange(Date.now(), periodLookbackYears(period));
  return fetchDomesticDailyWindow(code, mode, period, start, end);
}

async function fetchDomesticDailyWindow(
  code: string,
  mode: string | undefined,
  period: Exclude<IndexTimeframe, "intraday">,
  start: string,
  end: string,
): Promise<DailyPoint[]> {
  const response = await domesticStockQuote.getInquireDailyIndexchartprice({
    FID_COND_MRKT_DIV_CODE: "U",
    FID_INPUT_ISCD: code,
    FID_INPUT_DATE_1: start,
    FID_INPUT_DATE_2: end,
    FID_PERIOD_DIV_CODE: period,
    mode,
  }).catch((error: unknown) => {
    // 확정 봉이 없어 조회 불가로 답해도 받은 형성 중 봉은 화면에 남긴다.
    const forming = asRecord(asRecord(error)?.payload)?.forming_bars;
    if (!Array.isArray(forming) || forming.length === 0) throw error;
    const points = joinPeriodSeries([], forming.map(value => {
      const row = asRecord(value);
      if (!row || Array.isArray(value)) throw dataError("차트 행 형식");
      const date = row.stck_bsop_date;
      return { ...domesticPoint(row, dateEpoch(date), String(date)), date: String(date) };
    }));
    throw new IndexSeriesUnavailable("지수 조회 실패", points);
  });
  if (hasEnvelopeError(response))
    throw new Error("기간별 지수 데이터를 가져오지 못했습니다.");
  const metadata = unwrapEnvelopeData(response);
  const dailyPoint = (row: Row): DailyPoint => {
    const date = row.stck_bsop_date;
    const point = domesticPoint(row, dateEpoch(date), String(date));
    return { ...point, date: String(date) };
  };
  // 국내는 확정 봉이 output2, 형성 중 봉이 forming_bars 로 따로 온다(확정 output2 만 공식 입력).
  const formingRows = Array.isArray(metadata?.forming_bars) ? metadata.forming_bars : [];
  const points = joinPeriodSeries(
    envelopeRows(response, true).map(dailyPoint),
    formingRows.map(value => {
      const row = asRecord(value);
      if (!row || Array.isArray(value)) throw dataError("차트 행 형식");
      return dailyPoint(row);
    }),
  );
  if (metadata?.freshness === "stale" || metadata?.freshness === "unavailable") {
    throw new IndexSeriesUnavailable(
      typeof metadata.stale_reason === "string"
        ? metadata.stale_reason
        : "국내 지수 기간봉이 최신 확정 거래일을 충족하지 못했습니다.",
      points,
    );
  }
  if (metadata?.freshness === "fresh" && metadata.history_partial === true) {
    throw new IndexSeriesUnavailable("일부 과거 자료 없음", points, true);
  }
  return points;
}

/* ── 일봉: 해외 기간별 지수차트 — 실서비스 :808 파라미터 그대로 ────────── */

export async function fetchOverseasDailySeries(
  code: string,
  _mode?: string,
  period: Exclude<IndexTimeframe, "intraday"> = "D",
): Promise<DailyPoint[]> {
  // A cold 500-bar t3518 walk exceeds the core UI budget (F3-3).
  // Start with one smaller page; the existing older-window path extends it.
  return fetchOverseasDailyWindow(code, period, 100);
}

async function fetchOverseasDailyWindow(
  code: string,
  period: Exclude<IndexTimeframe, "intraday">,
  count: number,
  window?: { from: string; to: string },
): Promise<DailyPoint[]> {
  const timeframe = period === "D" ? "1d" : period === "W" ? "1w" : period === "Y" ? "1y" : "1mo";
  const stored = await fetchStoreOverseasIndexSeries(code, timeframe, count, window);
  // 해외는 확정·형성 봉이 candles 에 함께 오고 forming_bars 가 어느 것이 형성 중인지 알려 준다.
  const points = joinPeriodSeries(
    stored.candles.filter(candle => !stored.formingTs.has(candle.ts)).map(candle => storeDailyIndexPoint(candle)),
    stored.candles.filter(candle => stored.formingTs.has(candle.ts)).map(candle => storeDailyIndexPoint(candle)),
  );
  if (stored.stale) throw new IndexSeriesUnavailable(stored.reason || "해외 지수 기간봉 조회 실패", points);
  return points;
}

/**
 * 지수 기간봉을 왼쪽(과거)으로 이어서 받는다 — 이미 가진 가장 이른 봉(beforeTs, 초) 하루 전까지,
 * 처음 조회와 같은 길이만큼. 더 받을 자료가 없으면 빈 배열(끝)이다. 업종·연봉·당일 분봉은 대상이 아니다.
 */
export async function fetchOlderIndexSeries(
  def: IndexDef,
  period: Exclude<IndexTimeframe, "intraday">,
  beforeTs: number,
  mode?: string,
): Promise<IndexChartPoint[]> {
  if (period === "Y") return [];
  const [start, end] = domesticDateRange((beforeTs - 86_400) * 1000, periodLookbackYears(period));
  const loaders = {
    domestic: () => fetchDomesticDailyWindow(def.code, mode, period, start, end),
    overseas: () => fetchOverseasDailyWindow(def.code, period, 500, { from: start, to: end }),
  };
  try {
    return (await loaders[def.region]()).filter(point => point.timestamp < beforeTs);
  } catch (error) {
    if (error instanceof IndexSeriesUnavailable) return error.displayPoints.filter(point => point.timestamp < beforeTs);
    throw error;
  }
}

export async function fetchIndexSeries(
  def: IndexDef,
  timeframe: IndexTimeframe,
  mode?: string,
): Promise<IndexChartPoint[]> {
  if (timeframe === "intraday") {
    const snapshot =
      def.region === "domestic"
        ? await fetchDomesticTile(def, mode)
        : await fetchOverseasTile(def, mode);
    if (snapshot.chartError) throw new Error(snapshot.chartError);
    return snapshot.points;
  }
  return def.region === "domestic"
    ? fetchDomesticDailySeries(def.code, mode, timeframe)
    : fetchOverseasDailySeries(def.code, mode, timeframe);
}

/**
 * 대표 지수 기간봉을 5분 동안 공유한다. `force`는 지수 워크벤치의 명시적
 * 새로고침에만 쓰며, 새 promise를 같은 키에 다시 넣으므로 이후 데스크 조회도
 * 그 결과를 공유한다.
 */
export function fetchCachedIndexSeries(
  def: IndexDef,
  timeframe: IndexTimeframe,
  mode?: string,
  options: { force?: boolean } = {},
): Promise<IndexChartPoint[]> {
  // 정식 FE는 X-Trade-Mode가 prod 고정이다. 지수 보드는 명시적 `prod`, 데스크는
  // 생략(undefined)으로 같은 요청을 표현하므로 캐시 키에서는 하나로 합친다.
  const modeKey = !mode || mode === "prod" ? "prod" : mode;
  const key = `${modeKey}:${def.region}:${def.code}:${timeframe}`;
  const now = Date.now();
  const hit = indexSeriesCache.get(key);
  if (!options.force && hit && now - hit.at < DAILY_CACHE_MS) {
    return hit.promise;
  }
  const promise = fetchIndexSeries(def, timeframe, mode);
  // 실패 promise 도 TTL 동안 보존하는 캐시라, 끝난 세션의 거절을 남기지 않는다(F3).
  if (webSessionChain().live()) indexSeriesCache.set(key, { at: now, promise });
  return promise;
}

export async function fetchSectorSeries(
  code: string,
  timeframe: IndexTimeframe,
  mode?: string,
): Promise<IndexChartPoint[]> {
  if (timeframe !== "intraday") {
    return fetchDomesticDailySeries(code, mode, timeframe);
  }
  const response = await domesticStockQuote.getInquireIndexTimeprice({
    FID_INPUT_HOUR_1: DOMESTIC_CHART_GRANULARITY,
    FID_INPUT_ISCD: code,
    FID_COND_MRKT_DIV_CODE: "U",
    mode,
  });
  if (hasEnvelopeError(response))
    throw new Error("업종 차트 데이터를 가져오지 못했습니다.");
  const metadata = unwrapEnvelopeData(response);
  if (metadata?.chart_freshness === "stale" || metadata?.chart_freshness === "unavailable") {
    throw new Error(typeof metadata.chart_stale_reason === "string" ? metadata.chart_stale_reason : "업종 저장 차트 조회 불가");
  }
  const points = normalizeTimeline(envelopeRows(response).map(row => {
    const clock = row.bsop_hour ?? row.stck_cntg_hour;
    return domesticPoint(row, domesticMinuteEpoch(row.stck_bsop_date, clock), `${String(clock).slice(0, 2)}:${String(clock).slice(2, 4)}`);
  }), point => point.timestamp);
  const latest = points.length ? marketDate(points.at(-1)!.timestamp, "Asia/Seoul") : undefined;
  if (metadata?.chart_data_as_of !== undefined) {
    dateEpoch(metadata.chart_data_as_of);
    if (latest && metadata.chart_data_as_of !== latest) throw dataError("업종 기준 시각 충돌");
  }
  return points.filter(point => marketDate(point.timestamp, "Asia/Seoul") === latest);
}

/* ── 업종: 구분별전체시세 — 실서비스 :655 파라미터 그대로 ──────────────── */

/** KIS FHPUP02140000: four-digit codes, server-assigned market root.
 * Official workbook 국내업종 구분별전체시세 rows 31/33/34/64. The API
 * already selects the group; do not apply unrelated LS catalog ranges.
 */
function sectorCodeMatchesGroup(code: string, group: SectorGroupDef, root: unknown): boolean {
  const expectedRoot = { K: "001", Q: "301", K2: "101" }[group.marketClassCode];
  return /^\d{4}$/.test(code) && !["0001", "1001", "2001"].includes(code)
    && expectedRoot !== undefined && root === expectedRoot;
}

export async function fetchSectorRows(
  group: SectorGroupDef,
  mode?: string,
): Promise<SectorRowsResult> {
  const response = await domesticStockQuote.getInquireIndexCategoryPrice({
    FID_COND_MRKT_DIV_CODE: "U",
    FID_INPUT_ISCD: group.rootCode,
    FID_COND_SCR_DIV_CODE: DOMESTIC_CATEGORY_SCREEN_CODE,
    FID_MRKT_CLS_CODE: group.marketClassCode,
    FID_BLNG_CLS_CODE: group.belongingClassCode,
    mode,
  });
  if (hasEnvelopeError(response))
    throw new Error(`${group.label} 업종 시세를 가져오지 못했습니다.`);
  const data = unwrapEnvelopeData(response);
  if (data?.detail_price_status === "unimplemented") {
    return { rows: [], detailPriceStatus: "unimplemented" };
  }
  const rows: SectorRow[] = [];
  envelopeRows(response).forEach((row) => {
    const name =
      typeof row.hts_kor_isnm === "string" ? row.hts_kor_isnm.trim() : "";
    const code =
      typeof row.bstp_cls_code === "string"
        ? row.bstp_cls_code.trim()
        : typeof row.stck_shrn_iscd === "string"
          ? row.stck_shrn_iscd.trim()
          : "";
    const price = toNumber(row.bstp_nmix_prpr);
    if (
      !name ||
      !code ||
      price === null ||
      !sectorCodeMatchesGroup(code, group, row.root)
    )
      return;
    rows.push({
      code,
      name,
      price,
      change: toNumber(row.bstp_nmix_prdy_vrss),
      changePct: toNumber(row.bstp_nmix_prdy_ctrt),
      volume: toNumber(row.acml_vol),
      issuesUp: toNumber(row.ascn_issu_cnt),
      issuesDown: toNumber(row.down_issu_cnt),
      issuesFlat: toNumber(row.stnr_issu_cnt),
    });
  });
  if (rows.length === 0)
    throw new Error(`${group.label} 업종 응답이 비어 있습니다.`);
  // 실서비스(:645)와 같은 정렬 — 등락률 절대값 큰 순
  return {
    rows: rows.sort(
      (a, b) => Math.abs(b.changePct ?? 0) - Math.abs(a.changePct ?? 0),
    ),
    detailPriceStatus: "available",
  };
}
