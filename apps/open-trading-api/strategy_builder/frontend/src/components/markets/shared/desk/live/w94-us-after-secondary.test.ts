import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { decodeLastKnownPrices, type LastKnownPriceQuote, type LastKnownPricesResponse } from "@/lib/api/market";
import { US_PRESENTATION } from "../presentation";
import type { DeskLiveOverlay, DeskLiveQuoteFrame, DeskLiveQuoteSnapshot } from "./types";
import { formatSecondaryQuoteLabel, chartQuoteObservation, chooseDisplayedQuote } from "./quote-display-time";
import { mergeSecondaryObservation, withMergedSecondaryObservation } from "./quote-observation";
import { toLastKnownQuoteSnapshot } from "./stream";
import { applyDisplayQuoteBootstrap, createQuoteOnlyStore, quoteSourceLabel, type QuoteAxisContext } from "./useQuoteOnlyStream";

const QUOTED = "2026-12-05T00:59:58Z"; // 2026-12-04 19:59:58 ET (EST)
const CONTEXT: QuoteAxisContext = { axis: "regular", state: "closed", tradingDate: "2026-12-04" };
const KEY = "us:regular:closed:2026-12-04:AAPL,NVDA,MSFT";
const price = US_PRESENTATION.price;

function quote(overrides: Partial<LastKnownPriceQuote> = {}): LastKnownPriceQuote {
  return {
    kind: "snapshot", market: "us", symbol: "AAPL", quote_axis: "regular",
    price: 345.87, source: "daily_close", price_date: "2026-12-04", quoted_at: null,
    observed_at: "2026-12-05T01:00:00Z", stale_reason: "official_daily_close", durable_at: null,
    requested_axis: "regular", requested_axis_open: false, requested_axis_date: "2026-12-04",
    ...overrides,
  };
}

function observed(overrides: Partial<LastKnownPriceQuote> = {}): LastKnownPriceQuote {
  return quote({
    symbol: "AAPL",
    secondary_observation: { session: "after", price: 243.12, price_date: "2026-12-04", quoted_at: QUOTED, source: "feed_snapshot", status: "observed" },
    ...overrides,
  });
}

function response(quotes: LastKnownPriceQuote[], storedOnly = false): LastKnownPricesResponse {
  return {
    source: "ls-last-known", market: "us", quote_axis: "regular", quotes,
    ...(storedOnly ? { stored_only: true as const } : {}),
  };
}

test("W94 decoder accepts observed/absent/stale companions and rejects broken ones", () => {
  const decoded = decodeLastKnownPrices({
    source: "ls-last-known", market: "us", quote_axis: "regular",
    quotes: [
      observed(),
      quote({ symbol: "NVDA", secondary_observation: { session: "after", price: null, quoted_at: null, status: "absent" } }),
      quote({ symbol: "MSFT", secondary_observation: { session: "after", price: null, quoted_at: null, price_date: "2026-12-03", status: "stale" } }),
    ],
  });
  assert.equal(decoded.quotes[0].secondary_observation?.status, "observed");
  assert.equal(decoded.quotes[1].secondary_observation?.status, "absent");
  assert.equal(decoded.quotes[2].secondary_observation?.status, "stale");
  // 국장·열린 세션처럼 필드가 없으면 그대로 없다(기존 계약 보존).
  assert.equal(decodeLastKnownPrices(response([quote()])).quotes[0].secondary_observation, undefined);

  const broken: unknown[] = [
    { session: "after", price: 243.12, price_date: "2026-12-04", quoted_at: null, status: "observed" },
    { session: "after", price: null, price_date: "2026-12-04", quoted_at: QUOTED, status: "observed" },
    { session: "after", price: 243.12, price_date: "2026-12-04", quoted_at: "not-a-time", status: "observed" },
    { session: "after", price: 243.12, price_date: "2026-13-40", quoted_at: QUOTED, status: "observed" },
    { session: "closed", price: 243.12, price_date: "2026-12-04", quoted_at: QUOTED, status: "observed" },
    { session: "after", price: 243.12, quoted_at: QUOTED, status: "stale" },
    { session: "after", price: null, quoted_at: null, status: "unknown" },
    { session: "after", price: null, quoted_at: null, status: "observed" },
  ];
  for (const secondary_observation of broken) {
    assert.throws(() => decodeLastKnownPrices(response([quote({ secondary_observation: secondary_observation as never })])), /11필드/);
  }
});

