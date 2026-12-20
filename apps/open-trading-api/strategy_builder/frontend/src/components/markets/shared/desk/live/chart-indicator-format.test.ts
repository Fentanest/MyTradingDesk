import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { KR_PRESENTATION, US_PRESENTATION } from "../presentation";
import { formatChartIndicatorPrice } from "./chart-indicator-format";

const kr = (value: number) => KR_PRESENTATION.price(value);
const us = (value: number) => US_PRESENTATION.price(value);

test("R4-P3-4 국내 원화 지표 툴팁은 정수 원으로 반올림한다", () => {
  assert.equal(formatChartIndicatorPrice(476_566.667, "kr", kr), "476,567원");
  assert.equal(formatChartIndicatorPrice(371_497.849, "kr", kr), "371,498원");
  assert.equal(formatChartIndicatorPrice(308_119.065, "kr", kr), "308,119원");
});

test("R4-P3-4 미국 달러 지표 툴팁은 기존 소수점 2자리를 유지한다", () => {
  assert.equal(formatChartIndicatorPrice(200.604, "us", us), "200.60");
  assert.equal(formatChartIndicatorPrice(123.456, "us", us), "123.46");
});
