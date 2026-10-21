import { fetchLastDeskOrderbook, bookObservationLabel } from "./orderbook";
import { AUCTION_CAPABILITY, createAuctionReceiver, decodeAuction } from "./auction";
import type { IntradayDelivery } from "@/lib/api/intraday-http";
/**
 * 국장 라이브 어댑터 — LS 실시간 버스와 candle store만 사용.
 *
 * 반환 계약은 전부 `live/types.ts` 의 `DeskLiveAdapter` — `us.ts` 와 같은
 * 모양이라는 것이 국장/미장 공용화의 핵심이다.
 *
 * ── 세션 문맥 (CLAUDE.md 규칙 11·12·13 준수) ────────────────────────────
 *  - 시세·호가·분봉뿐 아니라 D/W/M/Y도 세션 탭 정규장=J / NXT=NX /
 *    통합=UN 을 market 파라미터로 **그대로** 전달한다. KRX·NXT는 별개
 *    거래소이고 각자의 공식 기간봉이 있으므로 기간봉을 J로 고정하지 않는다.
 *  - 장 마감/세션 공백이어도 선택 세션을 다른 축으로 바꾸지 않는다.
 *    비어 있으면 그 세션의 unavailable 상태를 그대로 표시한다.
 *  - 어느 주기에서도 선택 축의 응답을 다른 축으로 대체하지 않는다. 기간봉의
 *    라이브 틱 overlay는 active feed가 exact 축을 보증하지 못하므로 계속 끈다.
 *
 * 구독 종목 시세는 선택 세션의 LS 배치 1회만 사용한다.
 * 종목요약은 gateway cold 조회 3회와 별도로 성공-unavailable 응답만 400/800ms
 * 재조회한다. 끝까지 실패하면 fundamentals_unavailable_reason을 숨기지 않는다.
 */


import { KR_RULES } from "./market-rules";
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
import { getAccountInfo } from "@/lib/api/account";
import { ApiError, getStoredExecutionBroker, screenText } from "@/lib/api/client";
import type { AftermarketSupport } from "@/lib/api/aftermarket-support";
import type { PersistenceCoverage } from "@/lib/api/n7s9-lrh";
import { executionBrokerLabel, normalizeExecutionBrokerProvider } from "@/types/execution";
import {
  getCurrentPrice,
  getAuctionIndication,
  type AuctionIndication,
  getDailyLiveCandles,
  getInvestorFlow,
  getInvestorTimeTrend,
  getLsRealtimeInvestor,
  getLsRealtimeOrderbook,
  getLsRealtimePrices,
  getMinuteCandles,
  getTodayHistoryCacheMinutes,
  realtimeOrderbookStreamUrl,
  type LsRealtimeInvestorVenue,
  type PriceData,
  type SessionQuoteMarket,
} from "@/lib/api/market";
import {
  getOrderHistory,
  getOrdersAccount,
  getPendingOrders,
  type OrderHistoryRow,
} from "@/lib/api/orders";
import {
  lookupTradingAgentsReports,
  tradingAgentsReportHtmlPath,
} from "@/lib/api/trading-agents";
import {
  getDomesticTrendWatchlist,
  getRecordedTrendHistory,
} from "@/lib/api/trend-recorder";
import { normalizeDomesticStockCode } from "@/lib/domestic-stock-code";
import {
  formatPrice, formatShareCount, formatPercent,
  formatKstMinuteEpochMilliseconds,
  formatKstMinuteEpochSeconds,
} from "@/lib/markets/shared/desk-format";
import { normalizeCandleSeries } from "./candles";
import {
  emptySeriesNote,
  seriesAxisLabel,
  staleSeriesNote,
} from "./series-empty";
import { buildLsPriceData } from "./kr-quotes";
import {
  currentSeoulDateDigits,
  describeMarketStatus,
} from "@/lib/markets/domestic-market-time";
import type {
  DeskCandle,
  DeskFlow,
  DeskOrder,
  DeskPeerRow,
} from "../types";
import { fetchContextCommunity } from "./community";
import { fetchContextFinancials } from "./financials";
import { fetchContextHeadlines } from "./headlines";
import { fetchContextStockInfo } from "./stock-info";
import { retryUnavailableFundamentals } from "./fundamentals-retry";
import {
  buildDeskIndicators,
} from "./indicators";
import {
  buildInvestorSeriesPatch,
	investorBaselineReady,
  investorRealtimeFresh,
  mergeInvestorBaseline,
  mergeInvestorFrame,
  openDeskInvestorStream,
  resetInvestorSeries,
  type InvestorSeriesKey,
} from "./investor";
import {
  buildLsLadder,
  deriveOrderbookStrength,
  ladderSpread,
} from "./orderbook";
import {
  createFlushBuffer,
  openDeskSse,
  openLsQuoteStream,
  toLsQuoteFrame,
  type LsTickFrame,
} from "./stream";
import { fetchRecordedSparkSeeds, trendSessionOf } from "./spark";
import { openKisNoticeStream } from "./notice";
import {
  buildRelativeStrength,
  domesticBenchmarkForExchange,
  type RelativeStrengthPeriod,
} from "./relative-strength";
import { fetchRelativeStrengthIndex } from "./relative-strength-source";
import { waitForDeskRequest, withDeskRequestTimeout } from "./request-timeout";
import {
  errorMessage,
  nowTimeLabel,
  type DeskDomainPatch,
  type DeskLiveAdapter,
  type DeskLiveAxis,
  type DeskLiveBookFrame,
  type DeskLiveContext,
  type DeskLiveQuoteFrame,
  type DeskLiveSession,
  type DeskLiveStreamContext,
  type DeskIntradayHistoryResult,
} from "./types";

const krFmt = KR_RULES.fmt;
const krPrice = krFmt.price;

/**
 * 사용자가 고른 세션만 조회한다. 비어 있다는 사실은 다른 거래소/세션 값을
 * 사용할 근거가 되지 않는다.
 */
function selectedSessionMarket(session: DeskLiveSession): SessionQuoteMarket[] {
  if (session !== "J" && session !== "NX" && session !== "UN") {
    throw new Error(`국장 세션이 아닙니다: ${session}`);
  }
  return [session];
}

function fallbackNote(
  requested: DeskLiveSession,
  used: SessionQuoteMarket,
): string | undefined {
  return used === requested
    ? undefined
    : `선택: ${requested === "J" ? "정규장" : requested === "NX" ? "NXT" : "통합"} · 표시: ${used === "J" ? "정규장" : used === "NX" ? "NXT" : "통합"}`;
}

/* ── 구독 종목 캐시(5분) — 시세 폴링마다 워치리스트를 다시 읽지 않는다 ── */
// exchange 는 게이트웨이가 kospi|kosdaq 로 정규화해 내려주는 값이다
// (market_trends.go normalizeDomesticTrendExchange). 수급(투자자 추이)의
// 시장 축 판정에 그대로 쓰므로 시세용 code/name 과 함께 보존한다.
type WatchlistEntryLite = { code: string; name: string; exchange: string };
let watchlistCache: { at: number; entries: WatchlistEntryLite[] } | null = null;
const WATCHLIST_TTL_MS = 5 * 60_000;

async function loadWatchlistEntries(): Promise<WatchlistEntryLite[]> {
  if (watchlistCache && Date.now() - watchlistCache.at < WATCHLIST_TTL_MS) {
    return watchlistCache.entries;
  }
  const response = await getDomesticTrendWatchlist();
  const entries = (response.data?.entries ?? [])
    .map((entry) => ({
      code: normalizeDomesticStockCode(entry.code),
      name: entry.name,
      exchange: entry.exchange ?? "",
    }))
    .filter((entry) => entry.code.length === 6);
  watchlistCache = { at: Date.now(), entries };
  return entries;
}

/* ── 수급 시장/거래소 축 ────────────────────────────────────────────────── */

type InvestorMarket = "kospi" | "kosdaq";

const INVESTOR_MARKET_LABEL: Record<InvestorMarket, string> = {
  kospi: "코스피",
  kosdaq: "코스닥",
};

/** 세션 → t1602 exchgubun. 규칙 11: 통합/NXT 를 K 로 강제 다운그레이드하지 않는다. */
function investorExchange(session: DeskLiveSession): "K" | "N" | "U" {
  if (session === "J") return "K";
  if (session === "NX") return "N";
  return "U";
}

function investorSessionLabel(session: DeskLiveSession): string {
  if (session === "J") return "정규장";
  if (session === "NX") return "NXT";
  return "통합";
}

/**
 * 실시간(SSE/스냅샷) 타깃 venue. 조회형 exchange 와 **같은 문맥일 때만** 스트림을
 * 연다 — 다른 거래소 값을 한 시계열에 섞지 않기 위함(규칙 12).
 *
 * ── 세션 탭 × 시장 → 실시간 타깃 (규칙 11·12: 세션 문맥 그대로, 대체 금지) ──
 * ┌────────────┬────────┬──────────┬─────────────────┬───────────┬──────────┐
 * │ 세션 탭    │ 시장   │ exchange │ target id       │ LS tr_cd  │ tr_key   │
 * │ (DeskLive) │        │ (t1602)  │ ({venue}:{mkt}) │           │          │
 * ├────────────┼────────┼──────────┼─────────────────┼───────────┼──────────┤
 * │ 정규장 J   │ 코스피 │ K        │ krx:kospi       │ BMT       │ 001      │
 * │ 정규장 J   │ 코스닥 │ K        │ krx:kosdaq      │ BMT       │ 301      │
 * │ NXT    NX  │ 코스피 │ N        │ nxt:kospi       │ NBT       │ N001     │
 * │ NXT    NX  │ 코스닥 │ N        │ nxt:kosdaq      │ NBT       │ N301     │
 * │ 통합   UN  │ 코스피 │ U        │ unified:kospi   │ UBT       │ U001     │
 * │ 통합   UN  │ 코스닥 │ U        │ unified:kosdaq  │ UBT       │ U301     │
 * └────────────┴────────┴──────────┴─────────────────┴───────────┴──────────┘
 *
 * 근거: BMT/UBT U001 은 LS 스펙 열거(확정). 나머지 3종은 2026-08-03 09:03~09:11
 * 장중 실측으로 승격됐다 — 대조군 BMT 001 이 살아 있는 정규장에서 타깃당 16프레임,
 * ex_upcode 에코 일치, 주체 12종 제로섬 잔차 0~1. 특히 같은 tjjtime 프레임 대조에서
 * **U301 == BMT 301 + N301** 이 12개 주체 전부 정확히 성립해(U301 == N301 은 거짓)
 * 통합이 NXT 사본이 아니라 진짜 합산 스트림임이 확인됐다. 프리마켓 관측에서
 * U301 == N301 이었던 건 그 시간대 KRX 기여분이 0 이었기 때문이다.
 *
 * 이 표는 피드 investorCatalog(ls-market-feed/investor.go) 와 게이트웨이
 * 허용목록(handlers/market_redis_investor.go)과 **함께** 갱신해야 하는 커플링
 * 지점이다. 매핑이 없는 조합(null)은 스트림을 열지 않고 조회형 60초 폴링만
 * 유지한다 — 임의로 다른 거래소 값으로 대체하지 않는다(규칙 11).
 *
 * 주의: 게이트웨이 허용목록에 있다는 것은 **요청이 통과한다**는 뜻일 뿐, 그 순간
 * 프레임이 흐른다는 보장이 아니다(장 마감·피드 정지 구간에는 스트림이 열린 채
 * 하트비트만 온다). 그래서 note 문구는 매핑이나 응답코드가 아니라 **실제 프레임
 * 수신 여부**를 근거로 쓴다(investorSeriesNote ← investorRealtimeFresh).
 */
const INVESTOR_REALTIME_VENUE: Record<
  "K" | "N" | "U",
  Record<InvestorMarket, LsRealtimeInvestorVenue | null>
> = {
  K: { kospi: "krx", kosdaq: "krx" },
  N: { kospi: "nxt", kosdaq: "nxt" },
  U: { kospi: "unified", kosdaq: "unified" },
};

function investorRealtimeVenue(
  exchange: "K" | "N" | "U",
  market: InvestorMarket,
): LsRealtimeInvestorVenue | null {
  return INVESTOR_REALTIME_VENUE[exchange][market];
}

/** venue → LS 실시간 TR 코드. note 에 실제 스트림 이름을 그대로 적기 위한 표. */


