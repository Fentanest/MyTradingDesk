import assert from "node:assert/strict";
import test from "node:test";
import type { DeskCandle } from "../types";
import type { MinuteDisplayObservation } from "@/lib/api/chart-observation";
import { chartViewState, projectChartView, projectChartSeries, toDeskSeries, buildChartSeriesPatch, normalizeCandleAuthority, normalizeChartCandles, projectChartIndicators, projectMinuteDisplay, selectIndicatorBars } from "./chart-projection";
import { buildDeskIndicators, buildDeskIndicatorsWithGaps } from "./indicators";
import { krDeskLiveAdapter } from "./kr";
import { usDeskLiveAdapter } from "./us";
import { getDeskHistorySeries } from "@/lib/api/desk-history";

const row = (time: number, close = 100): DeskCandle => ({ time, open: close, high: close, low: close, close, volume: 2 });
const sessionRows = (session: string) => [0, 3, 10].map(i => ({ ...row(6000 + i * 60, 100 + i),
  displaySession: session, tradingDate: "2026-11-04", attribution: "confirmed" as const, evidenceState: "final" as const }));
const observation = (session: string, complete = true, first: number | null = 6000): MinuteDisplayObservation => ({
  api_authority_before: 6660, sessions: [{ session, trading_date: "2026-11-04", window_start: 5880,
    window_end: 6660, first_trade_ts: first, api_authority_before: 6660,
    complete, pagination_complete: complete, session_start_reached: complete, supply_policy_clear: true, parsing_ok: true }],
});

test("KR/US session inputs use one projection for sparse, mixed, incomplete and all-empty intervals", () => {
  for (const minutes of [1, 5]) {
    for (const complete of [true, false]) {
      const results = ["UN:regular", "regular"].map(session => projectMinuteDisplay({
        rows: sessionRows(session), observation: observation(session, complete), minutes,
      }));
      const values = (rows: DeskCandle[]) => rows.map(({displaySession, ...bar}) => { void displaySession; return bar; });
      assert.deepEqual(values(results[0].display), values(results[1].display));
      assert.deepEqual(results[0].indicators, results[1].indicators);
      assert.equal(results[0].display.some(r => r.time < 6000 || r.time >= 6660), false);
      assert.ok(results[0].official.every(r => !r.estimate));
      if (complete && minutes === 5) {
        assert.equal(results[0].display[0].estimate, "contains_estimated_minutes");
        assert.equal(results[0].display[1].estimate, "no_trade_display");
        assert.equal(results[0].display[0].volume, 4);
      }
    }
  }
  assert.deepEqual(projectMinuteDisplay({ rows: [], observation: observation("regular", true, null), minutes: 1 }).display, []);
});

test("history extension keeps official mixed-bucket values and never uses estimates", () => {
  const official = Array.from({ length: 5 }, (_, i) => row(6000 + i * 300, 100 + i));
  const display = official.map((bar, i) => i === 4 ? { ...bar, close: 999, estimate: "contains_estimated_minutes" as const } : bar);
  display.push({ ...row(7500, 999), estimate: "no_trade_display" });
  const result = projectChartIndicators(official, display, 5);
  assert.equal(result.ma5[4], 102);
  assert.equal(result.ma5[5], null);
  assert.equal(selectIndicatorBars(display).length, 4);
  assert.equal(buildDeskIndicatorsWithGaps(display, 300).ma5[4], null);
});

test("gap resets minute windows; contiguous session/date transitions and daily windows keep existing meaning", () => {
  const rows = Array.from({length: 10}, (_, i) => row(6000 + i * 60, 100 + i));
  assert.equal(projectChartIndicators(rows, rows, 1).ma5[4], 102);
  const gap = rows.map((bar, i) => ({ ...bar, time: bar.time + (i >= 5 ? 60 : 0) }));
  assert.equal(projectChartIndicators(gap, gap, 1).ma5[5], null);
  assert.equal(projectChartIndicators(gap, gap, 1).ma5[9], 107);
  const sessions = rows.map((bar, i) => ({...bar, displaySession: i < 5 ? "regular" : "after", tradingDate: i < 5 ? "2026-11-04" : "2026-11-05"}));
  assert.deepEqual(projectChartIndicators(sessions, sessions, 1), buildDeskIndicators(rows));
  assert.deepEqual(projectChartIndicators(gap, gap), buildDeskIndicators(gap));
});

