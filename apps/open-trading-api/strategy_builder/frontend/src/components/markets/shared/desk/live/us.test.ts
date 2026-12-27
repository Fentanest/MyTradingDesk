/**
 * 미장 데스크 어댑터 — 세션 인지 배선 + LS 해외 차트 매핑.
 *
 * **고정 픽스처로만 검증한다.** 이 테스트를 쓴 날은 휴장이라 실시간 틱이 없다.
 *
 * ── 픽스처는 **신 서버가 실제로 내보내는 모양**이다 ─────────────────────
 * LS g3203 원문 라벨은 구간의 **끝**이지만, 코어엔진
 * (`ls_overseas_chart.rs relabel_minute_bars_to_interval_start`)이 한 주기
 * 되돌려 보내고 `bar_labeling:"interval_start"` 로 그 사실을 선언한다. 즉
 * 전선 위 `ts`/`local_time` 은 **구간 시작**이고 원문 끝 라벨은
 * `ts_end`/`local_time_end` 로 함께 온다.
 *
 * 거래량이 곧 증거다(실측 2026-08-07 AAPL 3분봉, 게이트웨이 응답을 신 규약으로 옮긴 값):
 *   09:30 봉 108,233 → 개장 물량이 정규장 **첫** 봉에 있다
 *   15:57 봉 161,407 → 마감 크로스가 정규장 **마지막** 봉(c=313.37)에 있다
 *   16:00 봉  36,644 → 애프터 첫 봉(c=313.25)
 *
 * 종전 픽스처는 **구 배포본(끝 라벨)** 캡처였고, 그래서 프론트가 한 주기를 또
 * 빼도(이중 보정) 테스트만 초록이었다. 그 조합은 아래 "구 서버 호환" 절에서만
 * 다룬다 — 기본 픽스처는 배포될 조합이어야 한다.
 * HTTP fixture는 실제 Response를 사용한다. json 전용 객체는 원문 byte 소비를 검증하지 못한다.
 */

import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { clearSharedExecutionReads } from "@/lib/api/client";

import {
  toDeskCandles,
  usDeskLiveAdapter,
  usFrameAxis,
  usFrameTradeTs,
  usFrameTradingDate,
  usSessionBoundaryCrossings,
  usSessionOfBar,
} from "./us";
import { liveSampleGate } from "./chart-bar";
import type { SessionAuthority } from "@/lib/api/session-authority";
import { setSessionFormingClockForTest } from "@/lib/api/session-forming";
import { buildDeskIndicators } from "./indicators";
import { deskFormingRender } from "./forming-render";

/* ── 픽스처 ────────────────────────────────────────────────────────────── */

type RawBar = {
  ts: number;
  ts_end?: number;
  local_date: string;
  local_time: string;
  local_time_end?: string;
  trading_date: string;
  session: string;
  o: number;
  h: number;
  l: number;
  c: number;
  v: number;
  amount: number;
};

/**
 * 실측 3분봉(2026-08-07 거래일) 중 네 세션 경계만 뽑은 11봉 — **신 규약**.
 * `ts`/`local_time` = 구간 시작, `ts_end`/`local_time_end` = LS 원문 라벨(끝),
 * `session` = 코어엔진이 **시작 순간**으로 재판정한 값.
 */
const AAPL_3M_BARS: RawBar[] = [
  { ts: 1786060800, ts_end: 1786060980, local_date: "20260806", local_time: "200000", local_time_end: "200300", trading_date: "2026-08-07", session: "daytime", o: 312.69, h: 312.73, l: 312.43, c: 312.66, v: 250, amount: 0 },
  { ts: 1786089600, ts_end: 1786089780, local_date: "20260807", local_time: "040000", local_time_end: "040300", trading_date: "2026-08-07", session: "premarket", o: 312.59, h: 313, l: 311.82, c: 312.2523, v: 16754, amount: 0 },
  { ts: 1786108860, ts_end: 1786109040, local_date: "20260807", local_time: "092100", local_time_end: "092400", trading_date: "2026-08-07", session: "premarket", o: 311.41, h: 311.4929, l: 311.4, c: 311.4, v: 826, amount: 0 },
  { ts: 1786109040, ts_end: 1786109220, local_date: "20260807", local_time: "092400", local_time_end: "092700", trading_date: "2026-08-07", session: "premarket", o: 311.42, h: 312.15, l: 311.39, c: 311.85, v: 2206, amount: 0 },
  { ts: 1786109220, ts_end: 1786109400, local_date: "20260807", local_time: "092700", local_time_end: "093000", trading_date: "2026-08-07", session: "premarket", o: 312.09, h: 312.09, l: 311.35, c: 311.55, v: 4192, amount: 0 },
  { ts: 1786109400, ts_end: 1786109580, local_date: "20260807", local_time: "093000", local_time_end: "093300", trading_date: "2026-08-07", session: "regular", o: 311.37, h: 313.81, l: 311.135, c: 313.35, v: 108233, amount: 0 },
  { ts: 1786132440, ts_end: 1786132620, local_date: "20260807", local_time: "155400", local_time_end: "155700", trading_date: "2026-08-07", session: "regular", o: 313.57, h: 314.18, l: 313.22, c: 313.89, v: 113459, amount: 0 },
  { ts: 1786132620, ts_end: 1786132800, local_date: "20260807", local_time: "155700", local_time_end: "160000", trading_date: "2026-08-07", session: "regular", o: 313.88, h: 313.975, l: 313.33, c: 313.37, v: 161407, amount: 0 },
  { ts: 1786132800, ts_end: 1786132980, local_date: "20260807", local_time: "160000", local_time_end: "160300", trading_date: "2026-08-07", session: "after", o: 313.37, h: 313.58, l: 313.1568, c: 313.25, v: 36644, amount: 0 },
  { ts: 1786139640, ts_end: 1786139820, local_date: "20260807", local_time: "175400", local_time_end: "175700", trading_date: "2026-08-07", session: "after", o: 313.1, h: 313.1, l: 313.03, c: 313.07, v: 58, amount: 0 },
  { ts: 1786139820, ts_end: 1786140000, local_date: "20260807", local_time: "175700", local_time_end: "180000", trading_date: "2026-08-07", session: "after", o: 313.07, h: 313.15, l: 313.04, c: 313.04, v: 17, amount: 0 },
];

/**
 * 같은 실측을 **구 서버(끝 라벨)** 로 되돌린 픽스처 — `ts_end`/`bar_labeling` 이
 * 없다. 프론트 호환 분기가 한 주기 되돌려 위와 **같은 결과**를 내야 한다.
 */
const AAPL_3M_BARS_LEGACY: RawBar[] = AAPL_3M_BARS.map((bar) => ({
  ts: bar.ts_end!,
  local_date: bar.local_date,
  local_time: bar.local_time_end!,
  trading_date: bar.trading_date,
  // 구 코어엔진은 라벨 시각(=끝)으로 세션을 판정했다 — 경계에서 한 봉씩 어긋난다.
  session: bar.session,
  o: bar.o, h: bar.h, l: bar.l, c: bar.c, v: bar.v, amount: bar.amount,
}));

/** 실측 일봉 3봉. `ts` 가 이미 거래일 UTC 자정이고 `local_time` 이 없다. */
const AAPL_DAILY_BARS: RawBar[] = [
  { ts: 1785888000, local_date: "20260805", local_time: "", trading_date: "2026-08-05", session: "", o: 309, h: 312, l: 308, c: 311, v: 49438763, amount: 0 },
  { ts: 1785974400, local_date: "20260806", local_time: "", trading_date: "2026-08-06", session: "", o: 311, h: 313, l: 310, c: 312.41, v: 46139901, amount: 0 },
  { ts: 1786060800, local_date: "20260807", local_time: "", trading_date: "2026-08-07", session: "", o: 312.4, h: 314.2, l: 311.1, c: 313.33, v: 34437191, amount: 0 },
];

function chartPayload(bars: RawBar[], extra: Record<string, unknown> = {}) {
  return {
    source: "ls-overseas-chart",
    // 구형 게이트웨이처럼 종목 필드를 생략한다. 응답 종목 불일치 거부는
    // price-isolation 시험이 명시적인 symbol 로 따로 검증한다.
    exchange: "NAS",
    exchcd: "82",
    period: "3m",
    timezone: "America/New_York",
    session: "all",
    session_note: "세션은 현지(ET) 시각 창으로만 자른다.",
    session_counts: { daytime: 1, premarket: 4, regular: 3, after: 3, closed: 0 },
    session_exact: true,
    // 신 서버 자기 고지 — 이 값이 있어야 프론트가 자체 보정을 하지 않는다.
    bar_labeling: "interval_start",
    bar_labeling_note: "봉 라벨은 구간 시작이다(LS 원문 끝 라벨은 ts_end).",
    total_count: bars.length,
    truncated: false,
    stale: false,
    error: "",
    live_error: "",
    live_leg_outcome: bars.length ? "bars" : "no_row",
    live_leg_rows: bars.length,
    empty_reason: "",
    count: bars.length,
    candles: bars,
    current_bar_state: bars.length > 0 ? "present" : "not_expected",
    current_bar_ts: bars.at(-1)?.ts ?? null,
    expected_bucket: bars.at(-1)?.trading_date ?? "2026-08-08",
    state_as_of: "2026-08-08T00:00:00Z",
    retry_at: "2099-01-01T00:00:00Z",
    cache: { expires_at: Math.floor(Date.now() / 1000) + 300, client_ttl_sec: 300 },
    ...extra,
  };
}