test("W94 label formats MM-DD HH:MM:SS in the market zone and never invents a value", () => {
  const est = { session: "after" as const, price: 243.12, priceDate: "2026-12-04", quotedAt: Date.parse(QUOTED), source: "feed_snapshot", status: "observed" as const };
  assert.equal(formatSecondaryQuoteLabel(est, "us", price), "애프터 마지막 243.12 · 12-04 19:59:58 ET");
  // EDT (여름)도 같은 규칙으로 ET 벽시계를 낸다.
  const edt = { ...est, quotedAt: Date.parse("2026-07-16T00:59:58Z") };
  assert.equal(formatSecondaryQuoteLabel(edt, "us", price), "애프터 마지막 243.12 · 07-15 20:59:58 ET");
  assert.equal(formatSecondaryQuoteLabel({ ...est, status: "absent", price: null, quotedAt: null }, "us", price), "애프터 마지막 · -");
  assert.equal(formatSecondaryQuoteLabel({ ...est, status: "stale", price: null, quotedAt: null }, "us", price), "애프터 마지막 · -");
  assert.equal(formatSecondaryQuoteLabel({ ...est, quotedAt: null }, "us", price), "애프터 마지막 · -");
  assert.equal(formatSecondaryQuoteLabel({ ...est, price: 0 }, "us", price), "애프터 마지막 · -");
  assert.equal(formatSecondaryQuoteLabel(null, "us", price), null);
  // 국장 공용 포맷터도 같은 함수다(시장 전용 복제 없음).
  assert.equal(formatSecondaryQuoteLabel({ ...est, session: "regular", quotedAt: Date.parse("2026-12-04T10:59:58Z") }, "kr", (v) => `${Math.round(v).toLocaleString("ko-KR")}원`), "정규장 마지막 243원 · 12-04 19:59:58 KST");

  // 호스트 타임존과 무관: TZ 를 바꿔도 시장 존 포맷은 같다.
  const previous = process.env.TZ;
  try {
    process.env.TZ = "Pacific/Kiritimati";
    assert.equal(formatSecondaryQuoteLabel(est, "us", price), "애프터 마지막 243.12 · 12-04 19:59:58 ET");
  } finally {
    if (previous === undefined) delete process.env.TZ;
    else process.env.TZ = previous;
  }
});

function snap(overrides: Partial<DeskLiveQuoteSnapshot> = {}): DeskLiveQuoteSnapshot {
  return {
    kind: "snapshot", code: "AAPL", price: 345.87, change: -0.28, changeRate: null, strength: null,
    tradeTime: "", ts: 0, axis: "regular", tradingDate: "2026-12-04", source: "daily_close",
    priceDate: "2026-12-04", quotedAt: null, observedAt: null, staleReason: "official_daily_close", durableAt: null,
    secondaryObservation: { session: "after", price: 243.12, priceDate: "2026-12-04", quotedAt: Date.parse(QUOTED), source: "feed_snapshot", status: "observed" },
    ...overrides,
  };
}