test("shared normalization preserves metadata, last duplicate and authority defaults", () => {
  const last = {...row(6000), origin: "provider", finality: "forming" as const};
  assert.deepEqual(normalizeChartCandles([row(6060), row(6000, 1), row(6120, 0), row(NaN), last]), [last, row(6060)]);
  const authority = normalizeCandleAuthority({ state: "not_expected", finality: "forming", source: "provider", displayComplete: false });
  assert.equal(authority.displayComplete, false);
  assert.equal(authority.source, "provider");
  assert.equal(authority.currentBarTs, null);
  const facts = {state:"not_expected" as const, finality:"provisional" as const};
  const emptyAuthority = {confirmed:false, fallback:{state:"missing_retryable" as const}};
  assert.equal(toDeskSeries([], facts, emptyAuthority).authority.state, "missing_retryable");
  assert.equal(toDeskSeries([], facts, {...emptyAuthority, confirmed:true}).authority.state, "not_expected");
  assert.equal(toDeskSeries([last], facts, emptyAuthority).authority.currentBarTs, null);

});

test("KR fallback without completion evidence breaks a real gap and preserves its notice", async () => {
  const previous = globalThis.fetch;
  const candles = [0,1,2,3,4,6].map(i => ({ ts: 6000 + i*60, o:100, h:101, l:99, c:100, v:2, finality:"final" }));
  globalThis.fetch = (async () => new Response(JSON.stringify({ source:"history-cache:KIS", period:"1m", candles,
    provider_error_class:"gap", empty_reason:"일부 데이터 없음", current_bar_state:"not_expected" }), { headers: {"content-type":"application/json"} })) as typeof fetch;
  try {
    const patch = await krDeskLiveAdapter.fetchCandles({ code:"005930", session:"UN", timeframe:"1m" });
    assert.equal(patch.overlay.indicators?.ma5[4], 100);
    assert.equal(patch.overlay.indicators?.ma5[5], null);
    assert.equal(patch.overlay.candles?.length, 6);
    assert.match(patch.partialNote ?? "", /일부 데이터 없음/);
  } finally { globalThis.fetch = previous; }
});


test("normalized patches keep scope, incomplete authority and explicit clearing separate from retained fields", () => {
  const candles = [row(6000)];
  const authority = normalizeCandleAuthority({ state: "missing_retryable", displayComplete: false });
  const indicators = projectChartIndicators(candles, candles, 1);
  for (const axis of ["UN", null] as const) {
    const patch = buildChartSeriesPatch({ candles, authority }, {
      axis, liveBarPolicy: "off", indicators,
      overlay: { officialCandles: candles, sessionFormingBar: null },
      partialNote: "일부 데이터 없음", retainOverlay: false,
    });
    assert.equal(patch.overlay.candleAxis, axis);
    assert.equal(patch.overlay.candleAuthority, authority);
    assert.equal(patch.overlay.candleAuthority?.displayComplete, false);
    assert.equal(patch.overlay.candleEvidence, null);
    assert.equal(patch.overlay.persistenceCoverage, null);
    assert.equal(patch.overlay.sessionFormingBar, null);
    assert.equal(patch.overlay.indicators, indicators);
    assert.equal(Object.hasOwn(patch.overlay, "rsSeries"), false);
    assert.equal(patch.retainOverlay, false);
  }
  const empty = buildChartSeriesPatch({ candles: [] }, { axis: null, liveBarPolicy: "off" });
  assert.deepEqual(empty.overlay.candles, []);
  assert.equal(Object.hasOwn(empty.overlay, "sessionFormingBar"), false);
  assert.equal(Object.hasOwn(empty, "retainOverlay"), false);
});