/* ── fetch 목 ──────────────────────────────────────────────────────────── */

type FetchCall = { url: string };

function installFetch(route: (url: string) => unknown): FetchCall[] {
  const calls: FetchCall[] = [];
  globalThis.fetch = ((input: RequestInfo | URL) => {
    const url = String(input);
    calls.push({ url });
    const payload = url.includes("/api/symbols/overseas/search")
      ? { items: WATCHLIST_PAYLOAD.data.entries.filter(entry => entry.symbol === new URL(url, "http://fixture").searchParams.get("q")) }
      : route(url);
    return Promise.resolve(new Response(JSON.stringify(payload), {
      status: 200,
      headers: { "content-type": "application/json" },
    }));
  }) as typeof fetch;
  return calls;
}

/** 워치리스트는 어느 테스트에서든 같은 응답이면 된다(exchange 매핑 전용). */
const WATCHLIST_SYMBOLS = [
  "AAPL", "AXIS1", "AXIS2", "AXIS3", "BOOK1", "CACHE1", "CACHEABS2",
  "CACHEMISS2", "CACHEPER1", "CROSS1", "DAY1", "DAYAUTH1", "DAYSRC1", "EMPTY1",
  "FAIL1", "HOURS1", "INTRA1", "INTRA2", "INTRAEMPTY", "LBL1", "LBL2", "LBL3",
  "LBL4", "LBL5", "LBL6", "LEGACY1", "LEGACY2", "LIMIT1", "NOSESS1",
  "PARAM1", "SAME4", "TECH1", "TRUNCATED1",
  "NOFALLBACKW", "NOFALLBACKM", "NOFALLBACKY",
  "FORM1", "FORM2", "FORM3", "FORM4", "FORM5",
  "GRID120WIN", "GRID240WIN", "GRID120SUM", "GRID240SUM",
  "USPRESW", "USPRESM", "USPRESY", "USFORMW", "USFORMM", "USFORMY",
];
const WATCHLIST_PAYLOAD = {
  status: "success",
  data: {
    market: "overseas",
    configured: true,
    count: WATCHLIST_SYMBOLS.length,
    entries: WATCHLIST_SYMBOLS.map((symbol) => ({ symbol, name: symbol, exchange: "NAS" })),
  },
};

function chartRoute(options: {
  minute?: unknown;
  daily?: unknown;
  trends?: (url: string) => unknown;
  orderbook?: unknown;
}) {
  return (url: string) => {
    if (url.includes("/api/markets/watchlists/overseas")) return WATCHLIST_PAYLOAD;
    if (url.includes("/api/markets/realtime/orderbook")) return options.orderbook ?? { orderbooks: [] };
    if (url.includes("/api/markets/trends/today")) {
      return options.trends?.(url) ?? { status: "success", data: { date: "", series: [] } };
    }
    if (url.includes("/api/markets/overseas/candles/")) {
      return url.includes("period=D") ? options.daily : options.minute;
    }
    return {};
  };
}

function authorityFor(session: string): SessionAuthority | undefined {
  const active = session === "pre" ? "premarket" : session;
  if (active !== "daytime" && active !== "premarket" && active !== "regular" && active !== "after") return undefined;
  const asOf = Date.parse("2026-08-07T14:00:00Z") / 1000;
  return {
    schema_version: 1,
    market: "us",
    exchange: "NAS",
    state: "open",
    reason: "active_session",
    as_of: asOf,
    valid_until: asOf + 20,
    active_session: active,
    trading_date: "2026-08-07",
    session_start_ts: asOf - 60,
    calendar_state: "confirmed_open",
    basis: "confirmed",
    slot_generation: "a".repeat(64),
    calendar_generation: "b".repeat(64),
    authority_generation: "c".repeat(64),
  };
}

const ctx = (code: string, session: string, timeframe = "3m", candleLimit?: number) => ({
  code,
  session,
  timeframe,
  candleLimit,
  usAuthority: authorityFor(session),
});

const chartCalls = (calls: FetchCall[]) =>
  calls.filter((call) => call.url.includes("/api/markets/overseas/candles/"));

test("미장 기록 보기는 세션·정규 거래소를 레코더에 넘기고 ET 가격점으로 바꾼다", async () => {
  const calls = installFetch((url) => {
    if (url.includes("/api/markets/watchlists/overseas")) return WATCHLIST_PAYLOAD;
    if (url.includes("/api/markets/trends/history")) {
      return {
        status: "success",
        data: {
          market: "overseas",
          session: "premarket",
          symbol: "AAPL",
          exchange: "NAS",
          selected_date: "2026-08-11",
          dates: ["2026-08-11"],
          series: {
            date: "2026-08-11",
            points: [
              { timestamp: Date.parse("2026-08-11T08:00:00Z"), price: 221.25 },
            ],
          },
        },
      };
    }
    return {};
  });

  const result = await usDeskLiveAdapter.fetchIntradayHistory!(
    ctx("AAPL", "pre"),
    "2026-08-11",
  );
  const historyCall = calls.find((call) => call.url.includes("/trends/history"));
  assert.ok(historyCall, "저장 기록 API가 호출되지 않았다");
  assert.ok(historyCall.url.includes("session=premarket"), historyCall.url);
  assert.ok(historyCall.url.includes("exchange=NAS"), historyCall.url);
  assert.ok(historyCall.url.includes("date=2026-08-11"), historyCall.url);
  assert.deepEqual(result.points, [{ t: "04:00", value: 221.25 }]);
});

/* ── 봉 라벨: 서버 규약을 **그대로** 쓴다(이중 보정 금지) ──────────────── */

// 이 테스트가 이중 보정의 회귀 게이트다. 서버가 이미 시작 라벨로 되돌려 보내므로
// 프론트가 한 주기를 더 빼면 개장 물량 봉(108,233)이 09:27 로 밀려 프리마켓 탭에
// 떨어진다 — 이번 라운드가 없애려던 결함이 클라이언트에서 재발하는 지점이다.
test("fetchCandles: bar_labeling=interval_start 면 ts 를 그대로 시작으로 쓴다", async () => {
  installFetch(chartRoute({ minute: chartPayload(AAPL_3M_BARS) }));
  const patch = await usDeskLiveAdapter.fetchCandles(ctx("LBL1", "regular"));
  const opening = patch.overlay.candles?.find((candle) => candle.volume === 108233);
  assert.ok(opening, "개장 봉이 정규장 계열에 없다 — 이중 보정 회귀");
  // 서버가 준 ts 그대로. 한 주기(180초)라도 빼면 1786109220(09:27) 이 된다.
  assert.equal(opening!.time, 1786109400);
});

test("fetchCandles: 정규장 문맥에서도 전 세션 원문을 보존한다", async () => {
  installFetch(chartRoute({ minute: chartPayload(AAPL_3M_BARS) }));
  const patch = await usDeskLiveAdapter.fetchCandles(ctx("LBL2", "regular"));
  const candles = patch.overlay.candles ?? [];
  assert.deepEqual(candles.map((c) => c.volume), AAPL_3M_BARS.map((bar) => bar.v));
  assert.equal(candles.find((candle) => candle.volume === 161407)?.close, 313.37);
  assert.equal(patch.overlay.candleAxis, null);
});

test("fetchCandles: 프리마켓 문맥도 같은 전 세션 계열을 본다", async () => {
  installFetch(chartRoute({ minute: chartPayload(AAPL_3M_BARS) }));
  const patch = await usDeskLiveAdapter.fetchCandles(ctx("LBL3", "pre"));
  const volumes = (patch.overlay.candles ?? []).map((candle) => candle.volume);
  assert.deepEqual(volumes, AAPL_3M_BARS.map((bar) => bar.v));
});

test("fetchCandles: 애프터 원문 첫 봉의 절대 시각을 전 세션 계열에서 유지한다", async () => {
  installFetch(chartRoute({ minute: chartPayload(AAPL_3M_BARS) }));
  const patch = await usDeskLiveAdapter.fetchCandles(ctx("LBL5", "after"));
  const candles = patch.overlay.candles ?? [];
  assert.equal(candles.find((candle) => candle.volume === 36644)?.time, 1786132800);
});

test("fetchCandles: 주간거래 원문도 전 세션 계열의 첫 행으로 남는다", async () => {
  installFetch(chartRoute({ minute: chartPayload(AAPL_3M_BARS) }));
  const patch = await usDeskLiveAdapter.fetchCandles(ctx("LBL6", "daytime"));
  assert.equal(patch.overlay.candles?.[0].volume, 250);
  assert.equal(patch.overlay.candles?.length, AAPL_3M_BARS.length);
});

test("fetchCandles: 이전 세션 선택값이 바뀌어도 전 세션 계열 identity는 같다", async () => {
  installFetch(chartRoute({ minute: chartPayload(AAPL_3M_BARS) }));
  const of = async (session: string) => {
    const patch = await usDeskLiveAdapter.fetchCandles(ctx("LBL4", session));
    return (patch.overlay.candles ?? []).map((candle) => candle.time);
  };
  const daytime = await of("daytime");
  const pre = await of("pre");
  const regular = await of("regular");
  const after = await of("after");
  assert.deepEqual(daytime, pre);
  assert.deepEqual(pre, regular);
  assert.deepEqual(regular, after);
  assert.equal(after.length, AAPL_3M_BARS.length);
});

