import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import type { OverseasDeskChart } from "@/lib/api/overseas-market";
import { getOverseasLsChart } from "@/lib/api/overseas-market";
import type { DeskCandle } from "./types";
import { planDeskAllSessionTick } from "./live/chart-bar";
import { toDeskCandles } from "./live/us";
import type { DeskLiveTick } from "./live/types";

const hash = (letter: string) => letter.repeat(64);

function chart(): OverseasDeskChart {
  return {
    schemaVersion: 1,
    state: "available",
    reason: "verified_prefix",
    symbol: "AAPL",
    exchange: "NAS",
    period: "1m",
    requestGeneration: hash("a"),
    contentGeneration: hash("b"),
    asOf: 130,
    validUntil: 150,
    retryAt: null,
    authority: {
      schema_version: 1,
      market: "us",
      exchange: "NAS",
      state: "open",
      reason: "active_session",
      as_of: 130,
      valid_until: 150,
      active_session: "regular",
      trading_date: "2026-09-04",
      session_start_ts: 100,
      calendar_state: "confirmed_open",
      basis: "confirmed",
      slot_generation: hash("c"),
      calendar_generation: hash("d"),
      authority_generation: hash("e"),
    },
    dispatch: "own",
    generations: {
      calendar: hash("d"),
      slot: hash("c"),
      source: "source-1",
      evidence: "evidence-1",
      policy: null,
    },
    rows: [{
      ts: 100,
      tsEnd: 160,
      tradingDate: "2026-09-04",
      marketSession: "regular",
      attribution: "confirmed",
      kind: "own_minute",
      state: "forming",
      reason: "verified_prefix",
      priceBasis: "official_regular",
      open: 100,
      high: 101,
      low: 99,
      close: 100,
      volume: 10,
      dataAsOf: 130,
      requiredCount: 1,
      verifiedTradeCount: 1,
      verifiedNoTradeCount: 0,
      sourceGeneration: "source-1",
      evidenceGeneration: "evidence-1",
      origin: "fixture",
    }],
    range: {
      fromTs: 100,
      toTs: 200,
      observedToTs: 130,
      tradingDates: ["2026-09-04"],
    },
    windows: [{
      tradingDate: "2026-09-04",
      session: "regular",
      sessionStartTs: 100,
      endTs: 200,
      calendarGeneration: hash("d"),
      slotGeneration: hash("c"),
    }],
    observedRows: [],
    confirmedSessionCounts: { regular: 1 },
    unconfirmedCount: 0,
    forming: {
      rowIndex: 0,
      ts: 100,
      tsEnd: 160,
      tradingDate: "2026-09-04",
      session: "regular",
      sessionStartTs: 100,
      priceBasis: "official_regular",
      requestGeneration: hash("a"),
      contentGeneration: hash("b"),
      calendarGeneration: hash("d"),
      slotGeneration: hash("c"),
      sourceGeneration: "source-1",
      evidenceGeneration: "evidence-1",
      dataAsOf: 130,
      validUntil: 150,
    },
  };
}

const row: DeskCandle = {
  time: 100,
  open: 100,
  high: 101,
  low: 99,
  close: 100,
  volume: 10,
  finality: "forming",
  marketSession: "regular",
  attribution: "confirmed",
  evidenceState: "forming",
};

const tick: DeskLiveTick = {
  code: "AAPL",
  price: 102,
  batchHigh: 103,
  batchLow: 98,
  tradeVolume: 3,
  accVolume: 13,
  open: 100,
  ts: 999_999,
  axis: "regular",
  tradeTs: 130,
  priceBasis: "official_regular",
  requestGeneration: hash("a"),
};

test("N15-B chart tick needs the exact server forming binding", () => {
  assert.deepEqual(planDeskAllSessionTick(chart(), [row], "AAPL", "1m", tick), {
    kind: "update",
    rowIndex: 0,
    tradeTs: 130,
  });
});

test("N15-B never substitutes receipt time or crosses generation, basis, axis, interval, or finality", () => {
  const fixture = chart();
  const rejected: DeskLiveTick[] = [
    { ...tick, tradeTs: null },
    { ...tick, tradeTs: 160 },
    { ...tick, axis: "after" },
    { ...tick, priceBasis: "unknown" },
    { ...tick, requestGeneration: hash("f") },
  ];
  for (const candidate of rejected) {
    assert.deepEqual(planDeskAllSessionTick(fixture, [row], "AAPL", "1m", candidate), { kind: "drop" });
  }
  assert.deepEqual(
    planDeskAllSessionTick(fixture, [{ ...row, finality: "final" }], "AAPL", "1m", tick),
    { kind: "drop" },
  );
  assert.deepEqual(planDeskAllSessionTick(fixture, [row], "MSFT", "1m", tick), { kind: "drop" });
});

