import { fetchLastDeskOrderbook } from "./orderbook";
import { registerWebSessionCache } from "@/lib/api/web-session";
import { getOverseasOrderbookSnapshot } from "@/lib/api/overseas-market";
import { receiveSessionAuthority } from "@/lib/api/session-authority";
import type { IntradayDelivery } from "@/lib/api/intraday-http";
import { US_RULES } from "./market-rules";
import {
  buildAccountPatch,
  buildOrdersPatch,
  mapAccountHoldings,
  mergeOrderRows,
  createAgentFetcher,
  createContextFetchers,
  createNoticeStream,
  mapRecordedTrendHistory,
  mapTechnicalPatch,
  orderTimeLabel,
  quoteStreamCodes,
} from "./domain-factories";
import type { PersistenceCoverage } from "@/lib/api/n7s9-lrh";
/**
 * 미장 라이브 어댑터 — 시세 계열은 LS(실시간 버스 + 해외 차트), 계좌/주문은
 * 사용자가 고른 실행 브로커(KIS/키움/LS/토스).
 *
 * 반환 계약은 `kr.ts` 와 동일한 `DeskLiveAdapter` — 이것이 국장/미장
 * 공용화의 핵심이다. 소비자는 시장을 구분하지 않는다.
 *
 * N15 데스크 분봉은 `desk_all_sessions_v1` 한 축으로 주간·프리·정규·애프터를
 * 함께 받는다. 세션 탭이나 클라이언트 시각 필터는 없고, 서버가 같은 세대의
 * 캘린더로 확정한 행만 지표·현재 봉 입력에 쓴다. 귀속 미정 원문은 화면에 남기되
 * 지표 구간을 잇지 않는다. D는 공급자 응답을 표시 전용으로만 쓰며 W/M/Y로
 * 합성하지 않는다.
 *
 * ── 봉 라벨: 규약 변환은 **코어엔진 한 곳**에서 끝난다 ──────────────────
 * LS g3203 원문 라벨은 구간의 끝이지만, 코어엔진이 시작으로 되돌려 보내고
 * 응답 `bar_labeling:"interval_start"` 로 그 사실을 선언한다. 이 파일과
 * `lib/api/overseas-market.ts` 는 그 선언을 읽을 뿐 **자체 보정을 하지 않는다** —
 * 두 계층이 각자 보정하면 봉이 두 주기 밀린다. 세션 판정·차트 x축·당일추이 눈금은
 * 전부 `bar.startTs` 하나로 통일한다(같은 화면에서 두 눈금이 어긋나지 않게).
 *
 * 시세·차트·호가 결손은 KIS로 자동 보충하지 않는다. LS 실시간 버스·해외차트·
 * g3106이 주지 않는 펀더멘털은 빈 값으로 표시하며, 계좌·주문·체결통보만 사용자가
 * 고른 실행 브로커 경계를 탄다.
 *
 * N15-D 검수 수리: 서버가 완료 거래일/페이지 경계 미확보를 `truncated`로 알리면
 * 그 부분 봉을 데스크 지표 입력으로 쓰지 않고 도메인 실패로 남긴다. 공백 양쪽을
 * 한 MA/볼린저 창으로 잇거나 클라이언트가 추가 조회·자동 폴백하는 안은 기각했다.
 */

// U7: list membership survives missing quotes; original ET frame proof is
// mandatory for current quote consumers. N15-B activation/tab removal is separate.
import { apiGet, apiGetSharedExecution, getStoredExecutionBroker, screenText } from "@/lib/api/client";
import { findOverseasWatchlistEntry } from "@/lib/overseas-stocks";
import { getAccountInfo } from "@/lib/api/account";
import { executionBrokerLabel, normalizeExecutionBrokerProvider } from "@/types/execution";
import {
  getOverseasBalanceSummary,
  getOverseasLsChart,
  getOverseasOrderHistory,
  getOverseasPendingOrders,
  getOverseasQuoteDetail,
  getOverseasRealtimePrices,
  getOverseasTrendToday,
  overseasChartExpiresAt,
  overseasLsChartPeriod,
  type OverseasLsChartBar,
  type OverseasLsChartSeries,
  type OverseasOrderHistoryRow,
  type OverseasQuote,
  type OverseasTrendSession,
} from "@/lib/api/overseas-market";
import {
  noticeTrIdForMode,
  recentNewYorkDateRange,
} from "@/components/markets/shared/overseas-market-utils";
import {
  lookupTradingAgentsReports,
  tradingAgentsReportHtmlPath,
} from "@/lib/api/trading-agents";
import {
  getOverseasTrendWatchlist,
  getRecordedTrendHistory,
} from "@/lib/api/trend-recorder";
import {
  US_SESSION_WINDOWS,
  parseUsSessionCode,
  usSessionAt,
  usSessionFromLocal,
  type UsSessionCode,
} from "@/components/markets/shared/us-session";
import type { DeskCandle, DeskOrder } from "../types";
import { normalizeCandleSeries } from "./candles";
import { fetchContextCommunity } from "./community";
import { fetchContextFinancials } from "./financials";
import { fetchContextHeadlines } from "./headlines";
import { fetchContextStockInfo } from "./stock-info";
import {
  buildDeskIndicators,
  buildDeskIndicatorsWithGaps,
} from "./indicators";
// 국장과 **같은 문형**을 쓴다 — 같은 사실을 시장마다 다른 문장으로 말하지 않는다.
import { emptySeriesNote, seriesAxisLabel } from "./series-empty";
import {
  sparkSeedFromPoints,
  SPARK_SEED_MAX_POINTS,
  type SparkSeed,
  type SparkSeedResult,
} from "./spark";
import { openLsQuoteStream, toLsQuoteFrame, type LsTickFrame } from "./stream";
import { openKisNoticeStream } from "./notice";
import { periodicOutcome, usChartCheckIntervalMs } from "./chart-check";
import type { PeriodicCheck } from "@/lib/api/periodic-check";
import {
  buildRelativeStrength,
  usBenchmarkForExchange,
  type RelativeStrengthPeriod,
} from "./relative-strength";
import { fetchRelativeStrengthIndex } from "./relative-strength-source";
import { US_CHART_HTTP_TIMEOUT_MS, waitForDeskRequest, withDeskRequestTimeout } from "./request-timeout";
import {
  errorMessage,
  nowTimeLabel,
  type DeskDomainPatch,
  type DeskLiveAdapter,
  type DeskLiveAxis,
  type DeskLiveContext,
  type DeskLiveQuoteFrame,
  type DeskLiveStreamContext,
  type DeskIntradayHistoryResult,
} from "./types";
import { sessionFormingFromServer } from "./session-forming";
import { minuteDisplayArrays, minuteDisplayGridExact } from "./minute-display-candles";
import {
  SESSION_FORMING_CONTRACT,
  sessionFormingCacheUsable,
  type SessionForming,
} from "@/lib/api/session-forming";

import { createUsListLoader, usCurrentQuoteAxis } from "./us-watchlist";

const usFmt = US_RULES.fmt;
const usdPrice = usFmt.price;
const usdQty = usFmt.qty;

function usdCompact(v: number): string {
  if (v >= 1e12) return `$${(v / 1e12).toFixed(2)}T`;
  if (v >= 1e9) return `$${(v / 1e9).toFixed(1)}B`;
  if (v >= 1e6) return `$${(v / 1e6).toFixed(1)}M`;
  return `$${usdQty(Math.round(v))}`;
}

function usDisplayName(symbol: string, name: string): string {
  const names: Record<string, string> = { AAPL: "애플", NVDA: "엔비디아", MSFT: "마이크로소프트", AMZN: "아마존", META: "메타", GOOGL: "알파벳", AVGO: "브로드컴", TSLA: "테슬라", PLTR: "팔란티어", KO: "코카콜라", JPM: "JP모건", XOM: "엑손모빌", WMT: "월마트", LLY: "일라이릴리" };
  return names[normalizeSymbol(symbol)] ?? name;
}

function normalizeSymbol(value: string) {
  return value.trim().toUpperCase();
}

/* ── 구독 종목 캐시(5분) ───────────────────────────────────────────────── */
const listLoader = createUsListLoader(async (signal) => {
  const response = await getOverseasTrendWatchlist({ signal });
  if (response.status !== "success" || !Array.isArray(response.data?.entries)) throw new Error("구독 목록 응답을 확인할 수 없습니다");
  return response.data.entries.map((entry) => ({
    symbol: normalizeSymbol(entry.symbol),
    name: usDisplayName(entry.symbol, findOverseasWatchlistEntry(entry.symbol)?.name ?? entry.name),
    exchange: ["NAS", "NYS", "AMS"].includes(entry.exchange) ? entry.exchange : "",
  }));
});

// All panels consume the same membership. Concurrent first reads must not
// supersede the quote panel while it is establishing the selected exchange.
let pendingList: ReturnType<typeof listLoader.load> | undefined;
export async function loadUsWatchlist(signal?: AbortSignal) {
  signal?.throwIfAborted();
  pendingList ??= listLoader.load().finally(() => { pendingList = undefined; });
  const result = await pendingList;
  signal?.throwIfAborted();
  return result;
}

async function loadWatchlistEntries() {
  const result = await loadUsWatchlist();
  if (!result.entries) throw new Error(result.status.reason);
  return result.entries;
}

async function actualExchangeOf(symbol: string): Promise<"NAS" | "NYS" | "AMS" | null> {
  const exchange = await orderExchangeOf(symbol).catch(() => null);
  return exchange === "NASD" ? "NAS" : exchange === "NYSE" ? "NYS" : exchange === "AMEX" ? "AMS" : null;
}

export async function orderExchangeOf(symbol: string): Promise<string | null> {
  const normalized = normalizeSymbol(symbol);
  const result = await apiGetSharedExecution<{ items?: { symbol?: string; code?: string; exchange?: string }[] }>(
    `/api/symbols/overseas/search?q=${encodeURIComponent(normalized)}&limit=30&exchange=all`, 30_000,
  );
  const ex = result.items?.find(item => normalizeSymbol(item.symbol ?? item.code ?? "") === normalized)?.exchange;
  if (ex === "NYS") return "NYSE";
  if (ex === "AMS") return "AMEX";
  return ex === "NAS" ? "NASD" : null;
}

function currentUsAuthority(ctx: DeskLiveContext) {
  const authority = ctx.usAuthority;
  return authority?.state === "open" && authority.active_session && authority.trading_date
    ? authority
    : null;
}

/* ── 미장 세션 (ctx.session) ────────────────────────────────────────────
 * 시간표·타임존 변환·탭 id 어휘는 전부 `shared/us-session.ts` 한 곳에서 온다.
 * 여기서 04:00/09:30/16:00/20:00 을 다시 적지 않는다 — 같은 표가 여러 벌
 * 하드코딩돼 겨울(EST)에 정규장 개장이 1시간 어긋났던 사고의 재발 방지다.  */