test("W94 stream snapshot mapping keeps the companion and merge never regresses", () => {
  const mapped = toLastKnownQuoteSnapshot(observed(), "us");
  assert.deepEqual(mapped?.secondaryObservation, snap().secondaryObservation);
  assert.equal(toLastKnownQuoteSnapshot(quote(), "us")?.secondaryObservation, undefined);

  const observedSnap = snap();
  const absent = snap({ secondaryObservation: { session: "after", price: null, priceDate: "2026-12-04", quotedAt: null, status: "absent" } });
  const newer = snap({ secondaryObservation: { session: "after", price: 244.5, priceDate: "2026-12-04", quotedAt: Date.parse("2026-12-05T01:10:00Z"), source: "ls-redis", status: "observed" } });
  const older = snap({ secondaryObservation: { session: "after", price: 240, priceDate: "2026-12-04", quotedAt: Date.parse("2026-12-05T00:30:00Z"), source: "feed_snapshot", status: "observed" } });
  const nextDay = snap({ priceDate: "2026-12-05", secondaryObservation: { session: "after", price: null, priceDate: "2026-12-05", quotedAt: null, status: "absent" } });

  // 일시적 absent 는 관측을 지우지 않지만 화면 판정 근거인 stale 은 채택한다.
  assert.equal(mergeSecondaryObservation(observedSnap, absent), observedSnap.secondaryObservation);
  assert.equal(mergeSecondaryObservation(observedSnap, snap({ secondaryObservation: { ...absent.secondaryObservation!, status: "stale" } }))?.status, "stale");
  // 역행 금지, 같은 시각은 최신 쪽 유지.
  assert.equal(mergeSecondaryObservation(observedSnap, older), observedSnap.secondaryObservation);
  assert.equal(mergeSecondaryObservation(observedSnap, newer), newer.secondaryObservation);
  assert.equal(mergeSecondaryObservation(observedSnap, snap({ secondaryObservation: observedSnap.secondaryObservation })), observedSnap.secondaryObservation);
  // absent/stale 에서 observed 로는 즉시 갱신.
  assert.equal(mergeSecondaryObservation(absent, observedSnap), observedSnap.secondaryObservation);
  // 새 거래일은 새 상태를 채택하고, 이전 거래일은 역행하지 않는다.
  assert.equal(mergeSecondaryObservation(observedSnap, nextDay), nextDay.secondaryObservation);
  assert.equal(mergeSecondaryObservation(nextDay, observedSnap), nextDay.secondaryObservation);
  // 같은 날·같은 출처의 종가가 관측 필드 없이 다시 오면 보존한다(폴/차트 덮개).
  const plain = snap({ secondaryObservation: undefined });
  assert.equal(mergeSecondaryObservation(observedSnap, plain), observedSnap.secondaryObservation);
  assert.equal(mergeSecondaryObservation(observedSnap, snap({ secondaryObservation: undefined, priceDate: "2026-12-05" })), undefined);
  assert.equal(mergeSecondaryObservation(observedSnap, snap({ secondaryObservation: undefined, source: "daily_observation" })), undefined);
  // 실시간 체결은 보조 관측을 싣지 않는다.
  assert.equal(mergeSecondaryObservation(observedSnap, snap({ kind: "live_tick", secondaryObservation: observedSnap.secondaryObservation })), undefined);
  assert.equal(withMergedSecondaryObservation(plain, observedSnap).secondaryObservation, observedSnap.secondaryObservation);
  assert.equal(withMergedSecondaryObservation(observedSnap, observedSnap), observedSnap, "변화가 없으면 참조를 유지한다");
});

test("W94 interest row text is stable across stored_only, full, 30s polls and chart overwrite", () => {
  const store = createQuoteOnlyStore();
  store.reset(KEY, 30_000);
  const rows = [
    observed(),
    quote({ symbol: "NVDA", secondary_observation: { session: "after", price: null, quoted_at: null, status: "absent" } }),
    quote({ symbol: "MSFT", secondary_observation: { session: "after", price: null, quoted_at: null, price_date: "2026-12-03", status: "stale" } }),
  ];
  const rowText = () => {
    const display = store.getSnapshot().displayByCode ?? {};
    return ["AAPL", "NVDA", "MSFT"].map((code) => {
      const value = display[code];
      return `${quoteSourceLabel(value, "us", "regular")} || ${formatSecondaryQuoteLabel(value?.secondaryObservation, "us", price) ?? ""}`;
    });
  };
  const timeline: string[][] = [];
  applyDisplayQuoteBootstrap(store, response(rows, true), "us", CONTEXT, KEY);
  timeline.push(rowText());
  applyDisplayQuoteBootstrap(store, response(rows), "us", CONTEXT, KEY);
  timeline.push(rowText());
  for (let poll = 0; poll < 3; poll += 1) {
    applyDisplayQuoteBootstrap(store, response(rows), "us", CONTEXT, KEY);
    timeline.push(rowText());
  }
  // polledWatchlist 갱신: 종가가 같은 값으로 다시 와도 관측 줄은 그대로다.
  for (const code of ["AAPL", "NVDA", "MSFT"]) {
    const live = store.getSnapshot().displayByCode?.[code];
    const chosen = chooseDisplayedQuote(live, undefined, "us", "regular", 30_000, null, Date.now(), { state: "closed", trading_date: "2026-12-04" } as never);
    assert.equal(chosen?.secondaryObservation, live?.secondaryObservation);
  }
  timeline.push(rowText());
  // chartQuoteObservation 갱신: 같은 날짜의 차트 종가가 덮어도 관측 줄은 유지된다.
  const overlay = {
    officialCandles: [{ time: Date.parse("2026-12-04T21:00:00Z") / 1000, close: 345.87, volume: 10, marketSession: "regular", tradingDate: "2026-12-04" }],
    candleAuthority: { state: "present", currentBarTs: null, stateAsOf: "2026-12-05T01:00:00Z", liveLegOutcome: "ok", providerErrorClass: "" },
    candleAxis: "regular",
  } as unknown as DeskLiveOverlay;
  for (const code of ["AAPL", "NVDA", "MSFT"]) {
    const live = store.getSnapshot().displayByCode?.[code];
    const chart = chartQuoteObservation(overlay, "D", code, "regular", live, "us");
    const chosen = chooseDisplayedQuote(live, undefined, "us", "regular", 30_000, chart, Date.now(), { state: "closed", trading_date: "2026-12-04" } as never);
    assert.equal(chosen?.secondaryObservation, live?.secondaryObservation);
  }
  timeline.push(rowText());

  assert.equal(timeline.length, 7);
  for (const step of timeline) assert.deepEqual(step, timeline[0]);
  assert.equal(timeline[0][0], "정규장 종가 · 2026-12-04 || 애프터 마지막 243.12 · 12-04 19:59:58 ET");
  assert.equal(timeline[0][1], "정규장 종가 · 2026-12-04 || 애프터 마지막 · -");
  assert.equal(timeline[0][2], "정규장 종가 · 2026-12-04 || 애프터 마지막 · -");

  // 열린 장 live_tick: 현재가는 실시간으로 전환되고 보조 줄은 사라진다.
  const frame: DeskLiveQuoteFrame = {
    code: "AAPL", price: 346.5, change: 0.63, changeRate: 0.18, tradeVolume: 5, accVolume: 100,
    open: 345, high: 347, low: 344, strength: null, tradeTime: "21:10:00", ts: Date.now(), axis: "regular",
    tradeTs: Math.floor(Date.parse("2026-12-05T01:10:00Z") / 1000), tradingDate: "2026-12-04", priceBasis: null,
  };
  store.apply([frame], "regular", "open", Date.now());
  const live = store.getSnapshot().displayByCode?.AAPL;
  assert.equal(live?.price, 346.5);
  assert.equal(live?.kind, "snapshot");
  assert.equal(live?.secondaryObservation, undefined);
  assert.match(quoteSourceLabel(live, "us", "regular") ?? "", /^마지막 체결/);
  assert.equal(formatSecondaryQuoteLabel(live?.secondaryObservation, "us", price), null);
});