/**
 * 카드 note — 시장 라벨·소스·단위를 한 줄로. 패널은 이 문자열만 표시한다.
 *
 * `live` 는 "이 문맥의 곡선에 실시간 프레임이 실제로 반영되고 있는가"다
 * (investorRealtimeFresh). venue 매핑 유무로 쓰지 않는 이유: 게이트웨이가 아직
 * 그 타깃을 열지 않았거나 장 마감이라 프레임이 없는 구간에서 "+ NBT 실시간" 이라고
 * 적으면 화면이 거짓 경로를 광고하게 된다.
 */
function investorSeriesNote(
  market: InvestorMarket,
  exchange: "K" | "N" | "U",
  venue: LsRealtimeInvestorVenue | null,
  live: boolean,
  baselineSource: string,
): string {
  const axis = baselineSource === "kis" || exchange === "K" ? "KRX" : exchange === "N" ? "NXT" : "통합";
  return `${INVESTOR_MARKET_LABEL[market]} 시장 전체 · ${axis} · ${venue && live ? "실시간" : "60초마다 조회"} · 억원`;

}

/* ── 선택 종목 소속 시장 판정(캐시) ──────────────────────────────────────
 * 코스피/코스닥은 t1602 market 파라미터이자 실시간 타깃 id 의 일부다.
 * 근거 순서:
 *   (1) 모듈 캐시,
 *   (2) LS 스냅샷(md:last)의 market — **유일한 확정 근거 소스**,
 *   (3) 워치리스트 응답의 exchange — LS 버스 미가동 시의 폴백,
 *   (4) 둘 다 없으면 코스피 폴백 + 사유를 partialNote 로 남긴다.
 *
 * (3)을 1순위로 올리면 안 된다: 워치리스트 exchange 는 게이트웨이
 * normalizeDomesticTrendExchange(market_trends.go)가 정규화한 값이고, 그 함수는
 * "kosdaq" 이 아닌 모든 입력(빈 값·미상값·오타)을 **kospi 로 접는다**. 그러면
 * exchange 가 비어 있는 코스닥 종목이 확정값처럼 코스피로 판정돼 캐시에 박히고,
 * 진짜 근거인 LS 스냅샷은 조회조차 되지 않는다.
 *
 * 캐시 TTL 을 근거별로 나눈다 — 확정 근거(LS)는 10분, 폴백은 30초. 폴백을 길게
 * 잡으면 장이 열려 LS 가 살아난 뒤에도 오판정이 유지되고, 아예 캐시하지 않으면
 * 폴링(fetchFlow)과 스트림(openFlowStream)이 서로 다른 시장으로 갈려 한 카드에
 * 두 시장 값이 교대로 들어온다(규칙 12).
 */
type InvestorMarketSource = "ls" | "watchlist" | "fallback";
const investorMarketCache = new Map<
  string,
  { at: number; market: InvestorMarket; source: InvestorMarketSource; note?: string }
>();
const INVESTOR_MARKET_TTL_MS = 10 * 60_000;
const INVESTOR_MARKET_FALLBACK_TTL_MS = 30_000;

function toInvestorMarket(value: string | undefined): InvestorMarket | null {
  const normalized = (value ?? "").trim().toLowerCase();
  return normalized === "kospi" || normalized === "kosdaq" ? normalized : null;
}

function cacheInvestorMarket(
  code: string,
  market: InvestorMarket,
  source: InvestorMarketSource,
  note?: string,
): { market: InvestorMarket; note?: string } {
  investorMarketCache.set(code, { at: Date.now(), market, source, note });
  return note ? { market, note } : { market };
}

async function resolveInvestorMarket(
  code: string,
): Promise<{ market: InvestorMarket; note?: string }> {
  const cached = investorMarketCache.get(code);
  if (cached) {
    const ttl =
      cached.source === "ls" ? INVESTOR_MARKET_TTL_MS : INVESTOR_MARKET_FALLBACK_TTL_MS;
    if (Date.now() - cached.at < ttl) {
      return cached.note ? { market: cached.market, note: cached.note } : { market: cached.market };
    }
  }
  try {
    // 게이트웨이 Redis 읽기 1콜 — 증권사 호출량에는 영향이 없다(규칙 7).
    const ls = await getLsRealtimePrices([code]);
    const fromQuote = toInvestorMarket(ls.quotes?.[0]?.market);
    if (fromQuote) return cacheInvestorMarket(code, fromQuote, "ls");
  } catch {
    // LS 버스 미가동(장 마감 등) — 아래 워치리스트 폴백이 이어받는다.
  }
  try {
    const entry = (await loadWatchlistEntries()).find((e) => e.code === code);
    const fromWatchlist = toInvestorMarket(entry?.exchange);
    if (fromWatchlist) {
      return cacheInvestorMarket(
        code,
        fromWatchlist,
        "watchlist",
        `${code} 소속 시장 확인 필요`,
      );
    }
  } catch {
    // 워치리스트 조회 실패 — 폴백으로 떨어진다.
  }
  // 판정 불가. KP200 같은 지수/파생 코드가 여기로 온다. 짧은 TTL 로만 캐시해
  // 폴링/스트림이 같은 판정을 쓰되, 장이 열리면 LS 스냅샷으로 다시 판정된다.
  return cacheInvestorMarket(
    code,
    "kospi",
    "fallback",
    `${code} 소속 시장 판정 불가 — 코스피 기준 수급 표시`,
  );
}

/**
 * 수급 시계열 문맥 전환. 폴링(fetchFlow)과 스트림(openFlowStream)이 같은
 * 판정을 공유하므로 어느 쪽이 먼저 불려도 결과가 같다(멱등).
 * 문맥이 바뀌면 직전 키의 시계열을 통째로 버린다 — 다른 거래소/시장 값이
 * 한 곡선에 섞이지 않게(규칙 12).
 */
let lastInvestorSeriesKey: InvestorSeriesKey | null = null;
function switchInvestorSeriesKey(next: InvestorSeriesKey): void {
  if (lastInvestorSeriesKey && lastInvestorSeriesKey !== next) {
    resetInvestorSeries(lastInvestorSeriesKey);
  }
  lastInvestorSeriesKey = next;
}

/**
 * 지금 카드가 그리고 있는 시계열 키. 스트림 콜백이 자기 키가 아직 유효한지
 * 확인하는 데 쓴다 — 구독 시점에 고정된 키로 계속 쓰면 폴링이 재판정한 뒤
 * 죽은 버킷(고아)에 append 하게 된다.
 */
function currentInvestorSeriesKey(): InvestorSeriesKey | null {
  return lastInvestorSeriesKey;
}

/* ── 시세 (선택 세션 LS 배치 1회) ─────────────────────────────────────── */
async function fetchQuote(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  let entries: WatchlistEntryLite[] = [];
  let watchlistError: string | undefined;
  try {
    entries = await loadWatchlistEntries();
  } catch (error) {
    watchlistError = "구독 종목 목록 조회 실패 — 기존 목록 유지";
    void error;
  }

  const selected = normalizeDomesticStockCode(ctx.code);
  const codes = Array.from(
    new Set([...entries.map((e) => e.code), selected].filter(Boolean)),
  );
  if (codes.length === 0) throw new Error("조회할 종목이 없습니다");

  const quotes = new Map<string, PriceData>();
  try {
    // 활성 세션 축을 넘긴다 — 버스가 그 축을 싣지 않으면 게이트웨이가
    // present:false 로 비우고 그대로 unavailable로 남긴다.
    // 예전에는 축 없이 불러 통합값에 요청 세션 라벨만 찍혔다(규칙 12 위반).
    const ls = await withDeskRequestTimeout(ctx.signal, (signal) =>
      getLsRealtimePrices(codes, ctx.session as SessionQuoteMarket, { signal }),
    );
    for (const quote of ls.quotes ?? []) {
      // buildLsPriceData 는 LS feed_mode 를 그대로 축으로 쓴다 — 라벨 위조 없음.
      const built = buildLsPriceData(quote, ctx.session as SessionQuoteMarket);
      if (built) quotes.set(built.code, built.data);
    }
  } catch (error) {
    if (ctx.signal?.aborted) throw error;
    // LS 버스 미가동(장 마감 등) — 다른 원천이나 세션으로 자동 폴백하지 않는다.
  }


  const overlay: DeskDomainPatch["overlay"] = {};
  const notes: string[] = [];
  if (watchlistError) notes.push(watchlistError);

  // Membership is independent of quote availability, including a cold closed-market visit.
  if (!watchlistError) {
    overlay.watchlist = entries.map((entry) => ({
      code: entry.code, name: entry.name, exchange: entry.exchange,
      price: quotes.get(entry.code)?.price ?? null,
      rate: quotes.get(entry.code)?.change_rate ?? null,
    }));
    overlay.watchlistStatus = { state: entries.length ? "ready" : "empty" };
  } else {
    overlay.watchlistStatus = { state: "error", reason: "종목 목록 조회 실패" };
  }

  const picked = quotes.get(selected);
  if (picked) {
    overlay.tiles = [
      { label: "시가", value: formatPrice(picked.open ?? 0) },
      { label: "고가", value: formatPrice(picked.high), tone: "ds-up" },
      { label: "저가", value: formatPrice(picked.low), tone: "ds-down" },
      { label: "거래량", value: formatShareCount(picked.volume) },
    ];
  } else {
    notes.push("선택 종목 시세를 받지 못했습니다");
  }

  return { overlay, quoteError: quotes.size === 0 ? "시세 조회 실패" : undefined, partialNote: notes.join(" · ") || undefined };
}

/* ── 종목 상단 요약 ─────────────────────────────────────────────────────── */
/** 원 단위 금액을 조/억 축약 표기. */
function fmtKrwCompact(won: number): string {
  if (won >= 1e12) {
    const jo = Math.floor(won / 1e12);
    const eok = Math.round((won - jo * 1e12) / 1e8);
    return eok > 0 ? `${jo.toLocaleString("ko-KR")}조 ${eok.toLocaleString("ko-KR")}억` : `${jo.toLocaleString("ko-KR")}조`;
  }
  if (won >= 1e8) return `${Math.round(won / 1e8).toLocaleString("ko-KR")}억`;
  return krPrice(won);
}

/*
 * `/api/domestic-stock/quote/price/{code}` 공유 캐시.
 *
 * hero(30초)와 인트라데이(60초) 두 도메인이 **같은 URL 을 각자 폴링**하고 있었다.
 * 게이트웨이는 선택 세션의 LS 스냅샷만 주므로 응답은 두 도메인에 동일하다.
 * 클라이언트 캐시가 없어 60초마다 한 번은 같은 요청이 두 번
 * 나갔다(규칙 7). 짧은 창으로 그 중복만 접는다 — hero 의 30초 갱신 주기 자체는
 * 그대로 유지되도록 TTL 을 그보다 짧게 둔다.
 *
 * 세션 축이 키에 들어가야 한다: 통합/NXT/정규장은 서로 다른 응답이고, 섞으면
 * 다른 세션 값을 덮어쓰는 규칙 12 위반이 된다.
 */
type PriceCacheEntry = { at: number; promise: ReturnType<typeof sharedPriceRequest> };
const priceCache = new Map<string, PriceCacheEntry>();
const PRICE_SHARE_TTL_MS = 20_000;

function sharedPriceRequest(code: string, session: DeskLiveContext["session"]) {
  return withDeskRequestTimeout(undefined, (signal) =>
    getCurrentPrice(code, undefined, session as SessionQuoteMarket, { signal }),
  );
}

function sharedCurrentPrice(code: string, session: DeskLiveContext["session"]) {
  const key = `${code}|${session}`;
  const hit = priceCache.get(key);
  if (hit && Date.now() - hit.at < PRICE_SHARE_TTL_MS) return hit.promise;
  // 실제 HTTP는 캐시 엔트리 소유의 20초 타이머로 끊는다. 개별 도메인의 abort를
  // 여기에 직접 물리면 hero가 정리될 때 intraday까지 같은 취소를 뒤집어쓴다.
  const promise = sharedPriceRequest(code, session);
  // 실패한 응답을 캐시에 남기면 다음 회차까지 같은 실패를 되돌려준다.
  promise.catch(() => {
    if (priceCache.get(key)?.promise === promise) priceCache.delete(key);
  });
  priceCache.set(key, { at: Date.now(), promise });
  // 종목을 옮겨 다녀도 무한히 자라지 않게 가장 오래된 항목부터 버린다.
  if (priceCache.size > 8) priceCache.delete(priceCache.keys().next().value as string);
  return promise;
}

function invalidateSharedCurrentPrice(code: string, session: DeskLiveContext["session"]): void {
  priceCache.delete(`${code}|${session}`);
}