/** 세션 코드 → 화면 라벨. 표에서 뽑는다(두 번째 라벨 표를 만들지 않는다). */
function usSessionLabel(code: UsSessionCode): string {
  return US_SESSION_WINDOWS.find((w) => w.code === code)?.label ?? "장 마감";
}

/**
 * 실제로 거래가 일어나는 세션 코드 — `closed` 를 뺀 네 값. `DeskLiveAxis` 의
 * 미장 부분집합과 **같은 값**이라, 이 타입이 곧 축이 될 수 있다(별도 매핑 표를
 * 만들지 않는다 — 표가 두 벌이면 조용히 갈라진다).
 */
type UsActiveSession = Exclude<UsSessionCode, "closed">;

/**
 * 요청 세션 토큰 → 세션 코드. 데스크 탭 id("pre")도 버스 코드("premarket")도 받는다.
 *
 * `null` 은 **세션 미지정 = 전 세션**이다. 빈 값·미상·`closed` 가 여기 떨어지며,
 * 그때는 종전(세션을 한 번도 안 읽던 시절)과 같은 동작이어야 한다 — 세션 탭이
 * 아직 없는 소비자가 이 어댑터를 부를 수 있기 때문이다.
 */
function activeUsSession(session: string | undefined): UsActiveSession | null {
  const code = parseUsSessionCode(session ?? "");
  return code && code !== "closed" ? code : null;
}

/**
 * 봉 **시작 시각**이 속한 세션. 판정은 시각 창만 본다.
 *
 * `usSessionAt().code` 를 그대로 쓰지 않는 이유: 그 함수의 주말 게이트는 "지금
 * 장이 열렸나"를 답하는 것이라, 거래일이 토·일인 과거 봉(금요일 야간 주간거래
 * 구간)을 통째로 `closed` 로 떨어뜨린다. 봉이 존재한다는 것 자체가 그 시각에
 * 거래가 있었다는 뜻이므로, 봉 분류에는 창만 적용한다. ET 벽시계 변환은 여전히
 * `usSessionAt` 이 담당한다(고정 오프셋 하드코딩 0, DST 분기 0).
 */
export function usSessionOfBar(startTsSec: number): UsSessionCode {
  const et = usSessionAt(new Date(startTsSec * 1000));
  const [hour, minute] = et.etTime.split(":");
  const minuteOfDay = Number(hour) * 60 + Number(minute);
  if (!Number.isFinite(minuteOfDay)) return "closed";
  const window = US_SESSION_WINDOWS.find(
    (w) => minuteOfDay >= w.startMin && minuteOfDay < w.endMin,
  );
  return window?.code ?? "closed";
}

/**
 * 이 봉 길이가 걸치는 세션 경계(있으면 "HH:MM" 목록).
 *
 * 봉은 자정 기준 격자에 정렬되므로(실측: 60분봉이 정시, 3분봉이 :00/:03…),
 * 경계 분이 봉 길이의 배수가 아니면 그 경계를 **한 봉이 걸친다**. 09:30(=570분)
 * 은 60/120/240분의 배수가 아니라 항상 걸리고, 04:00·16:00·20:00 은 240 의
 * 배수라 걸리지 않는다. 실측(AAPL 60분봉): 라벨 10:00 봉이 09:00~10:00 이라
 * 프리마켓 30분 + 정규장 30분을 한 막대에 담고 거래량이 656,730 이다.
 *
 * 경계 목록도 시간표에서 파생한다 — 상수를 다시 적지 않는다.
 */
export function usSessionBoundaryCrossings(periodMinutes: number): string[] {
  if (!(periodMinutes > 0)) return [];
  const seen = new Set<number>();
  US_SESSION_WINDOWS.forEach((w) => {
    if (w.startMin > 0 && w.startMin % periodMinutes !== 0) seen.add(w.startMin);
  });
  return Array.from(seen)
    .sort((a, b) => a - b)
    .map((min) => `${String(Math.floor(min / 60)).padStart(2, "0")}:${String(min % 60).padStart(2, "0")}`);
}

/* ── LS 해외 차트 캐시 ──────────────────────────────────────────────────
 * 한 응답을 **여러 도메인·여러 세션 탭이 공유한다**(차트/당일 3분봉/계산 지표).
 * 세션 탭을 옮기면 `useDeskLiveData` 가 candles 도메인을 재조회하는데, 그때 이
 * 캐시가 즉시 같은 배열을 돌려주므로 이미 그려진 구간이 사라지지 않는다(규칙 13).
 *
 * 프라미스를 캐싱하는 것이 값을 캐싱하는 것보다 중요하다 — 콜드 2.1~2.3초 동안
 * 여러 도메인이 동시에 들어오므로 single-flight 이 없으면 같은 요청이 3벌 나간다.
 * 실패한 프라미스는 즉시 버려 다음 폴이 다시 시도하게 한다.                */
type ChartCacheEntry = {
  at: number;
  promise: Promise<OverseasLsChartSeries>;
  /** N15-R3-2: resolved F; reuse is gated on its monotonic deadline. */
  forming?: SessionForming | null;
};
const chartCache = new Map<string, ChartCacheEntry>();
// AUTH-04 N1: 로그인 세션이 끝나면 차트·구독 목록 캐시와 진행 중 목록 조회를 버린다.
registerWebSessionCache(() => {
  chartCache.clear();
  listLoader.clear();
  pendingList = undefined;
});
// 게이트웨이 캐시(분봉 30초 / 일봉 5분)보다 조금 길게 잡아 폴마다 최대 1홉.
const CHART_MINUTE_TTL_MS = 45_000;
const CHART_DAILY_TTL_MS = 300_000;
// 캐시 상한 — 종목·주기 조합이 늘어도 맵이 무한히 자라지 않게 한다.
const CHART_CACHE_MAX = 24;

async function loadUsChart(
  symbol: string,
  timeframe: string,
  consumerSignal?: AbortSignal,
  candleLimit?: number,
  validation?: DeskLiveContext["chartValidation"],
  formingRenew = false,
): Promise<OverseasLsChartSeries> {
  const requestedPeriod = overseasLsChartPeriod(timeframe);
  const minute = /m$/.test(requestedPeriod);
  // Completion metadata is attached to 1m. Keep the native N path when its
  // ET grid can differ from the server's UTC minute aggregation grid.
  const exactGrid = minute && minuteDisplayGridExact(Number.parseInt(requestedPeriod, 10));
  const period = exactGrid ? "1m" : requestedPeriod;
  const actualExchange = await actualExchangeOf(symbol);
  if (!actualExchange) {
    throw new Error("거래소 확인 필요");
  }
  const view = minute ? "desk_all_sessions_v1" : "legacy";
  // N15-R3-2: only D opts into the server forming envelope; the contract
  // version is part of the key so a rollback never reuses another version's F.
  const forming = usChartRequestsForming(period);
  const key = `${symbol}|${actualExchange}|${period}|${view}|${minute ? candleLimit ?? "default" : "daily"}|${forming ? SESSION_FORMING_CONTRACT : ""}`;
  const ttl = minute ? CHART_MINUTE_TTL_MS : CHART_DAILY_TTL_MS;
  const now = Date.now();
  const cached = chartCache.get(key);
  if (!validation && !formingRenew && cached && (cached.at === 0 || now < cached.at) && sessionFormingCacheUsable(cached.forming)) {
    return waitForDeskRequest(cached.promise, consumerSignal);
  }
  // An expired F is purged from this layer too (monotonic, rewind-proof).
  if (cached && !sessionFormingCacheUsable(cached.forming)) chartCache.delete(key);
  // 공유 HTTP는 개별 도메인의 signal에 소유권을 주지 않는다. 요청 자체는 독립
  // 40초 타이머가 끊고, 각 소비자는 아래 waitForDeskRequest로 자기 대기만 끝낸다.
  const restorePrior = () => {
    if (chartCache.get(key)?.promise !== promise) return;
    if (cached && sessionFormingCacheUsable(cached.forming)) chartCache.set(key, cached);
    else chartCache.delete(key);
  };
  const promise = withDeskRequestTimeout(undefined, (signal) =>
    getOverseasLsChart(
      {
        symbol,
        exchange: actualExchange,
        period,
        // 분봉은 최근 1 거래일의 원천 1m를 받는다. UC-2의 세션별 완주
        // 메타데이터가 1m에만 있으므로 선택한 N분은 표시 계층에서 집계한다.
        ...(minute
          ? {
              days: 1,
              limit: candleLimit,
              includeToday: true,
              view: "desk_all_sessions_v1" as const,
            }
          : {}),
        ...(forming ? { forming: true } : {}),
        formingRenew,
        validation,
      },
      { signal },
    ),
    US_CHART_HTTP_TIMEOUT_MS,
  )
    .then((series) => {
      const periodic = periodicOutcome(series.deskChart?.periodicCheck, validation,
        series.sessionForming?.reason, minute);
      if (series.currentBarState === "missing_retryable" || periodic.retain) {
        restorePrior();
      } else {
        const entry = chartCache.get(key);
        if (entry?.promise === promise) {
          entry.at = overseasChartExpiresAt(series, now, ttl);
          entry.forming = series.sessionForming;
        }
      }
      return series;
    })
    .catch((error) => {
      restorePrior();
      throw error;
    });
  // at=0은 single-flight 진행 중. 완료 시 절대 만료 epoch(ms)로 치환한다.
  chartCache.set(key, { at: 0, promise });
  if (chartCache.size > CHART_CACHE_MAX) {
    // 가장 오래된 항목부터 버린다(Map 은 삽입 순서를 보존한다).
    const oldest = chartCache.keys().next();
    if (!oldest.done && oldest.value !== key) chartCache.delete(oldest.value);
  }
  return waitForDeskRequest(promise, consumerSignal);
}

/**
 * 서버가 알린 실패/스테일/규약 사유. 없으면 빈 문자열.
 *
 * `labelingNote` 는 클라이언트가 구 서버 호환 보정을 걸었을 때만 생긴다 —
 * 봉이 한 주기 밀릴 수 있는 상태라 화면이 알아야 한다(가짜 데이터 금지의 짝:
 * "지금 무엇을 근거로 그렸는지"도 숨기지 않는다).
 */
function chartSourceNote(series: OverseasLsChartSeries): string {
  const notes: string[] = [];
  // 짧은 상태만 — 서버 사유 원문은 화면에 옮기지 않는다.
  if (series.stale) notes.push("마지막 조회");
  if (series.error) notes.push("조회 실패");
  if (series.liveError) notes.push("일부 조회 실패");
  if (series.truncated) notes.push("앞 구간 일부");
  if (series.labelingNote) notes.push(series.labelingNote);
  return notes.join(" · ");
}

/**
 * 주간거래 창의 출처 고지. 서버가 LS 헤더(`s_time`)로 확인해 준 값인지, 계약본
 * 표 단독인지를 밝힌다 — 시간표가 추측이 아니라는 근거를 화면까지 내보낸다(규칙 11).
 * 주간거래 탭에서만 붙인다.
 */