test("N15-B additive unavailable context preserves the original raw observation", async () => {
  const originalFetch = globalThis.fetch;
  const raw = {
    ts: 100,
    ts_end: 160,
    local_date: "20260904",
    local_time: "100000",
    local_time_end: "100100",
    trading_date: "2026-09-04",
    session: "regular",
    o: 100,
    h: 101,
    l: 99,
    c: 100.5,
    v: 10,
    amount: 1005,
    origin: "fixture",
  };
  globalThis.fetch = (async () => new Response(JSON.stringify({
    symbol: "N15FIX",
    exchange: "NAS",
    exchcd: "82",
    period: "3m",
    timezone: "America/New_York",
    bar_labeling: "interval_start",
    candles: [raw],
    current_bar_state: "not_expected",
    current_bar_ts: null,
    expected_bucket: "2026-09-04",
    state_as_of: "2026-09-04T14:00:00Z",
    retry_at: "2026-09-04T14:01:00Z",
    desk_chart: {
      schema_version: 1,
      view: "desk_all_sessions_v1",
      state: "unavailable",
      reason: "evidence_unavailable",
      request: {
        symbol: "N15FIX",
        exchange: "NAS",
        period: "3m",
        days: 1,
        to: null,
        limit: 3000,
        include_today: true,
        session: "all",
        view: "desk_all_sessions_v1",
      },
      request_generation: hash("a"),
      content_generation: null,
      as_of: 100,
      valid_until: null,
      retry_at: 120,
      authority: {
        schema_version: 1,
        market: "us",
        exchange: "NAS",
        state: "unknown",
        reason: "calendar_unverified",
        as_of: 100,
        valid_until: 120,
        active_session: null,
        trading_date: null,
        session_start_ts: null,
        calendar_state: "unverified",
        basis: "unverified",
        slot_generation: hash("c"),
        calendar_generation: null,
        authority_generation: null,
      },
      windows: null,
      range: null,
      dispatch: "own",
      generations: {
        calendar: null,
        slot: null,
        source: null,
        evidence: null,
        policy: null,
      },
      rows: [{
        ts: 100,
        ts_end: 160,
        trading_date: "2026-09-04",
        market_session: null,
        attribution: "unconfirmed",
        kind: "own_minute",
        state: "unavailable",
        reason: "attribution_unconfirmed",
        price_basis: null,
        o: null,
        h: null,
        l: null,
        c: null,
        v: null,
        data_as_of: null,
        required_count: null,
        verified_trade_count: null,
        verified_no_trade_count: null,
        source_generation: null,
        evidence_generation: null,
        origin: "fixture",
      }],
      observed_rows: [{
        base_index: 0,
        row_content_generation: hash("d"),
        ts: 100,
        ts_end: 160,
        market_session: null,
        attribution: "unconfirmed",
        reason: "attribution_unconfirmed",
        native_verified: false,
        price_basis: null,
      }],
      forming: null,
      confirmed_session_counts: {},
      unconfirmed_count: 1,
    },
  }), { status: 200, headers: { "content-type": "application/json" } })) as typeof fetch;
  try {
    const series = await getOverseasLsChart({
      symbol: "N15FIX",
      exchange: "NAS",
      period: "3m",
      days: 1,
      limit: 3000,
      includeToday: true,
      view: "desk_all_sessions_v1",
    });
    assert.equal(series.bars[0].close, 100.5);
    assert.equal(series.deskChart?.state, "unavailable");
    assert.equal(series.deskChart?.contentGeneration, null);
    assert.equal(series.deskChart?.observedRows[0].attribution, "unconfirmed");
    assert.equal(series.deskChart?.rows[0].open, null);
  } finally {
    globalThis.fetch = originalFetch;
  }
});

test("N15-B receipt projection is joined by timestamp and can append a server-only forming bucket", () => {
  const fixture = chart();
  fixture.rows[0].receiptAtoms = [{
    ts: 100,
    ownerId: "owner-a",
    flushSeq: 7,
    origin: "observed",
    state: "receipt_backed",
  }];
  fixture.rows.push({
    ...fixture.rows[0],
    ts: 160,
    tsEnd: 220,
    open: 102,
    high: 104,
    low: 101,
    close: 103,
    volume: 12,
    receiptAtoms: [{
      ts: 160,
      ownerId: "owner-a",
      flushSeq: 8,
      origin: "observed",
      state: "receipt_backed",
    }],
  });
  const candles = toDeskCandles([{
    startTs: 100,
    endTs: 160,
    localDate: "20260904",
    localTime: "093000",
    localTimeEnd: "093100",
    tradingDate: "2026-09-04",
    serverSession: "regular",
    open: 1,
    high: 2,
    low: 0.5,
    close: 1.5,
    volume: 1,
    amount: 1,
    finality: "final",
    captureCoverage: "complete",
    origin: "legacy-observation",
  }], null, fixture, "desk_chart_invalid", true);
  assert.equal(candles.length, 2);
  assert.deepEqual(candles.map((value) => value.time), [100, 160]);
  assert.equal(candles[0].open, 100, "receipt price replaces the raw observation at the same timestamp");
  assert.equal(candles[0].evidenceState, "forming");
  assert.equal(candles[1].open, 102, "a receipt-only server bucket is not dropped by array-index joining");
  assert.equal(candles[1].unsettled, true);
});
