"use client";

import { usExchangeLabel } from "@/components/markets/shared/desk/presentation";
import { getDeskHistorySeries } from "@/lib/api/desk-history";
import { normalizeCandleSeries } from "./live/candles";

/**
 * 공용 차트 패널 — 크롬 두 가지를 한 컴포넌트로.
 *
 *  - `token` : 배경 `transparent`. 카드 표면색을 물려받아 데스크에 녹는다.
 *  - `tv`    : TradingView 자체 크롬(지수 보드 계열). **테마를 따라간다** —
 *              라이트 데스크에서는 TV 도 라이트로 간다.
 *
 * 색은 전부 `tokens.ts` 에서 온다. lightweight-charts 는 캔버스에 직접 그려
 * CSS 변수를 못 읽으므로, 테마가 바뀌면 `applyOptions()` 로 다시 먹여야 한다 —
 * 그 경로가 이 컴포넌트 안에 있다. 이게 빠지면 캔버스만 바뀌고 차트는 옛 테마로
 * 남는다(현행 실 차트들이 색을 하드코딩하고 있던 이유이기도 하다).
 *
 * 지표는 **계산하지 않고 props 로 받는다.** 프리뷰는 목업을, 실 보드는 이미
 * 들고 있는 `technical` 값을 그대로 넣으면 된다.
 *
 * ── 두 가지 원칙 ──────────────────────────────────────────────────────
 *  1) **캔들이 없으면 그리지 않는다.** `candles` 가 `undefined` 면 축·시리즈를
 *     비워 두고 캔버스 위에 로딩/실패 오버레이만 얹는다. 시드 랜덤워크 같은
 *     대체 캔들을 그리면 사용자가 그것을 시세로 읽는다.
 *  2) **라이브 가격은 서버가 지목한 마지막 봉만 갱신한다.** 틱마다 `setData` 를 부르면
 *     일봉 4,000행 × 10시리즈를 매번 재업로드하게 된다 — 캔들·거래량 두
 *     시리즈에 `series.update()` 로 마지막 봉 하나만 흘린다. 지표선은 폴
 *     주기(캔들 재조회)에만 갱신한다.
 *  3) **덧칠 대상은 "진행 중인 봉"뿐이다.** 마지막 봉이 이미 마감된 봉이면
 *     그 위에 현재가를 쓰지 않는다 — 없는 봉보다 틀린 봉이 나쁘다.
 *     판정 근거는 (a) 서버 권위 표식 `unsettled`(D/W/M/Y — 국장은
 *     `exact_axis_period`로 동일 거래소 축 틱만, 미장은 `official_regular_daily`로
 *     정규장 축 틱만 허용하고 W/M/Y는 기존 거래량을 보존한다. KR 장후 시간외
 *     보기에서는 `off`), (b) 분봉은 서버 그리드 기준 버킷 계산이다. 실측
 *     (2026-08-03 16:27 KST): 게이트웨이
 *     `minute-candles` 의 마지막 1분봉은 16:26 — 진행 중인 16:27 봉을 내지
 *     않는다(MinuteRoller 가 분 경계에서만 flush). 다음 버킷을 첫 틱으로 열면
 *     세션 개시 이후 OHLCV가 아니므로, 동일 버킷 HTTP 권위 봉을 받을 때까지
 *     degraded만 버킷당 1회 통지한다. 첫 틱 시드/브라우저 날짜 신설은 기각했다.
 *
 * ── 틱 입력 경로 ───────────────────────────────────────────────────────
 *  · `ticks`     : 5Hz 틱 버스(권장). 구독은 effect 안에서만 일어나 **리렌더를
 *                  유발하지 않고**, 캔버스는 `series.update()` 로만 움직인다.
 *  · `livePrice` : 버스가 없는 소비자(목업/미장 폴 경로)용 폴백 입력.
 * 둘 다 아래 `applyLiveSample` 하나로 수렴한다 — 두 경로가 다른 규칙으로 봉을
 * 만들면 화면 숫자와 캔버스가 어긋난다.
 */