function daytimeWindowNoteFor(
  series: OverseasLsChartSeries,
  session: UsSessionCode | null,
): string {
  if (session !== "daytime") return "";
  const source = series.daytimeWindowSource;
  if (!source?.start_local) return "";
  const start = `${source.start_local}`.slice(0, 2);
  return source.confirmed_by_ls_header
    ? `주간거래 개시 ET ${start}:00`
    : `주간거래 개시 예정 ET ${start}:00 · 확인 필요`;
}

/* ── 시세 (LS 배치 1회, 미수신 심볼은 unavailable) ────────────────────── */
async function fetchQuote(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  const list = await loadUsWatchlist(ctx.signal);
  const selected = normalizeSymbol(ctx.code);
  const masterExchange = await orderExchangeOf(selected).catch(() => null);
  const selectedExchange = masterExchange === "NASD" ? "NAS" : masterExchange === "NYSE" ? "NYS" : masterExchange === "AMEX" ? "AMS" : "";
  const entries = (list.entries ?? []).map(entry => entry.symbol === selected ? { ...entry, exchange: selectedExchange } : entry);
  // A query-string symbol may be outside the saved list. Display it without saving membership.
  if (selected && !entries.some(entry => entry.symbol === selected)) {
    entries.push({ symbol: selected, name: usDisplayName(selected, selected), exchange: selectedExchange });
  }
  ctx.signal?.throwIfAborted();
  const symbols = Array.from(new Set([...entries.map(e => e.symbol), selected].filter(Boolean)));
  let authority = currentUsAuthority(ctx);
  if (!authority) {
    return {
      overlay: {
        watchlistStatus: list.status,
        watchlist: entries.map(entry => ({
          code: entry.symbol,
          name: entry.name,
          exchange: entry.exchange,
          orderExchange: entry.symbol === selected ? selectedExchange : undefined,
          price: null,
          rate: null,
        })),
        tiles: [],
      },
      partialNote: "현재 거래 시간 확인 필요",
    };
  }
  let quotes: Record<string, OverseasQuote> = {};
  let quoteError: string | undefined;
  try {
    if (symbols.length) quotes = await withDeskRequestTimeout(ctx.signal, signal => getOverseasRealtimePrices(symbols, { signal, throwOnError: true }));
  } catch (error) {
    if (ctx.signal?.aborted || (error instanceof Error && error.name === "AbortError")) throw error;
    quoteError = errorMessage(error, "시세 조회 실패");
  }
  ctx.signal?.throwIfAborted();
  // A quote can arrive after the controller's last authority sample. Recheck
  // against a fresh server sample, never extend as_of or relax the source clock
  // guard. A changed session/generation cannot authorize this old request.
  if (Object.values(quotes).some(q => q.quoteFrame && !usCurrentQuoteAxis(q.quoteFrame, ctx.session, authority ?? undefined))) {
    const previous = authority;
    try {
      const start = performance.now();
      const raw = await withDeskRequestTimeout(ctx.signal, signal => apiGet(
        `/api/markets/overseas/session-authority?exchange=${previous.exchange}`, { signal },
      ));
      const refreshed = receiveSessionAuthority(raw, previous.exchange, start, performance.now(), Date.now());
      authority = refreshed.state === "available" &&
        refreshed.authority.authority_generation === previous.authority_generation &&
        refreshed.authority.active_session === previous.active_session &&
        refreshed.authority.trading_date === previous.trading_date
        ? refreshed.authority : null;
    } catch (error) {
      if (ctx.signal?.aborted || (error instanceof Error && error.name === "AbortError")) throw error;
      authority = null;
      quoteError = errorMessage(error, "현재 거래 시간 확인 실패");
    }
  }
  ctx.signal?.throwIfAborted();
  const valid = (symbol: string) => {
    const q = quotes[symbol];
    return q?.quoteFrame && usCurrentQuoteAxis(q.quoteFrame, ctx.session, authority ?? undefined) ? q : undefined;
  };
  const rows = new Map(symbols.flatMap(symbol => { const q=valid(symbol); return q ? [[symbol,q] as const] : []; }));
  const missing = symbols.filter(s => !rows.has(s));
  const notes = [quoteError, missing.length ? `시세 미수신 ${missing.length}종목` : undefined].filter(Boolean);
  const overlay: DeskDomainPatch["overlay"] = { watchlistStatus: list.status, tiles: [] };
  overlay.watchlist = entries.map(entry => {
    const q = rows.get(entry.symbol);
    return { code: entry.symbol, name: entry.name, exchange: entry.exchange, orderExchange: entry.symbol === selected ? selectedExchange : undefined, price: q?.price ?? null,
      quoteFrame: q?.quoteFrame, quoteValidatedAt: q ? Date.now() : undefined,
      rate: q && Number.isFinite(q.quoteFrame?.change_pct) ? Math.round(q.changePct*100)/100 : null };
  });
  const picked = rows.get(selected);
  if (picked) overlay.tiles = [
    { label: "시가", value: picked.open > 0 ? usdPrice(picked.open) : "―" },
    { label: "고가", value: picked.high > 0 ? usdPrice(picked.high) : "―", tone: picked.high > 0 ? "ds-up" : undefined },
    { label: "저가", value: picked.low > 0 ? usdPrice(picked.low) : "―", tone: picked.low > 0 ? "ds-down" : undefined },
    { label: "거래량", value: Number.isFinite(picked.quoteFrame?.acc_volume) || Number.isFinite(picked.quoteFrame?.trade_volume) ? usdQty(picked.volume) : "―" },
  ];
  return { overlay, partialNote: notes.join(" · ") || undefined, quoteError };
}

/* ── 종목 상단 요약 ─────────────────────────────────────────────────────── */
async function fetchHero(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  const symbol = normalizeSymbol(ctx.code);
  const authority = currentUsAuthority(ctx);
  const exchange = await actualExchangeOf(symbol);
  if (!exchange) throw new Error("거래소 확인 필요");
  const [quotes, detail] = await withDeskRequestTimeout(ctx.signal, (signal) =>
    Promise.all([
      getOverseasRealtimePrices([symbol], { signal }),
      getOverseasQuoteDetail(symbol, exchange, { signal }).catch(() => null),
    ]),
  );
  const quote = quotes[symbol];
  const d = authority && quote?.quoteFrame && usCurrentQuoteAxis(quote.quoteFrame, ctx.session, authority) ? quote : undefined;
  if (!d && !detail) throw new Error("종목 정보를 불러올 수 없습니다.");
  const rows: { label: string; value: string; tone?: string }[] = [];
  if ((detail?.fields.w52_high ?? 0) > 0) rows.push({ label: "52주 최고", value: usdPrice(detail?.fields.w52_high ?? 0), tone: "ds-up" });
  if ((detail?.fields.w52_low ?? 0) > 0) rows.push({ label: "52주 최저", value: usdPrice(detail?.fields.w52_low ?? 0), tone: "ds-down" });
  if ((detail?.fields.per ?? 0) !== 0) rows.push({ label: "PER", value: (detail?.fields.per ?? 0).toFixed(2) });
  if ((detail?.fields.eps ?? 0) !== 0) rows.push({ label: "EPS", value: usdPrice(detail?.fields.eps ?? 0) });
  if (rows.length === 0) throw new Error("표시할 요약 항목이 없습니다");
  return {
    overlay: { hero: { rows } },
    partialNote: detail
      ? undefined
      : "일부 종목 정보를 불러올 수 없습니다.",
  };
}

/* ── 캔들 (LS 해외 차트) ─────────────────────────────────────────────────
 * `unsettled` 는 싣지 않는다 — 서버 계약에 그 필드가 없기 때문이다. 분봉은
 * `planLiveBar` 의 "마지막 서버 봉 + n×버킷" 산술이 진행 중 봉을 판정하고,
 * 그 산술은 봉이 **시작 시각**으로 라벨돼 있어야 성립한다(그래서 `startTs`).  */

/** LS 봉 → 데스크 캔들. `startTs` 가 곧 차트 x축이다. */
export function toDeskCandles(
  bars: OverseasLsChartBar[],
  unsettledBarTs: number | null = null,
  deskChart: OverseasLsChartSeries["deskChart"] = null,
  deskChartReason = "desk_chart_missing",
  allSessions = false,
): DeskCandle[] {
  const observed = new Map(deskChart?.observedRows.map(row => [row.baseIndex, row]) ?? []);
  const projected = new Map(deskChart?.rows.map(row => [row.ts, row]) ?? []);
  const consumed = new Set<number>();
  const base = bars
    .map((bar, index): DeskCandle | null => {
      if (deskChart?.apiObservation && bar.startTs >= deskChart.apiObservation.api_authority_before) return null;
      const binding = observed.get(index);
      const projection = projected.get(bar.startTs);
      if (projection) consumed.add(projection.ts);
      // A receipt describes evidence, but a present API observation owns every
      // minute before its G3 boundary. A stale receipt cannot replace a
      // corrected API price or turn a real API row into "no trade".
      const apiOwned = deskChart?.apiObservation != null;
      if (!apiOwned && projection?.state === "no_trade") return null;
      const priceBearing = !apiOwned && (projection?.state === "final" || projection?.state === "forming");
      const open = priceBearing ? projection.open : bar.open;
      const high = priceBearing ? projection.high : bar.high;
      const low = priceBearing ? projection.low : bar.low;
      const close = priceBearing ? projection.close : bar.close;
      const volume = priceBearing ? projection.volume : bar.volume;
      if (open == null || high == null || low == null || close == null || volume == null) return null;
      return {
        time: bar.startTs,
        open,
        high,
        low,
        close,
        volume,
        ...((unsettledBarTs === bar.startTs || priceBearing && projection?.state === "forming") ? { unsettled: true } : {}),
        finality: priceBearing && projection?.state === "forming" ? "forming" : bar.finality,
        captureCoverage: bar.captureCoverage,
        tradingDate: projection?.tradingDate ?? bar.tradingDate,
        origin: (priceBearing ? projection?.origin : bar.origin) || undefined,
        ...(allSessions
          ? {
              marketSession: projection?.marketSession ?? binding?.marketSession ?? null,
              attribution: projection?.attribution ?? binding?.attribution ?? "unconfirmed",
              attributionReason: projection?.reason ?? binding?.reason ?? deskChartReason,
              evidenceState: apiOwned ? bar.finality : projection?.state ?? "unavailable",
              evidenceReason: projection?.reason ?? deskChartReason,
            }
          : {}),
      };
    })
    .filter((candle): candle is DeskCandle => candle !== null && candle.close > 0);
  const receiptOnly = [...projected.values()]
    // G3 gives every minute from the first request minute onward to the
    // socket. Receipt rows may describe that minute, but cannot seed its OHLCV.
    .filter((row) => !consumed.has(row.ts) && !deskChart?.apiObservation &&
      (row.state === "final" || row.state === "forming"))
    .map((row): DeskCandle | null => {
      if (row.open == null || row.high == null || row.low == null || row.close == null || row.volume == null) return null;
      return {
        time: row.ts,
        open: row.open,
        high: row.high,
        low: row.low,
        close: row.close,
        volume: row.volume,
        ...(row.state === "forming" ? { unsettled: true } : {}),
        finality: row.state === "forming" ? "forming" : "final",
        captureCoverage: "complete",
        tradingDate: row.tradingDate ?? undefined,
        origin: row.origin ?? undefined,
        ...(allSessions
          ? {
              marketSession: row.marketSession,
              attribution: row.attribution,
              attributionReason: row.reason,
              evidenceState: row.state,
              evidenceReason: row.reason,
            }
          : {}),
      };
    })
    .filter((candle): candle is DeskCandle => candle !== null && candle.close > 0);
  return normalizeCandleSeries(
    [...base, ...receiptOnly],
  );
}