/* ── 구 서버 호환 (bar_labeling 미제공 → 게이트웨이가 "unknown") ────────── */

test("fetchCandles: 구 서버(끝 라벨)면 한 주기 되돌리고 그 사실을 사유로 남긴다", async () => {
  installFetch(
    chartRoute({
      // 게이트웨이가 구 코어엔진을 만나면 규약을 주장하지 않고 "unknown" 을 넣는다.
      minute: chartPayload(AAPL_3M_BARS_LEGACY, { bar_labeling: "unknown", bar_labeling_note: "" }),
    }),
  );
  const patch = await usDeskLiveAdapter.fetchCandles(ctx("LEGACY1", "regular"));
  // 신 서버 픽스처와 **같은 결과**여야 한다.
  assert.deepEqual((patch.overlay.candles ?? []).map((c) => c.volume), AAPL_3M_BARS.map((bar) => bar.v));
  assert.equal(patch.overlay.candles?.find((candle) => candle.volume === 108233)?.time, 1786109400);
  // 보정이 걸렸다는 사실을 숨기지 않는다.
  assert.ok(patch.partialNote?.includes("봉 시각 보정"), patch.partialNote);
});

test("fetchCandles: 신 서버에서는 호환 보정 사유가 붙지 않는다", async () => {
  installFetch(chartRoute({ minute: chartPayload(AAPL_3M_BARS) }));
  const patch = await usDeskLiveAdapter.fetchCandles(ctx("LEGACY2", "regular"));
  assert.ok(!patch.partialNote?.includes("되돌"), patch.partialNote);
});

/* ── 세션 축(candleAxis) ───────────────────────────────────────────────── */

// 배지("차트 세션 미분리")와 라이브 봉 게이트가 **둘 다** 이 값으로 판정한다.
test("fetchCandles: 전 세션 분봉은 단일 세션 candleAxis를 싣지 않는다", async () => {
  installFetch(chartRoute({ minute: chartPayload(AAPL_3M_BARS) }));
  for (const tab of ["pre", "regular", "after", "daytime"] as const) {
    const patch = await usDeskLiveAdapter.fetchCandles(ctx("AXIS1", tab));
    assert.equal(patch.overlay.candleAxis, null, tab);
    assert.equal(patch.overlay.liveBarPolicy, "desk_all_sessions");
  }
});

test("fetchCandles: 일봉은 candleAxis 를 null 로 못박는다", async () => {
  installFetch(chartRoute({ daily: chartPayload(AAPL_DAILY_BARS, { period: "D" }) }));
  const patch = await usDeskLiveAdapter.fetchCandles(ctx("AXIS2", "regular", "D"));
  // undefined(필드 생략)면 오버레이 병합에서 직전 분봉 탭의 세션 축이 남는다 —
  // 그러면 네 탭이 같은 계열인 일봉 화면이 "세션으로 갈렸다"고 말하게 된다.
  assert.ok("candleAxis" in patch.overlay);
  assert.equal(patch.overlay.candleAxis, null);
});

test("fetchCandles: 세션 미지정(구 소비자)이면 축이 없다", async () => {
  installFetch(chartRoute({ minute: chartPayload(AAPL_3M_BARS) }));
  const patch = await usDeskLiveAdapter.fetchCandles(ctx("AXIS3", ""));
  assert.equal(patch.overlay.candleAxis, null);
  // 계열도 자르지 않는다 — 종전 동작 그대로.
  assert.equal(patch.overlay.candles?.length, AAPL_3M_BARS.length);
});

/* ── 라이브 표본 축 게이트 (규칙 12: 세션 혼입 금지) ────────────────────── */

// 정규장 중에 프리마켓 탭을 보고 있으면 계열의 마지막 봉은 09:27 이다. 그 위에
// 정규장 틱을 먹이면 planLiveBar 가 09:27 + n×버킷 = 10:15 에 봉을 연다.
test("liveSampleGate: 시각 창 축은 다른 세션 표본을 통째로 버린다", () => {
  assert.equal(liveSampleGate("premarket", "regular"), "drop");
  assert.equal(liveSampleGate("premarket", null), "drop");
  assert.equal(liveSampleGate("premarket", "premarket"), "full");
  assert.equal(liveSampleGate("after", "daytime"), "drop");
});

// 국장은 종전 동작 그대로 — 계열이 하루 전체를 덮으므로 가격은 유효하고
// 거래량만 막는다(여기서 가격까지 막으면 J/NX 탭이 영구히 멈춘다).
test("liveSampleGate: 거래소 축은 축이 달라도 가격을 쓴다", () => {
  assert.equal(liveSampleGate("J", "UN"), "price-only");
  assert.equal(liveSampleGate("J", null), "price-only");
  assert.equal(liveSampleGate("J", "J"), "full");
  // 봉 축을 모르면(일봉 등) 종전대로 가격만.
  assert.equal(liveSampleGate(null, "regular"), "price-only");
  assert.equal(liveSampleGate(null, null), "price-only");
});

/* ── 틱 프레임 축 ──────────────────────────────────────────────────────── */

test("usFrameAxis: 프레임이 실어 준 session_code 가 1순위다", () => {
  assert.equal(usFrameAxis({ session_code: "premarket" }), "premarket");
  assert.equal(usFrameAxis({ session_code: "regular", feed_mode: "unified" }), "regular");
});

test("usFrameAxis: calendar stamp absent/unknown cannot regain weekday hours", () => {
  for (const session_code of [undefined, "unknown"]) {
    assert.equal(usFrameAxis({ tz: "America/New_York", date: "20260807", trade_time: "103000", session_code }), null);
    assert.equal(usFrameAxis({ tz: "America/New_York", date: "20260807", trade_time: "052000", session_code }), null);
  }
});

test("usFrameAxis: 근거가 하나도 없으면 null(축 미상)", () => {
  assert.equal(usFrameAxis({}), null);
  assert.equal(usFrameAxis({ feed_mode: "unified" }), null);
});

test("usFrameAxis: recv_ts never substitutes for original trade time", () => {
  assert.equal(usFrameAxis({ recv_ts: Date.UTC(2026, 7, 8, 0, 30) }), null);
  assert.equal(usFrameAxis({ session_code: "closed", recv_ts: Date.UTC(2026, 7, 8, 0, 30) }), null);
});

test("US chart trade time requires agreeing original KST and ET pairs", () => {
  const frame = {
    tz: "America/New_York",
    date: "20260904",
    trade_time: "100000",
    session_code: "regular",
    kor_date: "20260904",
    kor_time: "230000",
    recv_ts: Date.parse("2026-09-04T14:00:09Z"),
  };
  assert.equal(usFrameTradeTs(frame), Date.parse("2026-09-04T14:00:00Z") / 1000);
  assert.equal(usFrameTradingDate(frame), "2026-09-04");
  assert.equal(usFrameTradeTs({ ...frame, kor_time: "230001" }), null);
  assert.equal(usFrameTradeTs({ ...frame, kor_date: undefined, kor_time: undefined }), null);
  assert.equal(usFrameTradeTs({ ...frame, date: "20260903" }), null);
  assert.equal(usFrameTradingDate({ ...frame, session_code: "unknown" }), null);
});

/* ── 규칙 13: 탭 전환에 재조회가 없다 ──────────────────────────────────── */

test("fetchCandles: 공용 분봉 읽기는 캐시 없이 같은 전 세션 입력을 전달한다", async () => {
  const calls = installFetch(chartRoute({ minute: chartPayload(AAPL_3M_BARS) }));
  await usDeskLiveAdapter.fetchCandles(ctx("CACHE1", "regular"));
  await usDeskLiveAdapter.fetchCandles(ctx("CACHE1", "pre"));
  await usDeskLiveAdapter.fetchCandles(ctx("CACHE1", "after"));
  await usDeskLiveAdapter.fetchCandles(ctx("CACHE1", "daytime"));
  // The hook preserves history on session-only changes; direct reads use the common uncached path.
  assert.equal(chartCalls(calls).length, 4);
  assert.ok(chartCalls(calls).every(call => call.url.includes("session=all")));
});

test("UC-4 failed periodic response retains displayed rows; next common read is fresh", async () => {
  const initial = chartPayload(AAPL_3M_BARS);
  const failed = chartPayload(AAPL_3M_BARS.map((bar, index) =>
    index === 0 ? { ...bar, c: 999 } : bar));
  const calls = installFetch(url => {
    if (url.includes("/api/markets/watchlists/overseas")) return WATCHLIST_PAYLOAD;
    if (url.includes("/api/markets/overseas/candles/"))
      return url.includes("validation=periodic") ? failed : initial;
    return {};
  });
  const context = ctx("CACHEPER1", "regular");
  const first = await usDeskLiveAdapter.fetchCandles(context);
  const skipped = await usDeskLiveAdapter.fetchCandles({ ...context, chartValidation: "periodic" });
  assert.equal(skipped.retainOverlay, true);
  const restored = await usDeskLiveAdapter.fetchCandles(context);
  assert.deepEqual(restored.overlay.candles, first.overlay.candles);
  assert.equal(chartCalls(calls).length, 3, "the later ordinary read is fresh, as in KR");
});