test("W94 r2 동일 응답 재적용은 store emit(리렌더)을 만들지 않는다", () => {
  const store = createQuoteOnlyStore();
  store.reset(KEY, 30_000);
  const fresh = () => response([
    observed(),
    quote({ symbol: "NVDA", secondary_observation: { session: "after", price: null, quoted_at: null, status: "absent" } }),
    quote({ symbol: "MSFT", secondary_observation: { session: "after", price: null, quoted_at: null, price_date: "2026-12-03", status: "stale" } }),
  ]);
  applyDisplayQuoteBootstrap(store, fresh(), "us", CONTEXT, KEY);
  let emits = 0;
  const unsubscribe = store.subscribe(() => { emits += 1; });
  const before = store.getSnapshot();
  for (let poll = 0; poll < 5; poll += 1) applyDisplayQuoteBootstrap(store, fresh(), "us", CONTEXT, KEY);
  unsubscribe();
  assert.equal(emits, 0, "같은 값의 30초 폴은 store 를 다시 발행하면 안 된다");
  assert.equal(store.getSnapshot(), before, "스냅샷 참조도 그대로여야 한다");
});

test("W94 r2 지연된 과거 종가는 최신 실시간 값에 보조 관측을 붙이지 않는다", () => {
  const store = createQuoteOnlyStore();
  store.reset(KEY, 30_000);
  const frame: DeskLiveQuoteFrame = {
    code: "AAPL", price: 350.2, change: 1.2, changeRate: 0.34, tradeVolume: 3, accVolume: 50,
    open: 349, high: 351, low: 348, strength: null, tradeTime: "10:05:00", ts: Date.now(), axis: "regular",
    tradeTs: Math.floor(Date.parse("2026-12-07T15:05:00Z") / 1000), tradingDate: "2026-12-07", priceBasis: null,
  };
  store.apply([frame], "regular", "open", Date.now());
  assert.equal(store.getSnapshot().displayByCode?.AAPL?.price, 350.2);

  // 2026-12-04 종가(+애프터 관측)가 늦게 도착해도 2026-12-07 실시간 값을 덮지 않는다.
  const delayed = toLastKnownQuoteSnapshot(observed(), "us");
  assert.ok(delayed?.secondaryObservation);
  store.applySnapshots([delayed!], "regular", "open", KEY);
  const display = store.getSnapshot().displayByCode?.AAPL;
  const latest = store.getSnapshot().byCode.AAPL;
  assert.equal(display?.price, 350.2);
  assert.equal(display?.source, "ls_sse");
  assert.equal(display?.secondaryObservation, undefined, "실시간 값에 과거 보조 관측이 붙으면 안 된다");
  assert.equal(latest?.price, 350.2);
  assert.equal(latest?.secondaryObservation, undefined);
});
