import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import {
  buildDeskTechnical,
  deskIndicatorHiddenKey,
  deskIndicatorSeriesVisible,
} from "./indicators";

// QA-W-FIX-A w-gaps 9 (sibling): with 30 daily bars (the adapters' minimum) the
// 60/120-day averages do not exist. They used to show 0 and an "above average" tone.
test("평균선 기간보다 일봉이 짧으면 0 대신 — 로 보인다", () => {
  const daily = Array.from({ length: 30 }, (_, index) => {
    const close = 100 + index;
    return { t: index, date: `2026-09-${String(index + 1).padStart(2, "0")}`, open: close, high: close + 1, low: close - 1, close, volume: 1000 };
  });
  const technical = buildDeskTechnical(daily as never, { price: (value) => String(value), qty: (value) => String(value) });
  const rows = new Map(technical.groups[0].rows.map((row) => [row.label, row]));
  assert.equal(rows.get("MA120")?.value, "—");
  assert.equal(rows.get("MA120")?.tone, undefined);
  assert.equal(rows.get("MA60")?.value, "—");
  assert.notEqual(rows.get("MA20")?.value, "—");
  assert.ok(technical.gauges.every((gauge) => Number.isFinite(gauge.value)));
});

test("S4b: provisional 마지막 봉은 20일 평균 거래량에서 제외되고 role 이 잠정이다", () => {
  const daily = Array.from({ length: 25 }, (_, index) => {
    const close = 100 + index;
    const provisional = index === 24;
    return {
      time: index, open: close, high: close + 1, low: close - 1, close,
      volume: provisional ? 130 : 1000, provisional,
    };
  });
  const technical = buildDeskTechnical(daily as never, { price: (v) => String(v), qty: (v) => String(v) });
  const volumeGroup = technical.groups.find((group) => group.title === "거래량")!;
  const rows = new Map(volumeGroup.rows.map((row) => [row.label, row]));
  assert.equal(rows.get("거래량")?.role, "잠정(정산 전)");
  assert.equal(rows.get("20일 평균 거래량")?.value, "1000주");
  assert.equal(rows.get("20일 평균 거래량")?.role, "잠정(정산 전) · 직전 확정 봉 기준");
  assert.doesNotMatch(String(rows.get("20일 평균 거래량")?.role), /평균 대비/);

  const settled = buildDeskTechnical(
    daily.map((bar) => ({ ...bar, provisional: false })) as never,
    { price: (v) => String(v), qty: (v) => String(v) },
  );
  const settledRows = new Map(settled.groups.find((group) => group.title === "거래량")!.rows.map((row) => [row.label, row]));
  assert.equal(settledRows.get("거래량")?.role, "최근 봉 기준");
  assert.match(String(settledRows.get("20일 평균 거래량")?.role), /^평균 대비 /);
});

test("R4-P3-5a RSI 범례 토글은 베이스·분절 시리즈 visibility에 동일하게 적용된다", () => {
  const hidden: Record<string, boolean | undefined> = { rs: true };
  assert.equal(deskIndicatorSeriesVisible(hidden, "rsi"), true);
  hidden.rsi = true;
  assert.equal(deskIndicatorSeriesVisible(hidden, "rsi"), false);
  hidden.rsi = false;
  assert.equal(deskIndicatorSeriesVisible(hidden, "rsi"), true);
  assert.equal(deskIndicatorHiddenKey("rsi"), "rsi");
  assert.equal(deskIndicatorHiddenKey("bbUpper"), "bb");
  assert.equal(deskIndicatorHiddenKey("bbLower"), "bb");
  assert.equal(deskIndicatorSeriesVisible({ bb: true }, "bbUpper"), false);
  assert.equal(deskIndicatorSeriesVisible({ rsi: true }, "ma5"), true);
});