test("fetchCandles: desk view는 선택한 3m와 session=all을 서버에 보낸다", async () => {
  const calls = installFetch(chartRoute({ minute: chartPayload(AAPL_3M_BARS) }));
  await usDeskLiveAdapter.fetchCandles(ctx("PARAM1", "regular"));
  const url = chartCalls(calls)[0].url;
  assert.ok(url.includes("/api/markets/overseas/candles/PARAM1"));
  assert.equal(new URL(url, "http://fixture").searchParams.get("period"), "3m");
  // 분봉은 최근 1 거래일 — days=2 부터 코어엔진 LS 페이지 예산이 3→5 로 뛴다.
  assert.ok(url.includes("days=1"));
  assert.ok(url.includes("view=desk_all_sessions_v1"), url);
  assert.ok(url.includes("session=all"), url);
  assert.ok(url.includes("exchange=NAS"), url);
});

test("120/240m keeps the native ET grid in winter and summer, including session edges", async () => {
  const cases = [
    ["GRID120WIN", "120m", "2026-12-01T15:00:00Z"], // 10:00 EST
    ["GRID240WIN", "240m", "2026-12-01T13:00:00Z"], // 08:00 EST
    ["GRID120SUM", "120m", "2026-06-01T14:00:00Z"], // 10:00 EDT
    ["GRID240SUM", "240m", "2026-06-01T12:00:00Z"], // 08:00 EDT
  ] as const;
  const calls = installFetch((url) => {
    if (url.includes("/api/markets/watchlists/overseas")) return WATCHLIST_PAYLOAD;
    const selected = cases.find(([symbol]) => url.includes(`/candles/${symbol}`));
    if (!selected) return {};
    const ts = Date.parse(selected[2]) / 1000;
    return chartPayload([{ts,local_date:selected[2].slice(0,10).replaceAll("-",""),local_time:"",
      trading_date:selected[2].slice(0,10),session:"premarket",o:99,h:102,l:98,c:100,v:7,amount:0}],
      {period:selected[1]});
  });
  for (const [symbol,timeframe,label] of cases) {
    const patch = await usDeskLiveAdapter.fetchCandles(ctx(symbol,"pre",timeframe));
    assert.equal(patch.overlay.candles?.[0]?.time,Date.parse(label)/1000);
    assert.equal(patch.overlay.candles?.[0]?.volume,7);
    assert.equal(patch.overlay.candles?.[0]?.estimate,undefined);
  }
  const urls = chartCalls(calls).map(call => call.url);
  assert.equal(urls.length,4);
  for (const [,timeframe] of cases) assert.equal(urls.filter(url => url.includes(`period=${timeframe}`)).length,2);
  assert.ok(urls.every(url => !url.includes("period=1m")));
});

test("fetchCandles: 모바일·데스크톱 분봉 limit을 요청과 캐시 키에서 분리한다", async () => {
  const calls = installFetch(chartRoute({ minute: chartPayload(AAPL_3M_BARS) }));
  await usDeskLiveAdapter.fetchCandles(ctx("LIMIT1", "regular", "1m", 3_000));
  await usDeskLiveAdapter.fetchCandles(ctx("LIMIT1", "regular", "1m", 20_000));
  const urls = chartCalls(calls).map((call) => call.url);
  assert.equal(urls.length, 2);
  assert.ok(urls.some((url) => url.includes("limit=3000")), urls.join("\n"));
  assert.ok(urls.some((url) => url.includes("limit=20000")), urls.join("\n"));
});

/* ── 일봉: 세션 무관 ───────────────────────────────────────────────────── */

test("fetchCandles: 일봉은 ts 를 그대로 쓰고 세션과 무관하다", async () => {
  installFetch(chartRoute({ daily: chartPayload(AAPL_DAILY_BARS, { period: "D" }) }));
  const regular = await usDeskLiveAdapter.fetchCandles(ctx("DAY1", "regular", "D"));
  const pre = await usDeskLiveAdapter.fetchCandles(ctx("DAY1", "pre", "D"));
  // 보정 없음 — `ts` 는 이미 거래일 UTC 자정이다(us_session.rs and_hms_opt(0,0,0)).
  assert.deepEqual(
    regular.overlay.candles?.map((candle) => candle.time),
    [1785888000, 1785974400, 1786060800],
  );
  assert.deepEqual(regular.overlay.candles, pre.overlay.candles);
  assert.ok(regular.partialNote?.includes("확정 D/W/M/Y는 정규장 기준 공식 봉"));
});

test("A6: 데스크 바깥 캐시도 t0/t50/t100에서 안쪽 만료를 연장하지 않는다", async () => {
  const realNow = Date.now;
  const t0 = 2_000_100_000_000;
  let now = t0;
  Date.now = () => now;
  const expiresAt = t0 + 100_000;
  const calls = installFetch(
    chartRoute({
      daily: chartPayload(AAPL_DAILY_BARS, {
        period: "D",
        cache: { expires_at: expiresAt / 1000, client_ttl_sec: 100 },
      }),
    }),
  );
  try {
    const context = ctx("CACHEABS2", "regular", "D");
    await usDeskLiveAdapter.fetchCandles(context);
    assert.equal(chartCalls(calls).length, 1, "t0");
    now = t0 + 50_000;
    await usDeskLiveAdapter.fetchCandles(context);
    assert.equal(chartCalls(calls).length, 1, "t50");
    now = t0 + 100_000;
    await usDeskLiveAdapter.fetchCandles(context);
    assert.equal(chartCalls(calls).length, 2, "t100");
  } finally {
    Date.now = realNow;
  }
});

test("A2: 서버가 지목한 미장 D 현재 봉만 regular overlay 대상으로 표시한다", async () => {
  installFetch(
    chartRoute({
      daily: chartPayload(AAPL_DAILY_BARS, {
        period: "D",
        current_bar_state: "present",
        current_bar_ts: AAPL_DAILY_BARS.at(-1)!.ts,
      }),
    }),
  );
  const patch = await usDeskLiveAdapter.fetchCandles(ctx("DAYAUTH1", "regular", "D"));
  const candles = patch.overlay.candles ?? [];
  assert.equal(candles.at(-1)?.unsettled, true);
  assert.equal(candles.at(-2)?.unsettled, undefined);
  assert.equal(patch.overlay.liveBarPolicy, "official_regular_daily");
});

test("A6: 데스크 바깥 캐시는 missing_retryable 응답을 저장하지 않는다", async () => {
  const calls = installFetch(
    chartRoute({
      daily: chartPayload([], {
        period: "D",
        current_bar_state: "missing_retryable",
        retry_at: "2026-09-03T15:33:00Z",
        cache: { expires_at: 0, client_ttl_sec: 0 },
      }),
    }),
  );
  const context = ctx("CACHEMISS2", "regular", "D");
  await usDeskLiveAdapter.fetchCandles(context);
  await usDeskLiveAdapter.fetchCandles(context);
  assert.equal(chartCalls(calls).length, 2);
});

test("A4: 미장 D/W/M/Y는 네 탭의 HTTP 배열과 live overlay 결과가 같다", async () => {
  const calls = installFetch((url) => {
    if (url.includes("/api/markets/watchlists/overseas")) return WATCHLIST_PAYLOAD;
    if (url.includes("/api/markets/overseas/candles/")) {
      const period = new URL(url, "http://x").searchParams.get("period") ?? "D";
      return chartPayload(AAPL_DAILY_BARS, {
        period,
        current_bar_state: "present",
        current_bar_ts: AAPL_DAILY_BARS.at(-1)!.ts,
      });
    }
    return {};
  });

  for (const timeframe of ["D", "W", "M", "Y"] as const) {
    const patches = [];
    for (const session of ["daytime", "pre", "regular", "after"] as const) {
      patches.push(await usDeskLiveAdapter.fetchCandles(ctx("SAME4", session, timeframe)));
    }
    const first = patches[0].overlay.candles;
    for (const patch of patches) {
      assert.deepEqual(patch.overlay.candles, first, `${timeframe} HTTP 배열`);
      assert.equal(patch.overlay.candleAxis, null);
      assert.equal(patch.overlay.liveBarPolicy, "official_regular_daily");
    }
  }

  const chart = chartCalls(calls);
  assert.equal(chart.length, 4, "기간마다 한 번, 탭 전환은 추가 HTTP 0");
  assert.ok(chart.every((call) => !new URL(call.url, "http://x").searchParams.has("session")));
});

// LS g3204 의 W/M/Y 응답이 비어도 다른 주기의 봉으로 권위를 대체하지 않는다.
test("A3: W/M/Y가 비어도 일봉을 재조회·재집계하지 않는다", async () => {
  for (const timeframe of ["W", "M", "Y"] as const) {
    const calls = installFetch(
      chartRoute({
        minute: chartPayload([], {
          period: timeframe,
          current_bar_state: "missing_retryable",
          retry_at: "2026-09-03T15:33:00Z",
        }),
      }),
    );
    const patch = await usDeskLiveAdapter.fetchCandles(
      ctx(`NOFALLBACK${timeframe}`, "regular", timeframe),
    );
    assert.equal(patch.overlay.candles?.length, 0);
    assert.ok(patch.partialNote?.includes("확정 D/W/M/Y는 정규장 기준 공식 봉"));
    assert.equal(chartCalls(calls).filter((call) => call.url.includes("period=D")).length, 0);
    assert.equal(patch.overlay.candleAxis, null);
    assert.equal(patch.overlay.candleAuthority?.state, "missing_retryable");
    assert.equal(patch.overlay.liveBarPolicy, "official_regular_daily");
  }
});

