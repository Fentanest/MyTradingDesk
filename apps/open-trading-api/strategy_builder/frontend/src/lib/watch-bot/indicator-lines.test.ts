import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import type { WatchBotIndicatorSeriesData } from "@/types/watch-bot";
import { indicatorSeriesNotice, overlayLinesFor } from "./indicator-lines";

const data: WatchBotIndicatorSeriesData = {
  available: true,
  timeframe: "5m",
  evaluated_timeframe: "5m",
  series: [
    { node_id: "ma", title: "MA20", indicator_id: "sma", placement: "overlay", points: [{ time: 300, value: 11 }, { time: 100, value: 10 }, { time: 999, value: 5 }, { time: 200, value: Number.NaN }] },
    { node_id: "rsi", title: "RSI", indicator_id: "rsi", placement: "oscillator", points: [{ time: 100, value: 40 }] },
    { node_id: "empty", title: "EMA", indicator_id: "ema", placement: "overlay", points: [{ time: 999, value: 1 }] },
  ],
};

test("only overlay lines on drawn candle times are plotted, sorted, with no invented zero", () => {
  const lines = overlayLinesFor(data, new Set([100, 200, 300]));
  assert.equal(lines.length, 1);
  assert.equal(lines[0].nodeId, "ma");
  assert.deepEqual(lines[0].points, [{ time: 100, value: 10 }, { time: 300, value: 11 }]);
  assert.deepEqual(overlayLinesFor({ ...data, available: false }, new Set([100])), []);
  assert.deepEqual(overlayLinesFor(null, new Set([100])), []);
});

test("an unavailable answer is a quiet notice, a failed request another", () => {
  assert.equal(indicatorSeriesNotice({ ...data, available: false, reason: "기본 조건 전략은 차트 지표선을 제공하지 않습니다", series: [] }, false),
    "전략 지표선 없음 — 기본 조건 전략은 차트 지표선을 제공하지 않습니다");
  assert.equal(indicatorSeriesNotice(null, true), "전략 지표선을 불러오지 못했습니다.");
  assert.equal(indicatorSeriesNotice(data, false), null);
  assert.equal(indicatorSeriesNotice(null, false), null);
});
