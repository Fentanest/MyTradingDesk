import assert from "node:assert/strict";
import test from "node:test";
import { getDeskHistory, deskHistoryRange, DESK_HISTORY_CALENDAR_NOTICE } from "./desk-history";
import { readFileSync } from "node:fs";

test("LIVE2 F6 explicit NX history distinguishes calendar admission from query failure", async () => {
  const original = globalThis.fetch;
  let response: Record<string, unknown> = { candles: [], venue: "nxt", cache_reason: "calendar_unverified", empty_kind: "query_failed" };
  const urls: string[] = [];
  globalThis.fetch = async input => { urls.push(String(input)); return new Response(JSON.stringify(response), { headers: { "Content-Type": "application/json" } }); };
  const args = { code: "005930", market: "kr" as const, session: "NX", timeframe: "D", before: Date.parse("2025-03-05T00:00:00Z") / 1000 };
  try {
    await assert.rejects(getDeskHistory(args), { message: DESK_HISTORY_CALENDAR_NOTICE });
    assert.match(urls[0], /from=2024-09-05.*to=2025-03-04/);
    assert.equal(urls.length, 1, "no retry or wider-axis fallback");
    response = { candles: [], venue: "nxt", error: "조회 실패", empty_kind: "fetch_failed" };
    await assert.rejects(getDeskHistory(args), { message: "과거 시세 조회 실패" });
    response = { candles: [], venue: "nxt", empty_kind: "query_failed" };
    await assert.rejects(getDeskHistory(args), { message: "과거 시세 조회 실패" });
    response = { candles: [], venue: "nxt", empty_kind: "window" };
    assert.deepEqual(await getDeskHistory(args), []);
    const panel = readFileSync(new URL("../../components/markets/shared/desk/DeskChartPanel.tsx", import.meta.url), "utf8");
    assert.match(panel, /error.message === DESK_HISTORY_CALENDAR_NOTICE \? "calendar" : "failed"/);
    assert.match(panel, /history.state === "calendar" \? DESK_HISTORY_CALENDAR_NOTICE/);
  } finally { globalThis.fetch = original; }
});

test("LIVE3 R1 actual HTTP error envelope keeps calendar admission distinct", async () => {
  const original = globalThis.fetch;
  const args = { code: "005930", market: "kr" as const, session: "NX", timeframe: "M", before: Date.parse("2025-04-30T00:00:00Z") / 1000 };
  let details: Record<string, unknown> = { candles: [], venue: "nxt", provider_error_message: "calendar_unverified", empty_kind: "query_failed", empty_reason: "장 달력 확인 중" };
  let calls = 0;
  globalThis.fetch = async () => { calls++; return new Response(JSON.stringify({ code: "upstream_error", message: "조회 실패", details }), { status: 502 }); };
  try {
    await assert.rejects(getDeskHistory(args), { message: DESK_HISTORY_CALENDAR_NOTICE });
    assert.equal(calls, 1, "calendar failure must not retry or change axes");
    details = { error: "조회 실패", provider_error_message: "", empty_kind: "query_failed", aftermarket_support: { reason: "calendar_unverified" } };
    await assert.rejects(getDeskHistory(args), error => error instanceof Error && error.message !== DESK_HISTORY_CALENDAR_NOTICE && (error as { statusCode?: number }).statusCode === 502);
    const abort = new DOMException("cancelled", "AbortError");
    globalThis.fetch = async () => { throw abort; };
    await assert.rejects(getDeskHistory(args), error => error === abort);
  } finally { globalThis.fetch = original; }
});

test("WTS-FIX2 minute history retains the boundary date and uses server open dates", async () => {
  const original = globalThis.fetch;
  const before = Date.parse("2026-11-02T03:00:00Z") / 1000;
  let requested = "";
  globalThis.fetch = async input => {
    requested = String(input);
    return new Response(JSON.stringify({ venue: "unified", candles: [
      { ts: before - 300, o: 10, h: 12, l: 9, c: 11, v: 1 },
      { ts: before, o: 10, h: 12, l: 9, c: 11, v: 1 },
    ] }), { headers: { "Content-Type": "application/json" } });
  };
  try {
    const rows = await getDeskHistory({ code: "035420", market: "kr", session: "UN", timeframe: "5m", before });
    const params = new URL(requested, "http://local").searchParams;
    assert.equal(params.get("to"), "2026-11-02");
    assert.equal(params.has("from"), false, "gateway calendar selects open dates, including over a holiday");
    assert.deepEqual(rows.map(row => row.time), [before - 300], "same-day older bars survive, overlap does not");
  } finally { globalThis.fetch = original; }
});