test("normalized chart transitions distinguish empty success, empty failure, partial rows and retained refresh", () => {
  assert.deepEqual(chartViewState({count:0, emptyNotes:["체결 없음"]}), {retainOverlay:false, partialNote:"체결 없음"});
  assert.throws(() => chartViewState({count:0, failure:"조회 실패"}), /조회 실패/);
  assert.throws(() => chartViewState({count:1, failure:"조회 실패"}), /조회 실패/);
  const retained = buildChartSeriesPatch({candles:[]}, {axis:"UN", liveBarPolicy:"off", retainOverlay:true, partialNote:"갱신 지연"});
  assert.deepEqual(retained, {overlay:{}, retainOverlay:true, partialNote:"갱신 지연"});
  // The same decoded rows and observation have the same projection on initial
  // and older-page loads. Before-first-trade intervals still cannot fill.
  const input = {rows:sessionRows("UN"), observation:observation("UN"), minutes:1};
  assert.deepEqual(projectChartView(input), projectMinuteDisplay(input));
  assert.deepEqual(projectChartView({rows:[], observation:observation("regular", true, null), minutes:1}).display, []);
});


test("KR/US adapters and older history reject the same nonempty failure and accept empty success", async () => {
  const previous = globalThis.fetch;
  try {
    for (const market of ["kr", "us"] as const) {
      for (const scenario of ["rows", "empty", "failure"] as const) {
        const code = market === "kr" ? ({rows:"010130",empty:"010140",failure:"010150"})[scenario] : `R1${scenario.toUpperCase()}`;
        const candles = scenario === "empty" ? [] : [{ts: 1786060800, o:100, h:102, l:99, c:101, v:2, finality:"provisional", provisional:true}];
        globalThis.fetch = async input => {
          const url = String(input);
          if (!url.includes("candles")) return Response.json({status:"success", data:{entries:[]}});
          return Response.json({symbol:code, exchange:"NAS", period:"D", venue:"unified", candles,
            current_bar_state:"not_expected", current_bar_ts:null, live_leg_outcome:"no_row",
            error:scenario === "failure" ? "provider failure" : "", empty_kind:scenario === "empty" ? "axis_empty" : null});
        };
        const ctx = {code, exchange:"NAS", session:"UN", timeframe:"D"};
        const adapter = market === "kr" ? krDeskLiveAdapter : usDeskLiveAdapter;
        if (scenario === "failure") {
          await assert.rejects(adapter.fetchCandles(ctx), /차트 조회 실패/);
          await assert.rejects(getDeskHistorySeries({...ctx, market, before:1786147200}), /과거 시세 조회 실패/);
          globalThis.fetch = async () => Response.json({symbol:code, exchange:"NAS", period:"D", venue:"unified", candles,
            current_bar_state:"not_expected", current_bar_ts:null, live_leg_outcome:"no_row"});
          const recovered = await adapter.fetchCandles(ctx);
          assert.equal(recovered.overlay.candles?.length, 1, "a failed response cannot poison the next read");
        } else {
          const patch = await adapter.fetchCandles(ctx);
          assert.equal(patch.overlay.candles?.length, candles.length, market);
          assert.equal(patch.overlay.candleAuthority?.currentBarTs, null, "historical provisional never becomes current");
          if (market === "kr" && scenario === "rows") assert.equal(patch.overlay.candles?.[0].provisional, true);
        }
      }
    }
  } finally {globalThis.fetch = previous;}
});

test("failed periodic checks retain only the existing overlay; unconfirmed empty cannot claim current authority", () => {
  const input = {rows:[row(6000)], error:"failed", retain:true, notes:["갱신 지연"], facts:{state:"present" as const, currentBarTs:6000}};
  const view = projectChartSeries(input);
  assert.equal(view.retainOverlay, true);
  assert.deepEqual(buildChartSeriesPatch({candles:view.display}, {axis:null, liveBarPolicy:"off", retainOverlay:view.retainOverlay, partialNote:view.partialNote}),
    {overlay:{}, retainOverlay:true, partialNote:"갱신 지연"});
  assert.equal(projectChartSeries({rows:[], facts:input.facts}).authority.state, "missing_retryable");
});