import { KR_RANGE_FAILED, NO_KR_AFTER_KEPT, keepKrDailyDisplay, krAfterViewStatus, krDailyDisplay, krPollFailureSnapshot, krPollFailureSubscribe, krResponseBoot, krRowDate, krRowDisplays, krVisibleDateSpan, mergeKrDailyDisplay, nextKrDisplaySeq, type KrAfterKept, type KrPollFailure } from "./live/kr-daily-display";
import { krAfterProtocolSnapshot, krAfterProtocolSubscribe, krEnsureAfterProtocol, krNoteAfterOrigin } from "./live/kr-after-protocol";
import { getKrDailyDisplayRange } from "@/lib/api/market";
import { normalizeDomesticStockCode } from "@/lib/domestic-stock-code";
import { candleAuthorityBadge, projectChartIndicators, selectIndicatorBars } from "./live/chart-projection";
import { memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { MARKET_SESSION_AXIS_LABELS } from "@/generated/frontend-shared/utils/market-sessions";
import { Camera } from "@/generated/frontend-shared/ui/icons";
import type { PersistenceCoverage } from "@/lib/api/n7s9-lrh";
import {
  CandlestickSeries,
  HistogramSeries,
  LineSeries,
  TickMarkType,
  createChart,
  type IChartApi,
  type ISeriesApi,
  type LogicalRange,
  type MouseEventParams,
} from "lightweight-charts";
import {
  SERIES_PALETTE,
  TRADING_VIEW_THEMES,
  candleSeriesOptions,
  directionColors,
  volumeSeriesOptions,
  withAlpha,
  type MarketId,
  type ThemeName,
} from "@/generated/frontend-shared/design/tokens";
import type {
  DeskCandle,
  DeskLinePoint,
  DeskTimeframe,
  DeskIndicators,
  MarketPresentation,
} from "./types";
import {
  isTimeWindowAxis,
  type DeskCandleAuthority,
  type DeskLiveAxis,
  type DeskLiveBarPolicy,
  type DeskSessionFormingBar,
  type DeskLiveTick,
  type DeskTickSource,
} from "./live/types";
import { sessionFormingBadge, sessionFormingTooltip } from "./live/session-forming";
import { formingSocketTail, formingTailKey, rebaseFormingSocketTail, type FormingTailBar } from "./live/forming-socket-tail";
import {
  deskChartEmptyState,
  deskFormingRender,
  deskLiveBarRender,
  deskLiveTickUpdate,
  deskVisibleBarCount,
  deskVisibleBarsAfterRange,
  planDeskVisibleBarsApplication,
  resetDeskVisibleBarsOnContextChange,
  resolveDeskVisibleBarsCommit,
  type DeskLiveSample,
  type DeskRenderCandle,
} from "./live/forming-render";
// 라이브 봉 판정 규칙은 순수 모듈에 있다(React·차트 라이브러리 무관, 단위 테스트 가능).
import {
  chartIntervalMinutes,
  displayedCandleFacts,
  isoDay,
  liveSampleGateForPolicy,
  planLiveBar,
  type LiveBarPlan,
} from "./live/chart-bar";
import { type OverseasDeskChart } from "@/lib/api/overseas-market";
import { planFirstChartWindow } from "./live/chart-request";
import { deskIndicatorSegments, deskIndicatorSeriesVisible } from "./live/indicators";
import { formatChartIndicatorPrice } from "./live/chart-indicator-format";
import { deskOhlcHeaderText, isNoTradeRow, minuteEstimateTooltip } from "./live/minute-display-candles";
import {
  DESK_SLOT_PENDING,
  DeskSkeleton,
  deskSlotText,
  deskUserReason,
  type DeskSlotStatus,
} from "./DeskEmptyState";
import {
  createDeskChartTimeFormatter,
  type DeskChartTickKind,
  type DeskChartTimeFormatter,
} from "@/lib/markets/shared/desk-format";

/** TradingView 크롬은 지수 보드와 공용 토큰을 쓴다. */
const TV_THEMES = TRADING_VIEW_THEMES;

/**
 * 기간 선택 — 실제 데스크(`SubscribedStocksPage`)의 상수와 동일하게 맞춘다.
 *   DETAIL_CHART_MINUTE_OPTIONS   = 1,3,5,10,15,30,60,120,240
 *   DETAIL_CHART_PRIMARY_TIMEFRAMES = D 일봉 / W 주봉 / M 월봉 / Y 년봉
 * 실 데스크는 `detailChartIntervalMinutes()` 로 버킷을 바꿔 **데이터를 실제로
 * 갈아끼운다.** 프리뷰도 목업을 재집계해 같은 동작을 한다.
 */
export const DESK_MINUTE_OPTIONS = [1, 3, 5, 10, 15, 30, 60, 120, 240] as const;

export const DESK_TIMEFRAMES: DeskTimeframe[] = [
  ...DESK_MINUTE_OPTIONS.map((m) => ({ id: `${m}m`, label: String(m), group: "분" as const })),
  { id: "D", label: "일봉", group: "기간" },
  { id: "W", label: "주봉", group: "기간" },
  { id: "M", label: "월봉", group: "기간" },
  { id: "Y", label: "년봉", group: "기간" },
];

/**
 * 분봉이면 버킷 분 수, 아니면 null — 실 데스크 `detailChartIntervalMinutes` 대응.
 * 판정 규칙은 `live/chart-bar.ts` 하나에만 둔다(라이브 봉 판정과 같은 규약이어야
 * 하므로 정규식을 두 벌 두지 않는다).
 */
export const deskIntervalMinutes = chartIntervalMinutes;

export const DESK_INDICATOR_LEGEND = [
  { label: "MA5", key: "ma5" },
  { label: "MA20", key: "ma20" },
  { label: "MA60", key: "ma60" },
  { label: "MA120", key: "ma120" },
  { label: "LWMA30", key: "wma30" },
  { label: "BB(20,2)", key: "bb" },
  { label: "RSI(14)", key: "rsi" },
  { label: "RS(시장)", key: "rs" },
] as const;

function deskTickKind(tickMarkType: TickMarkType): DeskChartTickKind {
  switch (tickMarkType) {
    case TickMarkType.Year: return "year";
    case TickMarkType.Month: return "month";
    case TickMarkType.DayOfMonth: return "day";
    default: return "time";
  }
}

/**
 * 시간축과 크로스헤어 하단 칩은 반드시 같은 공통 formatter를 쓴다.
 * applyOptions는 병합이므로 D↔분봉 전환 때 두 callback을 모두 교체한다.
 */
function tvTimeOptions(market: MarketId, timeframe: string) {
  const formatter = createDeskChartTimeFormatter(market, timeframe);
  return {
    formatter,
    timeScale: {
      timeVisible: formatter.intraday,
      secondsVisible: false,
      tickMarkFormatter: (time: number, tickMarkType: TickMarkType) =>
        formatter.formatTick(time, deskTickKind(tickMarkType)),
    },
    localization: {
      timeFormatter: (time: number) => formatter.formatLabel(time),
    },
  };
}

function indicatorTextColor(theme: ThemeName, key: keyof (typeof SERIES_PALETTE)["light"]): string {
  if (key === "bb") return theme === "light" ? "#0369a1" : "#38bdf8";
  if (key === "rs") return theme === "light" ? "#9f1239" : "#fb7185";
  return SERIES_PALETTE[theme][key];
}

function tvChartOptions(theme: ThemeName, market: MarketId, timeframe: string) {
  const T = TV_THEMES[theme];
  const time = tvTimeOptions(market, timeframe);
  return {
    layout: { background: { color: T.bg }, textColor: T.text, attributionLogo: false, panes: { separatorColor: T.border, separatorHoverColor: T.border } },
    grid: { vertLines: { color: T.grid }, horzLines: { color: T.grid } },
    rightPriceScale: { borderColor: T.border, scaleMargins: { top: 0.14, bottom: 0.08 } },
    timeScale: {
      borderColor: T.border,
      ...time.timeScale,
      fixLeftEdge: false, fixRightEdge: true,
      lockVisibleTimeRangeOnResize: true, // A panel resize is not a user zoom of N slots.
    },
    localization: time.localization,
    crosshair: {
      mode: 1 as const,
      vertLine: { color: withAlpha(T.muted, 0.8), style: 2, labelBackgroundColor: T.chipBg },
      horzLine: { color: withAlpha(T.muted, 0.8), style: 2, labelBackgroundColor: T.chipBg },
    },
    trackingMode: { exitMode: 1 as const },
    handleScroll: { horzTouchDrag: true, vertTouchDrag: false },
    handleScale: { pinch: true },
  };
}

export function tvCandleOptions(theme: ThemeName, market: MarketId) {
  const c = candleSeriesOptions(theme, market);
  return { ...c, borderVisible: true, borderUpColor: c.upColor, borderDownColor: c.downColor };
}

/**
 * 우측 가격축 포맷 — 천단위 구분.
 *
 * ⚠️ 전역 `localization.priceFormatter` 로 하면 **모든 패널**의 축이 가격으로
 * 찍힌다(거래량 8,120,587 이 가격처럼, RSI 36.1 이 "36" 으로). 그래서 축을
 * 소유한 **캔들 시리즈에만** priceFormat 을 건다 — 실 `SharedOHLCDetailChart`
 * 도 같은 이유로 전역 포맷터를 걷어내고 시리즈별로 준다.
 */
function candlePriceFormat(presentation: MarketPresentation) {
  return {
    type: "custom" as const,
    minMove: presentation.priceMinMove,
    formatter: (price: number) => presentation.price(price),
  };
}

/** 캔들/지표 미도착 시의 안정 identity — 매 렌더 새 배열을 만들면 effect 가 돈다. */
/**
 * 세션 축 → 화면 라벨. 차트 헤더가 `presentation.exchange`("KRX")를 세션과
 * 무관하게 찍고 있어서, 통합/NXT 봉을 보면서도 "KRX"라고 적혀 있었다.
 * 지금 어느 축의 봉을 보고 있는지는 화면에 드러나야 한다.
 * 라벨 문구는 shared `market-sessions.ts` 표와 같은 어휘를 쓴다.
 */
const AXIS_LABEL: Record<DeskLiveAxis, string> = MARKET_SESSION_AXIS_LABELS;

const NO_CANDLES: DeskCandle[] = [];
const NO_RS: DeskLinePoint[] = [];
const NO_INDICATORS: DeskIndicators = {
  ma5: [], ma20: [], ma60: [], ma120: [], wma30: [], bbUpper: [], bbLower: [], rsi14: [],
};

function liveHeaderColor(
  bar: DeskCandle,
  baseRows: readonly DeskCandle[],
  themeName: ThemeName,
  marketId: MarketId,
): string {
  const dir = directionColors(themeName, marketId);
  const lastRow = baseRows[baseRows.length - 1];
  const prevRow = lastRow && bar.time > lastRow.time ? lastRow : baseRows[baseRows.length - 2];
  const refClose = prevRow?.close ?? bar.open;
  return bar.close >= refClose ? dir.up : dir.down;
}

function DeskChartWait({ reason }: { reason?: string }) {
  const [seconds, setSeconds] = useState(0);
  useEffect(() => {
    const started = performance.now();
    const timer = window.setInterval(() => setSeconds(Math.floor((performance.now() - started) / 1000)), 1000);
    return () => window.clearInterval(timer);
  }, []);
  return <span role="status">{reason && reason !== "조회 중" ? reason : "차트 불러오는 중"} · {seconds}초 경과</span>;
}

function DeskChartPanelImpl({
  presentation, instrument, theme, candles, officialCandles, indicators, rsSeries, rsNote,
  timeframe = "D", onTimeframeChange, livePrice = null, liveTs = null, liveAxis = null,
  ticks, candleAxis, candleAuthority, persistenceCoverage, deskChart, sessionFormingBar, liveBarPolicy = "server_authority",
  selectedSession = "",
  status = DESK_SLOT_PENDING, onRetry,
}: {
  selectedSession?: string;
  presentation: MarketPresentation;
  /** 헤더 표기용 — 가격은 쓰지 않는다(차트는 캔들과 라이브 틱만 본다). */
  instrument: { code: string; name: string; exchange?: string };
  theme: ThemeName;
  /** 아직 안 왔으면 `undefined` — **대체 캔들을 그리지 않는다.** */
  candles?: DeskCandle[];
  /** Real minute input; display-only inferred rows never become tick targets. */
  officialCandles?: DeskCandle[];
  indicators?: DeskIndicators;
  /** 시장 벤치마크 대비 상대강도 — 일/주/월/년봉 전용. */
  rsSeries?: DeskLinePoint[];
  /** RS만 비었을 때 크로스헤어와 칩 tooltip에 표시할 제한된 사유. */
  rsNote?: string;
  timeframe?: string;
  onTimeframeChange?: (id: string) => void;
  /**
   * 선택 종목의 최신 체결가 — **`ticks` 가 없을 때의 폴백 입력**이다.
   * `ticks` 가 있으면 그쪽이 권위이고 이 값은 readout 폴백에만 쓰인다.
   */
  livePrice?: number | null;
  /**
   * `livePrice` 가 실린 프레임의 시각(ms, `recv_ts`). **분봉 버킷 판정의 근거**다.
   * 렌더에서 벽시계(`Date.now()`)를 읽지 않기 위해 시각도 데이터로 받는다 —
   * 시계를 렌더에서 읽으면 같은 props 로도 결과가 달라진다(react-hooks/purity).
   * 없으면 분봉 readout 은 라이브 봉을 접지 않는다(캔버스는 계속 움직인다).
   */
  liveTs?: number | null;
  /**
   * `livePrice` 를 실어 온 프레임의 세션 축. 헤더 시/고/저/종 readout 이
   * 캔버스와 **같은 게이트**를 타게 하려고 받는다 — 캔버스만 막고 readout 을
   * 열어 두면 프리마켓 탭 헤더에 정규장 현재가가 찍힌다(규칙 12).
   * 거래소 축(국장)에서는 종전대로 무시된다.
   */
  liveAxis?: DeskLiveAxis | null;
  /**
   * 5Hz 틱 버스(`useDeskLiveData().live.ticks`). identity 가 마운트 동안
   * 고정이라 prop 으로 내려도 memo 가 깨지지 않고, 구독이 effect 안에서만
   * 일어나므로 틱이 리렌더를 유발하지 않는다.
   */
  ticks?: DeskTickSource;
  /**
   * 지금 그려진 캔들을 실제로 만들어 낸 세션 축(`overlay.candleAxis`).
   * `null` 은 "이 계열에는 세션 축이 없다"는 적극적 선언이다(미장 일봉 등).
   *
   * 축 불일치의 처리는 **축의 종류에 따라 다르다**(`isTimeWindowAxis`):
   *  · 거래소 축(국장 J/NX/UN) — 거래량만 막고 **가격은 쓴다**. LS 는 통합 단일
   *    채널이라 여기서 가격까지 막으면 J/NX 탭이 영구히 멈춘다.
   *  · 시각 창 축(미장 세션) — 계열이 그 창으로 이미 잘려 있으므로 표본을 통째로
   *    버린다. 안 그러면 프리마켓 탭 오른쪽 끝에 정규장 봉이 열린다(규칙 12).
   */
  candleAxis?: DeskLiveAxis | null;
  /** 현재 버킷의 서버 권위 상태와 provenance. */
  candleAuthority?: DeskCandleAuthority;
  persistenceCoverage?: PersistenceCoverage | null;
  /** N15 additive all-session capability and forming authority. */
  deskChart?: OverseasDeskChart | null;
  sessionFormingBar?: DeskSessionFormingBar | null;
  /** 틱 overlay 허용 범위(분봉/미장 D/그 외). */
  liveBarPolicy?: DeskLiveBarPolicy;
  /** 새 분봉 버킷을 틱으로 열지 못했음을 훅/status 소유자에게 알린다. */
  status?: DeskSlotStatus;
  onRetry?: () => void;
}) {
  const historyKey = `${presentation.id}:${instrument.code}:${selectedSession}:${timeframe}`;
  const [history, setHistory] = useState<{ key: string; rows: DeskCandle[]; officialRows: DeskCandle[]; state: string; note?: string }>({ key: historyKey, rows: [], officialRows: [], state: "" });
  const historyRequest = useRef<AbortController | null>(null);
  const requestOlderRef = useRef<() => void>(() => {});
  const historyArmed = useRef(false);
  const priorData = useRef<{ key: string; times: number[] }>({ key: "", times: [] });
  if (history.key !== historyKey) setHistory({ key: historyKey, rows: [], officialRows: [], state: "" });
  useEffect(() => {
    historyArmed.current = false;
    return () => { historyRequest.current?.abort(); historyRequest.current = null; };
  }, [historyKey]);
  const historyRows = useMemo(() => history.key === historyKey ? history.rows : [], [history, historyKey]);
  const historyOfficialRows = useMemo(() => history.key === historyKey ? history.officialRows : [], [history, historyKey]);
  const combined = useMemo(() => normalizeCandleSeries([...historyRows, ...(candles ?? NO_CANDLES)]), [historyRows, candles]);
  const [krDailyView, setKrDailyView] = useState<"regular" | "after">("regular");
  const hasKrDailyView = presentation.id === "kr" && timeframe === "D" && candleAxis === "J";
  const krAfterActive = hasKrDailyView && krDailyView === "after";
  const effectiveLiveBarPolicy: DeskLiveBarPolicy = krAfterActive ? "off" : liveBarPolicy;
  // R2-G4UI: the after view asks the server for the dates the chart shows (pan/zoom included)
  // and refreshes them every 60s, so older/history rows get their after-hours values too.
  const [krVisibleSpan, setKrVisibleSpan] = useState<{ key: string; from: string; to: string } | null>(null);
  // Which gateway boot is current is decided only by the one protocol check (kr-after-protocol);
  // data answers of any other boot are never shown. Values are ordered by the server's
  // answer_version, the failure notice by send number (keepKrDailyDisplay). Rows keep their
  // response's boot and send number, so folding them again changes nothing.
  const krProtocol = useSyncExternalStore(krAfterProtocolSubscribe, krAfterProtocolSnapshot, krAfterProtocolSnapshot);
  const krActiveBoot = krProtocol.kind === "supported" ? krProtocol.boot : null;
  useEffect(() => krAfterActive ? krEnsureAfterProtocol() : undefined, [krAfterActive]);
  // A failed shared-poll send (C) is folded once, like a failed range request, for this stock's
  // dates its answers carry. A failure answer of a boot other than the confirmed one is not this
  // view's (v2.2 §4.3); nor is a failure from before this chart key began.
  const krPollFailure = useSyncExternalStore(krPollFailureSubscribe, krPollFailureSnapshot, krPollFailureSnapshot);
  const krPollFailed = (f: KrPollFailure | null) => f && hasKrDailyView && normalizeDomesticStockCode(f.code) === normalizeDomesticStockCode(instrument.code)
    && (f.boot === null || f.boot === krActiveBoot) ? f.times.map(time => [time, KR_RANGE_FAILED, f.seq, null] as const) : [];
  const [krKept, setKrKept] = useState<{ key: string; rows: DeskCandle[]; active: string | null; failure: KrPollFailure | null; kept: KrAfterKept }>(() => ({ key: historyKey, rows: combined, active: krActiveBoot, failure: krPollFailure, kept: keepKrDailyDisplay(NO_KR_AFTER_KEPT, krRowDisplays(combined), krActiveBoot) }));
  if (krKept.key !== historyKey || krKept.rows !== combined || krKept.active !== krActiveBoot || krKept.failure !== krPollFailure) {
    setKrKept(prev => {
      const same = prev.key === historyKey;
      const failed = same && prev.failure !== krPollFailure ? krPollFailed(krPollFailure) : [];
      return { key: historyKey, rows: combined, active: krActiveBoot, failure: krPollFailure,
        kept: keepKrDailyDisplay(same ? prev.kept : NO_KR_AFTER_KEPT, [...failed, ...krRowDisplays(combined)], krActiveBoot) };
    });
  }
  const krSpanRowsRef = useRef<DeskCandle[]>(combined);
  const krSpanSetRef = useRef<(range: LogicalRange | null) => void>(() => {});
  // Unsupported or not yet decided: no after-hours value is shown (regular candles).
  const krAfterRows = useMemo(() => !krAfterActive ? combined
    : mergeKrDailyDisplay(combined, krProtocol.kind === "supported" && krKept.key === historyKey ? krKept.kept.byTime : new Map()),
  [combined, krAfterActive, krKept, historyKey, krProtocol]);
  const rows = useMemo(() => hasKrDailyView ? krDailyDisplay(krAfterRows, krDailyView) : combined, [krAfterRows,combined,hasKrDailyView,krDailyView]);
  useEffect(() => {
    krSpanRowsRef.current = combined;
    krSpanSetRef.current = (range) => {
      const span = krVisibleDateSpan(krSpanRowsRef.current, range);
      setKrVisibleSpan(prev => !span ? prev : prev && prev.key === historyKey && prev.from === span.from && prev.to === span.to ? prev : { key: historyKey, ...span });
    };
  }, [combined, historyKey]);
  useEffect(() => {
    if (!krAfterActive || !krVisibleSpan || krVisibleSpan.key !== historyKey) return;
    const abort = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const load = () => {
      const seq = nextKrDisplaySeq();
      void getKrDailyDisplayRange(instrument.code, krVisibleSpan.from, krVisibleSpan.to, { signal: abort.signal })
        .then(({ byTime, meta }) => {
          const boot = krResponseBoot(meta);
          krNoteAfterOrigin(boot);
          setKrKept(prev => prev.key !== historyKey ? prev : { ...prev, kept: keepKrDailyDisplay(prev.kept, [...byTime].map(([time, d]) => [time, d, seq, boot] as const), prev.active) });
        })
        // A failed request is a failed re-query of every date it asked for: the dates are marked
        // (shown answers stay), until a finished answer from a later request for each date.
        .catch(() => { if (!abort.signal.aborted) setKrKept(prev => prev.key !== historyKey ? prev : { ...prev, kept: keepKrDailyDisplay(prev.kept,
          prev.rows.filter(row => { const date = krRowDate(row.time); return date >= krVisibleSpan.from && date <= krVisibleSpan.to; }).map(row => [row.time, KR_RANGE_FAILED, seq, null] as const), prev.active) }); })
        .finally(() => { if (!abort.signal.aborted) timer = setTimeout(load, 60_000); });
    };
    timer = setTimeout(load, 400); // a pan settles before asking
    return () => { abort.abort(); clearTimeout(timer); };
    // A newly confirmed boot (or protocol state) asks the visible dates again at once.
  }, [krAfterActive, krVisibleSpan, historyKey, instrument.code, krActiveBoot]);
  // Badge facts come from the rows on screen only, so a past row drawn with its regular
  // candle (no after-hours value yet / unavailable / beyond the provider range) is counted.
  const krAfterStatus = useMemo(() => {
    if (!krAfterActive) return null;
    const span = krVisibleSpan?.key === historyKey ? krVisibleSpan : null;
    const shown = span ? krAfterRows.filter(row => { const date = krRowDate(row.time); return date >= span.from && date <= span.to; }) : krAfterRows;
    return krAfterViewStatus(shown, krKept.kept.refreshFailed, krProtocol.kind);
  }, [krAfterActive, krVisibleSpan, historyKey, krAfterRows, krKept, krProtocol]);
  // Received rows compute official indicators even while the acquisition is partial or failed.
  const acquisitionState = candleAuthority?.acquisition?.state;
  const acquisitionSettled = acquisitionState !== "partial";
  const acquisitionFailed = acquisitionState === "failed" || acquisitionState === "expired";
  // A paged preview has no current-bar lookup outcome yet. The history status owns the acquisition result.
  const authorityBadge = acquisitionSettled && !acquisitionFailed ? candleAuthorityBadge(candleAuthority) : null;
  const indicatorInput = useMemo(() => normalizeCandleSeries([
    ...selectIndicatorBars(historyOfficialRows),
    ...selectIndicatorBars(officialCandles ?? rows),
  ]), [historyOfficialRows, officialCandles, rows]);
  const ind = useMemo(() => hasKrDailyView || historyRows.length
    ? projectChartIndicators(indicatorInput, rows, deskIntervalMinutes(timeframe))
    : indicators ?? NO_INDICATORS, [hasKrDailyView, historyRows.length, indicatorInput, rows, indicators, timeframe]);
  useEffect(() => {
    requestOlderRef.current = () => {
      if (!acquisitionSettled || historyRequest.current || history.state === "end" || !combined.length) return;
      const abort = new AbortController();
      historyRequest.current = abort;
      setHistory(prev => ({ ...prev, state: "loading" }));
      void getDeskHistorySeries({ code: instrument.code, market: presentation.id, session: selectedSession,
        exchange: instrument.exchange, timeframe, before: combined[0].time, beforeTradingDate: combined[0].tradingDate }, { signal: abort.signal })
        .then(older => { if (!abort.signal.aborted) setHistory(prev => prev.key !== historyKey ? prev : ({ ...prev,
          rows: normalizeCandleSeries([...older.candles, ...prev.rows]),
          officialRows: normalizeCandleSeries([...older.officialCandles, ...prev.officialRows]), state: older.candles.length ? "" : "end",
          note: older.partialNote || prev.note })); })
        .catch(error => { if (!abort.signal.aborted) setHistory(prev => prev.key !== historyKey ? prev : ({ ...prev,
          state: "failed" })); })
        .finally(() => { if (historyRequest.current === abort) historyRequest.current = null; });
    };
  }, [acquisitionSettled, combined, history.state, historyKey, instrument.code, instrument.exchange, presentation.id, selectedSession, timeframe]);
  const rs = rsSeries ?? NO_RS;
  // N15-R3-5: per-candle render data of the D today cell (design tokens). The
  // official rows stay the indicator and live-tick input; an own-feed/paused
  // display slot is appended after them for rendering only.
  const formingRender = useMemo(
    () => deskFormingRender({
      rows,
      forming: sessionFormingBar,
      timeframe,
      theme,
      market: presentation.id,
      indicators: ind,
      timeSlots: candleAuthority?.timeSlots,
    }),
    [rows, sessionFormingBar, timeframe, theme, presentation.id, ind, candleAuthority?.timeSlots],
  );
  const renderTotal = formingRender.total;
  // Only the first socket-only candle changes React state; ordinary ticks
  // continue to paint through the series API without a React render.
  const [socketTailRender, setSocketTailRender] = useState<typeof formingRender | null>(null);
  const formingTailHeldRef = useRef<FormingTailBar | null>(null);
  const socketTailRenderRef = useRef<typeof formingRender | null>(null);

  const containerRef = useRef<HTMLDivElement | null>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const candleRef = useRef<ISeriesApi<"Candlestick"> | null>(null);
  const volumeRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const linesRef = useRef<Record<string, ISeriesApi<"Line">> | null>(null);
  const indicatorSegmentRefs = useRef<Record<string, ISeriesApi<"Line">[]>>({});

  // 지표 시리즈별 표시 토글 — 칩 클릭 시 applyOptions({visible})만 바꾼다.
  // 데이터를 다시 만들지 않으므로 줌·스크롤이 유지되고, 상태는 컴포넌트가
  // 살아 있는 동안(기간·테마 전환 포함) 이어진다. ref 동기화는 effect 에서만
  // 한다(렌더 중 ref 접근 금지 — react-hooks/refs).
  // RS는 기존 사용자 화면을 바꾸지 않도록 최초 진입 기본 off다.
  const [hidden, setHidden] = useState<Record<string, boolean>>({ rs: true });
  const hiddenRef = useRef(hidden);

  // 분봉 여부 — 시간축 표시/포맷의 근거. 판정 규칙은 chart-bar 한 곳(deskIntervalMinutes).
  const intraday = deskIntervalMinutes(timeframe) != null;
  const intradayRef = useRef(intraday);
  const timeframeRef = useRef(timeframe);
  const chartTimeFormatter = useMemo(
    () => createDeskChartTimeFormatter(presentation.id, timeframe),
    [presentation.id, timeframe],
  );
  const chartTimeFormatterRef = useRef<DeskChartTimeFormatter>(chartTimeFormatter);
  const themeRef = useRef(theme);
  const rsNoteRef = useRef(rsNote);
  /** 크로스헤어 판독 오버레이 — 값 갱신은 DOM 직접(마우스 이동마다 리렌더 금지, 규칙 14). */
  const readoutRef = useRef<HTMLDivElement | null>(null);
  const liveHeaderRef = useRef<HTMLSpanElement | null>(null);
  const attributionByTimeRef = useRef(new Map<number, DeskRenderCandle>());
  // The held bar belongs to one server array and chart context.
  const liveBarRef = useRef<{
    src: DeskCandle[];
    bar: DeskCandle;
    candle: DeskRenderCandle;
  } | null>(null);
  const candleAxisRef = useRef(candleAxis);
  const liveBarPolicyRef = useRef(effectiveLiveBarPolicy);
  const deskChartRef = useRef(deskChart);

  // "최근 N봉만 표시" — 양방향 동기화.
  //  · 입력 → 차트: Enter/blur 확정 시 timeScale 의 보이는 범위만 조절한다.
  //    데이터·지표는 자르지 않으므로 이후 수동 팬/줌이 자유롭고, 기간 전환·캔들
  //    갱신으로 setData 가 다시 돌 때도 재적용한다. 빈 값이면 fitContent.
  //  · 차트 → 입력: 휠·드래그 줌을 subscribeVisibleLogicalRangeChange 로 받아
  //    현재 보이는 봉 수를 입력에 표시한다. 자동 모드의 짧은 봉 수는 재적용
  //    기준으로 고정하지 않으므로 종목·주기 전환 시 해당 주기의 기본 표시
  //    범위로 초기화되고, 동일 주기 안의 수동 입력·줌만 유지된다.
  const [barsInput, setBarsInput] = useState("");
  const visibleBarsRef = useRef<{ bars: number | null; explicit: boolean }>({ bars: null, explicit: false });
  const barsInputElRef = useRef<HTMLInputElement | null>(null);
  // 구독 콜백은 차트 생성 effect 에 살고 candles 는 데이터 effect 로 갈린다 —
  // 콜백이 읽을 캔들 개수는 ref 로 넘긴다(ref 동기화는 effect 에서만).
  const totalBarsRef = useRef(0);

  const applyVisibleBars = useCallback((total: number) => {
    const ts = chartRef.current?.timeScale();
    if (!ts) return;
    // `total` is the rendered bar count (a D display slot counts as one bar).
    const plan = planDeskVisibleBarsApplication(visibleBarsRef.current, total);
    if (plan.range == null) {
      // setData may already have fitted the same short series, emitting no
      // later range event. Sync only the display input; an automatic short
      // count must not become the re-apply target for the next series.
      if (plan.autoSyncInput != null && document.activeElement !== barsInputElRef.current) {
        setBarsInput(String(plan.autoSyncInput));
      }
      // 미설정이거나 캔들 개수보다 크면 전체 표시.
      ts.fitContent();
      // BB-WTS-UI-016: 좌측 끝 X축 라벨(예: 12월)이 캔버스 좌단에 걸려 잘리지 않도록 소량 여백 확보.
      if (total > 0) {
        const fitted = ts.getVisibleLogicalRange();
        if (fitted && fitted.from >= 0 && fitted.to > fitted.from) {
          const leftPad = Math.max(1, (fitted.to - fitted.from) * 0.03);
          ts.setVisibleLogicalRange({ from: fitted.from - leftPad, to: fitted.to });
        }
      }
      return;
    }
    // 오른쪽 끝 고정을 유지하며 최신 N칸까지 표시한다.
    ts.setVisibleLogicalRange(plan.range);
  }, []);

  const commitVisibleBars = useCallback(() => {
    const next = resolveDeskVisibleBarsCommit(visibleBarsRef.current, barsInput, totalBarsRef.current);
    visibleBarsRef.current = next.state;
    if (next.display != null) setBarsInput(next.display);
    if (next.apply) applyVisibleBars(renderTotal);
  }, [barsInput, renderTotal, applyVisibleBars]);

  const applyVisibility = useCallback(() => {
    const L = linesRef.current;
    if (!L) return;
    const h = hiddenRef.current;
    (["ma5", "ma20", "ma60", "ma120", "wma30"] as const).forEach((key) =>
      L[key]?.applyOptions({ visible: deskIndicatorSeriesVisible(h, key) }),
    );
    L.bbUpper?.applyOptions({ visible: deskIndicatorSeriesVisible(h, "bbUpper") });
    L.bbLower?.applyOptions({ visible: deskIndicatorSeriesVisible(h, "bbLower") });
    L.rsi?.applyOptions({ visible: deskIndicatorSeriesVisible(h, "rsi") });
    L.rs?.applyOptions({ visible: !h.rs && !intradayRef.current });
    for (const [key, series] of Object.entries(indicatorSegmentRefs.current)) {
      const visible = deskIndicatorSeriesVisible(h, key);
      series.forEach((item) => item.applyOptions({ visible }));
    }
  }, []);

  const applyTheme = useCallback((next: ThemeName) => {
    chartRef.current?.applyOptions(tvChartOptions(next, presentation.id, timeframeRef.current));
    candleRef.current?.applyOptions({
      ...tvCandleOptions(next, presentation.id),
      priceFormat: candlePriceFormat(presentation),
    });
    volumeRef.current?.applyOptions(volumeSeriesOptions(next));
    const L = linesRef.current;
    if (!L) return;
    const P = SERIES_PALETTE[next];
    L.ma5.applyOptions({ color: P.ma5 });
    L.ma20.applyOptions({ color: P.ma20 });
    L.ma60.applyOptions({ color: P.ma60 });
    L.ma120.applyOptions({ color: P.ma120 });
    L.wma30.applyOptions({ color: P.wma30 });
    L.bbUpper.applyOptions({ color: P.bb });
    L.bbLower.applyOptions({ color: P.bb });
    L.rsi.applyOptions({ color: P.rsi });
    L.rs.applyOptions({ color: P.rs });
    const colors: Record<string, string> = {
      ma5: P.ma5, ma20: P.ma20, ma60: P.ma60, ma120: P.ma120,
      wma30: P.wma30, bbUpper: P.bb, bbLower: P.bb, rsi: P.rsi,
    };
    for (const [key, series] of Object.entries(indicatorSegmentRefs.current)) {
      series.forEach((item) => item.applyOptions({ color: colors[key] }));
    }
  }, [presentation]);

  // 생성은 1회. 테마 반영은 아래 effect.
  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    const P0 = SERIES_PALETTE.light;
    const base = tvChartOptions("light", presentation.id, timeframeRef.current);
    const chart = createChart(el, { autoSize: true, ...base });
    chartRef.current = chart;

    candleRef.current = chart.addSeries(
      CandlestickSeries,
      { ...tvCandleOptions("light", presentation.id), priceFormat: candlePriceFormat(presentation) },
    );

    const line = (color: string, lineWidth: 1 | 2 = 1) =>
      chart.addSeries(
        LineSeries,
        { color, lineWidth, priceLineVisible: false, lastValueVisible: false, crosshairMarkerVisible: false },
        0,
      );
    const L = {
      bbUpper: line(P0.bb), bbLower: line(P0.bb),
      ma5: line(P0.ma5), ma20: line(P0.ma20), ma60: line(P0.ma60), ma120: line(P0.ma120),
      wma30: line(P0.wma30, 2),
    } as Record<string, ISeriesApi<"Line">>;
    linesRef.current = L;

    volumeRef.current = chart.addSeries(
      HistogramSeries,
      {
        ...volumeSeriesOptions("light"),
        priceScaleId: "",
        priceLineVisible: false,
        lastValueVisible: false,
        // 거래량 패널은 가격이 아니므로 자체 포맷을 준다.
        priceFormat: { type: "custom" as const, minMove: 1, formatter: (v: number) => `${presentation.qty(Math.round(v))}주` },
      },
      1,
    );
    L.rsi = chart.addSeries(
      LineSeries,
      {
        color: P0.rsi, lineWidth: 1, priceLineVisible: false, lastValueVisible: false,
        priceFormat: { type: "custom", formatter: (v: number) => v.toFixed(1) },
      },
      2,
    );
    L.rs = chart.addSeries(
      LineSeries,
      {
        color: P0.rs, lineWidth: 2, priceLineVisible: false, lastValueVisible: false,
        crosshairMarkerVisible: true,
        priceFormat: { type: "custom", formatter: (v: number) => v.toFixed(1) },
      },
      2,
    );

    try {
      chart.panes()[1]?.setHeight(80);
      chart.panes()[2]?.setHeight(84);
    } catch { /* panes settle after data */ }
    // 차트를 다시 만들 때(presentation 변경) 토글 상태를 새 시리즈에 재적용.
    applyVisibility();

    // 역방향 동기화 — 수동 줌·팬으로 보이는 범위가 바뀌면 봉 수를 입력에 반영.
    // 우리가 applyVisibleBars 로 set 한 직후의 콜백도 여기로 오지만, 그 값은
    // 적용값과 일치해 자연 수렴한다 — 콜백에서는 다시 set 하지 않는다(표시만).
    const onVisibleRangeChange = (range: LogicalRange | null) => {
      if (totalBarsRef.current > 0 && range && range.from < 5 && historyArmed.current) {
        historyArmed.current = false;
        requestOlderRef.current();
      }
      // E2E observes the chart's applied time scale, not a derived React prop.
      el.dataset.deskVisibleLogicalRange = range ? JSON.stringify(range) : "";
      krSpanSetRef.current(range);
      // Keep observing the real scale, but a setData replay is not a user zoom:
      // its intermediate series times must not overwrite the chosen N/input.
      if (totalBarsRef.current === 0) return;
      // 수동 확대·이동의 논리 범위는 데이터 밖을 포함할 수 있다 — 실제 데이터
      // 범위로 클램프해 세면 fitContent(전체 표시)도 정확히 캔들 수가 된다.
      // total 은 렌더된 봉 수(D 오늘 표시 칸 포함)다.
      const bars = deskVisibleBarCount(range, totalBarsRef.current);
      if (bars == null) return;
      visibleBarsRef.current = deskVisibleBarsAfterRange(visibleBarsRef.current, bars);
      // 타이핑 중(포커스)인 입력은 덮어쓰지 않는다.
      if (document.activeElement !== barsInputElRef.current) setBarsInput(String(bars));
    };
    chart.timeScale().subscribeVisibleLogicalRangeChange(onVisibleRangeChange);

    /* ── 크로스헤어 판독 — 마우스 위치 봉의 시각·시/고/저/종·거래량·지표값 ────
     * 어느 패널(가격/거래량/RSI) 위에 있든 `seriesData` 에 전 시리즈 값이 실려
     * 오므로 판독 하나가 세 패널을 전부 답한다. 마우스 이동마다 발화하므로
     * React 상태를 거치지 않고 오버레이 DOM 을 직접 갱신한다(규칙 14 — 5Hz
     * 경로에 mousemove 리렌더를 얹지 않는다). 내용은 전부 우리 포맷터 산출
     * 숫자·고정 라벨이라 innerHTML 이 안전하다.
     */
    // cleanup 이 최신 ref 를 읽지 않도록 effect 수명 동안의 노드를 캡처한다.
    const readoutEl = readoutRef.current;
    const onCrosshair = (param: MouseEventParams) => {
      const out = readoutEl;
      if (!out) return;
      const candleSeries = candleRef.current;
      const bar = candleSeries && typeof param.time === "number" && param.point
        ? (param.seriesData.get(candleSeries) as { open: number; high: number; low: number; close: number } | undefined)
        : undefined;
      const slot = typeof param.time === "number" ? attributionByTimeRef.current.get(param.time) : undefined;
      if (slot && slot.open == null) {
        out.textContent = `${chartTimeFormatterRef.current.formatLabel(slot.time)} · 시 - 고 - 저 - 종 - 거래량 - · 자료 미확인`;
        out.style.display = "flex";
        return;
      }
      if (!bar) {
        if (out.style.display !== "none") out.style.display = "none";
        return;
      }
      const t = param.time as number;
      const th = themeRef.current;
      const P = SERIES_PALETTE[th];
      const dir = directionColors(th, presentation.id);
      const price = presentation.price;
      const h = hiddenRef.current;
      const L = linesRef.current;
      const lineValue = (s: ISeriesApi<"Line"> | undefined) => {
        if (!s) return null;
        const d = param.seriesData.get(s) as { value?: number } | undefined;
        return typeof d?.value === "number" ? d.value : null;
      };
      const indicatorValue = (key: string, base: ISeriesApi<"Line">) => {
        const primary = lineValue(base);
        if (primary != null) return primary;
        for (const series of indicatorSegmentRefs.current[key] ?? []) {
          const value = lineValue(series);
          if (value != null) return value;
        }
        return null;
      };
      const seg = (text: string, color?: string) =>
        `<span style="white-space:nowrap;${color ? `color:${color}` : ""}">${text}</span>`;
      const attributed = attributionByTimeRef.current.get(t);
      const candlePrice = (value: number) => isNoTradeRow(attributed) ? "-" : price(value);
      const parts: string[] = [
        seg(chartTimeFormatterRef.current.formatLabel(t)),
        seg(`시 ${candlePrice(bar.open)}`),
        seg(`고 ${candlePrice(bar.high)}`, dir.up),
        seg(`저 ${candlePrice(bar.low)}`, dir.down),
        seg(`종 ${candlePrice(bar.close)}`, bar.close >= bar.open ? dir.up : dir.down),
      ];
      const estimateText = minuteEstimateTooltip(attributed);
      if (estimateText) parts.push(seg(estimateText, TV_THEMES[th].muted));
      if (attributed?.formingSlot === "own_feed_aggregate" || attributed?.formingSlot === "paused_prefix") {
        // N15-R3-5: the display slot has no indicator values by construction.
        parts.push(seg(
          attributed.formingSlot === "paused_prefix"
            ? "오늘 · 마지막 관측 · 지표 제외"
            : "오늘 · 세션 일부 반영 · 지표 제외",
          TV_THEMES[th].muted,
        ));
      } else if (attributed?.formingSlot) {
        parts.push(seg(
          attributed.formingSlot === "quote_seed" ? "오늘 · 정규장 잠정값" : "오늘 · 정규장 잠정값",
          TV_THEMES[th].muted,
        ));
      }
      if (attributed?.attribution === "unconfirmed") {
        parts.push(seg("참고용 봉", indicatorTextColor(th, "bb")));
      } else if (attributed?.marketSession) {
        parts.push(seg(`세션 ${AXIS_LABEL[attributed.marketSession]}`, indicatorTextColor(th, "rs")));
      }
      if (attributed?.evidenceState && attributed.evidenceState !== "final" && attributed.evidenceState !== "forming") {
        parts.push(seg("지표 계산 제외", indicatorTextColor(th, "bb")));
      }
      const vol = volumeRef.current
        ? (param.seriesData.get(volumeRef.current) as { value?: number } | undefined)
        : undefined;
      if (typeof vol?.value === "number") parts.push(seg(`량 ${presentation.qty(Math.round(vol.value))}주`));
      if (L) {
        const indicatorPrice = (value: number) => formatChartIndicatorPrice(value, presentation.id, price);
        (["ma5", "ma20", "ma60", "ma120", "wma30"] as const).forEach((key) => {
          if (h[key]) return;
          const v = indicatorValue(key, L[key]);
          if (v != null) parts.push(seg(`${key.toUpperCase()} ${indicatorPrice(v)}`, P[key]));
        });
        if (!h.bb) {
          const up = indicatorValue("bbUpper", L.bbUpper);
          const lo = indicatorValue("bbLower", L.bbLower);
          if (up != null && lo != null) parts.push(seg(`BB ${indicatorPrice(lo)}~${indicatorPrice(up)}`, indicatorTextColor(th, "bb")));
        }
        if (!h.rsi) {
          const v = indicatorValue("rsi", L.rsi);
          if (v != null) parts.push(seg(`RSI ${v.toFixed(1)}`, P.rsi));
        }
        if (!intradayRef.current && !h.rs) {
          const v = lineValue(L.rs);
          if (v != null) parts.push(seg(`RS ${v.toFixed(1)}`, indicatorTextColor(th, "rs")));
          else if (rsNoteRef.current) parts.push(seg(`RS ${rsNoteRef.current}`, indicatorTextColor(th, "rs")));
        }
      }
      out.innerHTML = parts.join("");
      if (out.style.display !== "flex") out.style.display = "flex";
    };
    chart.subscribeCrosshairMove(onCrosshair);

    return () => {
      chart.unsubscribeCrosshairMove(onCrosshair);
      chart.timeScale().unsubscribeVisibleLogicalRangeChange(onVisibleRangeChange);
      chart.remove(); chartRef.current = null; linesRef.current = null;
      indicatorSegmentRefs.current = {};
      if (readoutEl) readoutEl.style.display = "none";
    };
  }, [presentation, applyVisibility]);

  // DOM으로 쓴 이전 봉 판독은 React가 지우지 않는다. 새 문맥을 그리기 전에 비운다.
  useLayoutEffect(() => {
    chartRef.current?.clearCrosshairPosition();
    if (readoutRef.current) {
      readoutRef.current.style.display = "none";
      readoutRef.current.textContent = "";
    }
  }, [historyKey]);

  // 기간 전환(분봉↔일봉)은 차트를 다시 만들지 않으므로 시간축 표시/포맷만 갱신.
  useEffect(() => {
    const time = tvTimeOptions(presentation.id, timeframe);
    timeframeRef.current = timeframe;
    intradayRef.current = time.formatter.intraday;
    chartTimeFormatterRef.current = time.formatter;
    chartRef.current?.applyOptions({
      timeScale: time.timeScale,
      localization: time.localization,
    });
    applyVisibility();
  }, [timeframe, presentation.id, applyVisibility]);

  useEffect(() => {
    rsNoteRef.current = rsNote;
  }, [rsNote]);

  // 기간 전환은 **데이터만** 갈아끼운다. 차트를 다시 만들면 줌·스크롤이 초기화되고
  // 깜빡인다 — 실 데스크도 시리즈 setData 로 처리한다.
  useEffect(() => {
    const L = linesRef.current;
    if (!L || !candleRef.current || !volumeRef.current) return;
    const previous = priorData.current;
    if (previous.key !== historyKey) formingTailHeldRef.current = null;
    // Effect setup can recreate the series (including StrictMode). Restore a
    // held bar from the same authority without folding its last tick again.
    const held = liveBarRef.current;
    if (held && (previous.key !== historyKey || held.src !== (officialCandles ?? rows) ||
        effectiveLiveBarPolicy !== liveBarPolicyRef.current || candleAxis !== candleAxisRef.current ||
        deskChart?.requestGeneration !== deskChartRef.current?.requestGeneration ||
        held.bar.time < (formingRender.candles.at(-1)?.time ?? -Infinity) ||
        formingRender.slot.status === "appended")) {
      liveBarRef.current = null;
    }
    // Symbol/timeframe changes reset the first window in the existing UI.
    // Session authority may pass through unknown without changing that context.
    const sameContext = previous.key.split(":").slice(0, 2).join(":") === historyKey.split(":").slice(0, 2).join(":") &&
      previous.key.endsWith(`:${timeframe}`);
    visibleBarsRef.current = resetDeskVisibleBarsOnContextChange(visibleBarsRef.current, sameContext);
    const firstMinuteWindow = !visibleBarsRef.current.explicit && timeframe.endsWith("m") && rows.length > 0 &&
      (previous.key !== historyKey || previous.times.length === 0)
      ? planFirstChartWindow({ timeframe, width: containerRef.current?.clientWidth }).visibleBars
      : null;
    const oldRange = chartRef.current?.timeScale().getVisibleLogicalRange();
    const previousTotal = totalBarsRef.current;
    const oldFirst = previous.times[0];
    const added = sameContext && oldFirst != null ? formingRender.candles.findIndex(row => row.time === oldFirst) : -1;
    priorData.current = { key: historyKey, times: formingRender.candles.map(row => row.time) };
    // Suspend reverse sync until all series share the new time scale. Reuse
    // the existing empty-data sentinel; no render state or deferred reset.
    totalBarsRef.current = 0;
    attributionByTimeRef.current = new Map(formingRender.candles.map((row) => [row.time, row]));
    // N15-R3-5: per-candle colour/border/wick (design tokens) of every row,
    // including the D today cell, come from the one pure render function.
    candleRef.current.setData(formingRender.candles as never);
    volumeRef.current.setData(formingRender.volumes as never);
    const heldLive = liveBarRef.current;
    let drawnTotal = formingRender.total;
    if (heldLive) {
      const shown = {
        ...heldLive.bar,
        estimate: heldLive.candle.estimate,
        estimatedMinuteCount: heldLive.candle.estimatedMinuteCount,
      };
      const { candle, volume } = deskLiveBarRender(shown, heldLive.candle, theme, presentation.id);
      candleRef.current.update(candle as never);
      volumeRef.current.update(volume as never);
      if (!attributionByTimeRef.current.has(candle.time)) drawnTotal++;
      attributionByTimeRef.current.set(candle.time, candle);
    }
    // A new API prefix owns earlier minutes; retain and repaint only socket
    // trades from its boundary onward. Expiry withdraws the display, but the
    // same session's held trades remain available for renewal.
    const heldTail = rebaseFormingSocketTail(sessionFormingBar, formingTailHeldRef.current);
    formingTailHeldRef.current = heldTail;
    if (timeframe === "D" && heldTail && heldTail.formingTailKey === formingTailKey(sessionFormingBar) && sessionFormingBar) {
      const continued = deskFormingRender({
        rows: officialCandles ?? rows, forming: { ...sessionFormingBar, bar: heldTail },
        timeframe, theme, market: presentation.id, indicators: ind,
      });
      const candle = continued.candles.at(-1);
      const volume = continued.volumes.at(-1);
      if (continued.slot.status === "appended" && candle && volume) {
        candleRef.current.update(candle as never);
        volumeRef.current.update(volume as never);
        attributionByTimeRef.current.set(candle.time, candle);
      }
    }
    const chart = chartRef.current;
    const palette = SERIES_PALETTE[themeRef.current];
    const syncSegments = (
      key: string,
      values: (number | null)[],
      base: ISeriesApi<"Line">,
      color: string,
      paneIndex: number,
      lineWidth: 1 | 2 = 1,
    ) => {
      // Official rows only: a display slot never extends or joins a line.
      const segments = deskIndicatorSegments(formingRender.indicatorRows, values);
      base.setData((segments[0] ?? []) as never);
      const extras = indicatorSegmentRefs.current[key] ?? [];
      while (extras.length < Math.max(0, segments.length - 1) && chart) {
        extras.push(chart.addSeries(LineSeries, {
          color, lineWidth, priceLineVisible: false, lastValueVisible: false,
          ...(key === "rsi"
            ? { priceFormat: { type: "custom" as const, formatter: (value: number) => value.toFixed(1) } }
            : { crosshairMarkerVisible: false }),
        }, paneIndex));
      }
      extras.forEach((series, index) => {
        series.setData((segments[index + 1] ?? []) as never);
        series.applyOptions({ visible: deskIndicatorSeriesVisible(hiddenRef.current, key) });
      });
      indicatorSegmentRefs.current[key] = extras;
    };
    syncSegments("ma5", ind.ma5, L.ma5, palette.ma5, 0);
    syncSegments("ma20", ind.ma20, L.ma20, palette.ma20, 0);
    syncSegments("ma60", ind.ma60, L.ma60, palette.ma60, 0);
    syncSegments("ma120", ind.ma120, L.ma120, palette.ma120, 0);
    syncSegments("wma30", ind.wma30, L.wma30, palette.wma30, 0, 2);
    syncSegments("bbUpper", ind.bbUpper, L.bbUpper, palette.bb, 0);
    syncSegments("bbLower", ind.bbLower, L.bbLower, palette.bb, 0);
    syncSegments("rsi", ind.rsi14, L.rsi, palette.rsi, 2);
    totalBarsRef.current = drawnTotal;
    // N봉 표시가 설정돼 있으면 갱신 후에도 재적용, 아니면 종전대로 전체 표시.
    // Prepending history keeps the viewed dates. At the tail, a new real bar or
    // display-only today slot must keep N visible at the right edge.
    if (firstMinuteWindow != null) {
      visibleBarsRef.current.bars = firstMinuteWindow;
      applyVisibleBars(drawnTotal);
    } else if (oldRange && added >= 0 && (previousTotal === drawnTotal || oldRange.to < previousTotal - 1)) chartRef.current?.timeScale().setVisibleLogicalRange({ from: oldRange.from + added, to: oldRange.to + added });
    else applyVisibleBars(drawnTotal);
    // E2E reads the points held by the actual line series after setData. This
    // catches an accidental F append even when the badge/indicator props agree.
    const canvas = containerRef.current;
    if (canvas) {
      const linePoints = (key: string, base: ISeriesApi<"Line">) =>
        [base, ...(indicatorSegmentRefs.current[key] ?? [])]
          .map((series) => series.data().map((point) => ({ time: point.time, value: "value" in point ? point.value : null })));
      canvas.dataset.deskMa5RenderedSegments = JSON.stringify(linePoints("ma5", L.ma5));
      canvas.dataset.deskRsiRenderedSegments = JSON.stringify(linePoints("rsi", L.rsi));
      // Bind diagnostics to the series after setData, never to a label alone.
      canvas.dataset.deskCandlesApplied = JSON.stringify({
        code: instrument.code, session: selectedSession, timeframe, phase: status.phase,
        generation: Number(canvas.dataset.deskCandlesGeneration ?? 0) + 1,
        at: Date.now(), count: candleRef.current.data().filter(point => "close" in point).length,
      });
      canvas.dataset.deskCandlesGeneration = String(Number(canvas.dataset.deskCandlesGeneration ?? 0) + 1);
    }
  }, [historyKey, formingRender, ind, applyVisibleBars, timeframe, sessionFormingBar, officialCandles, rows, theme, presentation, candleAuthority?.acquisition, effectiveLiveBarPolicy, candleAxis, deskChart?.requestGeneration]);

  // RS completion never replays candles/MA or mints a chart application.
  useEffect(() => {
    linesRef.current?.rs.setData(rs as never);
  }, [rs, presentation]);

  // A status-only transition must not replay setData or mint a new application.
  useEffect(() => {
    const canvas = containerRef.current;
    if (!canvas?.dataset.deskCandlesApplied) return;
    const applied = JSON.parse(canvas.dataset.deskCandlesApplied);
    canvas.dataset.deskCandlesApplied = JSON.stringify({ ...applied, phase: status.phase });
  }, [status.phase]);

  /* ── 라이브 틱 → 진행 중인 봉만 갱신 ──────────────────────────────────
   * 체결이 들어올 때마다 진행 중인 봉의 종가를 옮기고 고가/저가를 넓힌다.
   * **캔들·거래량 두 시리즈만** `update()` 하므로 비용은 봉 하나이고, 지표선
   * (MA/BB/RSI)은 손대지 않아 폴 주기(60초 캔들 재조회) 그대로다 — 틱마다
   * 지표를 다시 계산하면 실제로 계산되지 않은 값을 그리는 셈이 된다.
   *
   * `liveBarRef.src` 로 "어느 캔들 배열 위에 얹은 봉인가"를 기억한다. 폴이
   * 새 배열을 주면 누적 고/저를 **서버 봉에서 다시 시작**해 라이브 누적이
   * 서버 값을 영구히 덮어쓰지 않게 한다. 새 분봉은 해당 버킷의 실제 수신 틱만으로 연다.
   */
  // effect 콜백이 항상 최신 문맥을 읽도록 ref 경유 — 이 값들이 콜백 identity 에
  // 들어가면 캔들 폴(60초)마다 틱 구독이 끊겼다 붙는다. ref 쓰기는 effect 에서만
  // 한다(react-hooks/refs).
  const rowsRef = useRef(officialCandles ?? rows);
  /** The render data drawn over `rowsRef` (today-cell style and display slot). */
  const formingRenderRef = useRef(formingRender);
  const indicatorForTailRef = useRef(ind);
  const formingForTailRef = useRef(sessionFormingBar);
  useEffect(() => {
    rowsRef.current = officialCandles ?? rows;
    formingRenderRef.current = formingRender;
    timeframeRef.current = timeframe;
    candleAxisRef.current = candleAxis;
    liveBarPolicyRef.current = effectiveLiveBarPolicy;
    deskChartRef.current = deskChart;
    indicatorForTailRef.current = ind;
    formingTailHeldRef.current = rebaseFormingSocketTail(sessionFormingBar, formingTailHeldRef.current);
    formingForTailRef.current = sessionFormingBar;
    intradayRef.current = intraday;
    themeRef.current = theme;
  }, [rows, officialCandles, formingRender, timeframe, candleAxis, deskChart, sessionFormingBar, effectiveLiveBarPolicy, intraday, theme, ind]);

  const applyLiveSample = useCallback(
    (sample: DeskLiveSample) => {
      const series = candleRef.current;
      const vol = volumeRef.current;
      if (!series || !vol) return false;
      if (timeframeRef.current === "D" && formingForTailRef.current?.kind === "own_feed_aggregate") {
        const forming = formingForTailRef.current;
        const tail = formingSocketTail(forming, formingTailHeldRef.current, sample, instrument.code);
        if (tail && forming) {
          const rendered = deskFormingRender({
            rows: rowsRef.current,
            forming: { ...forming, bar: tail },
            timeframe: "D", theme: themeRef.current, market: presentation.id,
            indicators: indicatorForTailRef.current,
          });
          const candle = rendered.candles.at(-1);
          const volume = rendered.volumes.at(-1);
          if (rendered.slot.status === "appended" && candle && volume) {
            formingTailHeldRef.current = tail;
            series.update(candle as never);
            vol.update(volume as never);
            attributionByTimeRef.current.set(candle.time, candle);
            if (containerRef.current) {
              containerRef.current.dataset.deskFormingSocketTail = "true";
              containerRef.current.dataset.deskFormingSocketVolume = String(tail.volume);
            }
            if (liveHeaderRef.current) {
              liveHeaderRef.current.textContent = deskOhlcHeaderText(tail, false, presentation.price);
              if (liveHeaderRef.current.style) {
                liveHeaderRef.current.style.color = liveHeaderColor(tail, rowsRef.current, themeRef.current, presentation.id);
              }
              liveHeaderRef.current.dataset.deskChartLive = "true";
            }
            return true;
          }
        }
        return false;
      }
      // The whole decision (policy/axis gate, all-session binding, bar plan,
      // merge, today-cell restyle) is the tested pure `deskLiveTickUpdate`.
      // N15-R3-5: no tick paints while a D display slot follows the official
      // rows; a provider-D/quote-seed cell keeps its source style (R35-01)
      // while the merge base stays the unstyled official value.
      const rowsNow = rowsRef.current;
      const held = liveBarRef.current?.src === rowsNow ? liveBarRef.current.bar : null;
      const result = deskLiveTickUpdate({
        rows: rowsNow,
        held,
        render: formingRenderRef.current,
        policy: liveBarPolicyRef.current,
        candleAxis: candleAxisRef.current,
        deskChart: deskChartRef.current,
        code: instrument.code,
        timeframe: timeframeRef.current,
        sample,
        theme: themeRef.current,
        market: presentation.id,
      });
      if (result.kind !== "update") return false;
      const { bar } = result;
      liveBarRef.current = { src: rowsNow, bar, candle: result.candle };
      const scale = chartRef.current?.timeScale();
      const range = intradayRef.current ? scale?.getVisibleLogicalRange() : null;
      const previousTotal = totalBarsRef.current;
      const lastDrawnTime = Math.max(priorData.current.times.at(-1) ?? -Infinity, held?.time ?? -Infinity);
      const appended = bar.time > lastDrawnTime ? 1 : 0;
      // Socket-only bars are already drawn even before the next HTTP response.
      // A series update is not a zoom; suppress its intermediate reverse sync.
      if (range) totalBarsRef.current = 0;
      series.update(result.candle as never);
      vol.update(result.volume as never);
      if (range) {
        totalBarsRef.current = previousTotal + appended;
        const shift = range.to >= previousTotal - 1 ? appended : 0;
        scale?.setVisibleLogicalRange({ from: range.from + shift, to: range.to + shift });
      }
      // The crosshair reads this map without a React render. Match its source
      // to the exact candle just sent to the series, including estimate changes.
      attributionByTimeRef.current.set(result.candle.time, result.candle);
      if (bar.origin === "socket_partial" && socketTailRenderRef.current !== formingRenderRef.current) {
        socketTailRenderRef.current = formingRenderRef.current;
        setSocketTailRender(formingRenderRef.current);
      }
      // Browser acceptance reads the exact datum passed to the chart after a
      // regular tick; the static forming-slot swatch alone cannot prove this.
      if (containerRef.current) {
        containerRef.current.dataset.deskLastLiveSlotKind = result.candle.formingSlot ?? "";
        containerRef.current.dataset.deskLastLiveSlotColor = result.candle.color ?? "";
        containerRef.current.dataset.deskLastLiveSlotBorder = result.candle.borderColor ?? "";
      }
      if (liveHeaderRef.current) {
        // 합쳐진 봉이 여전히 무거래 행(가격 전용 표본)이면 React 판독과 같은 「-」.
        liveHeaderRef.current.textContent = deskOhlcHeaderText(bar, isNoTradeRow(bar), presentation.price);
        if (liveHeaderRef.current.style) {
          liveHeaderRef.current.style.color = liveHeaderColor(bar, rowsNow, themeRef.current, presentation.id);
        }
        liveHeaderRef.current.dataset.deskChartLive = "true";
      }
      return true;
    },
    [instrument.code, presentation],
  );

  /**
   * 틱 버스 구독 — **리렌더를 전혀 유발하지 않는 경로.** 캔버스는 여기서만
   * 움직인다(`series.update()` 두 번). 이 컴포넌트에는 라이브 값에서 파생된
   * 첫 소켓 전용 봉의 빈 화면 해제 외에는 5Hz 틱이 React 렌더 사이클에 닿지 않는다.
   *
   * `rows` 가 바뀌어도 구독을 다시 걸 필요가 없다: `applyLiveSample` 이
   * `liveBarRef.src === rowsNow` 로 배열 identity 를 확인해, 폴이 새 배열을 주면
   * 누적을 서버 봉에서 자동으로 다시 시작한다.
   */
  const busReplayRef = useRef<{
    historyKey: string;
    applied: WeakSet<DeskLiveTick>;
    pending: DeskLiveTick | null;
  } | null>(null);
  const selectedTickCode = presentation.id === "kr"
    ? normalizeDomesticStockCode(instrument.code)
    : instrument.code.trim().toUpperCase();
  const applyBusTick = useCallback((tick: DeskLiveTick) => {
    const tickCode = presentation.id === "kr"
      ? normalizeDomesticStockCode(tick.code)
      : tick.code.trim().toUpperCase();
    if (!tickCode || tickCode !== selectedTickCode) return;
    if (busReplayRef.current?.historyKey !== historyKey) {
      busReplayRef.current = { historyKey, applied: new WeakSet(), pending: null };
    }
    const replay = busReplayRef.current;
    // The bus retains and returns the same published object. Include older
    // deliveries still held by the bus/caller without retaining trade history.
    if (replay.applied.has(tick)) return;
    const applied = applyLiveSample({
      price: tick.price,
      batchOpen: tick.batchOpen,
      high: tick.batchHigh,
      low: tick.batchLow,
      tsSec: Math.floor(tick.ts / 1000),
      tradeVolume: tick.tradeVolume,
      accVolume: tick.accVolume,
      axis: tick.axis,
      code: instrument.code,
      tradeTs: tick.tradeTs,
      priceBasis: tick.priceBasis,
      requestGeneration: tick.requestGeneration,
    });
    if (applied) {
      replay.applied.add(tick);
      replay.pending = null;
      return;
    }
    const waitingForBoundary =
      (timeframeRef.current === "D" &&
        (!formingForTailRef.current || formingForTailRef.current.kind === "own_feed_aggregate") &&
        !formingTailKey(formingForTailRef.current)) ||
      (!intradayRef.current && rowsRef.current.length === 0) ||
      (presentation.id === "us" && intradayRef.current && !deskChartRef.current?.requestGeneration);
    replay.pending = waitingForBoundary ? tick : null;
  }, [applyLiveSample, historyKey, instrument.code, presentation.id, selectedTickCode]);

  useEffect(() => {
    if (!ticks) return;
    const unsubscribe = ticks.subscribe(applyBusTick);
    const last = ticks.getLast();
    if (last) applyBusTick(last);
    return unsubscribe;
  }, [ticks, applyBusTick]);

  const formingReplayKey = timeframe === "D" ? formingTailKey(sessionFormingBar) : null;
  const minuteReplayGeneration = effectiveLiveBarPolicy === "desk_all_sessions" ? deskChart?.requestGeneration : null;
  const periodRowsReady =
    !intraday &&
    effectiveLiveBarPolicy !== "off" &&
    effectiveLiveBarPolicy !== "desk_all_sessions" &&
    (officialCandles ?? rows).length > 0;
  // Only retry a buffered tick that was rejected while its authority was
  // absent. A fresh HTTP poll alone never replays a server-authority tick.
  useEffect(() => {
    if (!formingReplayKey && !minuteReplayGeneration && !periodRowsReady) return;
    const last = ticks?.getLast();
    const replay = busReplayRef.current;
    if (last && replay?.historyKey === historyKey && replay.pending === last) applyBusTick(last);
  }, [ticks, historyKey, applyBusTick, formingReplayKey, minuteReplayGeneration, periodRowsReady]);

  /**
   * 폴백 입력 — 틱이 한 번도 오지 않은 소비자(목업 모드, 미장 폴 경로)용.
   * `ticks` 버스를 받았더라도 그 시장이 시세 SSE 를 구현하지 않으면
   * (`us.ts` 는 `openQuoteStream` 이 없다) 버스가 영원히 비어 있으므로,
   * "버스 유무"가 아니라 **"틱이 실제로 왔는가"**로 갈라야 한다.
   * 시각은 `liveTs`(프레임 recv_ts)를 쓰고, 없으면 벽시계로 떨어진다 —
   * effect 안이라 시계를 읽어도 렌더 순수성에는 영향이 없다.
   */
  useEffect(() => {
    if (effectiveLiveBarPolicy === "desk_all_sessions") return;
    if (ticks?.getLast()) return;
    if (livePrice == null || !Number.isFinite(livePrice) || livePrice <= 0) return;
    applyLiveSample({
      price: livePrice,
      tsSec: Math.floor((liveTs ?? Date.now()) / 1000),
      // 이 값의 축도 그대로 넘긴다 — 시각 창 축(미장 세션)에서 축이 없거나 다르면
      // `applyLiveSample` 이 표본을 버린다. 폴백 경로만 게이트를 비껴가면
      // 캔버스에 다른 세션 가격이 그려진다.
      axis: liveAxis,
    });
  }, [ticks, livePrice, liveTs, liveAxis, effectiveLiveBarPolicy, applyLiveSample]);

  useEffect(() => { applyTheme(theme); }, [theme, applyTheme]);
  useEffect(() => {
    hiddenRef.current = hidden;
    applyVisibility();
  }, [hidden, applyVisibility]);

  // 스크린샷 — lightweight-charts 캔버스를 PNG 로 내려받는다.
  const handleScreenshot = useCallback(() => {
    const chart = chartRef.current;
    if (!chart) return;
    try {
      const canvas = chart.takeScreenshot();
      const link = document.createElement("a");
      link.href = canvas.toDataURL("image/png");
      link.download = `${instrument.code}_${timeframe}_${new Date().toISOString().slice(0, 10)}.png`;
      link.click();
    } catch {
      // 캔버스가 아직 없으면(초기 프레임) 조용히 무시한다.
    }
  }, [instrument.code, timeframe]);

  // 지표 토글 칩 — 종전의 정적 범례를 클릭 가능한 칩으로.
  const legend = (size: number) =>
    DESK_INDICATOR_LEGEND.map(({ label, key }) => {
      const disabled = key === "rs" && intraday;
      const title = disabled
        ? "분봉 RS는 미지원(일/주/월/년)"
        : key === "rs" && rsNote
          ? `RS 표시 불가 — ${rsNote}`
          : hidden[key]
            ? `${label} 표시`
            : `${label} 숨김`;
      return (
      <button
        key={label}
        data-desk-indicator={key}
        onClick={() => setHidden((prev) => ({ ...prev, [key]: !prev[key] }))}
        disabled={disabled}
        title={title}
        aria-pressed={!hidden[key] && !disabled}
        style={{
          display: "flex", alignItems: "center", gap: 4, fontSize: size,
          background: "transparent", border: "none", padding: 0,
          cursor: disabled ? "not-allowed" : "pointer",
          opacity: disabled ? 0.6 : hidden[key] ? 0.45 : 1,
        }}
      >
        <span style={{
          width: size === 11 ? 12 : 14, height: 0,
          borderTop: `${key === "wma30" ? 2 : 1.5}px solid ${indicatorTextColor(theme, key)}`,
        }} />
        <span style={{
          color: theme === "dark" ? TV_THEMES.dark.text : TV_THEMES[theme].muted,
          textDecoration: hidden[key] ? "line-through" : "none",
        }}>
          {label}
        </span>
      </button>
      );
    });

  const TV = TV_THEMES[theme];
  const dirC = directionColors(theme, presentation.id);

  // 축 표기. 거래소 축(국장)은 축 라벨이 곧 거래소라 그것만 찍고, 시각 창 축
  // (미장)은 거래소가 그대로 유효하므로 **거래소 · 세션** 둘 다 적는다
  // ("나스닥 · 프리마켓"). 거래소를 모르면 중립 문구("미국")를 쓴다.
  const baseExchange = presentation.id === "us"
    ? usExchangeLabel(instrument.exchange) ?? presentation.exchange
    : instrument.exchange || presentation.exchange;
  const axisText = !candleAxis
    ? presentation.id === "kr" ? AXIS_LABEL[selectedSession as DeskLiveAxis] ?? "거래소 미확인" : baseExchange
    : isTimeWindowAxis(candleAxis)
      ? `${baseExchange} · ${AXIS_LABEL[candleAxis]}`
      : AXIS_LABEL[candleAxis];

  // 시/고/저/종 readout — 캔들이 없으면 **0 이 아니라 `―`**. 0 은 "시가가
  // 0원"이라는 진술이라 그 자체가 가짜 숫자다(빈 상태 원칙 P1).
  //
  // 라이브 값은 캔버스와 **같은 규칙**(`planLiveBar`)으로 여기서도 한 번 접는다.
  // 컴포넌트에 라이브 파생 state 를 두지 않기 위해(5Hz setState 금지) 순수 계산으로
  // 다시 만든다 — 입력은 props(`livePrice`/`liveTs`)뿐이라 렌더가 순수하다.
  // 폴 사이에 쌓인 고/저 누적은 캔버스 쪽이 더 정확하고, 이 표시는 서버 봉과
  // 현재가만으로 만든 하한이다.
  const serverLast = rows[rows.length - 1];
  // 캔버스와 **같은 게이트**를 건다 — 시각 창 축(미장 세션)에서 다른 세션(또는
  // 축 미상) 현재가로 readout 을 접으면 프리마켓 탭 헤더에 정규장 값이 찍힌다.
  const liveOkPrice =
    formingRender.slot.status !== "appended" &&
    effectiveLiveBarPolicy !== "desk_all_sessions" &&
    liveSampleGateForPolicy(effectiveLiveBarPolicy, candleAxis, liveAxis) !== "drop" &&
    livePrice != null &&
    Number.isFinite(livePrice) &&
    livePrice > 0;
  const readoutPlan: LiveBarPlan =
    liveOkPrice && serverLast != null
      ? planLiveBar(
          serverLast,
          timeframe,
          // 시각을 모르면(폴 폴백) 분봉은 `skip` 으로 떨어진다 — 마감된 봉에
          // 덧칠하느니 서버 봉을 그대로 보여준다.
          liveTs != null ? Math.floor(liveTs / 1000) : Number.NaN,
        )
      : { kind: "skip" };
  const liveOk = readoutPlan.kind === "update";
  const last = formingRender.candles.at(-1) ?? serverLast;
  const readoutSource = rows.find(row => row.time === last?.time);
  const readoutText = deskOhlcHeaderText(last, isNoTradeRow(readoutSource), presentation.price);
  const prev = rows[rows.length - 2] ?? serverLast;
  const chg = last?.close != null && prev ? last.close - prev.close : null;
  const readoutColor = chg == null ? TV.muted : chg >= 0 ? dirC.up : dirC.down;
  useEffect(() => {
    const header = liveHeaderRef.current;
    if (!header) return;
    const tail = formingTailHeldRef.current;
    if (formingRender.slot.status === "appended" && tail && tail.formingTailKey === formingReplayKey) {
      header.textContent = deskOhlcHeaderText(tail, false, presentation.price);
      if (header.style) header.style.color = liveHeaderColor(tail, rowsRef.current, theme, presentation.id);
      header.dataset.deskChartLive = "true";
      return;
    }
    const held = liveBarRef.current;
    if (formingRender.slot.status !== "appended" && held?.src === (officialCandles ?? rows)) {
      const bar = held.bar;
      header.textContent = deskOhlcHeaderText(bar, isNoTradeRow(bar), presentation.price);
      if (header.style) header.style.color = liveHeaderColor(bar, rowsRef.current, theme, presentation.id);
      header.dataset.deskChartLive = "true";
      return;
    }
    // React may leave the DOM alone when two successive API strings are equal.
    if (header.textContent !== readoutText) header.textContent = readoutText;
    if (header.style) header.style.color = readoutColor;
    delete header.dataset.deskChartLive;
  });
  // U2: 일·주·월·년봉에서도 주기와 무관한 「현재가」를 별도 항목으로 함께 보여 준다 — 어느 주기에서도 같은 값.
  const periodPrice =
    ["D", "W", "M", "Y"].includes(timeframe) && livePrice != null && Number.isFinite(livePrice) && livePrice > 0
      ? livePrice
      : null;
  // R35-02: empty = nothing rendered. A today-cell slot without any official
  // row is drawn; the missing official history is its own notice.
  const { chartEmpty: staticChartEmpty, officialHistoryEmpty } = deskChartEmptyState(formingRender);
  const chartEmpty = staticChartEmpty && socketTailRender !== formingRender;
  const displayed = displayedCandleFacts(rows);
  const providerFailure = (!officialHistoryEmpty || acquisitionFailed) ? candleAuthority?.providerFailureReason : undefined;
  const historyEmpty = officialHistoryEmpty && !(displayed.count && (acquisitionState === "partial" || acquisitionFailed));
  const unconfirmedRows = rows.filter((row) => row.attribution === "unconfirmed");
  const unavailableRows = rows.filter((row) => row.evidenceState === "unavailable" || row.evidenceState === "conflict");
  const expectedSpan = (deskIntervalMinutes(timeframe) ?? 0) * 60;
  const gapIndexes = rows.flatMap((row, index) => {
    const previous = rows[index - 1];
    const evidenceBreak = row.attribution === "unconfirmed" ||
      (row.evidenceState != null && row.evidenceState !== "final" && row.evidenceState !== "forming");
    const timeBreak = previous != null && expectedSpan > 0 && row.time - previous.time !== expectedSpan;
    return evidenceBreak || timeBreak ? [index] : [];
  });
  const indicatorRows = [ind.ma5, ind.ma20, ind.ma60, ind.ma120, ind.wma30, ind.bbUpper, ind.bbLower, ind.rsi14];
  const indicatorGapSafe = gapIndexes.every((index) => indicatorRows.every((series) => series[index] == null));
  const ma5PointCount = ind.ma5.filter((value) => value != null).length;
  const indicatorGapBreakCount = gapIndexes.filter((index) => ind.ma5[index] == null).length;
  const indicatorMa5SegmentCount = deskIndicatorSegments(rows, ind.ma5).length;

  const timeframesRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const container = timeframesRef.current;
    if (!container) return;
    const activeBtn = container.querySelector?.<HTMLElement>(`[data-desk-timeframe-option="${timeframe}"]`);
    activeBtn?.scrollIntoView?.({ inline: "nearest", block: "nearest" });
  }, [timeframe]);

  return (
    <div style={{
      flex: 1, minHeight: 0, display: "flex", flexDirection: "column",
      background: TV.bg, border: `1px solid ${TV.border}`,
      borderRadius: "var(--ds-radius-lg)", overflow: "hidden",
    }}>
      <div className="ds-desk-chart-toolbar" style={{
        background: TV.panel, borderBottom: `1px solid ${TV.border}`,
      }}>
        <span className="ds-desk-chart-code" style={{ color: TV.text, fontWeight: 700, fontSize: 13, flex: "none" }}>{instrument.code}</span>
        <span className="ds-desk-chart-axis" style={{ color: TV.muted, fontSize: 12 }}>
          · {axisText} · {DESK_TIMEFRAMES.find((t) => t.id === timeframe)?.label ?? timeframe}
        </span>
        <div ref={timeframesRef} className="ds-desk-chart-timeframes">
          <span style={{ width: 1, height: 16, background: TV.border, margin: "0 4px" }} />
          {/* 분봉 1/3/5/10/15/30/60 */}
          {DESK_TIMEFRAMES.filter((t) => t.group === "분").map((tf) => (
            <button
              key={tf.id}
              data-desk-timeframe-option={tf.id}
              onClick={() => onTimeframeChange?.(tf.id)}
              style={{
              background: tf.id === timeframe ? TV.chipBg : "transparent",
              color: tf.id === timeframe ? TV.text : TV.muted,
              border: "none", borderRadius: 4, padding: "3px 7px", fontSize: 12, cursor: "pointer",
            }}>{tf.label}</button>
          ))}
          <span style={{ color: TV.muted, fontSize: 11, marginLeft: -2 }}>분</span>
          <span style={{ width: 1, height: 16, background: TV.border, margin: "0 4px" }} />
          {/* 기간 일/주/월/년 */}
          {DESK_TIMEFRAMES.filter((t) => t.group === "기간").map((tf) => (
            <button
              key={tf.id}
              data-desk-timeframe-option={tf.id}
              onClick={() => onTimeframeChange?.(tf.id)}
              style={{
              background: tf.id === timeframe ? TV.chipBg : "transparent",
              color: tf.id === timeframe ? TV.text : TV.muted,
              border: "none", borderRadius: 4, padding: "3px 9px", fontSize: 12, cursor: "pointer",
            }}>{tf.label}</button>
          ))}
        </div>
        <div style={{ flex: 1, minWidth: 0 }} />
        {/* 최근 N봉만 표시 — Enter/blur 로 확정, 빈 값이면 전체 표시.
            차트를 직접 줌하면 이 입력도 현재 보이는 봉 수로 따라온다. */}
        <div
          className="ds-desk-chart-controls inline-flex items-center whitespace-nowrap shrink-0"
          style={{ display: "inline-flex", alignItems: "center", gap: 6, whiteSpace: "nowrap", flexShrink: 0 }}
        >
          <span style={{ fontSize: 11, color: TV.muted }}>봉수</span>
          <input
            ref={barsInputElRef}
            className="ds-input"
            type="number"
            min={5}
            value={barsInput}
            onChange={(e) => setBarsInput(e.target.value)}
            onBlur={commitVisibleBars}
            onKeyDown={(e) => { if (e.key === "Enter") e.currentTarget.blur(); }}
            placeholder="봉수"
            aria-label="최근 N봉만 표시"
            title="최근 N봉만 표시 — Enter 적용, 비우면 전체 · 차트 줌을 따라감"
            style={{ width: 72, padding: "3px 8px", fontSize: 12 }}
          />
          <button
            onClick={handleScreenshot}
            aria-label="차트 PNG 저장"
            title="차트 PNG 저장"
            style={{ background: "transparent", border: "none", color: TV.muted, cursor: "pointer", display: "flex" }}
          >
            <Camera className="ds-icon ds-icon--sm" />
          </button>
        </div>
      </div>

      {history.key === historyKey && history.note && <div className="ds-caption" role="status" data-desk-history-partial="">과거 일부만 받음 · {history.note}</div>}
      {history.key === historyKey && history.state && <div className="ds-caption" role="status">
        {history.state === "loading" ? "과거 시세 불러오는 중" : history.state === "end" ? "이전 자료 없음" : "과거 시세 조회 실패"}
        {history.state === "failed" && <button onClick={() => requestOlderRef.current()}>다시 조회</button>}
      </div>}
      <div
        data-desk-chart-code={instrument.code}
        data-desk-chart-timeframe={timeframe}
        data-desk-chart-last-time={displayed.latest ?? ""}
        data-desk-chart-count={displayed.count}
        data-desk-official-count={(officialCandles ?? rows).length}
        data-desk-estimated-count={rows.filter(row => row.estimate === "no_trade_display").length}
        data-desk-mixed-count={rows.filter(row => row.estimate === "contains_estimated_minutes").length}
        data-desk-chart-from={displayed.from ?? ""}
        data-desk-chart-to={displayed.to ?? ""}
        data-desk-chart-latest={displayed.latest ?? ""}
        data-desk-current-bar-state={candleAuthority?.state ?? "unknown"}
        data-desk-persistence-status={persistenceCoverage?.status ?? "unavailable"}
        data-desk-persistence-reason={persistenceCoverage?.reason ?? ""}
        data-desk-current-bar-finality={candleAuthority?.finality ?? ""}
        data-desk-live-leg-outcome={candleAuthority?.liveLegOutcome ?? ""}
        data-desk-expected-source-axis={candleAuthority?.expectedSourceAxis ?? ""}
        data-desk-chart-live={liveOk && !chartEmpty ? "true" : "false"}
        data-desk-unconfirmed-count={unconfirmedRows.length}
        data-desk-evidence-unavailable-count={unavailableRows.length}
        data-desk-session-forming-state={sessionFormingBar?.state ?? ""}
        data-desk-session-forming-kind={sessionFormingBar?.kind ?? ""}
        data-desk-session-forming-reason={sessionFormingBar?.reason ?? ""}
        data-desk-session-forming-connection={sessionFormingBar?.connection ?? ""}
        data-desk-session-forming-identity={sessionFormingBar?.identityKey ?? ""}
        data-desk-forming-slot-status={formingRender.slot.status}
        data-desk-forming-slot-kind={formingRender.slot.kind ?? ""}
        data-desk-forming-slot-time={formingRender.slot.time ?? ""}
        data-desk-forming-slot-color={formingRender.slot.style?.color ?? ""}
        data-desk-forming-slot-border={formingRender.slot.style?.borderColor ?? ""}
        data-desk-forming-slot-wick={formingRender.slot.style?.wickColor ?? ""}
        data-desk-render-total={formingRender.total}
        data-desk-indicator-basis-date={formingRender.indicatorBasis.tradingDate ?? ""}
        data-desk-indicator-basis-unsettled={formingRender.indicatorBasis.includesUnsettled ? "true" : "false"}
        data-desk-confirmed-session-counts={deskChart ? JSON.stringify(deskChart.confirmedSessionCounts) : ""}
        data-desk-authority-state={deskChart?.authority.state ?? "unknown"}
        data-desk-active-session={deskChart?.authority.active_session ?? ""}
        data-desk-gap-count={gapIndexes.length}
        data-desk-indicator-gap-safe={indicatorGapSafe ? "true" : "false"}
        data-desk-ma5-point-count={ma5PointCount}
        data-desk-indicator-gap-break-count={indicatorGapBreakCount}
        data-desk-ma5-segment-count={indicatorMa5SegmentCount}
        data-desk-rs-points={rs.length}
        data-desk-rs-note={rsNote ?? ""}
        style={{ padding: "8px 12px 0", display: "flex", flexDirection: "column", gap: 4 }}
      >
        <div style={{ display: "flex", gap: 10, flexWrap: "wrap", alignItems: "baseline" }}>
          <span style={{ color: TV.text, fontSize: 13, fontWeight: 600 }}>
            {instrument.name} · {DESK_TIMEFRAMES.find((t) => t.id === timeframe)?.label ?? timeframe} ·{" "}
            {axisText}
          </span>
          {/* 한 문자열로 렌더해야 라이브 textContent 갱신 뒤에도 React가 새 OHLC를 쓸 수 있다. */}
          <span key={historyKey} ref={liveHeaderRef} data-desk-chart-close="" style={{ fontSize: 12, color: readoutColor, fontVariantNumeric: "tabular-nums", wordBreak: "keep-all" }}>
            {readoutText}
          </span>
          {periodPrice != null ? (
            <span data-desk-chart-current-price="" style={{ fontSize: 12, color: TV.text, fontWeight: 600, fontVariantNumeric: "tabular-nums", whiteSpace: "nowrap" }}>
              현재가 {presentation.price(periodPrice)}
            </span>
          ) : null}
          {acquisitionState === "partial" ? (
            <span role="status" className="ds-caption">
              과거 구간 받는 중 · 부분 자료 기준
            </span>
          ) : (providerFailure || acquisitionFailed) && (
            <span role="status" data-desk-provider-failure="" className="ds-caption">{providerFailure || "통신 오류 · 부분 자료 기준"}</span>
          )}
          {/* 적재 범위 — 실 데스크는 DB 캔들스토어에서 과거 전체를 받아 온다.
              몇 봉이 실려 있는지 보이지 않으면 "과거가 있는지" 확인이 안 된다. */}
          <span style={{ fontSize: 11, color: TV.muted, fontVariantNumeric: "tabular-nums" }}>
            {historyEmpty ? status.phase === "pending" ? "조회 중" : "자료 없음" : `${displayed.count.toLocaleString("ko-KR")}봉`}
            {displayed.from != null && displayed.to != null
              ? ` · ${isoDay(displayed.from)} ~ ${isoDay(displayed.to)}`
              : ""} · 과거 시세
            {liveOk && !chartEmpty ? " · 라이브 반영" : ""}
          </span>
          {officialHistoryEmpty && !chartEmpty ? (
            <span
              data-desk-official-history-empty=""
              className="ds-badge ds-badge--muted"
              title="공식 확정 봉이 없어 공식 지표도 없습니다. 수신한 현재 값만 표시합니다."
            >
              {timeframe === "D" ? "공식 이력 없음 · 오늘 칸만 표시 · 공식 지표 없음" : "공식 이력 없음 · 소켓 부분 수신만 표시 · 공식 지표 없음"}
            </span>
          ) : null}
          {presentation.id === "us" ? (
            <span data-desk-us-candle-basis-note="" style={{ fontSize: 11, color: TV.muted }}>
              지난 봉은 정규장 기준 · 오늘은 현재 세션 · 분봉은 모든 세션
            </span>
          ) : null}
          {!intraday && presentation.id !== "us" ? (
            <span data-desk-official-bars-note="" style={{ fontSize: 11, color: TV.muted }}>
              선택한 거래소의 일·주·월·년봉
            </span>
          ) : null}
          {!intraday && (formingRender.indicatorBasis.includesUnsettled || rows.some((bar) => bar.provisional === true) || candleAuthority?.finality === "provisional") ? (
            <span data-desk-provisional="" className="ds-badge ds-badge--warning"
              title={presentation.id === "kr"
                ? "KRX 봉은 기간 마지막 거래일의 다음 달력일 06:00 KST 이후 재수신으로 확정합니다."
                : presentation.id === "us"
                  ? "미국 일봉 거래량은 기간 마지막 거래일의 다음 평일 정규장 개장(09:30 ET) 이후 재수신으로 확정합니다."
                  : "미확정(잠정·진행 중) 봉이 포함되어 있습니다."}>
              잠정 봉 포함{formingRender.indicatorBasis.includesUnsettled ? " · 지표 잠정" : ""}
            </span>
          ) : null}
          {authorityBadge ? (
            <span data-desk-chart-degraded={authorityBadge.kind} className={`ds-badge ds-badge--${authorityBadge.kind === "slot-empty" ? "muted" : "warning"}`} title={authorityBadge.title}>
              {authorityBadge.text}
            </span>
          ) : candleAuthority?.state === "seeded" ? (
            <span data-desk-chart-seeded="" className="ds-badge ds-badge--muted">
              잠정 시세
            </span>
          ) : null}
          {unconfirmedRows.length > 0 ? (
            <span
              data-desk-chart-unconfirmed=""
              className="ds-badge ds-badge--warning"
              title={unconfirmedRows.slice(0, 8).map((row) => `${chartTimeFormatter.formatLabel(row.time)} · 참고용 봉`).join("\n")}
              style={{ background: withAlpha(TV.muted, 0.18) }}
            >
              참고용 {unconfirmedRows.length}봉
            </span>
          ) : null}
          {unavailableRows.length > 0 ? (
            <span className="ds-badge ds-badge--muted" data-desk-chart-evidence-unavailable="" title="이동평균·볼린저밴드·RSI 계산에 필요한 자료가 부족한 봉입니다.">
              지표 계산 제외 {unavailableRows.length}봉
            </span>
          ) : null}
          {hasKrDailyView ? (
            <span data-desk-kr-daily-view="" style={{display:"flex",gap:6}}>
              {(["regular","after"] as const).map((view) => <button key={view} type="button" className="ds-badge" aria-pressed={krDailyView===view} onClick={() => setKrDailyView(view)}>{view==="regular"?"정규장 보기":"장후 시간외 보기"}</button>)}
              {krAfterStatus?.warning ? <span className="ds-badge ds-badge--warning" title={deskUserReason(krAfterStatus.title)}>{krAfterStatus.warning}</span> : null}
              {krAfterStatus?.basis ? <span className="ds-badge">{krAfterStatus.basis}</span> : null}
            </span>
          ) : null}
          {timeframe === "D" && sessionFormingBar ? (() => {
            // N15-R3-3: only an available value gets the current (LIVE) tone;
            // a supply-paused prefix is always muted.
            const badge = sessionFormingBadge(sessionFormingBar);
            // N15-R3-5: badge, swatch, tooltip and candle style all derive from
            // the one server object, so a session change swaps them together.
            const swatch = formingRender.slot.style;
            return (
              <span
                data-desk-session-forming=""
                data-desk-session-forming-tone={badge.tone}
                data-desk-session-forming-source={sessionFormingBar.supply?.source ?? ""}
                data-desk-session-forming-supply={sessionFormingBar.supply?.state ?? ""}
                data-desk-session-forming-prefix-end={sessionFormingBar.lastObservedPrefix ? String(sessionFormingBar.windowEnd ?? "") : ""}
                data-desk-session-forming-price-basis={sessionFormingBar.priceBasis ?? ""}
                data-desk-session-forming-session={sessionFormingBar.session ?? ""}
                className={`ds-badge ds-direction-info ${badge.tone === "current" ? "ds-badge--up" : "ds-badge--muted"}`}
                title={sessionFormingTooltip(sessionFormingBar, formingRender.indicatorBasis)}
                style={{ display: "inline-flex", alignItems: "center", gap: 4 }}
              >
                {swatch ? (
                  <span
                    aria-hidden
                    data-desk-forming-swatch={formingRender.slot.kind ?? ""}
                    style={{
                      width: 8, height: 10, borderRadius: 1,
                      background: swatch.color,
                      border: `1px solid ${swatch.borderColor}`,
                    }}
                  />
                ) : null}
                {badge.text}
                {formingRender.indicatorBasis.tradingDate
                  ? ` · 공식 지표 기준 ${formingRender.indicatorBasis.tradingDate}`
                  : ""}
              </span>
            );
          })() : null}
        </div>
        <div style={{ display: "flex", gap: 10, flexWrap: "wrap" }}>{legend(11)}</div>
        {intraday && deskChart?.windows && deskChart.windows.length > 0 ? (
          <div data-desk-session-bands="" style={{ display: "flex", minHeight: 18, borderRadius: 4, overflow: "hidden", border: `1px solid ${TV.border}` }}>
            {deskChart.windows.map((window, index) => {
              const duration = Math.max(1, window.endTs - window.sessionStartTs);
              return (
                <span
                  key={`${window.tradingDate}:${window.session}:${window.sessionStartTs}`}
                  data-desk-session-band={window.session}
                  title={`${window.tradingDate} · ${AXIS_LABEL[window.session]} · ${chartTimeFormatter.formatLabel(window.sessionStartTs)}~${chartTimeFormatter.formatLabel(window.endTs)}`}
                  style={{
                    flex: duration,
                    minWidth: 24,
                    padding: "1px 4px",
                    fontSize: 10,
                    color: TV.muted,
                    background: withAlpha(index % 2 === 0 ? TV.muted : SERIES_PALETTE[theme].bb, 0.12),
                    borderLeft: index === 0 ? "none" : `1px solid ${TV.border}`,
                    textAlign: "center",
                    whiteSpace: "nowrap",
                    overflow: "hidden",
                  }}
                >
                  {AXIS_LABEL[window.session]}
                </span>
              );
            })}
          </div>
        ) : null}
      </div>

      {/* 캔들이 없을 때는 **아무 봉도 그리지 않고** 캔버스 위에 상태만 얹는다.
          기간 버튼은 살려 둔다 — 다른 기간은 성공할 수 있다. */}
      <div
        data-desk-chart-viewport=""
        style={{ flex: 1, position: "relative" }}
      >
        <div
          ref={containerRef}
          onPointerDownCapture={() => { historyArmed.current = true; }}
          onPointerMoveCapture={(event) => {
            if (event.buttons) visibleBarsRef.current.explicit = true;
          }}
          onTouchMoveCapture={() => { visibleBarsRef.current.explicit = true; }}
          onPointerUpCapture={() => {
            const range = chartRef.current?.timeScale().getVisibleLogicalRange();
            if (historyArmed.current && range && range.from < 5) {
              historyArmed.current = false;
              requestOlderRef.current();
            }
          }}
          onWheelCapture={() => {
            visibleBarsRef.current.explicit = true;
            historyArmed.current = true;
            // An already fitted chart may not emit a range change at its fixed
            // left edge. Still honor the user's attempt to see older bars.
            const range = chartRef.current?.timeScale().getVisibleLogicalRange();
            if (range && range.from < 5) {
              historyArmed.current = false;
              requestOlderRef.current();
            }
          }}
          data-desk-chart-canvas=""
          style={{ position: "absolute", inset: 0 }}
        />
        {/* 크로스헤어 판독 — 내용·표시 여부는 subscribeCrosshairMove 가 DOM 으로 직접 관리 */}
        <div
          ref={readoutRef}
          data-desk-chart-crosshair=""
          className="ds-data-xs ds-desk-chart-readout"
          style={{
            position: "absolute", zIndex: 5, display: "none",
            gap: 10, flexWrap: "wrap", alignItems: "baseline", maxWidth: "88%",
            padding: "3px 8px", borderRadius: 8, pointerEvents: "none",
            background: "var(--ds-surface)", border: "1px solid var(--ds-hairline)", opacity: 0.95,
          }}
        />
        {chartEmpty && (
          <div
            data-desk-chart-empty=""
            style={{
              position: "absolute", inset: 0, display: "flex", flexDirection: "column",
              alignItems: "center", justifyContent: "center", gap: 12,
              background: TV.bg, padding: "0 var(--ds-space-lg)", textAlign: "center",
              // **zIndex 를 생략하면 안 된다.** 같은 뷰포트에 lightweight-charts 가
              // 캔버스 두 장을 z-index 1·2 로 주입한다. 위치지정 형제끼리는 DOM
              // 순서보다 z-index 가 이기므로 `auto`(=0)면 이 오버레이가 캔버스
              // **밑에** 깔린다 — DOM 에 문구가 있고 getComputedStyle 도 visible
              // 인데 픽셀에는 한 글자도 안 나온다(2026-08-17 playwright 실측:
              // elementFromPoint 가 CANVAS#z2 를 돌려줬고 스크린샷은 격자선만).
              // 형제 크로스헤어 readout 이 zIndex 5 라 그 위인 6 을 쓴다.
              zIndex: 6,
            }}
          >
            {status.phase === "pending" && (
              <div style={{ width: "min(420px, 80%)", display: "flex", flexDirection: "column", gap: 8 }}>
                <DeskSkeleton height={10} width="55%" />
                <DeskSkeleton height={72} />
                <DeskSkeleton height={10} width="35%" />
              </div>
            )}
            <span
              style={{
                fontSize: 12,
                color: status.phase === "failed" ? dirC.down : TV.muted,
                // 고지 문구는 40~60자짜리 한글 두 절이다. 폭 제한이 없으면 좁은
                // 화면(모바일도 이 컴포넌트를 쓴다 — DeskMobileSymbol)에서 한 줄에
                // 두세 글자씩 흐르거나 차트 박스 높이를 넘겨 잘린다.
                // `keep-all` 은 한글 어절 중간 절단을 막는다.
                maxWidth: "34ch",
                lineHeight: 1.5,
                wordBreak: "keep-all",
              }}
            >
              {status.phase === "pending" ? <DeskChartWait key={historyKey} reason={status.reason} /> : deskSlotText(
                `${DESK_TIMEFRAMES.find((t) => t.id === timeframe)?.label ?? timeframe} 차트`,
                status,
              )}
            </span>
            {status.phase === "failed" && onRetry && <button className="ds-btn ds-btn--sm ds-btn--utility" onClick={onRetry}>다시 시도</button>}
          </div>
        )}
      </div>
    </div>
  );
}

/**
 * memo — 페이지가 200ms flush(5Hz) 라이브 스냅샷을 소비하므로 상위 렌더가 초당
 * 최대 5회 돈다. 차트는 `ticks` 버스(identity 고정)로 값을 받으므로 props 가
 * 실제로 바뀌는 건 캔들 폴(60초)·기간·테마뿐이다 — 그 사이 재조정을 막는다.
 */
export const DeskChartPanel = memo(DeskChartPanelImpl);