function candleAuthority(series: OverseasLsChartSeries) {
  return {
    state: series.currentBarState,
    currentBarTs: series.currentBarTs,
    expectedBucket: series.expectedBucket ?? "",
    stateAsOf: series.stateAsOf ?? "",
    retryAt: series.retryAt ?? "",
    source: series.currentBarSource ?? "",
    tradingDate: series.tradingDate ?? "",
    expectedSourceAxis: series.expectedSourceAxis ?? "",
    liveLegOutcome: series.liveLegOutcome,
    liveLegRows: series.liveLegRows,
    skippedReason: series.skippedReason ?? "",
    providerErrorClass: series.providerErrorClass ?? "",
    providerErrorMessage: series.providerErrorMessage ?? "",
    finality: series.currentBarFinality ?? "",
    providerFinality: series.providerFinality ?? "unknown",
    providerCapturedAt: series.providerCapturedAt ?? "",
  } as const;
}

/**
 * N15-R3-2: only the D chart asks for the server forming envelope. W/M/Y and
 * minute charts never carry F ("D not entered" = no request, no display).
 */
export function usChartRequestsForming(period: string): boolean {
  return period === "D";
}

/** 세션별 봉 수 요약("주간거래 141 · 프리마켓 109 · …"). 화면 사유 문구용. */
function sessionCountsNote(bars: OverseasLsChartBar[]): string {
  const counts = new Map<UsSessionCode, number>();
  bars.forEach((bar) => {
    const code = usSessionOfBar(bar.startTs);
    counts.set(code, (counts.get(code) ?? 0) + 1);
  });
  return Array.from(counts.entries())
    .map(([code, n]) => `${usSessionLabel(code)} ${n}`)
    .join(" · ");
}

/**
 * 봉이 하나도 없을 때의 오버레이 — 목업으로 메우지 않고 빈 계열 + 사유.
 *
 * `axis` 도 함께 못박는다. 빈 계열에 직전 탭의 축이 남아 있으면 화면이
 * "세션으로 갈린 계열"이라고 말하는데 실제로는 아무 봉도 없는 상태가 된다.
 */
function emptyCandlePatch(
  reason: string,
  axis: DeskLiveAxis | null,
  authority?: ReturnType<typeof candleAuthority>,
  evidence?: IntradayDelivery,
  persistenceCoverage?: PersistenceCoverage,
): DeskDomainPatch {
  const candles: DeskCandle[] = [];
  return {
    overlay: {
      candles,
      indicators: buildDeskIndicators(candles),
      rsSeries: [],
      rsNote: "분봉 RS 미지원",
      candleAxis: axis,
      candleAuthority: authority,
      candleEvidence: evidence ?? null,
      persistenceCoverage: persistenceCoverage ?? null,
      liveBarPolicy: axis == null ? "off" : "server_authority",
      sessionFormingBar: null,
    },
    partialNote: reason,
  };
}

async function loadUsPeriodCandles(
  symbol: string,
  timeframe: string,
  period: RelativeStrengthPeriod,
  signal?: AbortSignal,
  validation?: DeskLiveContext["chartValidation"],
  formingRenew = false,
): Promise<{
  candles: DeskCandle[];
  note: string;
  authority: ReturnType<typeof candleAuthority>;
  evidence?: IntradayDelivery;
  persistenceCoverage: PersistenceCoverage;
  forming: SessionForming | null;
  periodicCheck: PeriodicCheck | null;
}> {
  const series = await loadUsChart(symbol, timeframe, signal, undefined, validation, formingRenew);
  const sourceNote = chartSourceNote(series);
  if (series.bars.length === 0 && (series.error || series.liveError || series.liveLegOutcome === "error")) throw new Error("차트 조회 실패");

  const dailyNote = "확정 D/W/M/Y는 정규장 기준 공식 봉";
  // 미장 D는 서버가 지목한 현재 권위 봉만 regular 틱 overlay 대상으로 삼는다.
  // 브라우저 날짜로 오늘 행을 고르지 않는다.
  const unsettledBarTs =
    period === "D" &&
    (series.currentBarState === "present" || series.currentBarState === "seeded")
      ? series.currentBarTs
      : null;
  const candles = toDeskCandles(series.bars, unsettledBarTs);
  if (candles.length > 0) {
    return {
      candles,
      note: [sourceNote, dailyNote].filter(Boolean).join(" · "),
      authority: candleAuthority(series),
      evidence: series.intradayEvidence,
      persistenceCoverage: series.persistenceCoverage,
      forming: series.sessionForming,
      periodicCheck: series.deskChart?.periodicCheck ?? null,
    };
  }

  return {
    candles: [],
    note: [
      sourceNote,
      emptySeriesNote({
        unitLabel: period === "D" ? "일봉" : period === "W" ? "주봉" : period === "M" ? "월봉" : "연봉",
        detail: series.emptyReason,
      }),
      series.currentBarState === "not_expected" ? undefined : "차트 다시 조회 중",
      dailyNote,
    ].filter(Boolean).join(" · "),
    authority: candleAuthority(series),
    evidence: series.intradayEvidence,
    persistenceCoverage: series.persistenceCoverage,
    forming: series.sessionForming,
    periodicCheck: series.deskChart?.periodicCheck ?? null,
  };
}

async function fetchCandles(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  const symbol = normalizeSymbol(ctx.code);
  await loadWatchlistEntries().catch(() => []);
  const period = (["D", "W", "M", "Y"].includes(ctx.timeframe)
    ? ctx.timeframe
    : null) as RelativeStrengthPeriod | null;

  if (period) {
    const stockPromise = loadUsPeriodCandles(symbol, ctx.timeframe, period, ctx.signal, ctx.chartValidation, ctx.formingRenew);
    // RS는 주문용 NASD/NYSE/AMEX 변환값이 아니라 워치리스트 원 거래소
    // NAS/NYS/AMS를 쓴다. 기존 exchangeOf의 NAS 기본 폴백은 시장을 지어내므로
    // 이 경로에서는 쓰지 않는다.
    const benchmark = usBenchmarkForExchange(
      await actualExchangeOf(symbol) ?? undefined,
    );
    if (!benchmark) {
      const stock = await stockPromise;
      const forming = period === "D" ? sessionFormingFromServer(stock.forming, symbol) : null;
      const periodic = periodicOutcome(stock.periodicCheck, ctx.chartValidation, stock.forming?.reason);
      return {
        retainOverlay: periodic.retain,
        overlay: {
          candles: stock.candles,
          indicators: buildDeskIndicators(stock.candles),
          rsSeries: [],
          rsNote: "거래소 확인 필요",
          candleAxis: null,
          candleAuthority: stock.authority,
          candleEvidence: stock.evidence ?? null,
          persistenceCoverage: stock.persistenceCoverage,
          sessionFormingBar: forming,
          liveBarPolicy: period === "D" ? "official_regular_daily" : "off",
        },
        partialNote: [periodic.note, stock.note, "RS 거래소 확인 필요"].filter(Boolean).join(" · "),
      };
    }

    const [stockResult, indexResult] = await Promise.allSettled([
      stockPromise,
      fetchRelativeStrengthIndex(benchmark, period),
    ]);
    if (stockResult.status === "rejected") throw stockResult.reason;
    const stock = stockResult.value;
    const forming = period === "D" ? sessionFormingFromServer(stock.forming, symbol) : null;
    const periodic = periodicOutcome(stock.periodicCheck, ctx.chartValidation, stock.forming?.reason);
    if (indexResult.status === "rejected") {
      return {
        retainOverlay: periodic.retain,
        overlay: {
          candles: stock.candles,
          indicators: buildDeskIndicators(stock.candles),
          rsSeries: [],
          rsNote: "지수 조회 실패",
          candleAxis: null,
          candleAuthority: stock.authority,
          candleEvidence: stock.evidence ?? null,
          persistenceCoverage: stock.persistenceCoverage,
          sessionFormingBar: forming,
          liveBarPolicy: period === "D" ? "official_regular_daily" : "off",
        },
        partialNote: [periodic.note, stock.note, "RS 지수 조회 실패"].filter(Boolean).join(" · "),
      };
    }
    const rsSeries = buildRelativeStrength(stock.candles, indexResult.value.points);
    const rsNote = rsSeries.length === 0 ? "공통 거래일 없음" : undefined;
    return {
      retainOverlay: periodic.retain,
      overlay: {
        candles: stock.candles,
        indicators: buildDeskIndicators(stock.candles),
        rsSeries,
        rsNote,
        candleAxis: null,
        candleAuthority: stock.authority,
        candleEvidence: stock.evidence ?? null,
        persistenceCoverage: stock.persistenceCoverage,
        sessionFormingBar: forming,
        liveBarPolicy: period === "D" ? "official_regular_daily" : "off",
      },
      partialNote: [
        periodic.note,
        stock.note,
        indexResult.value.note,
        rsNote ? `RS ${rsNote}` : undefined,
      ].filter(Boolean).join(" · ") || undefined,
    };
  }

  const series = await loadUsChart(
    symbol,
    ctx.timeframe,
    ctx.signal,
    ctx.candleLimit,
    ctx.chartValidation,
  );
  const sourceNote = chartSourceNote(series);
  const periodic = periodicOutcome(series.deskChart?.periodicCheck, ctx.chartValidation, null, true);
  if (periodic.retain) return { overlay: {}, retainOverlay: true, partialNote: periodic.note };

  // 조회 자체가 실패했으면 도메인 실패로 올려 직전 표시를 유지한다(사유는 status 칩).
  // 성공했는데 봉이 0 이면 그건 **실제 상태**라 빈 계열 + 사유로 남긴다(아래).
  if (series.bars.length === 0 && (series.error || series.liveError || series.liveLegOutcome === "error")) throw new Error("차트 조회 실패");
  // 부분 분봉을 그리면 직후 실시간 틱이 지표를 다시 계산하면서 과거 공백 양쪽을
  // 같은 MA/볼린저 창으로 잇는다. 서버가 미완을 증명한 계열은 아예 적용하지 않아
  // 직전 완전 계열을 유지한다. 추가 provider 호출이나 다른 축 폴백은 만들지 않는다.
  if (series.minute) {
    const axis: DeskLiveAxis | null = null;
    if (series.bars.length === 0) {
      return emptyCandlePatch(
        emptySeriesNote({
          axisLabel: seriesAxisLabel(axis),
          unitLabel: `${ctx.timeframe}봉`,
          detail: series.emptyReason,
        }),
        axis,
        candleAuthority(series),
        series.intradayEvidence,
        series.persistenceCoverage,
      );
    }
    const minutes = Number.parseInt(ctx.timeframe, 10);
    const notes: string[] = [];
    if (sourceNote) notes.push(sourceNote);
    if (periodic.note) notes.push(periodic.note);
    notes.push(`전 세션 ${series.bars.length}봉 · 시간 확인 ${Object.values(series.deskChart?.confirmedSessionCounts ?? {}).reduce((sum, value) => sum + value, 0)}봉 · 시간 미확인 ${series.deskChart?.unconfirmedCount ?? series.bars.length}봉`);
    notes.push("시각 기준: ET");
    if (!series.deskChart || series.deskChart.state !== "available") {
      notes.push("분봉 확인 필요");
    }
    if (series.truncated) notes.push("앞 구간 일부");
    if (!series.deskChart?.generations.policy) {
      notes.push("갱신 상태 확인 필요");
    }
    const daytimeNote = daytimeWindowNoteFor(series, "daytime");
    if (daytimeNote) notes.push(daytimeNote);
    const crossings = usSessionBoundaryCrossings(minutes);
    if (crossings.length > 0) {
      notes.push(`세션 경계 걸침 ${crossings.join("·")} ET`);
    }
    if (series.bars.length === 0) {
      return emptyCandlePatch(
        [`전 세션 봉 0 (${sessionCountsNote(series.bars)})`, ...notes]
          .filter(Boolean)
          .join(" · "),
        axis,
        candleAuthority(series),
        series.intradayEvidence,
        series.persistenceCoverage,
      );
    }
    const realMinutes = toDeskCandles(
      series.bars,
      null,
      series.deskChart,
      series.deskChartReason,
      true,
    );
    const { official, display, indicators } = minuteDisplayGridExact(minutes)
      ? minuteDisplayArrays(realMinutes, series.deskChart?.apiObservation, minutes)
      : {
          official: realMinutes,
          display: realMinutes,
          indicators: buildDeskIndicatorsWithGaps(realMinutes, minutes * 60),
        };
    const inferred = display.filter(row => row.estimate === "no_trade_display").length;
    const mixed = display.filter(row => row.estimate === "contains_estimated_minutes").length;
    if (inferred || mixed) notes.push(`표시용 ${inferred}봉 · 표시용 분봉 포함 ${mixed}봉 · 계산값`);
    return {
      overlay: {
        candles: display,
        officialCandles: official,
        indicators,
        candleAxis: axis,
        candleAuthority: candleAuthority(series),
        candleEvidence: series.intradayEvidence ?? null,
        persistenceCoverage: series.persistenceCoverage,
        deskChart: series.deskChart,
        sessionFormingBar: null,
        liveBarPolicy: "desk_all_sessions",
      },
      partialNote: notes.join(" · ") || undefined,
    };
  }

  // 기간봉은 위의 period 분기에서 처리한다. 여기까지 왔다면 알 수 없는 프레임이다.
  return emptyCandlePatch(
    emptySeriesNote({ unitLabel: "봉", detail: series.emptyReason }),
    null,
    candleAuthority(series),
  );
}