async function fetchHero(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  // 활성 세션 축을 그대로 넘긴다 — hero 가 J 고정이던 시절엔 통합 탭에서
  // 정규장 거래량(5,432,833)이 타일의 통합 거래량(9,174,994) 옆에 같이 떴다.
  const code = normalizeDomesticStockCode(ctx.code);
  const response = await retryUnavailableFundamentals(
    async (attempt) => {
      // 성공-unavailable 응답도 20초 공유 캐시에 있으므로 backoff 재조회 직전에만
      // 그 exact 세션 키를 버린다. 다른 종목/세션과 인트라데이 소비자는 건드리지 않는다.
      if (attempt > 0) invalidateSharedCurrentPrice(code, ctx.session);
      return waitForDeskRequest(sharedCurrentPrice(code, ctx.session), ctx.signal);
    },
    { signal: ctx.signal },
  );
  const data = response.data;
  if (response.status !== "success" || !data) {
    throw new Error(screenText(response.message, "시세 상세 조회 실패"));
  }
  const rows: { label: string; value: string; tone?: string }[] = [];
  if (data.volume > 0) rows.push({ label: "거래량", value: formatShareCount(data.volume) });
  if ((data.turnover ?? 0) > 0) rows.push({ label: "거래대금", value: fmtKrwCompact(data.turnover ?? 0) });
  if (data.w52_high != null && data.w52_high > 0) rows.push({ label: "52주 최고", value: formatPrice(data.w52_high), tone: "ds-up" });
  if (data.w52_low != null && data.w52_low > 0) rows.push({ label: "52주 최저", value: formatPrice(data.w52_low), tone: "ds-down" });
  // market_cap이 제공되면 이미 원 단위다. LS에 없는 펀더멘털은 0으로 생략한다.
  if ((data.market_cap ?? 0) > 0) rows.push({ label: "시가총액", value: fmtKrwCompact(data.market_cap ?? 0) });
  if ((data.per ?? 0) !== 0) rows.push({ label: "PER", value: `${data.per?.toFixed(2)}배` });
  if ((data.pbr ?? 0) !== 0) rows.push({ label: "PBR", value: `${data.pbr?.toFixed(2)}배` });
  if ((data.eps ?? 0) !== 0) rows.push({ label: "EPS", value: formatPrice(data.eps ?? 0) });
  if ((data.foreign_ownership ?? 0) > 0) rows.push({ label: "외국인 지분율", value: formatPercent(data.foreign_ownership ?? 0, false) });
  if (rows.length === 0) throw new Error("표시할 요약 항목이 없습니다");
  return {
    overlay: { hero: { rows } },
    partialNote: data.fundamentals_unavailable
      ? `한투 종목요약 미제공 — 52주·시총·PER/PBR/EPS를 표시할 수 없습니다${data.fundamentals_unavailable_reason ? ` (${data.fundamentals_unavailable_reason})` : ""}`
      : data.fundamentals_partial
        ? "한투 종목요약 일부 자료만 제공됨 — 없는 항목은 생략"
        : rows.length < 8
          ? "응답에 없는 항목은 생략"
          : undefined,
  };
}

/* ── 캔들 (분봉=캔들스토어+LS 병합, 일봉=DB 캔들스토어) ────────────────── */

/**
 * 축 루프 한 바퀴의 결과. 백엔드 3상태(`LiveBarProbe` / `empty_kind`)를 그대로
 * 프론트에 이식한 것이다.
 *  - 봉이 있다        → 그 축을 쓴다.
 *  - `axis_empty`     → **그 축엔 자료가 없다는 확정 답** → 폴백을 멈추고 고지한다.
 *  - 그 밖(조회 실패 / `not_ingested` / `window`) → 더 넓은 문맥으로 폴백(규칙 13).
 */
type KrAxisSeries = {
  candles: DeskCandle[];
  usedMarket: SessionQuoteMarket;
  /** 폴백을 멈춘 근거 문장(빈 계열일 때만). */
  emptyNote?: string;
  /** 계열이 얼어 있을 때의 고지(봉이 있어도 붙는다). */
  staleNote?: string;
  authority: ReturnType<typeof krCandleAuthority>;
  evidence?: IntradayDelivery;
  aftermarketSupport: AftermarketSupport | null;
  persistenceCoverage?: PersistenceCoverage;
};

function krCandleAuthority(facts: {
  current_bar_state?: "present" | "not_expected" | "missing_retryable" | "seeded";
  current_bar_ts?: number | null;
  expected_bucket?: string | null;
  state_as_of?: string | null;
  retry_at?: string | null;
  current_bar_source?: string | null;
  trading_date?: string | null;
  expected_source_axis?: "K" | "N" | "U" | "official_regular" | null;
  live_leg_outcome?: "bars" | "no_row" | "skipped" | "error" | null;
  live_leg_rows?: number | null;
  skipped_reason?: string | null;
  provider_error_class?: string | null;
  provider_error_message?: string | null;
  current_bar_finality?: "forming" | "provisional" | "final" | null;
}) {
  return {
    state: facts.current_bar_state ?? "missing_retryable",
    currentBarTs: facts.current_bar_ts ?? null,
    expectedBucket: facts.expected_bucket ?? "",
    stateAsOf: facts.state_as_of ?? "",
    retryAt: facts.retry_at ?? "",
    source: facts.current_bar_source ?? "",
    tradingDate: facts.trading_date ?? "",
    expectedSourceAxis: facts.expected_source_axis ?? "",
    liveLegOutcome: facts.live_leg_outcome ?? "error",
    liveLegRows: facts.live_leg_rows ?? 0,
    skippedReason: facts.skipped_reason ?? "",
    providerErrorClass: facts.provider_error_class ?? "",
    providerErrorMessage: facts.provider_error_message ?? "",
    finality: facts.current_bar_finality ?? "",
  } as const;
}

/** 다른 탭에서 같은 종목을 볼 수 있다는 안내 — 빈 축 고지의 마지막 절. */
function otherAxisHint(market: SessionQuoteMarket): string {
  return market === "J"
    ? "NXT·통합 탭에서 같은 종목을 볼 수 있습니다"
    : market === "NX"
      ? "정규장·통합 탭에서 같은 종목을 볼 수 있습니다"
      : "정규장·NXT 탭에서 같은 종목을 볼 수 있습니다";
}

/**
 * 이 응답이 "그 축엔 자료가 없다"는 **확정 답**인가.
 *
 * 서버 계약(`empty_kind`, 국장·미장 공용 어휘):
 *   `axis_empty`   → 조회했고 자료가 없다  ← 여기서만 폴백을 멈춘다
 *   `not_ingested` → **우리 적재 결손**이다. 여기서 멈추면 사용자가 보던 곡선이
 *                    빈 차트로 바뀐다(규칙 15) — 실측 nxt/1m 빈 파일 3,758개 중
 *                    1,132개가 조회조차 안 된 상태다.
 *   `window`       → 요청 구간에만 없다.
 *   `fetch_failed` → 장애. 폴백은 규칙 13 이 요구하는 그 폴백이다.
 * `empty_kind` 를 모르는 구버전 서버는 `undefined` 라 폴백이 종전대로 동작한다.
 */
function axisConfirmedEmpty(kind?: string | null): boolean {
  return kind === "axis_empty";
}

function axisStaleNote(
  market: SessionQuoteMarket,
  facts: { latest_bar_date?: string | null; axis_stale_days?: number | null },
): string | undefined {
  return staleSeriesNote({
    axisLabel: seriesAxisLabel(market),
    latestBarDate: facts.latest_bar_date,
    staleDays: facts.axis_stale_days,
  });
}

async function fetchDailyCandles(
  code: string,
  session: DeskLiveSession,
  period: "D" | "W" | "M" | "Y",
  signal?: AbortSignal,
): Promise<KrAxisSeries> {
  // 국장 기간봉은 선택 거래소의 공식 축 하나만 조회한다. `axis_empty`, 적재 결손,
  // provider 오류 어느 것도 다른 거래소 봉을 대신 보여 줄 근거가 아니다.
  const markets = selectedSessionMarket(session);
  let lastError: unknown = null;
  let lastEmptyNote: string | undefined;
  const unitLabel = period === "D" ? "일봉" : period === "W" ? "주봉" : period === "M" ? "월봉" : "연봉";
  for (const market of markets) {
    // 1차: 과거=DB 캔들스토어 + **오늘=LS 미확정 봉** 병합(무캐시). 이게 없으면
    // 스토어가 마감 후에만 적재되므로 장중 내내 마지막 봉이 전 거래일에 멈춘다.
    // 요청 market은 그대로 t8451 exchgubun K/N/U에 대응한다. 틱 overlay는 끈다 —
    // 단일 active feed의 틱을 다른 거래소의 공식 기간봉으로 재라벨하지 않는다.
    try {
      const live = await withDeskRequestTimeout(signal, (requestSignal) =>
        getDailyLiveCandles(code, market, period, undefined, { signal: requestSignal }),
      );
      // 실패(코어엔진 타임아웃/오류)를 "이 축엔 봉이 없다"로 읽지 않는다 — 그렇게
      // 읽으면 다음 축으로 조용히 내려가 통합 차트가 정규장 차트가 된다(규칙 11).
      if (live.error) throw new Error(`${market} ${unitLabel} 조회 실패 — ${live.error}`);
      const candles = (live.candles ?? [])
        .map((bar) => ({
          time: bar.ts,
          open: bar.o,
          high: bar.h,
          low: bar.l,
          close: bar.c,
          volume: bar.v,
          // 서버 권위 "진행 중 봉" 표식 — 차트가 이 봉에만 라이브 틱을 덧칠한다.
          unsettled: bar.unsettled,
          dailyDisplay: bar.daily_display,
        }))
        .filter((c) => c.close > 0);
      const normalized = normalizeCandleSeries(candles);
      if (normalized.length > 0) {
        return {
          candles: normalized,
          usedMarket: market,
          staleNote: live.empty_reason || axisStaleNote(market, live),
          authority: krCandleAuthority(live),
          evidence: live.intradayEvidence,
          aftermarketSupport: live.aftermarket_support,
          persistenceCoverage: live.persistenceCoverage,
        };
      }
      // 0행인데 홉은 성공했다. **여기가 축 혼입이 되살아나던 자리다** — 종전에는
      // 표식 없이 다음 축으로 흘러가 NXT 탭에 통합/KRX 곡선이 그려졌다.
      if (axisConfirmedEmpty(live.empty_kind)) {
        return {
          candles: [],
          usedMarket: market,
          emptyNote: emptySeriesNote({
            axisLabel: seriesAxisLabel(market),
            unitLabel,
            detail: live.empty_reason,
            hint: otherAxisHint(market),
          }),
          authority: krCandleAuthority(live),
          evidence: live.intradayEvidence,
          aftermarketSupport: live.aftermarket_support,
          persistenceCoverage: live.persistenceCoverage,
        };
      }
      if (live.empty_reason) {
        // exact-axis 계약: 적재 결손도 다른 거래소로 내리지 않고 그대로 고지한다.
        lastEmptyNote = emptySeriesNote({
          axisLabel: seriesAxisLabel(market),
          unitLabel,
          detail: live.empty_reason,
        });
      }
    } catch (error) {
      if (signal?.aborted) throw error;
      lastError = error;
      // 코어엔진/LS 미가용 시 같은 축의 확정 스토어 경로만 한 번 확인한다.
    }


  }
  // 어떤 축도 답을 못 줬다. **장애가 하나라도 있었으면 실패로 올린다** — 빈 계열로
  // 접으면 장애가 "자료 없음"이라는 참말처럼 보이는 고지로 둔갑한다.
  if (lastError) throw lastError;
  return {
    candles: [],
    // 축은 **요청한 축**으로 못박는다(us.ts emptyCandlePatch 와 같은 규약).
    usedMarket: markets[0],
    emptyNote:
      lastEmptyNote ??
      emptySeriesNote({ axisLabel: seriesAxisLabel(markets[0]), unitLabel }),
    authority: {
      state: "missing_retryable",
      currentBarTs: null,
      expectedBucket: currentSeoulDateDigits(),
      stateAsOf: "",
      retryAt: "",
      source: "",
      tradingDate: currentSeoulDateDigits(),
      expectedSourceAxis: markets[0] === "J" ? "K" : markets[0] === "NX" ? "N" : "U",
      liveLegOutcome: "error",
      liveLegRows: 0,
      skippedReason: "",
      providerErrorClass: "",
      providerErrorMessage: "",
      finality: "",
    },
    aftermarketSupport: null,
  };
}