test("WTS-FIX2 US history follows the row trading date across the evening and DST boundary", () => {
  const first = Date.parse("2026-11-01T20:00:00-05:00") / 1000;
  assert.equal(deskHistoryRange(first, "5m", "us", "2026-11-02").to, "2026-11-02");
  assert.equal(deskHistoryRange(first, "D", "us").to, "2026-11-01", "daily labels remain UTC dates");
});


test("R4 pending 60m history is retryable, never the end of history", async () => {
  const original = globalThis.fetch;
  globalThis.fetch = async () => new Response(JSON.stringify({ venue: "unified", candles: [], empty_kind: "history_backfill" }), { status: 202, headers: {"Content-Type":"application/json"} });
  try {
    await assert.rejects(getDeskHistory({code:"005930", market:"kr", session:"UN", timeframe:"60m", before:Date.parse("2026-11-04T00:00:00Z")/1000}), /과거 봉 채우는 중/);
  } finally { globalThis.fetch = original; }
});

test("UC-5 sparse history with no official N buckets still uses the shared display projection", async () => {
  const original=globalThis.fetch;
  const ts=Date.parse('2026-11-04T00:00:00Z')/1000;
  globalThis.fetch=async()=>Response.json({venue:'unified',candles:[],empty_kind:'cache_unavailable',minute_display:{api_authority_before:ts+540,
    minutes:[{candle:{ts:ts+60,open:100,high:102,low:99,close:101,volume:5},session:'UN',trading_date:'2026-11-04',finality:'final'}],
    sessions:[{session:'UN',trading_date:'2026-11-04',window_start:ts,window_end:ts+540,first_trade_ts:ts+60,api_authority_before:ts+540,complete:true,pagination_complete:true,session_start_reached:true,supply_policy_clear:true,parsing_ok:true}]}});
  try {
    const rows=await getDeskHistory({code:'010130',market:'kr',session:'UN',timeframe:'3m',before:ts+540});
    assert.equal(rows.length,3);
    assert.equal(rows.filter(row=>row.estimate==='no_trade_display').length,2);
    assert.equal(rows[0].volume,5);
    assert.equal(rows[1].volume,0);
  } finally {globalThis.fetch=original;}
});

test("history keeps mixed display buckets separate from official indicator inputs", async () => {
  const previous = globalThis.fetch;
  const ts = Date.parse("2026-11-04T00:00:00Z") / 1000;
  globalThis.fetch = async () => Response.json({ venue: "unified", candles: [
    {ts, o:100, h:102, l:99, c:101, v:5, finality:"final"},
  ], minute_display: { api_authority_before: ts+600,
    minutes: [{candle:{ts,open:100,high:102,low:99,close:101,volume:5},session:"UN",trading_date:"2026-11-04",finality:"final"}],
    sessions:[{session:"UN",trading_date:"2026-11-04",window_start:ts,window_end:ts+600,first_trade_ts:ts,api_authority_before:ts+600,complete:true,pagination_complete:true,session_start_reached:true,supply_policy_clear:true,parsing_ok:true}] } });
  try {
    const {getDeskHistorySeries} = await import("./desk-history");
    const series = await getDeskHistorySeries({code:"005930",market:"kr",session:"UN",timeframe:"5m",before:ts+600});
    assert.equal(series.candles.length, 2);
    assert.equal(series.candles[0].estimate, "contains_estimated_minutes");
    assert.equal(series.candles[1].estimate, "no_trade_display");
    assert.equal(series.officialCandles.length, 1);
    assert.equal(series.officialCandles[0].estimate, undefined);
    assert.equal(series.officialCandles[0].close, 101);
  } finally { globalThis.fetch = previous; }
});

test("native US N-minute history keeps its request period and authoritative OHLCV", async () => {
  const previous = globalThis.fetch;
  const ts = Date.parse("2026-09-09T13:30:00Z") / 1000;
  let requested = "";
  globalThis.fetch = async input => {
    requested = String(input);
    return Response.json({source:"synthetic-native",symbol:"AAPL",exchange:"NAS",period:"5m",timezone:"America/New_York",bar_labeling:"interval_start",live_leg_outcome:"bars",candles:[
      {ts,ts_end:ts+300,local_date:"20260909",local_time:"093000",trading_date:"2026-09-09",o:100,h:102,l:99,c:101,v:5,finality:"final"},
    ]});
  };
  try {
    const {getDeskHistorySeries} = await import("./desk-history");
    const series = await getDeskHistorySeries({code:"AAPL",exchange:"NAS",market:"us",session:"regular",timeframe:"5m",before:ts+600});
    assert.equal(new URL(requested, "http://local").searchParams.get("period"), "5m");
    assert.equal(series.candles.length, 1);
    assert.deepEqual(series.candles, series.officialCandles);
    assert.equal(series.candles[0].close, 101);
    assert.equal(series.candles[0].volume, 5);
  } finally {globalThis.fetch = previous;}
});
