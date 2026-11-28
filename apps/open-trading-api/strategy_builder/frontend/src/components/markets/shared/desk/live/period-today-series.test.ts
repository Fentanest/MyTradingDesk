import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { toDeskSeries } from "./chart-projection";
import { buildTodaySeriesPatch, projectTodayPoints } from "./today-intraday";
import type { DeskCandle, DeskIntradayPoint } from "../types";

test("period DTO keeps provisional history separate from current authority and preserves metadata", () => {
  const older: DeskCandle = {time: 100, open: 10, high: 12, low: 9, close: 11, volume: 3,
    provisional: true, origin: "provider", tradingDate: "2026-11-03"};
  const current = {...older, time: 200, unsettled: true};
  const series = toDeskSeries([current, {...older, close: 1}, older], {
    state: "not_expected", finality: "provisional", source: "provider", providerFinality: "unknown",
  });
  assert.deepEqual(series.candles, [older, current]);
  assert.equal(series.authority.currentBarTs, null);
  assert.equal(series.authority.state, "not_expected");
  assert.equal(series.authority.finality, "provisional");
  assert.equal(series.authority.providerFinality, "unknown");
});

test("today common patch includes received unconfirmed volume and resets every live field on empty success", () => {
  const point: DeskIntradayPoint = {t:"09:00", ts:100, plotTs:100, tsEnd:280, value:10, volume:3,
    gapBefore:false, stale:true, sourceAcquiredAt:"2026-11-05T00:00:00Z"};
  const points: DeskIntradayPoint[] = [point, {...point, value:20, volume:1, attribution:"confirmed"},
    {...point, value:999, volume:1000, attribution:"unconfirmed", gapBefore:true}];
  const patch = buildTodaySeriesPatch({points, prevClose:9, vwapDigits:2});
  assert.equal(patch.overlay.intraday?.vwap, 995.07);
  assert.equal(patch.overlay.intraday?.prevClose, 9);
  assert.deepEqual(patch.overlay.intraday?.points, points);
  const empty = buildTodaySeriesPatch({points:[]});
  assert.deepEqual(empty.overlay.intraday, {points:[], vwap:null, prevClose:null, today:null});
  assert.equal(buildTodaySeriesPatch({points:[{...point, volume:0}]}).overlay.intraday?.vwap, null);
});


test("today point assembly keeps missing and unconfirmed intervals disconnected for either decoder", () => {
  const input = [100, 280, 640].map(time => ({
    bar:{time, open:10, high:12, low:9, close:11, volume:3},
    label:String(time), plotTs:time, tsEnd:time + 180, continuityEnd:time + 180,
  }));
  const points = projectTodayPoints(input);
  assert.deepEqual(points.map(p => p.gapBefore), [false, false, true]);
  const uncertain = projectTodayPoints(input.map((row, i) => ({...row,
    metadata:{attribution:i === 1 ? "unconfirmed" as const : "confirmed" as const}})));
  assert.deepEqual(uncertain.map(p => p.gapBefore), [false, true, true]);
  assert.equal(buildTodaySeriesPatch({points:uncertain}).overlay.intraday?.vwap, 11);
  assert.deepEqual(projectTodayPoints([]), []);
});