/* ── 호가 (LS 10호가 → 장외에는 NBBO 1호가 스냅샷) ───────────────────────
 * **세션을 요청 파라미터로 넘기지 않는다.** LS 미장 호가에는 국장 UH1 의
 * `krx_`/`nxt_`/`unt_` 같은 축 분해가 없고, 게이트웨이 `market=` 은 국장 거래소
 * 축으로 읽혀(`venueForMarket`) 미장 토큰이 전부 `krx` 로 떨어진다 — 넘기면
 * 호가가 통째로 걸러진다.
 *
 * ── 그래서 라벨은 "고른 탭"이 아니라 "이 책의 시각"에서 온다 (규칙 12) ──
 * 미장 호가 책은 **한 벌뿐**이고 항상 "지금 열린 세션"의 책이다. 여기에 사용자가
 * 고른 탭 이름을 붙이면 ET 10:30 에 프리마켓 탭을 누른 사용자가 살아 있는
 * 정규장 호가를 "오늘 프리마켓 호가"로 읽는다 — 세션 라벨 위조다. 그래서
 * 스냅샷이 실어 준 현지(ET) 시각으로 그 책의 세션을 판정해 적고, 고른 탭과
 * 다르면 **둘 다** 밝힌다. 시각을 못 얻으면 세션 이름을 아예 붙이지 않는다
 * (없는 사실을 라벨로 만들지 않는다).                                       */

async function fetchOrderbook(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  const symbol = normalizeSymbol(ctx.code);
  // Existing snapshot read also registers the selected desk's book demand.
  // The display response, not a receipt-derived local clock, proves date/session.
  const exchange = await actualExchangeOf(symbol);
  if (!exchange) throw new Error("거래소 확인 필요");
  await getOverseasOrderbookSnapshot(symbol, undefined, exchange, { signal: ctx.signal });
  return fetchLastDeskOrderbook({ ...ctx, code: symbol }, "us");
}

/* ── 당일 3분봉 ─────────────────────────────────────────────────────────
 * 차트와 **같은 캐시**를 소비한다(3분봉 + 일봉). 기간 탭이 3m 이면 차트와 요청이
 * 통째로 겹치고, 일봉은 아래 계산 지표와 겹친다 — 폴이 두 도메인에서 돌아도
 * 게이트웨이 홉은 최대 2 다(규칙 7).                                        */

/**
 * 봉 **시작 시각**의 ET 벽시계 "HH:MM".
 *
 * 종전에는 LS 가 준 `local_time` 원문을 그대로 썼는데, 그 원문의 의미가 서버
 * 버전에 달려 있다(신 서버=구간 시작, 구 서버=구간 끝). 그러면 같은 화면에서
 * 차트 x축(`startTs`)과 당일추이 눈금이 한 주기 어긋난다. 그래서 두 눈금 모두
 * `startTs` 하나에서 뽑는다.
 *
 * 로컬 시계로 지어내는 것이 아니다 — 서버가 준 epoch 을 `usSessionAt` 이
 * `Intl` 로 ET 벽시계로 옮길 뿐이고, 고정 오프셋(+13/+14)도 DST 분기도 없다
 * (시간표·존 변환은 `shared/us-session.ts` 한 곳).
 */
function etClockLabel(startTsSec: number): string {
  return usSessionAt(new Date(startTsSec * 1000)).etTime.slice(0, 5);
}

/**
 * 활성 세션의 **직전 거래일 종가**. 기준선(prevClose)에 쓴다.
 *
 * 일봉 계열에서 "당일 봉보다 앞선 마지막 봉"을 고른다. 미장 거래일은 ET 20:00 에
 * 시작해 자정을 넘기므로(야간 주간거래) 로컬 달력일로 비교하면 하루 어긋난다 —
 * 그래서 분봉이 실어 준 `tradingDate` 를 기준으로 자른다.
 */
function prevTradingClose(daily: OverseasLsChartBar[], tradingDate: string): number | null {
  const ymd = tradingDate.replace(/-/g, "");
  if (ymd.length !== 8) return null;
  for (let i = daily.length - 1; i >= 0; i--) {
    if (daily[i].localDate < ymd && daily[i].close > 0) return daily[i].close;
  }
  return null;
}

async function fetchIntraday(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  const symbol = normalizeSymbol(ctx.code);
  await loadWatchlistEntries().catch(() => null);
  const [minuteSeries, dailySeries] = await Promise.all([
    loadUsChart(symbol, "3m", ctx.signal, ctx.candleLimit),
    // 전일종가 전용 — KIS `price-detail.base` 를 대체한다. 계산 지표와 캐시를
    // 공유하므로 추가 홉이 실질적으로 0 이다.
    loadUsChart(symbol, "D", ctx.signal).catch(() => null),
  ]);
  if (minuteSeries.bars.length === 0 && (minuteSeries.error || minuteSeries.liveError || minuteSeries.liveLegOutcome === "error")) throw new Error("분봉 조회 실패");
  const notes: string[] = [];
  notes.push("전 세션 · 시각 기준: ET");
  if (!minuteSeries.deskChart || minuteSeries.deskChart.state !== "available") {
    notes.push("분봉 확인 필요");
  }
  if (minuteSeries.bars.length === 0) {
    // **실패가 아니라 사실이다** — "이 세션엔 체결이 없었다". 예외로 올리면
    // 훅이 status 만 바꾸고 `overlay.intraday` 는 그대로 두므로, 직전 세션 곡선이
    // 새 탭 라벨 아래 그대로 남는다(규칙 12 세션 혼입). 빈 계열을 실어 화면이
    // 실제로 비게 하고 사유만 남긴다 — `fetchCandles` 의 emptyCandlePatch 와 같은 규약.
    return {
      overlay: { intradayEvidence: minuteSeries.intradayEvidence ?? null, intraday: { points: [] } },
      partialNote: [
        `전 세션 3분봉 0봉 (${sessionCountsNote(minuteSeries.bars)})`,
        ...notes,
      ].join(" · "),
    };
  }

  // Server-fixed trading-date response is already bounded by days=1. Keep the
  // complete all-session chronology; a browser row cap would silently remove
  // daytime/premarket history.
  const recent = minuteSeries.bars;
  const bindings = new Map(
    minuteSeries.deskChart?.observedRows.map((row) => [row.baseIndex, row]) ?? [],
  );
  let volSum = 0;
  let pvSum = 0;
  const points = recent.map((bar, index) => {
    const binding = bindings.get(index);
    const confirmed = binding?.attribution === "confirmed";
    if (confirmed) {
      volSum += bar.volume;
      pvSum += bar.close * bar.volume;
    }
    const previous = index > 0 ? recent[index - 1] : undefined;
    const previousBinding = index > 0 ? bindings.get(index - 1) : undefined;
    // 눈금은 **구간 시작**의 ET 벽시계다 — 차트 x축(`startTs`)과 같은 값이라야
    // 같은 화면의 두 카드가 다른 시각을 가리키지 않는다.
    return {
      t: etClockLabel(bar.startTs),
      value: bar.close,
      volume: bar.volume,
      ts: bar.startTs,
      plotTs: bar.startTs,
      tsEnd: bar.endTs ?? undefined,
      gapBefore: !confirmed || previousBinding?.attribution === "unconfirmed" ||
        (previous?.endTs != null && previous.endTs < bar.startTs),
      marketSession: binding?.marketSession ?? null,
      attribution: binding?.attribution ?? "unconfirmed",
      attributionReason: binding?.reason ?? minuteSeries.deskChartReason,
    };
  });
  const tradingDate = minuteSeries.deskChart?.authority.trading_date ?? recent[recent.length - 1]?.tradingDate ?? "";
  const prevClose = dailySeries ? prevTradingClose(dailySeries.bars, tradingDate) : null;
  if (!(typeof prevClose === "number" && prevClose > 0)) {
    notes.push("전일종가 미수신 — 기준선 표시 안 함");
  }
  return {
    overlay: {
      intradayEvidence: minuteSeries.intradayEvidence ?? null,
      intraday: {
        points,
        vwap: volSum > 0 ? Math.round((pvSum / volSum) * 100) / 100 : null,
        ...(typeof prevClose === "number" && prevClose > 0 ? { prevClose } : {}),
        today: minuteSeries.deskChart?.range
          ? {
              startTs: minuteSeries.deskChart.range.fromTs,
              endTs: minuteSeries.deskChart.range.toTs,
              asOf: new Date(minuteSeries.deskChart.asOf * 1_000).toISOString(),
              tradingDate,
              coverage: "unavailable",
              status: minuteSeries.deskChart.reason,
            }
          : null,
      },
    },
    partialNote: notes.join(" · "),
  };
}