async function fetchMinuteCandleSeries(
  code: string,
  session: DeskLiveSession,
  minutes: number,
  limit?: number,
  signal?: AbortSignal,
): Promise<KrAxisSeries> {
  let lastError: unknown = null;
  let lastEmptyNote: string | undefined;
  const markets = selectedSessionMarket(session);
  const unitLabel = `${minutes}분봉`;
  // 규칙 13: 요청 세션 문맥을 먼저, 비어 있으면 더 넓은 문맥(UN→NX→J) 순.
  for (const market of markets) {
    try {
      const response = await withDeskRequestTimeout(signal, (requestSignal) =>
        getMinuteCandles(code, market, minutes, limit, { signal: requestSignal }),
      );
      // 분봉에는 `error` 채널 자체가 없었다 — 코어엔진 타임아웃·비2xx·파싱 실패가
      // 전부 사유 없는 0행으로 나가서, 장애와 빈 축이 화면에서 완전히 같아 보였다.
      // 이제 일봉과 같은 계약이므로 같은 규칙으로 읽는다.
      if (response.error) throw new Error(`${market} ${unitLabel} 조회 실패 — ${response.error}`);
      // N9부터 MinuteRoller가 형성 중 봉을 서버 권위로 싣는다. 브라우저가 마지막
      // 시각으로 새 봉을 만들지 않고 `finality=forming`인 기존 행에만 틱을 얹는다.
      // `capture_coverage`는 별도 축이라 partial을 complete로 바꾸지 않는다.
      const candles = (response.candles ?? [])
        .map((bar) => ({
          time: bar.ts,
          open: bar.o,
          high: bar.h,
          low: bar.l,
          close: bar.c,
          volume: bar.v,
          ...(bar.finality === "forming" ? { unsettled: true } : {}),
          finality: bar.finality,
          captureCoverage: bar.capture_coverage,
          origin: bar.source,
        }))
        .filter((c) => c.close > 0);
      const normalized = normalizeCandleSeries(candles);
      if (normalized.length > 0) {
        return {
          candles: normalized,
          usedMarket: market,
          staleNote: response.empty_reason || axisStaleNote(market, response),
          authority: krCandleAuthority(response),
          evidence: response.intradayEvidence,
          aftermarketSupport: response.aftermarket_support,
          persistenceCoverage: response.persistenceCoverage,
        };
      }
      if (axisConfirmedEmpty(response.empty_kind)) {
        return {
          candles: [],
          usedMarket: market,
          emptyNote: emptySeriesNote({
            axisLabel: seriesAxisLabel(market),
            unitLabel,
            detail: response.empty_reason,
            hint: otherAxisHint(market),
          }),
          authority: krCandleAuthority(response),
          evidence: response.intradayEvidence,
          aftermarketSupport: response.aftermarket_support,
          persistenceCoverage: response.persistenceCoverage,
        };
      }
      if (response.empty_reason) {
        lastEmptyNote = emptySeriesNote({
          axisLabel: seriesAxisLabel(market),
          unitLabel,
          detail: response.empty_reason,
        });
      }
    } catch (error) {
      if (signal?.aborted) throw error;
      lastError = error;
    }
  }
  if (lastError) throw lastError;
  return {
    candles: [],
    usedMarket: markets[0],
    emptyNote:
      lastEmptyNote ??
      emptySeriesNote({ axisLabel: seriesAxisLabel(markets[0]), unitLabel }),
    authority: {
      state: "missing_retryable",
      currentBarTs: null,
      expectedBucket: "",
      stateAsOf: "",
      retryAt: "",
      source: "",
      tradingDate: "",
      expectedSourceAxis: markets[0] === "J" ? "K" : markets[0] === "NX" ? "N" : "U",
      liveLegOutcome: "error",
      liveLegRows: 0,
      skippedReason: "",
      providerErrorClass: "",
      providerErrorMessage: "",
      finality: "",
    },
    aftermarketSupport: null,
  };
}

async function fetchCandles(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  const code = normalizeDomesticStockCode(ctx.code);
  const minuteMatch = /^(\d+)m$/.exec(ctx.timeframe);

  if (minuteMatch) {
    const { candles, usedMarket, emptyNote, staleNote, authority, evidence, aftermarketSupport, persistenceCoverage } = await fetchMinuteCandleSeries(
      code,
      ctx.session,
      Number(minuteMatch[1]),
      ctx.candleLimit,
      ctx.signal,
    );
    return {
      overlay: {
        candles,
        indicators: buildDeskIndicators(candles),
        rsSeries: [],
        rsNote: "분봉 RS 미지원",
        candleAxis: usedMarket,
        candleAuthority: authority,
        candleEvidence: evidence ?? null,
        persistenceCoverage: persistenceCoverage ?? null,
        // N17 retains row OHLCV/finality but expired authority cannot accept new ticks.
        liveBarPolicy: evidence?.verdict.status === "unavailable" && evidence.verdict.reason === "cache_authority_expired" && evidence.producerReason === "cache_authority_expired" ? "off" : "server_authority",
        aftermarketSupport,
      },
      // 고지가 먼저다 — 폴백 문맥 표기보다 "왜 비었는지"가 사용자 질문이다.
      partialNote:
        [emptyNote, staleNote, fallbackNote(ctx.session, usedMarket)]
          .filter(Boolean)
          .join(" · ") || undefined,
    };
  }

  const period = (["D", "W", "M", "Y"].includes(ctx.timeframe) ? ctx.timeframe : "D") as
    RelativeStrengthPeriod;
  const exchange = (await loadWatchlistEntries().catch(() => []))
    .find((entry) => entry.code === code)?.exchange;
  const benchmark = domesticBenchmarkForExchange(exchange);

  const stockPromise = fetchDailyCandles(code, ctx.session, period, ctx.signal).then((result) => ({
    ...result,
    note: [result.emptyNote, result.staleNote, `${seriesAxisLabel(result.usedMarket)} 기준 공식 기간봉`]
      .filter(Boolean)
      .join(" · ") || undefined,
  }));

  if (!benchmark) {
    const stock = await stockPromise;
    const empty = stock.candles.length === 0;
    return {
      overlay: {
        candles: stock.candles,
        indicators: buildDeskIndicators(stock.candles),
        rsSeries: [],
        rsNote: empty ? undefined : "소속 시장 확인 필요",
        candleAxis: stock.usedMarket,
        candleAuthority: stock.authority,
        candleEvidence: stock.evidence ?? null,
        persistenceCoverage: stock.persistenceCoverage ?? null,
        liveBarPolicy: "off",
        aftermarketSupport: stock.aftermarketSupport,
      },
      partialNote:
        (empty
          ? stock.note
          : [stock.note, "RS 소속 시장 확인 필요"].filter(Boolean).join(" · ")) || undefined,
    };
  }

  const [stockResult, indexResult] = await Promise.allSettled([
    stockPromise,
    fetchRelativeStrengthIndex(benchmark, period),
  ]);
  if (stockResult.status === "rejected") throw stockResult.reason;
  const stock = stockResult.value;
  // 빈 계열에서는 RS 를 계산하지 않는다. 계산하면 필연적으로 0점이 나오고
  // "… · RS 공통 거래일 없음" 이 고지 뒤에 붙어, 사용자가 RS 를 **별개의 두 번째
  // 문제**로 오인한다. 빈 계열의 유일한 사실은 고지 한 줄뿐이다.
  if (stock.candles.length === 0) {
    return {
      overlay: {
        candles: stock.candles,
        indicators: buildDeskIndicators(stock.candles),
        rsSeries: [],
        rsNote: undefined,
        candleAxis: stock.usedMarket,
        candleAuthority: stock.authority,
        candleEvidence: stock.evidence ?? null,
        persistenceCoverage: stock.persistenceCoverage ?? null,
        liveBarPolicy: "off",
        aftermarketSupport: stock.aftermarketSupport,
      },
      partialNote: stock.note || undefined,
    };
  }
  if (indexResult.status === "rejected") {
    return {
      overlay: {
        candles: stock.candles,
        indicators: buildDeskIndicators(stock.candles),
        rsSeries: [],
        rsNote: "지수 조회 실패",
        candleAxis: stock.usedMarket,
        candleAuthority: stock.authority,
        candleEvidence: stock.evidence ?? null,
        persistenceCoverage: stock.persistenceCoverage ?? null,
        liveBarPolicy: "off",
        aftermarketSupport: stock.aftermarketSupport,
      },
      partialNote: [stock.note, "RS 지수 조회 실패"].filter(Boolean).join(" · "),
    };
  }
  const rsSeries = buildRelativeStrength(stock.candles, indexResult.value.points);
  const rsNote = rsSeries.length === 0 ? "공통 거래일 없음" : undefined;
  return {
    overlay: {
      candles: stock.candles,
      indicators: buildDeskIndicators(stock.candles),
      rsSeries,
      rsNote,
      candleAxis: stock.usedMarket,
      candleAuthority: stock.authority,
        candleEvidence: stock.evidence ?? null,
        persistenceCoverage: stock.persistenceCoverage ?? null,
      liveBarPolicy: "off",
      aftermarketSupport: stock.aftermarketSupport,
    },
    partialNote: [
      stock.note,
      indexResult.value.note,
      rsNote ? `RS ${rsNote}` : undefined,
    ].filter(Boolean).join(" · ") || undefined,
  };
}

/* ── 호가 (선택 세션 LS 10단계) ───────────────────────────────────────── */
async function fetchOrderbook(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  const code = normalizeDomesticStockCode(ctx.code);
  // 시가/종가 단일가·NXT 접수 제한·애프터 체결 전 구간 판정 — KST 시간표
  // 단일 소스(lib/markets/domestic-market-time.ts)를 읽고 숫자는 복사하지 않는다.
  // 종가매매처럼 다른 실행 창이 겹쳐도 NXT order-entry-only 사실은 별도로 보존한다.
  const orderEntryOnly = describeMarketStatus().orderEntryOnly;

  // LS 버스: 호가 + 체결강도(시세 프레임의 strength)를 한 번에. **활성 세션 축을
  // 넘긴다** — 호가는 UH1 의 krx_/nxt_/unt_ 중 그 축 잔량만 오고, 그 축이 없으면
  // present:false 로 와서 unavailable로 남는다. 예전에는 축 없이 불러
  // J/NX 탭도 통합 책을 그대로 봤다(규칙 12 위반).
  const session = ctx.session as SessionQuoteMarket;
  try {
    const [bookResponse, pxResponse] = await Promise.all([
      withDeskRequestTimeout(ctx.signal, (signal) =>
        getLsRealtimeOrderbook([code], session, { signal }),
      ).then((response) => ({ response, receivedAt: performance.now() })),
      withDeskRequestTimeout(ctx.signal, (signal) =>
        getLsRealtimePrices([code], session, { signal }),
      ).catch(() => null),
    ]);
    // 보조 시세 응답이 늦어도 호가 응답 자체를 받은 시각을 보존한다.
    const { response: obResponse, receivedAt } = bookResponse;
    const ob = (obResponse?.orderbooks ?? []).find(
      (item) => normalizeDomesticStockCode(item.stock_code) === code && item.present,
    );
    if (ob) {
      const { asks, bids } = buildLsLadder(ob);
      const strength = (pxResponse?.quotes ?? []).find(
        (q) => normalizeDomesticStockCode(q.code) === code && q.present,
      )?.strength;
      return {
        overlay: {
          asks,
          bids,
          orderbookMeta: {
            tradeStrength: typeof strength === "number" ? strength : null,
            tradeStrengthStatus: typeof strength === "number" ? "live" : "idle",
            orderbookStrength: deriveOrderbookStrength(
              ob.total_bid_volume,
              ob.total_ask_volume,
            ),
            // LS 통합 호가 프레임에는 예상체결이 실리지 않는다 — 없는 값은 비운다.
            expectedPrice: null,
            expectedVolume: null,
            spread: ladderSpread(asks, bids),
            origin: "live",
            // **폴 경로다.** LS 실시간 버스를 읽긴 하지만 이건 REST 스냅샷이지
            // 스트림이 아니다. 종전에 여기가 `true` 라, 스트림이 죽어 폴로
            // 강등된 바로 그 순간에도 화면에 "WS 연결됨" 초록 배지가 남았다.
            // 실제 연결 여부는 소비자가 **마지막 스트림 프레임 적용 시각**으로
            // 판정해 덮어쓴다(DeskPage 의 bookStreamFresh).
            connected: false,
            syncedAt: bookObservationLabel(ob),
            ts: ob.recv_ts,
            receivedAt,
            error: null,
            orderEntryOnly,
            // 이 사다리는 요청 축(`market=`)의 잔량이다 — 게이트웨이가 UH1 의
            // krx_/nxt_/unt_ 중 그 축만 골라 준다. 축이 없으면 present:false 로
            // 와서 여기 오지 않고 unavailable로 남는다.
            axis: session,
            axisNote: null,
          },
        },
      };
    }
  } catch (error) {
    if (ctx.signal?.aborted) throw error;
    // LS 미가동 — 다른 원천으로 자동 폴백하지 않는다.
  }
  return fetchLastDeskOrderbook(ctx, "kr");
}