test("D580-4: US W/M/Y 진행 봉(present/seeded 또는 finality=forming)은 unsettled:true, official_regular_daily, sessionFormingBar:null이다", async () => {
  for (const timeframe of ["W", "M", "Y"] as const) {
    installFetch(
      chartRoute({
        minute: chartPayload(AAPL_DAILY_BARS, {
          period: timeframe,
          current_bar_state: "present",
          current_bar_ts: AAPL_DAILY_BARS.at(-1)!.ts,
        }),
      }),
    );
    const present = await usDeskLiveAdapter.fetchCandles(ctx(`USPRES${timeframe}`, "regular", timeframe));
    assert.equal(present.overlay.candles?.at(-1)?.unsettled, true, `${timeframe} present`);
    assert.equal(present.overlay.candles?.at(-2)?.unsettled, undefined, `${timeframe} prev`);
    assert.equal(present.overlay.liveBarPolicy, "official_regular_daily");
    assert.equal(present.overlay.sessionFormingBar, null);

    installFetch(
      chartRoute({
        minute: chartPayload(
          AAPL_DAILY_BARS.map((bar, idx) =>
            idx === AAPL_DAILY_BARS.length - 1 ? { ...bar, finality: "forming" as const } : bar,
          ),
          {
            period: timeframe,
            current_bar_state: "not_expected",
            current_bar_ts: null,
          },
        ),
      }),
    );
    const formingOnly = await usDeskLiveAdapter.fetchCandles(ctx(`USFORM${timeframe}`, "regular", timeframe));
    assert.equal(formingOnly.overlay.candles?.at(-1)?.unsettled, true, `${timeframe} finality=forming`);
    assert.equal(formingOnly.overlay.candles?.at(-2)?.unsettled, undefined);
    assert.equal(formingOnly.overlay.liveBarPolicy, "official_regular_daily");
    assert.equal(formingOnly.overlay.sessionFormingBar, null);
  }
});

/* ── 빈 응답 / 실패 ────────────────────────────────────────────────────── */

// 조회는 성공했는데 봉이 0 이면 그건 **실제 상태**다 — 목업으로 메우지 않고
// 빈 계열 + 사유를 올린다(가짜 데이터 금지).
test("fetchCandles: 빈 응답은 빈 계열 + 사유로 남긴다", async () => {
  installFetch(
    chartRoute({ minute: chartPayload([], { empty_reason: "LS 응답 0건(휴장)" }) }),
  );
  const patch = await usDeskLiveAdapter.fetchCandles(ctx("EMPTY1", "regular"));
  assert.deepEqual(patch.overlay.candles, []);
  assert.ok(patch.partialNote?.includes("LS 응답 0건(휴장)"));
});

// 반대로 **가져오다 실패**한 것이면 도메인 실패로 올려 사유 칩을 남긴다.
test("fetchCandles: error 가 실린 빈 응답은 도메인 실패로 올린다", async () => {
  installFetch(
    chartRoute({
      minute: chartPayload([], { error: "코어엔진 HTTP 502: LS 예산 초과", empty_reason: "코어엔진 HTTP 502" }),
    }),
  );
  await assert.rejects(
    () => usDeskLiveAdapter.fetchCandles(ctx("FAIL1", "regular")),
    /차트 조회 실패/,
  );
});

test("fetchCandles: 절단된 분봉은 짧은 사실로 표시하고 공백 연결 지표에서 제외한다", async () => {
  installFetch(
    chartRoute({
      minute: chartPayload(AAPL_3M_BARS, {
        truncated: true,
        truncated_reason:
          "LS g3203 응답에 요청 완료 거래일 20260828이 없다 — 불완전 계열",
      }),
    }),
  );
  const patch = await usDeskLiveAdapter.fetchCandles(ctx("TRUNCATED1", "regular"));
  assert.equal(patch.overlay.candles?.length, AAPL_3M_BARS.length);
  // SW-INT2-F2 N1: 잘림 사유 원문 대신 짧은 사실만 보인다.
  assert.ok(patch.partialNote?.includes("앞 구간 일부"), patch.partialNote);
  assert.ok(!patch.partialNote?.includes("g3203"), patch.partialNote);
  assert.ok(patch.overlay.indicators?.ma5.every((value) => value === null));
});

test("fetchCandles: 한 세션만 관측돼도 선택값으로 원문을 숨기지 않는다", async () => {
  // 정규장 봉이 하나도 없는 응답(프리마켓 구간만).
  const preOnly = AAPL_3M_BARS.filter((bar) => bar.session === "premarket");
  installFetch(chartRoute({ minute: chartPayload(preOnly) }));
  const patch = await usDeskLiveAdapter.fetchCandles(ctx("NOSESS1", "regular"));
  assert.equal(patch.overlay.candles?.length, preOnly.length);
  assert.ok(patch.partialNote?.includes("전 세션"));
  assert.equal(patch.overlay.candleAxis, null);
});

/* ── 서버가 실어 준 고지를 화면까지 ────────────────────────────────────── */

// LS 헤더 e_time 은 실측 ET 18:00 인데 우리 애프터 창은 20:00 까지다. 그 사실을
// 말하지 않으면 사용자가 18:00~20:00 공백을 결측/피드 장애로 읽는다.
test("fetchCandles: legacy LS header note is not promoted to scoped supply policy", async () => {
  const note =
    "LS 헤더 장 운영 구간(현지 ET): 시작 20:00 / 종료 18:00(익일). 애프터 세션 창은 ET 20:00 까지지만 LS 공급은 18:00 에 끝난다 — 그 뒤 공백은 결측이 아니라 공급 종료다.";
  installFetch(
    chartRoute({ minute: chartPayload(AAPL_3M_BARS, { market_hours_note: note }) }),
  );
  const after = await usDeskLiveAdapter.fetchCandles(ctx("HOURS1", "after"));
  assert.ok(!after.partialNote?.includes("공급은 18:00 에 끝난다"), after.partialNote);
  assert.ok(after.partialNote?.includes("갱신 상태 확인 필요"), after.partialNote);
  const regular = await usDeskLiveAdapter.fetchCandles(ctx("HOURS1", "regular"));
  assert.ok(!regular.partialNote?.includes("공급은 18:00"), regular.partialNote);
  assert.ok(regular.partialNote?.includes("갱신 상태 확인 필요"), regular.partialNote);
});

test("fetchCandles: 주간거래 탭에 창 출처(LS 헤더 확인 여부)를 싣는다", async () => {
  installFetch(
    chartRoute({
      minute: chartPayload(AAPL_3M_BARS, {
        daytime_window_source: {
          start_local: "200000",
          basis: "ls_g3203_s_time",
          ls_s_time: "200000",
          confirmed_by_ls_header: true,
        },
      }),
    }),
  );
  const patch = await usDeskLiveAdapter.fetchCandles(ctx("DAYSRC1", "daytime"));
  assert.ok(patch.partialNote?.includes("주간거래 개시 ET 20:00"), patch.partialNote);
});

/* ── 경계 걸침 고지 ────────────────────────────────────────────────────── */

// 09:30(=자정 기준 570분)은 60/120/240 의 배수가 아니라 그 길이의 봉이 항상
// 경계를 걸친다. 04:00·16:00·20:00 은 240 의 배수라 걸리지 않는다.
test("usSessionBoundaryCrossings: 60분 이상 봉만 09:30 을 걸친다", () => {
  assert.deepEqual(usSessionBoundaryCrossings(1), []);
  assert.deepEqual(usSessionBoundaryCrossings(3), []);
  assert.deepEqual(usSessionBoundaryCrossings(30), []);
  assert.deepEqual(usSessionBoundaryCrossings(60), ["09:30"]);
  assert.deepEqual(usSessionBoundaryCrossings(120), ["09:30"]);
  assert.deepEqual(usSessionBoundaryCrossings(240), ["09:30"]);
});

test("fetchCandles: 경계를 걸치는 봉 길이면 화면 사유에 그 사실을 적는다", async () => {
  installFetch(chartRoute({ minute: chartPayload(AAPL_3M_BARS, { period: "60m" }) }));
  const patch = await usDeskLiveAdapter.fetchCandles(ctx("CROSS1", "regular", "60m"));
  assert.ok(patch.partialNote?.includes("09:30"), patch.partialNote);
});

/* ── 봉 세션 판정 ──────────────────────────────────────────────────────── */

// `usSessionAt().code` 를 그대로 쓰면 거래일이 주말인 과거 봉이 통째로 `closed`
// 가 된다. 봉이 존재한다는 것 자체가 거래가 있었다는 뜻이므로 창만 본다.
test("usSessionOfBar: 주말 게이트 없이 시각 창으로만 판정한다", () => {
  // 2026-08-07(금) 20:30 ET — 거래일은 토요일이라 usSessionAt 은 closed 를 준다.
  const friNight = Date.UTC(2026, 7, 8, 0, 30) / 1000; // ET 금 20:30 = UTC 토 00:30
  assert.equal(usSessionOfBar(friNight), "daytime");
  // 정규장 개장 직후.
  assert.equal(usSessionOfBar(1786109400), "regular"); // 2026-08-07 09:30 ET
  assert.equal(usSessionOfBar(1786109220), "premarket"); // 09:27 ET
  assert.equal(usSessionOfBar(1786132980), "after"); // 16:03 ET
});