/**
 * 미장 세션별 저장 기록. exchange는 레코더 파일 경로의 정규 거래소 코드
 * (NAS/NYS/AMS)이며, 주간거래 BAQ/BAY/BAA는 기록 시 가격 조회에만 쓰인다.
 */
async function fetchIntradayHistory(
  ctx: DeskLiveContext,
  date?: string,
): Promise<DeskIntradayHistoryResult> {
  const symbol = normalizeSymbol(ctx.code);
  await loadWatchlistEntries();
  const session = activeUsSession(ctx.session);
  if (!session) throw new Error("미국 주식 저장 기록 세션을 확인할 수 없습니다");
  const exchange = await actualExchangeOf(symbol);
  if (!exchange) throw new Error("거래소 확인 필요");
  const response = await getRecordedTrendHistory({
    market: "overseas",
    symbol,
    session,
    exchange,
    ...(date ? { date } : {}),
  });
  if (response.status !== "success" || !response.data) {
    throw new Error(screenText(response.message, "미국 주식 저장 기록 조회 실패"));
  }
  return mapRecordedTrendHistory(
    response.data,
    (timestamp) => usSessionAt(new Date(timestamp)).etTime.slice(0, 5),
  );
}

/* ── 계산 지표 ─────────────────────────────────────────────────────────
 * **일봉에서만** 산출한다(kr.ts·구 데스크와 같은 규약) — 그래서 세션 탭과 무관
 * 하다. 당일 3분봉/차트와 같은 일봉 캐시를 공유하므로 추가 홉이 없다.       */
async function fetchTechnical(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  const symbol = normalizeSymbol(ctx.code);
  await loadWatchlistEntries().catch(() => null);
  const series = await loadUsChart(symbol, "D", ctx.signal);
  const daily = toDeskCandles(series.bars);
  if (daily.length < 30) {
    throw new Error(series.error || "지표 계산에 필요한 일봉이 부족합니다");
  }
  return mapTechnicalPatch(daily, usFmt);
}

/* ── 뉴스 — context-service headlines ───────────────────────────────────
 * KIS 해외 속보(`getOverseasBreakingNews`) 호출은 **제거했다**. 시장 전체
 * 헤드라인이라 종목 필터가 없었고, 원문 링크가 없어 전 행이 Yahoo 심볼 뉴스
 * **허브**로 갔다. context headlines 는 심볼 단위이고 원문 링크가 전건 실린다
 * (실측 us/NVDA 32건 전부 `link_status:"available"`). 매핑은 국장과 공용
 * (`live/headlines.ts`).                                                  */
const usContextFetchers = createContextFetchers({
  market: "us",
  normalizeCode: normalizeSymbol,
  news: fetchContextHeadlines,
  community: fetchContextCommunity,
  stockInfo: fetchContextStockInfo,
  financials: fetchContextFinancials,
});
async function fetchNews(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  return usContextFetchers.fetchNews(ctx);
}

/* ── 커뮤니티 — context-service community ───────────────────────────────
 * 게이트웨이 `getOverseasCommunity` 호출은 **제거했다**. context 패널은
 * StockTwits(감성 라벨 포함) + Reddit 두 소스를 싣는다. 다만 **양쪽 다 글 단위
 * 원문 링크가 없어**(백엔드가 permalink 을 만들지 않는다) 카드 링크는 실존
 * 허브(심볼 스트림 / 서브레딧)로 가고 그 사실을 소스 note 에 적는다.
 * 매핑은 국장과 공용(`live/community.ts`).                                */
async function fetchCommunity(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  return usContextFetchers.fetchCommunity(ctx);
}

/* ── 기업정보 — context-service company-overview / official / reports ───
 * 커버 범위가 국장보다 좁다(실측):
 *  · 기업개요  : Yahoo Finance 펀더멘털 — 시총/PER/PBR/EPS/베타/52주 등 라이브
 *  · 공시(SEC) : `status:"empty"`, filing_entries 0건 — **실제로 비어 있는 것**이라
 *                채우지 않고 빈 목록 + 사유로 남긴다
 *  · 리포트    : 원문 텍스트는 미제공이고 `action_entries`(브로커 등급 변경)만
 *                실데이터다 → 등급 변경 표로만 채운다(목표주가 없음)
 * 매핑은 국장과 공용(`live/stock-info.ts`).                               */
async function fetchStockInfo(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  return usContextFetchers.fetchStockInfo(ctx);
}

/* ── 재무 — context-service financials (us_finance/yfinance) ────────────
 * 매핑은 국장과 공용(`live/financials.ts`, market 파라미터만 다르다).
 * 손익 시계열·비율 3그룹·5개년 라이브. 재무상태/현금흐름은 최근 분기
 * 스냅샷, 자본변동표·포괄손익은 소스 미제공(빈 상태). 폴링 없음.        */
async function fetchFinancials(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  return usContextFetchers.fetchFinancials(ctx);
}

/* ── TradingAgents ─────────────────────────────────────────────────────── */
const fetchAgents = createAgentFetcher({
  normalizeCode: normalizeSymbol,
  emptyNote: "이 종목의 보고서가 아직 없습니다.",
  lookup: lookupTradingAgentsReports,
  reportPath: tradingAgentsReportHtmlPath,
});

/* ── 계좌 / 보유 ───────────────────────────────────────────────────────── */
async function fetchAccount(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  const orderExchange = await orderExchangeOf(ctx.code);
  if (!orderExchange) throw new Error("거래소 확인 필요");
  const [summary, infoRes] = await Promise.all([
    getOverseasBalanceSummary(orderExchange, "USD", undefined, ctx.session),
    // 브로커 표시명 근거 — account/info 는 4사 brokerFor 디스패치라
    // 미지정 표시명은 서버 provider 식별자로 보완한다.
    getAccountInfo().catch(() => null),
  ]);
  if (!summary) throw new Error("해외 잔고 조회 실패");
  const { totalEval, holdings } = mapAccountHoldings(summary.holdings, (h) => h.evalAmount, (h) => ({
    code: normalizeSymbol(h.symbol),
    name: h.symbol,
    qty: h.quantity,
    avgPrice: h.avgPrice,
    lastPrice: h.currentPrice,
    evalAmount: h.evalAmount,
    pnl: h.profitLoss,
    pnlRate: h.profitRate,
  }));
  const isToss = (infoRes?.data?.provider ?? getStoredExecutionBroker()) === "toss";
  const selected = normalizeSymbol(ctx.code);
  const rawMine = summary.holdings.find((h) => normalizeSymbol(h.symbol) === selected);
  return buildAccountPatch({
    account: {
      id: `${getStoredExecutionBroker()}-us`,
      cachedAt: summary.cachedAt,
      stale: summary.stale,
      staleReason: summary.staleReason,
      // "한국투자증권" 하드코딩 금지 — 키움/LS/토스 선택 시 실계좌가 남의
      // 명의로 표시된다. 정상 표시명을 보존하고 미지정만 provider/저장값으로 보완.
      broker: infoRes?.data?.provider_display?.trim() && infoRes.data.provider_display.trim() !== "미지정"
        ? infoRes.data.provider_display
        : infoRes?.data?.provider
          ? executionBrokerLabel(normalizeExecutionBrokerProvider(infoRes.data.provider))
          : executionBrokerLabel(getStoredExecutionBroker()),
      label: `${executionBrokerLabel(getStoredExecutionBroker())} 해외`,
      mode: "실전",
      accountNo: infoRes?.data?.account_no_full ?? infoRes?.data?.account_no ?? "—",
      productCode: infoRes?.data?.prod_code,
      cash: summary.cashAmount ?? null,
      cashState: summary.cashAmount == null ? "unavailable" : "actual",
      totalEvalStatus: summary.totalEvaluationStatus ?? "partial",
      ...(isToss ? { cashLabel: "주문가능 현금", cashState: summary.cashAmount == null ? "unavailable" as const : "actual" as const,
        cashReason: summary.cashAmount == null ? "USD 주문가능 현금 조회 실패" : undefined,
        totalEvalStatus: summary.totalEvaluationStatus ?? "partial" as const } : {}),
      // 토스의 미조회 null을 합계 매입금액·손익률 표시까지 보존한다.
      buyAmount: summary.totalBuyAmount,
      evalAmount: totalEval,
      totalEval: summary.totalEvaluation ?? null,
      unrealized: summary.totalProfitLoss,
      unrealizedRate: summary.totalProfitRate,
      realized: (infoRes?.data?.provider ?? getStoredExecutionBroker()) === "toss" ? null : summary.realizedProfitLoss,
      ...((infoRes?.data?.provider ?? getStoredExecutionBroker()) === "toss" ? { realizedStatus: "web_session_missing", realizedSource: "토스 웹", realizedAsOf: "" } : {}),
      ...(summary.realizedProfitLossCurrency ? { realizedCurrency: summary.realizedProfitLossCurrency } : {}),
      ...(summary.realizedProfitLossLabel ? { realizedLabel: summary.realizedProfitLossLabel } : {}),
    },
    holdings,
    selected,
    orderableQty: rawMine?.orderableQty,
    partialNote: [summary.stale ? "계좌 조회 지연 · 이전 조회 자료" : "", summary.cashAmount == null ? "현금 미조회 · 일부 평가" : ""].filter(Boolean).join(" · "),
  });
}

/* ── 주문 활동 (미체결 조회 — GET 전용) ────────────────────────────────── */
/**
 * 이력 행 상태 — 거부/취소 표시를 먼저 보고, 그 밖에는 KIS 상태 라벨 어휘를
 * 추측하지 않고 수량으로 판정한다(prcs_stat_name 문구는 문서화된 열거가 아니다).
 */