// Expected values have their own patch: a missing book must still fail and
// leave the stream ladder fallback intact.
async function fetchAuction(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  const code = normalizeDomesticStockCode(ctx.code);
  const session = ctx.session as SessionQuoteMarket;
  const response = await withDeskRequestTimeout(ctx.signal, (signal) =>
    getAuctionIndication([code], session, { signal }),
  ).catch(() => null);
  const auction = response?.capabilities?.includes(AUCTION_CAPABILITY)
    ? decodeAuction(response.items[0], code, session) : null;
  return { overlay: { auction } };
}

/* ── 당일 3분봉 ─────────────────────────────────────────────────────────── */
function minuteLabelFromTs(tsSec: number): string {
  // minute-candles 의 ts 는 **진짜 UTC epoch** 다(게이트웨이 2026-07-30 정규화,
  // market_minute_candles.go 의 aggregateFeedBars 주석). 예전 주석은 "UTC 로
  // 포맷하면 KST 벽시계"였고 그 전제로 getUTCHours 를 쓰는 바람에 x축 라벨이
  // **9시간 밀려** 있었다 — 13:18 봉이 04:18, 20:00 봉이 11:00 로 찍혔다.
  // 규칙 13("x축 문맥")상 NXT/통합 시간외 구간이 특히 어긋나므로 KST 로 못박는다.
  return formatKstMinuteEpochSeconds(tsSec);
}

async function fetchIntraday(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  const code = normalizeDomesticStockCode(ctx.code);
  const response = await getTodayHistoryCacheMinutes(code, ctx.session as "J" | "NX" | "UN", { signal: ctx.signal });
  if (response.error) throw new Error(response.error);
  const window = response.window;
  const hasWindow = window?.start_ts != null && window.end_ts != null
    && Number.isFinite(window.start_ts) && Number.isFinite(window.end_ts) && window.end_ts > window.start_ts;
  let volume=0,weighted=0;
  const points=response.candles.map((bar,index)=>{
    volume+=bar.v;weighted+=bar.c*bar.v;
    // Opening prints merge into the first regular slot; only standalone prints have zero duration.
    const execution = response.execution_windows?.find((w) => w.emission === "Continuous" && bar.ts < w.end_ts && bar.ts + 180 > w.start_ts)
      ?? response.execution_windows?.find((w) => w.emission === "SinglePrintAtBoundary" && w.start_ts === bar.ts);
    const plotTs = execution ? Math.max(bar.ts, execution.start_ts) : bar.ts;
    const tsEnd = execution ? Math.min(bar.ts + 180, execution.end_ts) : bar.ts + 180;
    const previousTs = response.candles[index-1]?.ts;
    const missing = previousTs != null && response.continuity?.some((slot) => slot.ts > previousTs && slot.ts <= bar.ts
      && slot.state !== "healthy" && slot.state !== "no_trade");
    return {t:formatKstMinuteEpochSeconds(bar.ts),value:bar.c,volume:bar.v,ts:bar.ts,plotTs,tsEnd,
      gapBefore:index>0&&(bar.ts-previousTs>180||!!missing)};
  });
  return {overlay:{aftermarketSupport:response.aftermarket_support,intradayEvidence:response.intradayEvidence??null,intraday:{points,vwap:volume>0?weighted/volume:null,prevClose:null,
    today:{startTs:hasWindow?window.start_ts:null,endTs:hasWindow?window.end_ts:null,asOf:response.as_of,tradingDate:response.trading_date,
      coverage:hasWindow?response.coverage_status??"partial":"partial",status:hasWindow?response.window_status??"partial":"calendar_unavailable"}}},
    partialNote:[response.empty_reason,!hasWindow?"거래일·거래 창 확인 불가":undefined].filter(Boolean).join(" · ")||undefined};
}

/**
 * 트렌드 레코더의 세션별 저장 기록. broker API를 다시 호출하지 않고 서버가
 * 30초마다 배치 저장한 파일만 읽는다. 저장 포인트에는 거래량이 없다.
 */
async function fetchIntradayHistory(
  ctx: DeskLiveContext,
  date?: string,
): Promise<DeskIntradayHistoryResult> {
  const response = await getRecordedTrendHistory({
    market: "domestic",
    symbol: normalizeDomesticStockCode(ctx.code),
    session: trendSessionOf(ctx.session),
    ...(date ? { date } : {}),
  });
  if (response.status !== "success" || !response.data) {
    throw new Error(screenText(response.message, "국장 저장 기록 조회 실패"));
  }
  return mapRecordedTrendHistory(response.data, formatKstMinuteEpochMilliseconds);
}

/* ── 계산 지표 — 일봉에서 산출 가능한 것만 (지어내지 않는다) ───────────── */
async function fetchTechnical(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  const code = normalizeDomesticStockCode(ctx.code);
  const { candles, usedMarket } = await fetchDailyCandles(
    code,
    ctx.session,
    "D",
    ctx.signal,
  );
  const daily = candles.slice(-300);
  if (daily.length < 30) throw new Error("지표 계산에 필요한 일봉이 부족합니다");
  return {
    ...mapTechnicalPatch(daily, krFmt),
    partialNote: fallbackNote(ctx.session, usedMarket),
  };
}

/* ── 수급 — 실제 있는 섹션만 라이브, 없는 섹션은 부재 사유 표시 ─────────── */

/**
 * 세션 무관 종목 수급(getInvestorFlow) 재사용 캐시.
 *
 * 수급 도메인 effect 는 세션 탭(정규장/NXT/통합)이 deps 라 탭을 누를 때마다 즉시
 * 재조회한다. 그런데 세션 축이 실제로 필요한 건 시간대별 곡선(t1602 exchgubun)
 * 뿐이다. 이 구간만 폴링 주기 직전까지 재사용한다. 시장 전체 스냅샷·곡선은
 * 선택 세션의 LS t1602/BMT·NBT·UBT 경로에서 별도로 만든다.
 *
 * TTL 은 flow 폴링 주기(60초)보다 짧게 잡아 **정규 폴링은 항상 새로 받는다** —
 * 재사용은 "세션 탭 전환 때만" 걸린다.
 */
const FLOW_BASE_TTL_MS = 55_000;
type FlowBase = {
  at: number;
  code: string;
  sections: Partial<DeskFlow>;
  peers: DeskPeerRow[];
  notes: string[];
};
let flowBaseCache: FlowBase | null = null;

/** 세션 무관 구간 1회 조회 — 결과를 그대로 캐시에 넣는다. */
async function fetchFlowBase(code: string): Promise<FlowBase> {
  const response = await getInvestorFlow(code);
  const data = response.data;
  if (response.status !== "success" || !data) {
    throw new Error(screenText(response.message, "수급 조회 실패"));
  }

  const flow: Partial<DeskFlow> = {};
  const notes: string[] = ["한투 일별 수급 · 회원사 매수·매도 상위 5개사는 독립 순위, 반대편 미등재 수량은 미제공", ...(data.note ? [data.note] : [])];

  // 일별 순매수 — history 의 flows 라벨을 컬럼으로 그대로 쓴다(수량 기준).
  // 스토어에 같은 날짜 행이 중복돼 올 수 있다(캔들과 동일 근거 — candles.ts 주석).
  // 같은 날짜는 마지막 행이 이기고, 행 순서는 원본 그대로 유지한다.
  const historyByDate = new Map<string, NonNullable<typeof data.history>[number]>();
  for (const row of data.history ?? []) historyByDate.set(row.date, row);
  const history = Array.from(historyByDate.values());
  if (history.length > 0) {
    const columns = history[0].flows.map((f) => f.label);
    flow.columns = columns;
    flow.unit = "주";
    flow.rows = history.map((row) => ({
      // 전체 날짜 유지 — 연도를 자르면 해마다 같은 키가 나와 React 가 충돌한다.
      // 응답이 YYYYMMDD 무대시 형식이라 표·x축·월경계 파싱이 공유하는
      // YYYY-MM-DD 표시 계약으로 정규화한다.
      date: /^\d{8}$/.test(row.date)
        ? `${row.date.slice(0, 4)}-${row.date.slice(4, 6)}-${row.date.slice(6, 8)}`
        : row.date,
      values: columns.map((label) => {
        const item = row.flows.find((f) => f.label === label);
        return item?.netQty ?? null;
      }),
      unavailableReasons: columns.map((label) => {
        const item = row.flows.find((f) => f.label === label);
        return item?.netQty == null
          ? item?.unavailable_reason || "순매수 수량 미제공"
          : null;
      }),
    }));
  } else {
    notes.push("일별 순매수 이력 없음");
  }

  // 회원사 스냅샷.
  const member = data.member_snapshot;
  if (member && (member.buyers?.length || member.sellers?.length)) {
    flow.members = {
      buy: (member.buyers ?? []).slice(0, 5).map((p) => ({ name: p.name, qty: p.qty })),
      sell: (member.sellers ?? []).slice(0, 5).map((p) => ({ name: p.name, qty: p.qty })),
    };
    flow.memberTotals = [
      { label: "외국계 순매수", value: member.foreign_net_qty },
      { label: "외국계 총매수", value: member.foreign_total_buy_qty },
      { label: "외국계 총매도", value: member.foreign_total_sell_qty },
    ];
  } else {
    notes.push("회원사 수급 자료 없음");
  }

  // 외국계 시간흐름 (HTS 0433 대응).
  const trend = data.foreign_time_trend ?? [];
  if (trend.length > 0) {
    // 값이 빈 시각은 선에 0 으로 넣지 않는다.
    flow.foreignIntraday = trend.flatMap((p) => p.global_net_buy_qty == null ? [] : [{
      t: p.label || p.time,
      net: p.global_net_buy_qty,
    }]);
    flow.foreignIntradayStatus = "live";
  } else {
    flow.foreignIntradayStatus =
      data.foreign_time_trend_status === "unsupported" ? "unsupported" : "unavailable";
    notes.push(
      flow.foreignIntradayStatus === "unsupported"
        ? "외국계 시간별 추이 미지원"
        : "외국계 시간별 자료 없음",
    );
  }

  // 장중 기관 추정 (HTS 0442 대응).
  const estimate = data.intraday_estimate;
  if (estimate?.available && (estimate.slots?.length ?? 0) > 0) {
    flow.institutionEstimate = {
      asOf: data.basis_date,
      columns: ["외국인", "기관", "합산"],
      slots: estimate.slots.map((slot) => ({
        t: slot.label || slot.slot,
        values: [slot.foreignNetQty, slot.institutionNetQty, slot.combinedNetQty],
      })),
    };
    // 오늘 장중 추정 수량 흐름 — 실 응답 slots 는 최신(5차)부터 내려오므로
    // 실제 카드(DomesticInvestorFlowCard)와 같이 slot 번호 오름차순으로
    // 정렬해 시간순 차트 계약(institutionIntraday)에 싣는다.
    flow.institutionIntraday = {
      slots: [...estimate.slots]
        .sort((a, b) => Number(a.slot) - Number(b.slot))
        .flatMap((slot) => slot.foreignNetQty == null || slot.institutionNetQty == null || slot.combinedNetQty == null ? [] : [{
          t: slot.label || slot.slot,
          foreign: slot.foreignNetQty,
          institution: slot.institutionNetQty,
          combined: slot.combinedNetQty,
        }]),
      ...(estimate.note ? { note: estimate.note } : {}),
    };
  } else {
    notes.push("장중 기관 잠정 집계 없음");
  }

  // 우측 레일 투자자별 수급 미니 패널 — 당일 flows 에서 주요 주체만.
  const peers: DeskPeerRow[] = (data.flows ?? [])
    .filter((f) => ["개인", "외국인", "기관계", "기관"].includes(f.label))
    .map((f) => {
      const value = f.netQty;
      return {
        label: f.label,
        value: value == null
          ? `미제공 (${f.unavailable_reason || "순매수 수량 미제공"})`
          : `${value > 0 ? "+" : ""}${Math.round(value).toLocaleString("ko-KR")}`,
        ...(value == null ? {} : { rate: value > 0 ? 1 : value < 0 ? -1 : 0 }),
      };
    });

  const base: FlowBase = { at: Date.now(), code, sections: flow, peers, notes };
  flowBaseCache = base;
  return base;
}