/* ── 당일 3분봉 ────────────────────────────────────────────────────────── */

test("fetchIntraday: 전 세션을 시간순으로 두고 눈금은 봉 시작의 ET 벽시계다", async () => {
  installFetch(
    chartRoute({
      minute: chartPayload(AAPL_3M_BARS),
      daily: chartPayload(AAPL_DAILY_BARS, { period: "D" }),
    }),
  );
  const patch = await usDeskLiveAdapter.fetchIntraday!(ctx("INTRA1", "regular"));
  const points = patch.overlay.intraday?.points ?? [];
  // 차트 x축(startTs)과 **같은 시각**이어야 한다 — 두 카드가 다른 눈금을 가리키면 안 된다.
  assert.deepEqual(
    points.map((point) => point.t),
    ["20:00", "04:00", "09:21", "09:24", "09:27", "09:30", "15:54", "15:57", "16:00", "17:54", "17:57"],
  );
  // 기준선은 **직전 거래일** 종가(2026-08-06 312.41) — 당일(08-07) 봉이 아니다.
  assert.equal(patch.overlay.intraday?.prevClose, 312.41);
  assert.ok(patch.partialNote?.includes("전 세션"));
  // Session attribution remains unknown; received price/volume still support the average.
  assert.ok(points.some(point=>point.attribution==="unconfirmed"));
  assert.deepEqual(points.map(point=>[point.value,point.volume]),AAPL_3M_BARS.map(bar=>[bar.c,bar.v]));
  assert.equal(patch.overlay.intraday?.vwap,313.42);
});

// 실패가 아니라 사실이다("이 세션엔 체결이 없었다"). 예외로 올리면 훅이 status 만
// 바꾸고 overlay.intraday 는 그대로 둬서 직전 세션 곡선이 새 탭 라벨 아래 남는다.
test("fetchIntraday: 다른 세션 선택값도 관측된 원문을 숨기지 않는다", async () => {
  const preOnly = AAPL_3M_BARS.filter((bar) => bar.session === "premarket");
  installFetch(
    chartRoute({ minute: chartPayload(preOnly), daily: chartPayload(AAPL_DAILY_BARS, { period: "D" }) }),
  );
  const patch = await usDeskLiveAdapter.fetchIntraday!(ctx("INTRA2", "after"));
  assert.equal(patch.overlay.intraday?.points?.length, preOnly.length);
  assert.ok(patch.partialNote?.includes("전 세션"), patch.partialNote);
  assert.deepEqual(patch.overlay.intraday?.points?.map(point=>[point.value,point.volume]),preOnly.map(bar=>[bar.c,bar.v]));
  assert.equal(patch.overlay.intraday?.vwap,312.06);
});

test("fetchIntraday: empty success clears VWAP, baseline and today window", async () => {
  installFetch(chartRoute({minute: chartPayload([]), daily: chartPayload(AAPL_DAILY_BARS, {period:"D"})}));
  const patch = await usDeskLiveAdapter.fetchIntraday!(ctx("INTRAEMPTY", "regular"));
  assert.deepEqual(patch.overlay.intraday, {points:[], vwap:null, prevClose:null, today:null});
});

/* ── 호가: 라벨은 "고른 탭"이 아니라 "이 책의 시각" ─────────────────────── */

function orderbookPayload(hotime: string, axis = "premarket") {
  return {
    market: "us", quote_axis: axis, query_failed: false,
    orderbooks: [
      {
        stock_code: "BOOK1",
        market: "us-nasdaq",
        ask_prices: [313.5, 313.6],
        ask_volumes: [100, 200],
        bid_prices: [313.4, 313.3],
        bid_volumes: [150, 250],
        total_ask_volume: 300,
        total_bid_volume: 400,
        hotime,
        tz: "America/New_York",
        date: "20260807",
        quote_axis: axis, price_date: "2026-08-07", quoted_at: null,
        source: "feed_snapshot", kind: "snapshot", display_only: true, query_failed: false,
        stale_reason: "last_known_snapshot",
        recv_ts: 1786120000000,
        present: true,
      },
    ],
  };
}

// P12/P13 last-known DTO: an explicit original date/axis allows a display-only
// snapshot. Neither receipt time nor the quote clock proves a current live book.
test("fetchOrderbook: receipt-derived date cannot prove a current premarket book", async () => {
  const calls = installFetch(chartRoute({ orderbook: orderbookPayload("053000") }));
  const patch = await usDeskLiveAdapter.fetchOrderbook!(ctx("BOOK1", "pre"));
  assert.equal(patch.overlay.asks?.[0].px, 313.6);
  assert.equal(patch.overlay.bids?.[0].px, 313.4);
  assert.equal(patch.overlay.orderbookMeta?.displayOnly, true);
  assert.equal(patch.overlay.orderbookMeta?.connected, false);
  assert.equal(patch.overlay.orderbookMeta?.priceDate, "2026-08-07");
  assert.equal(patch.overlay.orderbookMeta?.quotedAt, null);
  assert.equal(patch.overlay.orderbookMeta?.source, "feed_snapshot");
  assert.equal(patch.overlay.orderbookMeta?.syncedAt, "2026-08-07 · 시각 없음 ET");
  assert.equal(calls.filter((call) => call.url.includes("realtime/orderbook") && call.url.includes("include_stale=true")).length, 1);
});

test("fetchOrderbook: quote time is not attached as regular book proof", async () => {
  const calls = installFetch(chartRoute({ orderbook: orderbookPayload("103000", "regular") }));
  const patch = await usDeskLiveAdapter.fetchOrderbook!(ctx("BOOK1", "regular"));
  assert.equal(patch.overlay.asks?.[0].px, 313.6);
  assert.equal(patch.overlay.bids?.[0].px, 313.4);
  assert.equal(patch.overlay.orderbookMeta?.displayOnly, true);
  assert.equal(patch.overlay.orderbookMeta?.connected, false);
  assert.equal(patch.overlay.orderbookMeta?.priceDate, "2026-08-07");
  assert.equal(patch.overlay.orderbookMeta?.quotedAt, null);
  assert.equal(patch.overlay.orderbookMeta?.source, "feed_snapshot");
  assert.equal(patch.overlay.orderbookMeta?.syncedAt, "2026-08-07 · 시각 없음 ET");
  assert.equal(calls.filter((call) => call.url.includes("realtime/orderbook") && call.url.includes("include_stale=true")).length, 1);
});

test("fetchOrderbook: missing local time remains explicitly unavailable", async () => {
  const payload = orderbookPayload("");
  payload.orderbooks[0].recv_ts = 0;
  installFetch(chartRoute({ orderbook: payload }));
  const patch = await usDeskLiveAdapter.fetchOrderbook!(ctx("BOOK1", "pre"));
  assert.equal(patch.overlay.asks?.[0].px, 313.6);
  assert.equal(patch.overlay.bids?.[0].px, 313.4);
  assert.equal(patch.overlay.orderbookMeta?.displayOnly, true);
  assert.equal(patch.overlay.orderbookMeta?.connected, false);
  assert.equal(patch.overlay.orderbookMeta?.priceDate, "2026-08-07");
  assert.equal(patch.overlay.orderbookMeta?.quotedAt, null);
  assert.equal(patch.overlay.orderbookMeta?.source, "feed_snapshot");
  assert.equal(patch.overlay.orderbookMeta?.syncedAt, "2026-08-07 · 시각 없음 ET");
});

/* ── 계산 지표 ─────────────────────────────────────────────────────────── */

test("fetchTechnical: 일봉이 30봉 미만이면 지어내지 않고 실패한다", async () => {
  installFetch(chartRoute({ daily: chartPayload(AAPL_DAILY_BARS, { period: "D" }) }));
  await assert.rejects(
    () => usDeskLiveAdapter.fetchTechnical!(ctx("TECH1", "regular", "D")),
    /일봉이 부족/,
  );
});

/* ── 스파크라인 세션 ───────────────────────────────────────────────────── */

test("fetchSparkSeed: 활성 세션 계열을 요청한다", async () => {
  const calls = installFetch(
    chartRoute({
      trends: () => ({
        status: "success",
        data: {
          date: "2026-08-07",
          session: "regular",
          series: [
            {
              symbol: "AAPL",
              points: [
                { timestamp: 1_786_109_400_000, price: 311.55 },
                { timestamp: 1_786_109_580_000, price: 313.35 },
              ],
            },
          ],
        },
      }),
    }),
  );
  const result = await usDeskLiveAdapter.fetchSparkSeed!({
    ...ctx("AAPL", "regular"),
    codes: ["AAPL"],
  });
  const trendCalls = calls.filter((call) => call.url.includes("/api/markets/trends/today"));
  assert.equal(trendCalls.length, 1, "구독 목록 전 종목 1콜(규칙 7)");
  assert.ok(trendCalls[0].url.includes("market=overseas"));
  assert.ok(trendCalls[0].url.includes("session=regular"));
  assert.deepEqual(result.seeds.AAPL?.values, [311.55, 313.35]);
  assert.equal(result.seeds.AAPL?.date, "2026-08-07");
});