function usHistoryDeskStatus(row: OverseasOrderHistoryRow): DeskOrder["status"] {
  if (row.rejectReason || row.rejectReasonLabel) return "거부";
  if (row.reviseCancelCode === "02" || row.reviseCancelLabel.includes("취소")) return "취소";
  // An unknown quantity (null) is never confirmed as 0 (G1): it stays 「접수」.
  const { orderedQty, filledQty, remainingQty } = row;
  if (filledQty != null && remainingQty != null && filledQty > 0 && remainingQty > 0) return "부분체결";
  if (orderedQty != null && filledQty != null && remainingQty === 0 && orderedQty > 0 && filledQty >= orderedQty) {
    return "체결";
  }
  return "접수";
}

async function fetchOrders(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  // 미체결 + 당일 이력을 **같은 폴 주기에** 병렬 조회한다 — 추가 폴 금지(규칙 7,
  // 주기는 어댑터 intervals.orders 하나뿐이다).
  const exchange = await orderExchangeOf(ctx.code);
  if (!exchange) throw new Error("거래소 확인 필요");
  const symbol = normalizeSymbol(ctx.code);
  // "오늘"은 ET 거래일 기준 — KST 고정 오프셋 계산 금지(규칙 12).
  const range = recentNewYorkDateRange(1);
  if (getStoredExecutionBroker() === "kiwoom") {
    const date = range.end;
    const next = new Date(`${date.slice(0, 4)}-${date.slice(4, 6)}-${date.slice(6, 8)}T00:00:00Z`);
    next.setUTCDate(next.getUTCDate() + 1);
    range.end = next.toISOString().slice(0, 10).replaceAll("-", "");
  }
  const [pendingRes, historyRes] = await Promise.allSettled([
    getOverseasPendingOrders(exchange, undefined, ctx.session),
    // KIS inquire-ccnl 은 PDNO 필터를 받는다 — 이 이력은 계좌 전체가 아니라
    // **선택 종목** 기준이다(공백=전종목 조회는 실계좌 검증 전이라 쓰지 않는다).
    // 그 범위 차이는 아래 partialNote 로 화면에 남긴다.
    getOverseasOrderHistory(symbol, exchange, range.start, range.end, undefined, ctx.session),
  ]);

  const pendingOutcome =
    pendingRes.status === "rejected"
      ? { rows: null, error: pendingRes.reason as unknown }
      : pendingRes.value.supported
        ? { rows: pendingRes.value.orders, error: pendingRes.value.queryFailed || pendingRes.value.partial ? new Error("미체결 조회 지연") : null }
        : {
            rows: null,
            error: new Error(screenText(pendingRes.value.message, "해외 미체결 조회 미지원")),
          };
  const historyOutcome =
    historyRes.status === "rejected"
      ? { rows: null, error: historyRes.reason as unknown }
      : historyRes.value.supported
        ? { rows: historyRes.value.orders, error: historyRes.value.queryFailed || historyRes.value.partial ? new Error("주문 이력 조회 지연") : null }
        : {
            rows: null,
            error: new Error(screenText(historyRes.value.message, "해외 이력 조회 미지원")),
          };
  // 양쪽 다 실패 — 도메인 실패로 올려 화면에 실패 사유를 표시한다.
  if (pendingOutcome.error && historyOutcome.error && !pendingOutcome.rows && !historyOutcome.rows) throw pendingOutcome.error;

  const orders = mergeOrderRows(
    historyOutcome.rows,
    pendingOutcome.rows,
    (row) => ({
      time: orderTimeLabel(row.orderTime),
      side: row.sideLabel.includes("매도") || row.sideCode === "01" ? "매도" : "매수",
      priceType: row.orderedPrice > 0 ? "지정가" : "시장가",
      price: row.orderedPrice > 0 ? row.orderedPrice : null,
      qty: row.orderedQty,
      openQty: row.remainingQty,
      status: usHistoryDeskStatus(row),
      orderNo: row.orderNo,
      orderDate: row.orderDate,
      orderVenue: row.exchange || undefined,
      orgNo: row.orderBranchNo || undefined,
      code: normalizeSymbol(row.symbol),
    }),
    (order) => ({
      time: orderTimeLabel(order.orderTime),
      side: order.sideLabel.includes("매도") || order.sideCode === "01" ? "매도" : "매수",
      priceType: order.orderPrice > 0 ? "지정가" : "시장가",
      price: order.orderPrice > 0 ? order.orderPrice : null,
      qty: order.orderedQty,
      openQty: order.remainingQty,
      fromPending: true,
      status: order.rejectReason
        ? "거부"
        : order.filledQty != null && order.remainingQty != null && order.filledQty > 0 && order.remainingQty > 0
          ? "부분체결"
          : order.remainingQty === 0 && order.orderedQty != null && order.orderedQty > 0
            ? "체결"
            : "접수",
      orderNo: order.orderNo,
      orderDate: order.orderDate,
      orderVenue: order.exchange || undefined,
      code: normalizeSymbol(order.symbol),
    }),
  );

  return buildOrdersPatch({
    orders,
    pendingError: pendingOutcome.error,
    historyError: historyOutcome.error,
    historyUnsupported: historyRes.status === "fulfilled" && !historyRes.value.supported,
    timeLabel: (pendingRes.status === "fulfilled" && pendingRes.value.cachedAt) || (historyRes.status === "fulfilled" && historyRes.value.cachedAt) || (pendingOutcome.error || historyOutcome.error ? "시각 미확인" : nowTimeLabel()),
    // 부분 실패는 성공분만 싣고 그 사실을 남긴다. 전부 성공이어도 이력의 종목
    // 필터 범위는 고지한다 — 반쪽을 전체인 척하지 않는다.
    partialNote: pendingOutcome.error
      ? `미체결 조회 실패 — 선택 종목 당일 이력만 표시 (${errorMessage(pendingOutcome.error, "조회 실패")})`
      : historyOutcome.error
        ? `당일 이력 조회 실패 — 미체결만 표시 (${errorMessage(historyOutcome.error, "조회 실패")})`
        : "이력은 선택 종목 · 미체결은 계좌 전체",
  });
}

/* ── 시세 스트림 (md:tick) ──────────────────────────────────────────────
 * 게이트웨이 `/api/markets/realtime/stream` 은 국장 6자리 코드든 미장 심볼이든
 * **같은 채널**을 흘린다. 실측(2026-08-04 21:16 ET, 애프터 구간):
 *   `{"code":"TSLA","market":"us-nasdaq","feed_mode":"unified","price":321.47,
 *     "change":-0.61,"change_pct":-0.19,"trade_volume":3,"acc_volume":29923,
 *     "trade_time":"211614","session":"본장","recv_ts":…,"present":true}`
 * — `LsRealtimeQuote` 모양 그대로라 국장과 **같은 코드 경로**(live/stream.ts)를
 * 탄다. 종전에는 이 배선이 없어 선택 종목 1개짜리 체결 전용 연결만 있었고,
 * 그래서 미장 사이드바 시세와 스파크라인이 영구히 폴링/빈 칸이었다.
 *
 * ── 세션 파라미터를 넘기지 않는 이유 (치명적) ──────────────────────────
 * 게이트웨이는 `market=` 을 국장 거래소 축으로 읽고(`NX→nxt`, `UN→unified`,
 * **그 밖은 전부 krx**) 버스 축과 다르면 틱을 흘리지 않는다. 미장 세션 id 는
 * `daytime`/`pre`/`regular`/`after` 라 전부 `krx` 로 떨어져 통합 버스와 불일치 →
 * `serving:false` 로 프레임이 0건이 된다. 미장에는 거래소 축 개념이 없으므로
 * 파라미터를 생략한다(실측: 생략 시 `serving:true` + 실틱). 세션 순도는 요청이
 * 아니라 **프레임 자기서술**로 판정해야 한다 — 아래 참조.
 *
 * ── 프레임 축은 **세션**이다 (규칙 12 미장 확장분) ──────────────────────
 * `feed_mode:"unified"` 를 국장 통합(UN)으로 매핑하면 안 된다 — 그건 LS 피드
 * 모드일 뿐 거래소 축이 아니다. 미장 축은 **ET 시각 창**이고, 프레임이 이미
 * 자기 세션을 싣는다: ls-market-feed `sessions_us.go` 가 프레임의 현지 시각
 * (ovsdate/trdtm)으로 판정 → `redisbus.go` 가 `session_code` 로 발행 → 게이트웨이
 * `marketdata.Quote.SessionCode` → SSE 원문. 어휘는 계약본
 * `contracts/us-session-contract.json` 이라 `parseUsSessionCode` 가 그대로 받는다.
 *
 * 이 축이 **반드시** 필요한 이유: 이 어댑터는 분봉 계열을 세션 시각 창으로
 * 잘라서 준다. 축이 null 이면 차트가 "축 미상"으로 보고 **가격은 그대로 쓰므로**,
 * 프리마켓 탭(마지막 봉 09:27)에 정규장 틱(10:15)이 들어와 `planLiveBar` 가
 * 09:27 + n×버킷 = 10:15 에 봉을 연다 — 프리마켓 곡선 오른쪽에 정규장 봉이
 * 자란다. 축을 실으면 `DeskChartPanel` 이 `isTimeWindowAxis` 로 그 표본을
 * 통째로 버린다("없는 봉보다 틀린 봉이 나쁘다").                             */

/**
 * 틱 프레임 → 미장 세션 축. 근거 우선순위(전부 **프레임 자기서술**이다):
 *  1. `session_code` — 피드가 체결 시각으로 판정한 값. 지연·재전송에도 정확하다.
 *  2. `date` + `trade_time` — 피드가 현지 쌍을 싣는 경로(타임존 변환 없음).
 * 수신시각(`recv_ts`)은 세션/체결시각 근거가 아니므로 fallback으로 쓰지 않는다.
 *
 * `closed`(거래일이 주말)는 **창 판정으로 되돌린다** — 봉/틱이 존재한다는 것
 * 자체가 그 시각에 거래가 있었다는 뜻이라, 금요일 야간 주간거래를 통째로 버리면
 * 안 된다(`usSessionOfBar` 주석과 같은 근거).
 */
export function usFrameAxis(frame: LsTickFrame): DeskLiveAxis | null {
  const declared = parseUsSessionCode(frame.session_code ?? "");
  // The feed stamp is WTS-backed. Missing/unknown never regains weekday hours.
  return declared && declared !== "closed" ? declared : null;
}

/** Trading date carried by the original ET pair; receipt time is never used. */
export function usFrameTradingDate(frame: LsTickFrame): string | null {
  if (frame.tz !== "America/New_York") return null;
  const local = usSessionFromLocal(frame.date ?? "", frame.trade_time ?? "");
  const declared = parseUsSessionCode(frame.session_code ?? "");
  if (!local || !declared || declared === "closed") {
    return null;
  }
  const rawDate = `${frame.date ?? ""}`.replace(/\D/g, "");
  if (rawDate.length !== 8 || local.etDate.replace(/-/g, "") !== rawDate) return null;
  return local.tradingDate;
}

