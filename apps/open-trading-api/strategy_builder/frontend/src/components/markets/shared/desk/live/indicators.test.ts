import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { buildDeskTechnical } from "./indicators";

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
