import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import {
  computeAtrSeries,
  computeMacdSeries,
  exponentialMovingAverage,
  movingAverage,
} from "@/generated/frontend-shared/utils/technical-indicators";

// 40-bar vector shared with core-engine-rust indicator_tests.rs and the BT canonical tests.
const points = Array.from({ length: 40 }, (_, i) => {
  const close = 100 + i * 0.75 + ((i % 7) - 3) * 1.4;
  return {
    close,
    high: close + 1.5 + (i % 5) * 0.4,
    low: close - 1.2 - (i % 4) * 0.3,
  };
});
const close = points.map((p) => p.close);
const EPS = 1e-9;

function near(actual: number | null | undefined, expected: number) {
  assert.ok(
    typeof actual === "number" && Math.abs(actual - expected) < EPS,
    `${actual} != ${expected}`,
  );
}

test("SMA(10) matches Rust golden values", () => {
  const s = movingAverage(close, 10);
  assert.equal(s[8], null);
  near(s[9], 102.535);
  near(s[39], 125.875);
});

test("EMA uses SMA seed like Rust ema", () => {
  const e12 = exponentialMovingAverage(close, 12);
  assert.equal(e12[10], null);
  near(e12[11], 103.54166666666667);
  near(e12[39], 124.98643568318224);
  const e26 = exponentialMovingAverage(close, 26);
  assert.equal(e26[24], null);
  near(e26[25], 109.10576923076923);
  near(e26[39], 119.72619034354912);
  assert.deepEqual(exponentialMovingAverage([1, 2], 3), [null, null]);
});

test("MACD(12,26,9) matches Rust golden values", () => {
  const m = computeMacdSeries(close);
  for (let i = 0; i <= 32; i += 1) {
    assert.equal(m.signal[i], null);
    assert.equal(m.histogram[i], null);
  }
  assert.equal(m.line[24], null);
  near(m.line[33], 5.527143445703459);
  near(m.signal[33], 5.3783440502327675);
  near(m.histogram[33], 0.1487993954706912);
  near(m.line[39], 5.260245339633116);
  near(m.signal[39], 5.271010676486368);
  near(m.histogram[39], -0.010765336853252094);
});

test("ATR(14) is Wilder RMA like Rust atr", () => {
  const a = computeAtrSeries(points, 14);
  for (let i = 0; i <= 12; i += 1) assert.equal(a[i], null);
  near(a[13], 4.703571428571431);
  near(a[39], 5.139148406008646);
});