/**
 * GSC's original KST pair is converted to UTC and checked against the original
 * ET pair.  KST has no DST; the ET round-trip uses the shared timezone helper.
 * Any absent, normalized, or contradictory pair is unproven.
 */
export function usFrameTradeTs(frame: LsTickFrame): number | null {
  const kstDate = `${frame.kor_date ?? ""}`.replace(/\D/g, "");
  const kstTime = `${frame.kor_time ?? ""}`.replace(/\D/g, "").slice(0, 6);
  const etDate = `${frame.date ?? ""}`.replace(/\D/g, "");
  const etTime = `${frame.trade_time ?? ""}`.replace(/\D/g, "").slice(0, 6);
  if (
    frame.tz !== "America/New_York" ||
    kstDate.length !== 8 || kstTime.length !== 6 ||
    etDate.length !== 8 || etTime.length !== 6
  ) return null;
  const parts = [
    Number(kstDate.slice(0, 4)), Number(kstDate.slice(4, 6)), Number(kstDate.slice(6, 8)),
    Number(kstTime.slice(0, 2)), Number(kstTime.slice(2, 4)), Number(kstTime.slice(4, 6)),
  ];
  if (parts.some(part => !Number.isInteger(part))) return null;
  const [year, month, day, hour, minute, second] = parts;
  const millis = Date.UTC(year, month - 1, day, hour - 9, minute, second);
  if (!Number.isFinite(millis) || millis < 0) return null;
  // Reject Date.UTC normalization (e.g. 2026-02-31) before comparing ET.
  const kstRoundTrip = new Date(millis + 9 * 3_600_000).toISOString();
  if (
    kstRoundTrip.slice(0, 10).replace(/-/g, "") !== kstDate ||
    kstRoundTrip.slice(11, 19).replace(/:/g, "") !== kstTime
  ) return null;
  const et = usSessionAt(new Date(millis));
  if (et.etDate.replace(/-/g, "") !== etDate || et.etTime.replace(/:/g, "").slice(0, 6) !== etTime) {
    return null;
  }
  const declared = parseUsSessionCode(frame.session_code ?? "");
  const local = usSessionFromLocal(frame.date ?? "", frame.trade_time ?? "");
  if (!declared || declared === "closed" || !local) return null;
  return Math.floor(millis / 1000);
}

/** 실제 미장 SSE가 쓰는 normalizer. 회귀 테스트도 이 경로를 그대로 호출한다. */
export function toUsQuoteFrame(frame: LsTickFrame): DeskLiveQuoteFrame | null {
  return toLsQuoteFrame(frame, {
    normalizeCode: normalizeSymbol,
    axisOf: usFrameAxis,
    tradeTsOf: usFrameTradeTs,
    tradingDateOf: usFrameTradingDate,
  });
}

function openUsQuoteStream(
  ctx: DeskLiveStreamContext,
  onFrames: (frames: DeskLiveQuoteFrame[], syncedAt: string) => void,
  onDown: (error: string) => void,
): () => void {
  const codes = quoteStreamCodes(ctx, normalizeSymbol);
  return openLsQuoteStream({
    codes,
    normalizeCode: normalizeSymbol,
    axisOf: usFrameAxis,
    tradeTsOf: usFrameTradeTs,
    tradingDateOf: usFrameTradingDate,
    onFrames,
    onDown,
  });
}

/* ── 스파크라인 백필 ────────────────────────────────────────────────────
 * 국장과 **같은 소스**(트렌드 레코더 당일 계열)를 쓴다 — 시장별로 다른 건
 * `market` 파라미터뿐이다("데이터만 다른 같은 페이지"). 규칙 7: 구독 목록 전
 * 종목 1콜, 브로커 호출 0(레코더가 이미 30초마다 써 둔 파일을 읽는 것뿐이다).
 *
 * ── 세션을 넘기는 근거 (종전에는 넘기지 않았다) ─────────────────────────
 * 게이트웨이 `normalizeTrendSession` 이 예전에는 미장이면 무조건 빈 문자열을
 * 돌려줘 세션을 죽였다. 지금은 `ussession.Parse` 로 미장 토큰을 흡수하고,
 * 레코더도 세션이 열린 구간에만 `.../{symbol}/sessions/{session}/{date}.json`
 * 을 따로 쓴다(`market_trends.go` recordOverseasQuotes / seriesPath). 즉
 * **세션마다 실제로 다른 기록 창**이 존재한다 — 국장 regular/nxt/integrated 와
 * 같은 구조다.
 *
 * ── 레거시 계열 폴백 (적용 범위를 좁혀 명시) ────────────────────────────
 * 세션별 파일은 이 배선이 배포된 뒤 **장이 한 번 열려야** 생긴다. 그때까지
 * 세션 계열은 전부 비고, 곡선을 통째로 죽이면 사이드바가 얼어붙는다(규칙 14/15).
 * 그래서 세션 계열이 0건일 때만 세션 미분리 레거시 계열(ET 달력일 = 네 세션이
 * 섞인 하루)로 내려가고, **그 사실을 note 로 화면까지 내보낸다**(규칙 11).
 * 섞인 계열에 세션 라벨을 붙여 내보내지 않는다 — 사유가 함께 간다.
 * 이 폴백은 세션 파일이 생기는 순간 저절로 꺼진다.                          */
async function fetchSparkSeed(ctx: DeskLiveStreamContext): Promise<SparkSeedResult> {
  const codes = Array.from(
    new Set([...ctx.codes, ctx.code].map(normalizeSymbol).filter((s) => s.length > 0)),
  );
  const session = activeUsSession(ctx.session);
  const authority = currentUsAuthority(ctx);
  if (!session || !authority || session !== authority.active_session || codes.length === 0) {
    return { seeds: {}, note: "현재 거래 시간 확인 필요" };
  }

  const scoped = await fetchUsSessionSparkSeeds(codes, session, authority.trading_date as string);
  if (Object.keys(scoped).length > 0) {
    return { seeds: scoped, note: sparkMissingNote(codes, scoped, usSessionLabel(session)) };
  }
  return {
    seeds: {},
    note: "현재 세션의 가격 흐름을 기다리고 있습니다.",
  };
}

/** 미장 세션 계열 1콜 → 코드별 시드. 기록이 없는 코드는 **키를 만들지 않는다**. */
async function fetchUsSessionSparkSeeds(
  codes: string[],
  session: UsSessionCode,
  tradingDate: string,
): Promise<Record<string, SparkSeed>> {
  // `UsSessionCode` 의 `closed` 는 위에서 이미 걸러졌다(activeUsSession).
  const token = session as OverseasTrendSession;
  const response = await getOverseasTrendToday({
    session: token,
    symbols: codes,
    // 곡선 예산의 여유분(×4)만. 미장 전량은 종목당 2000점 = 워치리스트 1.2MB 다.
    points: SPARK_SEED_MAX_POINTS * 4,
  });
  if (`${response.date}`.replace(/\D/g, "") !== tradingDate.replace(/\D/g, "")) {
    return {};
  }
  const seeds: Record<string, SparkSeed> = {};
  for (const series of response.series) {
    const code = normalizeSymbol(series.symbol);
    if (!code) continue;
    const seed = sparkSeedFromPoints(series.points, response.date, SPARK_SEED_MAX_POINTS);
    if (seed) seeds[code] = seed;
  }
  return seeds;
}

/** 일부 종목만 비었을 때의 사유. 지어내지 않고 왜 비었는지만 남긴다. */
function sparkMissingNote(
  codes: string[],
  seeds: Record<string, SparkSeed>,
  sessionLabel: string,
): string | undefined {
  const missing = codes.filter((code) => !seeds[code]);
  if (missing.length === 0) return undefined;
  return `${sessionLabel} 가격 흐름 대기 ${missing.length}종목`;
}

/**
 * 체결통보 WS — **계좌/모드 단위** 스트림(선택 종목 무관). 미장 TR 은
 * H0GSCNI0(실전)/H0GSCNI9(모의) — 매핑 단일 소스는 구 화면과 같은
 * `overseas-market-utils.noticeTrIdForMode` 다. 연결/파싱은 `live/notice.ts`
 * 공용 배선(구 OverseasStocksPage 와 같은 경로). **수신 전용** — 주문
 * 전송/취소/정정 호출 없음(S3 범위).
 */
const openUsNoticeStream = createNoticeStream({
  trIdForMode: noticeTrIdForMode,
  normalizeCode: normalizeSymbol,
  openStream: openKisNoticeStream,
});

/* ── 어댑터 ────────────────────────────────────────────────────────────── */
export const usDeskLiveAdapter: DeskLiveAdapter = {
  market: "us",
  rules: US_RULES,
  // 스트림 프레임 코드와 화면 선택 코드를 같은 표기로 맞춘다. 게이트웨이가 어차피
  // 대문자화하지만(normalizeRealtimeCode) 키 일치를 우연에 맡길 이유가 없다.
  normalizeCode: normalizeSymbol,
  intervals: {
    quote: 5_000,
    hero: 60_000,
    candles: usChartCheckIntervalMs(),
    orderbook: 5_000,
    intraday: 60_000,
    technical: 300_000,
    // context-service 패널 도메인 — 국장과 같은 주기(서버 캐시 TTL 900초 기준).
    news: 900_000,
    community: 900_000,
    stockInfo: 900_000,
    agents: 300_000,
    account: 30_000,
    orders: 20_000,
  },
  fetchQuote,
  fetchHero,
  fetchCandles,
  periodicChartCheck: true,
  fetchOrderbook,
  // openTapeStream 은 **의도적으로 없다.** 체결 테이프는 아래 openQuoteStream 의
  // 프레임에서 만들어진다 — 같은 md:tick 채널을 두 연결로 받으면 순서 역전으로
  // 현재가가 뒤로 튄다(kr.ts 와 같은 근거). 훅도 두 필드를 배타적으로 다룬다.
  openQuoteStream: openUsQuoteStream,
  fetchSparkSeed,
  // 미장 시드는 **세션별로 다른 계열**이다 — 레코더가 세션이 열린 구간에만
  // `sessions/{session}/{date}.json` 을 따로 쓰기 때문이다(fetchSparkSeed 주석).
  // 이게 false 면 탭을 바꿔도 직전 세션 곡선이 그대로 남는다(규칙 12).
  sparkSeedSessionScoped: true,
  fetchIntraday,
  fetchIntradayHistory,
  fetchTechnical,
  // 수급(flow)은 미장에 없는 개념 — 탭 자체가 없다(어댑터에서도 생략).
  fetchNews,
  fetchCommunity,
  fetchStockInfo,
  fetchFinancials,
  fetchAgents,
  fetchAccount,
  fetchOrders,
  openNoticeStream: openUsNoticeStream,
};