// 데스크 탭 id("pre")를 버스 코드("premarket")로 옮겨야 서버 파일과 짝이 맞는다.
test("fetchSparkSeed: 탭 id 를 세션 코드로 옮겨 보낸다", async () => {
  const calls = installFetch(
    chartRoute({
      trends: () => ({
        status: "success",
        data: { date: "2026-08-07", series: [{ symbol: "AAPL", points: [{ timestamp: 1, price: 1 }, { timestamp: 2, price: 2 }] }] },
      }),
    }),
  );
  await usDeskLiveAdapter.fetchSparkSeed!({
    ...ctx("AAPL", "pre"),
    codes: ["AAPL"],
  });
  const trendCalls = calls.filter((call) => call.url.includes("/api/markets/trends/today"));
  assert.ok(trendCalls[0].url.includes("session=premarket"), trendCalls[0].url);
});

// 세션별 파일은 이 배선 배포 뒤 장이 한 번 열려야 생긴다. 그때까지 곡선을 죽이지
// 않되(규칙 14/15), 섞인 계열이라는 사실을 note 로 화면까지 보낸다(규칙 11).
test("fetchSparkSeed: 세션 계열이 비어도 세션 미분리 레거시로 내려가지 않는다", async () => {
  const calls = installFetch(
    chartRoute({
      trends: (url) =>
        url.includes("session=")
          ? { status: "success", data: { date: "2026-08-07", series: [] } }
          : {
              status: "success",
              data: {
                date: "2026-08-07",
                series: [
                  {
                    symbol: "AAPL",
                    points: [
                      { timestamp: 1_786_109_400_000, price: 311.55 },
                      { timestamp: 1_786_109_580_000, price: 313.35 },
                    ],
                  },
                ],
              },
            },
    }),
  );
  const result = await usDeskLiveAdapter.fetchSparkSeed!({
    ...ctx("AAPL", "regular"),
    codes: ["AAPL"],
  });
  const trendCalls = calls.filter((call) => call.url.includes("/api/markets/trends/today"));
  assert.equal(trendCalls.length, 1);
  assert.deepEqual(result.seeds, {});
  assert.equal(result.note, "현재 세션의 가격 흐름을 기다리고 있습니다.");
});

test("fetchSparkSeed: 세션 권위가 없어도 마지막 기록을 조회한다", async () => {
  const calls = installFetch(
    chartRoute({ trends: () => ({ status: "success", data: { date: "2026-08-07", series: [{ symbol: "AAPL", date: "2026-08-07", session: "regular", points: [{timestamp:1786138200000,price:100},{timestamp:1786138230000,price:101}] }] } }) }),
  );
  const result = await usDeskLiveAdapter.fetchSparkSeed!({
    ...ctx("AAPL", ""),
    codes: ["AAPL"],
  });
  const trendCalls = calls.filter((call) => call.url.includes("/api/markets/trends/today"));
  assert.equal(trendCalls.length, 1);
  assert.deepEqual(result.seeds.AAPL.values, [100,101]);
  assert.equal(result.seeds.AAPL.date, "2026-08-07");
  assert.equal(result.seeds.AAPL.session, "regular");
  assert.equal(result.seeds.AAPL.endTs, 1786138230000);
  assert.equal(result.note, undefined);
});

/* ── N15-R3-2 D forming envelope ──────────────────────────────────────── */

function formingBlock(symbol: string, servedAt: number, extra: Record<string, unknown> = {}) {
  return {
    contract: "uc2_session_forming_v1",
    gateway_contract: "uc2_session_forming_v1",
    served_at: servedAt,
    served_at_ms: servedAt * 1_000,
    identity: { schema: 1, symbol, period: "D", trading_date: "2026-08-07", session_code: "regular",
      session_start_ts: servedAt - 600, authority_generation: "c".repeat(64) },
    identity_key: "k1",
    discard_previous: true,
    schema_version: 1,
    as_of: servedAt,
    active_session: "regular",
    session_state: "open",
    trading_date: "2026-08-07",
    next_boundary_ts: servedAt + 3_600,
    attachment: "eligible",
    window_start: servedAt - 600,
    window_end: servedAt + 3_600,
    observed_one_minute_count: null,
    verified_no_trade_count: null,
    required_prefix_count: null,
    evidence_generation: null,
    observed_at: servedAt - 5,
    calendar_generation: "cal",
    slot_generation: "slot",
    diagnostics: null,
    supply: {
      source: "g3204", state: "unknown", reason: null, window_id: null, window_start: null,
      window_end: null, policy_revision: null, evidence_sha256: null,
    },
    forming_bar: { time: 1786060800, open: 312.4, high: 314.2, low: 311.1, close: 313.33, volume: 34437191 },
    state: "forming",
    reason: "provider_unsettled",
    bar_kind: "provider_unsettled",
    price_basis: "official_regular",
    data_as_of: null,
    data_as_of_reason: "provider_data_as_of_unreported",
    valid_until: servedAt + 20,
    retry_at: servedAt + 20,
    ...extra,
  };
}

test("N15-R3-2: D asks for the server F envelope; W/M/Y never do", async () => {
  const calls = installFetch((url) => {
    if (url.includes("/api/markets/watchlists/overseas")) return WATCHLIST_PAYLOAD;
    if (url.includes("/api/markets/overseas/candles/")) {
      const period = new URL(url, "http://x").searchParams.get("period") ?? "D";
      return chartPayload(AAPL_DAILY_BARS, { period });
    }
    return {};
  });
  const daily = await usDeskLiveAdapter.fetchCandles(ctx("FORM1", "regular", "D"));
  for (const timeframe of ["W", "M", "Y"]) {
    const patch = await usDeskLiveAdapter.fetchCandles(ctx("FORM1", "regular", timeframe));
    assert.equal(patch.overlay.sessionFormingBar, null, timeframe);
  }
  const urls = chartCalls(calls).map((call) => new URL(call.url, "http://x"));
  assert.equal(urls.find((u) => u.searchParams.get("period") === "D")?.searchParams.get("forming"), "uc2_v1");
  assert.ok(urls.filter((u) => u.searchParams.get("period") !== "D").every((u) => !u.searchParams.has("forming")));
  // Legacy server (no block): unavailable; never composed from browser authority.
  assert.equal(daily.overlay.sessionFormingBar?.state, "unavailable");
  assert.equal(daily.overlay.sessionFormingBar?.reason, "server_capability_missing");
  assert.equal(daily.overlay.sessionFormingBar?.bar, null);
});

test("N15-R3-2: both frontend caches expire F on the monotonic clock; wall-clock rewind revives nothing", async () => {
  const realNow = Date.now;
  const wall0 = 2_000_000_000_000;
  let wall = wall0;
  let mono = 10_000;
  Date.now = () => wall;
  setSessionFormingClockForTest(() => mono);
  const calls = installFetch(
    chartRoute({
      daily: chartPayload(AAPL_DAILY_BARS, {
        period: "D",
        current_bar_state: "present",
        current_bar_ts: AAPL_DAILY_BARS.at(-1)!.ts,
        cache: { expires_at: Math.floor(wall0 / 1000) + 300, client_ttl_sec: 300 },
        session_forming: formingBlock("FORM2", 2_000_000_000),
      }),
    }),
  );
  try {
    const context = ctx("FORM2", "regular", "D");
    const first = await usDeskLiveAdapter.fetchCandles(context);
    assert.equal(first.overlay.sessionFormingBar?.state, "available");
    assert.equal(first.overlay.sessionFormingBar?.bar?.close, 313.33);
    assert.equal(chartCalls(calls).length, 1);
    mono += 19_000;
    wall += 19_000;
    await usDeskLiveAdapter.fetchCandles(context);
    assert.equal(chartCalls(calls).length, 1, "inside the F lifetime");
    // 25s of monotonic time pass but the wall clock is set back by one hour:
    // the base cache (Date.now) would still hit, the F gate must not.
    mono += 6_000;
    wall = wall0 - 3_600_000 + 25_000;
    const after = await usDeskLiveAdapter.fetchCandles(context);
    assert.equal(chartCalls(calls).length, 2, "expired F purged from both caches");
    assert.equal(after.overlay.sessionFormingBar?.state, "available", "fresh snapshot applied");
  } finally {
    Date.now = realNow;
    setSessionFormingClockForTest();
  }
});

test("N15-R3-2: F that expires in transit arrives stale, not with a new lifetime", async () => {
  let mono = 50_000;
  setSessionFormingClockForTest(() => mono);
  installFetch((url) => {
    if (url.includes("/api/markets/watchlists/overseas")) return WATCHLIST_PAYLOAD;
    if (url.includes("/api/markets/overseas/candles/")) {
      mono += 3_000; // gateway->browser transit / slow body: 3s
      return chartPayload(AAPL_DAILY_BARS, {
        period: "D",
        session_forming: formingBlock("FORM4", 2_000_000_000, { valid_until: 2_000_000_002 }),
      });
    }
    return {};
  });
  try {
    const patch = await usDeskLiveAdapter.fetchCandles(ctx("FORM4", "regular", "D"));
    assert.equal(patch.overlay.sessionFormingBar?.bar, null);
    assert.equal(patch.overlay.sessionFormingBar?.state, "stale");
    assert.equal(patch.overlay.sessionFormingBar?.reason, "authority_expired");
  } finally {
    setSessionFormingClockForTest();
  }
});