async function fetchFlow(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  const code = normalizeDomesticStockCode(ctx.code);
  const cached =
    flowBaseCache && flowBaseCache.code === code && Date.now() - flowBaseCache.at < FLOW_BASE_TTL_MS
      ? flowBaseCache
      : null;
  const base = cached ?? (await fetchFlowBase(code));
  // 캐시 객체를 그대로 넘기면 아래에서 곡선을 얹을 때 캐시가 오염된다 — 얕은 복사.
  const flow: Partial<DeskFlow> = { ...base.sections, marketInvestorUnavailableReason: "" };
  const notes = [...base.notes];

  // 시장 전체 시간대별 투자자 곡선과 현재 누적 스냅샷을 한 응답에서 함께 만든다.
  // U20: KRX는 정정된 KIS 0403 관측 이력만 표시한다. NXT/통합은
  // 공식 대응 축이 없어 사유를 표시한다. LS 실시간 프레임을 섞지 않는다.
  //  - 시장 축: 선택 종목의 소속 시장(LS 스냅샷 market → 워치리스트 exchange).
  //    종전에는 코스피 고정이라 코스닥 종목도 코스피 수급을 봤다.
  //  - 거래소 축: 세션 탭 그대로(J→K / NX→N / UN→U). 통합·NXT 를 K 로 강제
  //    다운그레이드하지 않는다(규칙 11).
  //  - 게이트웨이가 60초 캐시(키에 exchange 포함)를 가지므로 데스크 폴링과
  //    호출량 규약(≥60s) 충족. 세션 탭을 되돌리면 그 캐시에 그대로 맞는다.
  try {
    const pick = await resolveInvestorMarket(code);
    if (pick.note) notes.push(pick.note);
    const exchange = investorExchange(ctx.session);
    if (exchange !== "K") {
      flow.marketInvestorUnavailableReason = "현재 연동 미지원·공식 축 미확인";
      throw new Error(flow.marketInvestorUnavailableReason);
    }

    const key: InvestorSeriesKey = `${exchange}:${pick.market}`;
    switchInvestorSeriesKey(key);
    const venue = investorRealtimeVenue(exchange, pick.market);

    let filled = false;
    // KIS 0403 영속 이력(KRX): Gateway recorder를 조회한다. 화면에는 시장·축·시각만 표시한다.
    try {
      const trend = await getInvestorTimeTrend(pick.market, exchange);
      if (trend.status !== "success" || !trend.data || trend.data.available === false) {
        throw new Error(trend.data?.unavailable_reason || trend.message || "빈 응답");
      }
      // summary와 rows는 같은 시장·거래소·소스 축의 당일 누적이다. 백만원을 화면
      // 계약 억원으로 한 번만 변환한다.
      const summarySpec = [
        ["individual", "개인", "주체"],
        ["foreign_total", "외국인", "주체"],
        ["institution_total", "기관계", "주체"],
        ["securities", "금융투자", "기관 세부"],
        ["invest_trust", "투신", "기관 세부"],
        ["private_fund", "사모펀드", "기관 세부"],
        ["bank", "은행", "기관 세부"],
        ["insurance", "보험", "기관 세부"],
        ["merchant_bank", "종금", "기관 세부"],
        ["pension_fund", "기금", "기관 세부"],
        ["other_corp", "기타법인", "기타"],
        ["state_org", "기타단체", "기타"],
      ] as const;
      flow.marketInvestorToday = {
        asOf: nowTimeLabel(),
        rows: summarySpec.map(([field, label, group]) => ({
          label,
          group,
          netAmtEok: trend.data!.summary[field] == null ? null : Math.round(trend.data!.summary[field]! / 100),
        })),
        note: `현재 누적 · ${INVESTOR_MARKET_LABEL[pick.market]} · ${exchange === "K" ? "KRX" : exchange === "N" ? "NXT" : "통합"} · 억원`,
      };
      const rows = trend.data?.rows ?? [];
      if (rows.length === 0) {
        throw new Error(trend.message || "빈 응답");
      }
      // 30초 행(같은 HH:MM 2행)의 분 단위 다운샘플은 스토어가 라벨 키로 처리한다
      // — 누적 계열이라 그 분의 마지막 행이 그 분의 값이다(rows 는 시간 오름차순
      // 보장, core-engine 정렬). 금액은 백만원 그대로 넣고 카드에서만 억원 환산.
      mergeInvestorBaseline(key, rows);
      filled = true;
    } catch (error) {
      const reason = screenText(error instanceof Error ? error.message : "", "조회 실패");
      flow.marketInvestorUnavailableReason = `투자자 수급 조회 실패: ${reason}`;
      notes.push(flow.marketInvestorUnavailableReason);
    }
    if (!filled) throw new Error("기준선 없음");
    // note 는 매핑이 아니라 실제 수신 상태 기준 — 스트림이 아직(또는 이미) 죽어
    // 있으면 "60초 폴링"이라고 정직하게 적는다.
    const patch = buildInvestorSeriesPatch(
      key,
      `${INVESTOR_MARKET_LABEL[pick.market]} 시장 전체 · KRX · 60초마다 조회 · 억원`,
    );
    if (!patch) throw new Error("시계열이 비어 있음");
    flow.marketInvestorIntradaySeries = patch;
  } catch {
    notes.push("시간대별 투자자 추이 없음");
  }

  const overlay: DeskDomainPatch["overlay"] = {};
  if (Object.keys(flow).length > 0) overlay.flow = flow;
  if (base.peers.length > 0) overlay.peers = base.peers;

  if (Object.keys(overlay).length === 0) throw new Error("수급 응답에 표시할 섹션이 없습니다");
  return { overlay, partialNote: notes.join(" · ") || undefined };
}

/* ── 뉴스 — context-service headlines ───────────────────────────────────
 * KIS `getHeadlines` 호출은 **제거했다**. 제목만 주고 원문 링크가 없어서
 * 카드의 링크가 전부 `finance.naver.com` 종목 뉴스 **목록**으로 갔기 때문이다.
 * context headlines 는 기사 단위 원문 링크를 싣는다(실측 21건 중 20건 보유:
 * 국내 매체 n.news.naver.com 8 + 해외 와이어 12). 매핑은 미장과 공용
 * (`live/headlines.ts`).                                                  */
const krContextFetchers = createContextFetchers({
  market: "kr",
  normalizeCode: normalizeDomesticStockCode,
  news: fetchContextHeadlines,
  community: fetchContextCommunity,
  stockInfo: fetchContextStockInfo,
  financials: fetchContextFinancials,
});
async function fetchNews(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  return krContextFetchers.fetchNews(ctx);
}

/* ── 커뮤니티 — context-service community ───────────────────────────────
 * 게이트웨이 네이버+토스 스크래핑(`getCommunity`) 호출은 **제거했다**.
 * context-service 는 같은 두 소스에 **씽크풀까지** 이미 수집하므로
 * (`kr_thinkpool.py` + kr_task_registry `community` 그룹), 패널을 쓰면 3열
 * (토스/네이버/씽크풀)이 그대로 채워진다. 매핑은 미장과 공용
 * (`live/community.ts`).                                                  */
async function fetchCommunity(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  return krContextFetchers.fetchCommunity(ctx);
}

/* ── 기업정보 — context-service company-overview / official / reports ───
 * 기업개요(OpenDART 회사개요 + KRX 상장정보) · 공시(DART 원문 링크) ·
 * 증권사 리포트(네이버 PDF + 씽크풀 리포트 브리핑) + 재무 요약(아래
 * fetchFinancials 가 이미 받는 응답 재사용). 매핑은 미장과 공용
 * (`live/stock-info.ts`).                                                 */
async function fetchStockInfo(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  return krContextFetchers.fetchStockInfo(ctx);
}

/* ── 재무 — context-service financials (DART fnlttSinglAcntAll) ─────────
 * 재무제표(손익/재무상태/현금흐름 시계열 + 자본변동 스냅샷)·비율 3그룹·
 * 5개년까지 전부 라이브. 매핑은 미장과 공용(`live/financials.ts`).
 * 폴링 없음 — 종목 변경 시 1회 fetch(공시 데이터라 장중 변동이 없다).   */
async function fetchFinancials(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  return krContextFetchers.fetchFinancials(ctx);
}

/* ── TradingAgents ─────────────────────────────────────────────────────── */
const fetchAgents = createAgentFetcher({
  normalizeCode: normalizeDomesticStockCode,
  emptyNote: "이 종목의 보고서가 아직 없습니다",
  lookup: lookupTradingAgentsReports,
  reportPath: tradingAgentsReportHtmlPath,
});

/* ── 계좌 / 보유 / 내 포지션 ───────────────────────────────────────────── */
async function fetchAccount(ctx: DeskLiveContext): Promise<DeskDomainPatch> {
  const [accountRes, infoRes] = await Promise.all([
    getOrdersAccount(),
    getAccountInfo().catch(() => null),
  ]);
  const balance = accountRes.deposit;
  const tossCashUnavailable = accountRes.provider === "toss" &&
    (balance.cash_state !== "actual" || balance.deposit == null);
  const rawHoldings = accountRes.holdings;
  const { holdings } = mapAccountHoldings(rawHoldings, (h) => h.eval_amount ?? null, (h) => ({
    code: normalizeDomesticStockCode(h.stock_code),
    name: h.stock_name,
    qty: h.quantity,
    avgPrice: h.avg_price ?? null,
    lastPrice: h.current_price ?? null,
    evalAmount: h.eval_amount ?? null,
    pnl: h.profit_loss ?? null,
    pnlRate: h.profit_rate ?? null,
  }));
  const selected = normalizeDomesticStockCode(ctx.code);
  return buildAccountPatch({
    account: {
      id: "kis-real",
      ...(accountRes.cached_at ? { cachedAt: accountRes.cached_at } : {}),
      ...(accountRes.stale ? { stale: true, staleReason: accountRes.stale_reason } : {}),
      // 계좌 API 는 4사 brokerFor 디스패치라 "한국투자증권" 하드코딩은 키움/LS/
      // 토스 선택 시 실계좌를 남의 명의로 표시한다 — 응답 provider_display 를
      // 쓰고, 부재 시 브로커 셀렉터 저장값 라벨로 폴백한다.
      broker:
        executionBrokerLabel(normalizeExecutionBrokerProvider(infoRes?.data?.provider ?? accountRes.provider ?? getStoredExecutionBroker())),
      label: executionBrokerLabel(normalizeExecutionBrokerProvider(infoRes?.data?.provider ?? accountRes.provider ?? getStoredExecutionBroker())),
      mode: "실전",
      accountNo: infoRes?.data?.account_no_full ?? infoRes?.data?.account_no ?? "—",
      productCode: infoRes?.data?.prod_code,
      cash: tossCashUnavailable ? null : balance.deposit ?? null,
      ...(accountRes.provider === "toss" ? {
        cashLabel: "주문가능 현금",
        cashState: tossCashUnavailable ? "unavailable" : "actual",
        cashReason: balance.cash_reason ?? (tossCashUnavailable ? "주문가능 현금 조회 실패" : undefined),
        totalEvalStatus: tossCashUnavailable ? "partial" : balance.valuation_status ?? "complete",
      } : {}),
      // 키움 등: 예수금만 실패한 200 응답은 현금 미조회·총평가 일부로 표시한다(0원 아님).
      ...(accountRes.provider !== "toss" && (balance.cash_state === "unavailable" || balance.valuation_status === "partial") ? {
        cashState: balance.cash_state === "unavailable" ? "unavailable" as const : "actual" as const,
        totalEvalStatus: "partial" as const,
      } : {}),
      buyAmount: balance.purchase_amount ?? null,
      evalAmount: balance.eval_amount ?? null,
      totalEval: balance.total_eval,
      unrealized: balance.profit_loss ?? null,
      unrealizedRate:
        balance.purchase_amount == null || balance.profit_loss == null ? null : balance.purchase_amount > 0
          ? Math.round((balance.profit_loss / balance.purchase_amount) * 10000) / 100
          : 0,
      // 국내 계좌 API는 실현손익을 제공하지 않는다.
      realized: null,
      ...(accountRes.provider === "toss" ? { realizedStatus: "web_session_missing", realizedSource: "토스 웹", realizedAsOf: "" } : {}),
    },
    holdings,
    selected,
    partialNote: [
      accountRes.stale ? `계좌 조회 지연 · 확인 중 — ${accountRes.stale_reason ?? "이전 조회 자료"}` : undefined,
      accountRes.provider === "toss" ? "실현손익은 토스 웹에서 별도 조회" : "실현손익 자료 없음",
      accountRes.provider === "toss"
        ? tossCashUnavailable
          ? "주문가능 현금 확인 불가"
          : "주문가능 현금 기준"
        : undefined,
    ].filter(Boolean).join(" · "),
  });
}

