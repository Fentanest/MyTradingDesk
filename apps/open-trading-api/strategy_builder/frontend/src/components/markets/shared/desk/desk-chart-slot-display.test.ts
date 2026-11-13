import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import type { DeskCandle } from "./types";
import { buildDeskIndicatorsWithGaps, deskIndicatorPoints, deskIndicatorSegments } from "./live/indicators";

function candle(index: number, overrides: Partial<DeskCandle> = {}): DeskCandle {
  const close = index + 1;
  return {
    time: 1_000 + index * 60,
    open: close,
    high: close,
    low: close,
    close,
    volume: 1,
    attribution: "confirmed",
    evidenceState: "final",
    ...overrides,
  };
}

test("N15-C unavailable and unconfirmed slots break indicator windows", () => {
  const rows = Array.from({ length: 11 }, (_, index) => candle(index));
  rows[5] = candle(5, {
    attribution: "unconfirmed",
    evidenceState: "unavailable",
    attributionReason: "attribution_unconfirmed",
  });
  const indicators = buildDeskIndicatorsWithGaps(rows, 60);
  assert.equal(indicators.ma5[4], 3);
  assert.equal(indicators.ma5[5], null);
  assert.equal(indicators.ma5[9], null, "gap 전 가격을 다음 창에 연결하면 안 된다");
  assert.equal(indicators.ma5[10], 9);
  const points = deskIndicatorPoints(rows, indicators.ma5);
  assert.deepEqual(points[5], { time: rows[5].time }, "gap timestamp must remain as line whitespace");
  const segments = deskIndicatorSegments(rows, indicators.ma5);
  assert.equal(segments.length, 2, "결손 양쪽은 서로 다른 렌더 시리즈여야 한다");
  assert.deepEqual(segments.map((segment) => segment.map((point) => point.time)), [
    [rows[4].time],
    [rows[10].time],
  ]);
  assert.equal("value" in points[4], true);
  assert.equal("value" in points[10], true);
});

test("N15-C a missing timestamp is also a hard segment boundary", () => {
  const rows = Array.from({ length: 10 }, (_, index) => candle(index));
  rows[5] = { ...rows[5], time: rows[4].time + 120 };
  for (let index = 6; index < rows.length; index++) rows[index] = { ...rows[index], time: rows[5].time + (index - 5) * 60 };
  const indicators = buildDeskIndicatorsWithGaps(rows, 60);
  assert.equal(indicators.ma5[4], 3);
  assert.equal(indicators.ma5[9], 8);
  assert.equal(indicators.ma20[9], null);
});