test("N15-R3-2: identity-less server error discards the previous F", async () => {
  installFetch(
    chartRoute({
      daily: chartPayload(AAPL_DAILY_BARS, {
        period: "D",
        session_forming: formingBlock("FORM3", 2_000_000_000, {
          identity: null, identity_key: null, forming_bar: null, state: "unavailable", reason: "calendar_unknown",
        }),
      }),
    }),
  );
  const patch = await usDeskLiveAdapter.fetchCandles(ctx("FORM3", "regular", "D"));
  const f = patch.overlay.sessionFormingBar;
  assert.equal(f?.bar, null);
  assert.equal(f?.identityKey, null);
  assert.equal(f?.reason, "calendar_unknown");
});

/* ── N15-R3-5 D today cell: indicator and strategy input exclusion ─────── */

test("N15-R3-5: an own-feed F reaches the display only; candles and indicators stay the official rows", async () => {
  const nextLabel = 1786147200; // 2026-08-08, after the last official row (08-07)
  const block = formingBlock("FORM5", 2_000_000_000, {
    identity: { schema: 1, symbol: "FORM5", period: "D", trading_date: "2026-08-08", session_code: "daytime",
      session_start_ts: 1_999_999_400, authority_generation: "c".repeat(64) },
    active_session: "daytime",
    trading_date: "2026-08-08",
    forming_bar: { time: nextLabel, open: 320, high: 330, low: 318, close: 329, volume: 999 },
    bar_kind: "own_feed_aggregate",
    reason: "verified_prefix",
    price_basis: "raw",
    observed_one_minute_count: 2,
    verified_no_trade_count: 0,
    required_prefix_count: 2,
    evidence_generation: "e".repeat(64),
    data_as_of: 2_000_000_000,
    data_as_of_reason: null,
  });
  installFetch(
    chartRoute({
      daily: chartPayload(AAPL_DAILY_BARS, {
        period: "D",
        current_bar_state: "not_expected",
        current_bar_ts: null,
        session_forming: block,
      }),
    }),
  );
  const patch = await usDeskLiveAdapter.fetchCandles(ctx("FORM5", "daytime", "D"));
  const candles = patch.overlay.candles ?? [];
  const f = patch.overlay.sessionFormingBar;
  assert.equal(f?.state, "available");
  assert.equal(f?.kind, "own_feed_aggregate");
  assert.equal(f?.bar?.time, nextLabel);
  // The official D rows only: the F is not a candle, so it is not an MA/RSI,
  // strategy, backtest or watch-bot input either.
  assert.equal(candles.length, AAPL_DAILY_BARS.length);
  assert.ok(candles.every((row) => row.time !== nextLabel));
  assert.deepEqual(patch.overlay.indicators, buildDeskIndicators(candles));
  for (const series of Object.values(patch.overlay.indicators ?? {})) {
    assert.equal((series as unknown[]).length, candles.length);
  }
  // The same overlay renders the F as the display slot after those rows.
  const render = deskFormingRender({
    rows: candles, forming: f, timeframe: "D", theme: "dark", market: "us", indicators: patch.overlay.indicators,
  });
  assert.equal(render.slot.status, "appended");
  assert.equal(render.candles.at(-1)?.close, 329);
  assert.equal(render.indicatorRows, candles);
});


test("F3 N4: unlisted WMT uses master for chart and order; unknown exchange stays unresolved", async () => {
  const original = globalThis.fetch;
  const calls: string[] = [];
  let resolved = true;
  clearSharedExecutionReads();
  globalThis.fetch = (async input => {
    const url = String(input); calls.push(url);
    const body = url.includes("/symbols/overseas/search") ? { items: resolved ? [{ symbol: "WMT", exchange: "NAS" }] : [] }
      : url.includes("/watchlists/overseas") ? WATCHLIST_PAYLOAD
      : url.includes("/candles/") ? chartPayload(AAPL_3M_BARS, { symbol: "WMT" }) : {};
    return new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  try {
    const context = ctx("WMT", "regular", "3m");
    const quote = await usDeskLiveAdapter.fetchQuote(context);
    const wmt = quote.overlay.watchlist?.find(row => row.code === "WMT");
    assert.equal(wmt?.exchange, "NAS"); assert.equal(wmt?.orderExchange, "NAS");
    const chart = await usDeskLiveAdapter.fetchCandles(context);
    assert.ok(chart.overlay.candles?.length);
    assert.ok(calls.some(url => url.includes("/candles/WMT") && url.includes("exchange=NAS")));
    clearSharedExecutionReads(); resolved = false;
    const missing = await usDeskLiveAdapter.fetchQuote(context);
    assert.equal(missing.overlay.watchlist?.find(row => row.code === "WMT")?.orderExchange, "");
    const before = calls.filter(url => url.includes("/candles/")).length;
    await assert.rejects(usDeskLiveAdapter.fetchCandles(context), /거래소 확인 필요/);
    assert.equal(calls.filter(url => url.includes("/candles/")).length, before);
  } finally { globalThis.fetch = original; clearSharedExecutionReads(); }
});

test("period candles return without index reads; RS failure stays in the common follow-up", async () => {
  const calls = installFetch(chartRoute({daily: chartPayload(AAPL_DAILY_BARS, {period: "D"})}));
  const context = ctx("AAPL", "regular", "D");
  const primary = await usDeskLiveAdapter.fetchCandles(context);
  assert.equal(primary.overlay.candles?.length, 3);
  assert.deepEqual(primary.overlay.rsSeries, []);
  assert.equal(calls.some(c => c.url.includes("index-series")), false);
  const { loadDeskRelativeStrength, mergeDeskRelativeStrength } = await import("./relative-strength-source");
  const patch = await loadDeskRelativeStrength(usDeskLiveAdapter.fetchRelativeStrength!, context,
    primary.overlay.candles!, 1000, () => true);
  assert.equal(patch?.rsNote, "지수 조회 실패");
  assert.equal(mergeDeskRelativeStrength(primary.overlay, patch).candles, primary.overlay.candles);
  assert.ok(calls.some(c => c.url.includes("index-series")));
});

test("D519: usDeskLiveAdapter.fetchOrders queries account-wide pending and history without symbol/exchange lock", async () => {
  const original = globalThis.fetch;
  clearSharedExecutionReads();
  const calls = installFetch((url) => {
    if (url.includes("/api/overseas-stock/account/inquire-nccs")) {
      return {
        rt_cd: "0",
        output: [{
          ord_dt: "20261210", odno: "p1", pdno: "MSFT", sll_buy_dvsn_cd: "02", sll_buy_dvsn_cd_name: "매수",
          ovrs_excg_cd: "NASD", ft_ord_qty: "5", ft_ccld_qty: "0", nccs_qty: "5", ft_ord_unpr3: "420.5", ord_tmd: "100100",
        }],
      };
    }
    if (url.includes("/api/overseas-stock/account/inquire-ccnl")) {
      return {
        rt_cd: "0",
        output: [{
          ord_dt: "20261210", odno: "h1", pdno: "AAPL", sll_buy_dvsn_cd: "01", sll_buy_dvsn_cd_name: "매도",
          ovrs_excg_cd: "NASD", ft_ord_qty: "2", ft_ccld_qty: "2", nccs_qty: "0", ft_ord_unpr3: "230.0", ord_tmd: "093500",
        }],
      };
    }
    return {};
  });
  try {
    // Unknown symbol without watchlist exchange must still fetch account-wide orders.
    const patch = await usDeskLiveAdapter.fetchOrders!({ code: "UNLISTED_X", session: "regular", timeframe: "3m" });
    const nccs = calls.find((c) => c.url.includes("/inquire-nccs"));
    const ccnl = calls.find((c) => c.url.includes("/inquire-ccnl"));
    assert.ok(nccs && ccnl);
    const nccsParams = new URL(nccs.url, "http://fixture").searchParams;
    const ccnlParams = new URL(ccnl.url, "http://fixture").searchParams;
    assert.equal(nccsParams.get("OVRS_EXCG_CD"), "%");
    assert.equal(ccnlParams.get("PDNO"), "");
    assert.equal(ccnlParams.get("OVRS_EXCG_CD"), "%");
    assert.equal(patch.partialNote, "");
    assert.deepEqual(patch.overlay.orders?.map((o) => [o.orderNo, o.code]), [["p1", "MSFT"], ["h1", "AAPL"]]);
  } finally {
    globalThis.fetch = original;
    clearSharedExecutionReads();
  }
});

test("S4b: finality provisional 은 provisional 로 매핑되고 지난 봉에 unsettled 를 세우지 않는다", () => {
  const bar = (startTs: number, finality: "provisional" | "final") => ({
    startTs, endTs: startTs + 86_400,
    localDate: "20261207", localTime: "", localTimeEnd: "",
    tradingDate: "2026-12-07", serverSession: "",
    open: 100, high: 101, low: 99, close: 100, volume: 10, amount: 1000,
    origin: "", finality, captureCoverage: "complete" as const,
  });
  const candles = toDeskCandles([bar(100, "provisional"), bar(200, "final")] as never, 200);
  assert.equal(candles[0].provisional, true);
  assert.equal(candles[0].unsettled, undefined);
  assert.equal(candles[0].finality, "provisional");
  assert.equal(candles[1].provisional, undefined);
  assert.equal(candles[1].unsettled, true, "현재 진행 중 봉만 unsettled 다");
});