/* ── 주문 활동 (미체결 조회 — GET 전용, 주문 전송 없음) ────────────────── */
function orderSide(order: { order_type: string }): DeskOrder["side"] {
  if (order.order_type.includes("매도") || order.order_type === "01") return "매도";
  return "매수";
}

/**
 * 이력 상태 → 카드 어휘. KIS 정규화 6값(kis_normalize.go orderHistoryStatus)은
 * 그대로 매핑하고, **비-KIS 브로커의 원문 상태 문자열**은 어휘를 추측하지 않고
 * 취소 플래그·수량으로 재판정한다(키움 ord_stat 등 — 실계좌라 코드 추측 금지).
 */
function historyDeskStatus(row: OrderHistoryRow): DeskOrder["status"] {
  switch (row.status) {
    case "partial_cancelled":
    case "cancelled":
      return "취소";
    case "filled":
      return "체결";
    case "partial":
      return "부분체결";
    case "pending":
    case "submitted":
      return "접수";
  }
  if (row.cancelled || row.status.includes("취소")) return "취소";
  if (row.status.includes("거부")) return "거부";
  if (row.order_qty > 0 && row.filled_qty >= row.order_qty) return "체결";
  if (row.filled_qty > 0 && row.unfilled_qty > 0) return "부분체결";
  return "접수";
}

async function fetchOrders(): Promise<DeskDomainPatch> {
  // 미체결 + 당일 이력을 **같은 15초 주기에** 병렬 조회한다 — 추가 폴 금지
  // (규칙 7). 반복분은 게이트웨이 캐시(8s/stale 90s, orders.go /history)가
  // 흡수한다. 날짜는 명시로 넘긴다 — 키움 경로는 미전달 시 빈 값으로 내려간다.
  const today = currentSeoulDateDigits();
  const [pendingRes, historyRes] = await Promise.allSettled([
    getPendingOrders(),
    getOrderHistory({ dateFrom: today, dateTo: today }),
  ]);

  // data 봉투 자체가 없으면 실패, 있는데 orders 만 비면 정상(0건)이다.
  const pendingRows =
    pendingRes.status === "fulfilled" && !pendingRes.value.stale && pendingRes.value.data
      ? pendingRes.value.data.orders ?? []
      : null;
  const historyRows =
    historyRes.status === "fulfilled" && !historyRes.value.stale && historyRes.value.data
      ? historyRes.value.data.orders ?? []
      : null;
  const pendingError: unknown =
    pendingRes.status === "rejected"
      ? pendingRes.reason
      : pendingRes.value.stale
        ? new Error(`미체결 조회 지연 · 확인 중 — ${pendingRes.value.stale_reason ?? "이전 조회 자료"}`)
        : pendingRows === null
          ? new Error("미체결 조회 응답이 비어 있습니다")
          : null;
  const historyError: unknown =
    historyRes.status === "rejected"
      ? historyRes.reason
      : historyRes.value.stale
        ? new Error(`이력 조회 지연 · 확인 중 — ${historyRes.value.stale_reason ?? "이전 조회 자료"}`)
        : historyRows === null
          ? new Error("이력 조회 응답이 비어 있습니다")
          : null;

  // 인증 만료면 기존 주문 목록을 덮어쓰지 않고 인증 필요 배지를 띄운다.
  const isAuthError = (e: unknown) =>
    e instanceof ApiError && (e.statusCode === 401 || e.statusCode === 403);
  if (isAuthError(pendingError) || isAuthError(historyError)) {
    return {
      overlay: {
        orderMeta: {
          authRequired: true,
          syncing: false,
          // noticeConnected 는 폴 경로가 찍지 않는다 — WS 실제 상태를 아는
          // 훅(useDeskLiveData)이 적용 시점에 채운다(openNoticeStream 배선).
          syncedAt: `${nowTimeLabel()} 인증 필요`,
        },
        orderHistory: { phase: "failed", reason: "인증 필요" },
      },
      partialNote: "인증 오류 — 주문 목록 표시 불가",
    };
  }
  // 양쪽 다 실패 — 도메인 실패로 올려 화면에 실패 사유를 표시한다.
  if (pendingError && historyError) throw pendingError;

  const orders = mergeOrderRows(
    historyRows,
    pendingRows,
    (row) => ({
      time: orderTimeLabel(row.order_time),
      side: orderSide(row),
      priceType: row.order_price > 0 ? "지정가" : "시장가",
      price: row.order_price > 0 ? row.order_price : null,
      qty: row.order_qty,
      openQty: row.unfilled_qty,
      status: historyDeskStatus(row),
      orderNo: row.order_no,
      orderDate: row.order_date || today,
      orderVenue: row.order_venue || row.exchname,
      requestedVenue: row.requested_venue,
      originalOrderNo: row.orgordno,
      brokerPriceType: row.hogagb,
      priceTypeLabel: row.resolved_order_type_label,
      orgNo: row.org_no || undefined,
      code: normalizeDomesticStockCode(row.stock_code),
    }),
    (order) => ({
      time: orderTimeLabel(order.order_time),
      side: orderSide(order),
      priceType: order.order_price > 0 ? "지정가" : "시장가",
      price: order.order_price > 0 ? order.order_price : null,
      qty: order.order_qty,
      openQty: order.unfilled_qty,
      status:
        order.filled_qty > 0 && order.unfilled_qty > 0
          ? "부분체결"
          : order.unfilled_qty === 0 && order.order_qty > 0
            ? "체결"
            : "접수",
      orderNo: order.order_no,
      // Domestic pending and history endpoints both query this KST date.
      orderDate: today,
      orderVenue: order.venue ?? (order.order_venue || order.exchname),
      requestedVenue: order.requested_venue,
      originalOrderNo: order.orgordno,
      brokerPriceType: order.hogagb,
      priceTypeLabel: order.resolved_order_type_label,
      orgNo: order.org_no || undefined,
      code: normalizeDomesticStockCode(order.stock_code),
    }),
  );

  return buildOrdersPatch({
    orders,
    pendingError,
    historyError,
    timeLabel: nowTimeLabel(),
    // 부분 실패는 성공분만 싣고 그 사실을 남긴다 — 조용히 반쪽을 전체인 척하지 않는다.
    partialNote: pendingError
      ? `미체결 조회 실패 — 당일 이력만 표시 (${errorMessage(pendingError, "조회 실패")})`
      : historyError
        ? `당일 이력 조회 실패 — 미체결만 표시 (${errorMessage(historyError, "조회 실패")})`
        : undefined,
  });
}

/* ── 실시간 스트림 (시세 1연결 + 호가 1연결) ──────────────────────────────
 *
 * 국장 데스크의 실시간 경로는 이 두 연결이 전부다. 종목당 연결을 만들지 않고
 * (규칙 7), `md:tick` 을 두 곳에서 받지 않는다.
 *
 *   (a) /api/markets/realtime/stream?codes={구독 전 종목 ∪ 선택 종목}
 *       └ 현재가/등락 · 사이드바 행 · 체결 테이프 · 차트 마지막 봉
 *   (b) /api/markets/realtime/orderbook-stream?codes={선택 종목}
 *       ├ event "orderbook" → 호가 사다리 + 호가강도
 *       └ event "tick"      → **체결강도(strength)만**
 *
 * (b) 의 체결 프레임을 가격에 쓰지 않는 이유: 같은 체결이 두 연결로 들어오는데
 * 둘 다 반영하면 순서 역전 시 현재가가 뒤로 튄다. 가격 권위는 (a) 하나로 고정하고
 * (b) 에서는 REST 호가 응답에 없는 체결강도만 가져온다.
 *
 * ── 세션 축 (규칙 12) ──────────────────────────────────────────────────
 * 두 엔드포인트 모두 **활성 세션을 `market=` 으로 넘긴다.**
 *
 *   호가: 통합(UH1) 프레임은 가격 사다리 하나 위에 `krx_`/`nxt_`/`unt_` 세 계열을
 *         함께 싣는다. 게이트웨이가 요청 축 잔량만 골라 보내므로 J/NX/UN 탭이
 *         **추가 구독 없이** 각자 축 호가를 실시간으로 받는다.
 *   체결: `md:tick` 은 축 분해가 없는 단일 계열(배포 기본 `feed_mode=unified`)이다.
 *         요청 축과 버스 축이 다르면 게이트웨이가 틱을 흘리지 않고 `axis` 이벤트로
 *         사유만 알린다. 예전에는 통합 틱을 J/NX 탭에도 그대로 밀어 넣었고, 그게
 *         "다른 세션 값을 그 세션인 척" 보여주는 규칙 12 위반이었다.
 *
 * 축이 끊긴 탭은 다른 세션 값으로 채우지 않고 unavailable 사유를 표시한다.
 * 세 탭 모두 푸시를 받으려면 피드가 축별 TR 을 함께 구독해야 한다
 * (`LS_FEED_MARKET_MODE` — 운영 변경 사항이라 여기서 손대지 않는다).
 *
 * 프레임의 축은 여전히 `feed_mode` 로 자기서술하며(`frameAxis`), 요청 세션으로
 * 라벨을 찍지 않는다. 소비자는 세션 집계(시/고/저/누적거래량)와 봉 거래량을
 * **축이 일치할 때만** 쓴다.
 */

type KrBookFrame = {
  date?: string; hotime?: string; tz?: string;
  stock_code?: string;
  ask_prices?: number[];
  ask_volumes?: number[];
  bid_prices?: number[];
  bid_volumes?: number[];
  total_ask_volume?: number;
  total_bid_volume?: number;
  recv_ts?: number;
};

/**
 * LS `feed_mode` → 국장 거래소 축. 모르는 값이면 null(축 불명) — 요청 세션으로
 * 찍지 않는다. 프레임 전체를 받지만 국장이 보는 것은 `feed_mode` 하나다
 * (시각 창 축이 필요한 미장과 시그니처를 공유한다 — `live/stream.ts axisOf`).
 */
export function krFrameAxis(frame: LsTickFrame): DeskLiveAxis | null {
  const feedMode = frame.feed_mode;
  if (feedMode === "krx") return "J";
  if (feedMode === "nxt") return "NX";
  if (feedMode === "unified") return "UN";
  return null;
}

/**
 * 국장 체결 원문의 KST 날짜·시각을 절대 시각으로 바꾼다. `recv_ts`는 피드가
 * 받은 시각일 뿐 체결 시각이 아니므로 fallback으로 쓰지 않는다. KST는 DST가
 * 없지만 런타임 로컬 TZ에는 맡기지 않고 +09:00을 코드에 명시한다.
 */
function krFrameInstant(frame: LsTickFrame): { epochSeconds: number; tradingDate: string } | null {
  if (frame.tz !== "Asia/Seoul") return null;
  const date = `${frame.date ?? ""}`.replace(/\D/g, "");
  const clock = `${frame.trade_time ?? ""}`.replace(/\D/g, "").slice(0, 6);
  if (date.length !== 8 || clock.length !== 6) return null;
  const parts = [
    Number(date.slice(0, 4)), Number(date.slice(4, 6)), Number(date.slice(6, 8)),
    Number(clock.slice(0, 2)), Number(clock.slice(2, 4)), Number(clock.slice(4, 6)),
  ];
  if (parts.some((part) => !Number.isInteger(part))) return null;
  const [year, month, day, hour, minute, second] = parts;
  const millis = Date.UTC(year, month - 1, day, hour - 9, minute, second);
  if (!Number.isFinite(millis) || millis < 0) return null;
  // Date.UTC의 2월 31일 같은 자동 보정을 원문으로 오인하지 않는다.
  const roundTrip = new Date(millis + 9 * 3_600_000).toISOString();
  if (
    roundTrip.slice(0, 10).replace(/-/g, "") !== date ||
    roundTrip.slice(11, 19).replace(/:/g, "") !== clock
  ) return null;
  return {
    epochSeconds: Math.floor(millis / 1_000),
    tradingDate: `${date.slice(0, 4)}-${date.slice(4, 6)}-${date.slice(6, 8)}`,
  };
}

export function krFrameTradeTs(frame: LsTickFrame): number | null {
  return krFrameInstant(frame)?.epochSeconds ?? null;
}

export function krFrameTradingDate(frame: LsTickFrame): string | null {
  return krFrameInstant(frame)?.tradingDate ?? null;
}

/** 실제 국장 SSE가 쓰는 normalizer. 회귀 테스트도 이 경로를 그대로 호출한다. */
export function toKrQuoteFrame(frame: LsTickFrame): DeskLiveQuoteFrame | null {
  return toLsQuoteFrame(frame, {
    normalizeCode: normalizeDomesticStockCode,
    axisOf: krFrameAxis,
    tradeTsOf: krFrameTradeTs,
    tradingDateOf: krFrameTradingDate,
  });
}

/**
 * 시세 스트림 — 구독 전 종목 1연결, 200ms 배치. 연결/파싱은 `live/stream.ts`
 * 공용 배선이고(미장도 같은 경로를 탄다) 국장이 채우는 건 두 가지뿐이다:
 * 코드 정규화(A 접두 제거)와 **세션 축 전달**.
 */
function openKrQuoteStream(
  ctx: DeskLiveStreamContext,
  onFrames: (frames: DeskLiveQuoteFrame[], syncedAt: string) => void,
  onDown: (error: string) => void,
): () => void {
  const codes = quoteStreamCodes(ctx, normalizeDomesticStockCode);
  return openLsQuoteStream({
    codes,
    // 축을 넘겨야 게이트웨이가 버스 축과 다를 때 틱을 흘리지 않는다(규칙 12).
    market: ctx.session as SessionQuoteMarket,
    normalizeCode: normalizeDomesticStockCode,
    axisOf: krFrameAxis,
    tradeTsOf: krFrameTradeTs,
    tradingDateOf: krFrameTradingDate,
    onFrames,
    onDown,
  });
}

/**
 * 스파크라인 백필 — 세션별 레코더 계열(`regular`/`nxt`/`integrated`)을
 * **구독 목록 전 종목 1콜**로 받는다(규칙 7, 브로커 호출 0).
 *
 * 세션 매핑이 이 파일에 남아 있는 이유: 탭 id(J/NX/UN)는 국장 데스크의 어휘이고
 * 레코더 파일 이름은 게이트웨이의 어휘라, 그 사이 변환은 국장 어댑터의 책임이다.
 * 값 축이 통합 스냅샷 하나라는 사실과 그 근거는 `live/spark.ts` 주석에 있다.
 */
function fetchSparkSeed(ctx: DeskLiveStreamContext) {
  const codes = Array.from(
    new Set(
      [...ctx.codes, ctx.code]
        .map((code) => normalizeDomesticStockCode(code))
        .filter((code) => code.length === 6),
    ),
  );
  return fetchRecordedSparkSeeds({
    market: "domestic",
    session: trendSessionOf(ctx.session),
    codes,
    // 레코더 응답 심볼은 `A005930` 표기다 — 데스크 6자리 키로 되돌린다.
    normalizeCode: normalizeDomesticStockCode,
    // 규칙 11 이 요구하는 "폴백 근거와 적용 범위"를 주석에만 두지 않고 화면까지
    // 내보낸다. J/NX 는 세션별 **기록 창**은 맞지만 값의 축은 통합 스냅샷이다.
    axisNote:
      ctx.session === "UN"
        ? undefined
        : "곡선 값은 통합(UN) 체결 기준 — 세션별 기록 창만 분리(축별 체결원 미제공)",
  });
}

/**
 * 호가 스트림 — 선택 종목 1연결. 배치의 **최신 1건**만 반영(호가는 스냅샷).
 *
 * 요청의 market=J/NX/UN에 따라 게이트웨이가 해당 축의 잔량을 골라 준다.
 * 프레임에도 axis가 있다(2026-10-19 실측: 통합은 axis:"unified").
 * 화면 메타는 이 호가 연결의 요청 세션을 사용한다. 시세의 feed_mode와 달리
 * 호가는 이미 선택 축으로 필터링되며, REST도 같은 market= 계약을 따른다.
 * 세션 전환 시 useDeskLiveData가 직전 사다리와 메타를 비운다.
 * recv_ts/hotime은 표시·진단용이다. 사다리는 브라우저 수신 시각으로만 비교한다.
 */
function openKrOrderbookStream(
  ctx: DeskLiveContext,
  onBook: (
    book: DeskLiveBookFrame,
    tradeStrength: number | null,
    syncedAt: string,
  ) => void,
  onDown: (error: string) => void,
  onAlive?: () => void,
  onAuction?: (row: AuctionIndication | null) => void,
): () => void {
  const code = normalizeDomesticStockCode(ctx.code);
  if (!code) {
    onDown("선택 종목이 없어 호가 스트림을 열지 않습니다");
    return () => {};
  }
  // 체결강도는 호가 프레임에 실리지 않는다 — 같은 연결의 tick 이벤트에서 받아
  // 다음 호가 프레임에 얹는다(REST 폴백에는 아예 없는 값이다).
  const auction = createAuctionReceiver(code, ctx.session, (row) => onAuction?.(row));
  auction.reset();
  let strength: number | null = null;
  const buffer = createFlushBuffer<DeskLiveBookFrame>((batch) => {
    const latest = batch[batch.length - 1];
    if (latest) onBook(latest, strength, latest.quotedLabel ?? "호가 시각 없음");
  });
  const close = openDeskSse(
    realtimeOrderbookStreamUrl([code], ctx.session as SessionQuoteMarket),
    {
    events: {
      // 게이트웨이 하트비트(5초). **데이터가 아니라 파이프**의 생존 신호다 —
      // 빈 시장에도 계속 온다. 종전에는 `: ping` SSE **주석**이라 EventSource
      // 가 이벤트를 발생시키지 않아 브라우저에서 볼 수 없었다.
      hb: () => onAlive?.(),
      axis: (data) => { onAlive?.(); auction.axis(data); },
      auction: (data) => { onAlive?.(); auction.auction(data); },
      orderbook: (data) => {
        const receivedAt = performance.now();
        onAlive?.();
        try {
          const raw = JSON.parse(data) as KrBookFrame;
          const frameCode = normalizeDomesticStockCode(raw.stock_code ?? "");
          if (frameCode && frameCode !== code) return;
          const { asks, bids } = buildLsLadder(raw);
          if (asks.length === 0 && bids.length === 0) return;
          buffer.push({
            code,
            asks,
            bids,
            quotedLabel: bookObservationLabel(raw),
            totalAsk: raw.total_ask_volume ?? 0,
            totalBid: raw.total_bid_volume ?? 0,
            ts: Number.isFinite(raw.recv_ts) ? Number(raw.recv_ts) : undefined,
            receivedAt,
          });
        } catch {
          // 손상 프레임은 버린다.
        }
      },
      tick: (data) => {
        onAlive?.();
        try {
          const raw = JSON.parse(data) as LsTickFrame;
          const frameCode = normalizeDomesticStockCode(raw.code ?? "");
          if (frameCode && frameCode !== code) return;
          // **가격은 취하지 않는다** — 이 파일 상단 (b) 주석 참고.
          if (typeof raw.strength === "number" && Number.isFinite(raw.strength)) {
            strength = raw.strength;
          }
        } catch {
          // 손상 프레임은 버린다.
        }
      },
    },
    onDown,
    onDisconnect: () => auction.reset(),
    labels: {
      rejected: "호가 스트림 거절됨 — 폴링으로 복귀",
      retrying: "호가 스트림 재연결 중 — 폴링으로 복귀",
    },
  });
  return () => {
    close();
    buffer.cancel();
  };
}

/**
 * 체결통보 WS — **계좌/모드 단위** 스트림(선택 종목 무관). 국장 TR 은
 * H0STCNI0(실전)/H0STCNI9(모의), tr_key 는 HTS ID 다. 연결/파싱은
 * `live/notice.ts` 공용 배선이고 이 어댑터는 TR id 와 코드 정규화만 채운다
 * (구 DomesticOrderActivityCard 와 같은 경로). **수신 전용** — 주문
 * 전송/취소/정정 호출 없음(S3 범위).
 */
const openKrNoticeStream = createNoticeStream({
  trIdForMode: (mode) => mode === "prod" ? "H0STCNI0" : "H0STCNI9",
  normalizeCode: normalizeDomesticStockCode,
  openStream: openKisNoticeStream,
});

/* ── 어댑터 ────────────────────────────────────────────────────────────── */
export const krDeskLiveAdapter: DeskLiveAdapter = {
  market: "kr",
  rules: KR_RULES,
  normalizeCode: normalizeDomesticStockCode,
  intervals: {
    // ── 폴링 주기 (스트림 배선 이후의 의미) ─────────────────────────────
    // 폴링은 이제 **주 경로가 아니라 안전망**이다: (1) 첫 화면 (2) 재연결 공백
    // (3) 프록시 버퍼링에 의한 조용한 기아. 스트림 프레임이 신선한 동안에는
    // `useDeskLiveData` 의 stale-gate 가 반복분을 건너뛴다(호출량 규칙 7).
    // 값 자체는 "스트림이 죽었을 때의 복귀 속도"로 읽으면 된다.
    quote: 5_000,
    hero: 30_000,
    candles: 60_000,
    // 2.5s → 3s: 기존 데스크 useSelectedLiveOrderbook 의 스냅샷 인터벌과 같은 값.
    // 호가는 스트림이 초당 5프레임으로 채우므로 폴은 기아 감지용이면 충분하다.
    orderbook: 3_000,
    intraday: 60_000,
    technical: 300_000,
    flow: 60_000,
    // ── context-service 패널 도메인 ─────────────────────────────────────
    // 서버 캐시 TTL 이 전 패널 900초라 **그보다 자주 물으면 같은 payload 를
    // 그대로 다시 받는다**. 뉴스/커뮤니티를 5분으로 두던 동안 15분마다 동일
    // 응답을 3번 내려받고 있었다(규칙 7). 갱신 주기를 만드는 건 클라이언트가
    // 아니라 서버 TTL 이므로 전 패널을 900초에 맞춘다. 기업정보는 콜드 빌드가
    // 6~17초라 어차피 같은 값이었다 — 도메인이 갈려 있어 늦어도 다른 **카드**를
    // 막지 않는다.
    // 다만 도메인 분리는 React 계층 이야기고, 전송 계층에서는 여섯 패널이
    // 시세·호가 폴과 같은 오리진(HTTP/1.1, 커넥션 6)을 두고 경쟁한다. 그쪽은
    // `live/context-panel.ts` 의 동시 2건 상한이 막는다.
    news: 900_000,
    community: 900_000,
    stockInfo: 900_000,
    // financials 는 폴링 없음(공시 데이터) — 종목 변경 시 1회 fetch.
    agents: 300_000,
    account: 30_000,
    orders: 15_000,
  },
  fetchQuote,
  fetchHero,
  fetchCandles,
  fetchOrderbook,
  fetchAuction,
  // openTapeStream 은 **의도적으로 구현하지 않는다.** 체결 테이프는 아래
  // openQuoteStream 의 프레임에서 만들어진다 — 같은 md:tick 채널을 두 연결로
  // 받으면 순서 역전으로 현재가가 뒤로 튄다(openKrQuoteStream 위 주석).
  openQuoteStream: openKrQuoteStream,
  fetchSparkSeed,
  // 레코더가 세션별 파일을 따로 쓴다 — 탭이 바뀌면 곡선을 새로 받아야 한다.
  sparkSeedSessionScoped: true,
  openOrderbookStream: openKrOrderbookStream,
  fetchIntraday,
  fetchIntradayHistory,
  fetchTechnical,
  fetchFlow,
  // 수급 SSE — fetchFlow 60초 폴링(기준선)과 **공존**한다. 시장 판정이 비동기라
  // 구독 개시가 한 틱 늦고, 그 사이 정리(cleanup)가 오면 열지 않는다.
  // U20: the displayed investor curve is exclusively KIS observations.
  // Legacy LS feed producers/routes stay owned by P4; do not mix LS frames here.
  openFlowStream: (_ctx, _onPatch, onDown) => {
    onDown("투자자 추이는 60초마다 조회 · NXT/통합 미지원");
    return () => {};
  },
  fetchNews,
  fetchCommunity,
  fetchStockInfo,
  fetchFinancials,
  fetchAgents,
  fetchAccount,
  fetchOrders,
  openNoticeStream: openKrNoticeStream,
};
