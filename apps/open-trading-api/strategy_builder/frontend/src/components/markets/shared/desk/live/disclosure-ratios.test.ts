import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import test from "node:test";
import { fetchContextStockInfo } from "./stock-info";
import { fetchContextFinancials } from "./financials";

const fixtures = JSON.parse(readFileSync(path.resolve(process.cwd(), "../../../../tests/e2e/fixtures/disclosure-ratios.json"), "utf8"));
test("공시 비율: 두 시장이 같은 응답과 캐시를 쓰며 결손을 '-'로 보존", async () => {
  const original = globalThis.fetch;
  let financialRequests = 0;
  globalThis.fetch = (async input => {
    const url = String(input);
    if (url.includes("/financials")) financialRequests++;
    return new Response(JSON.stringify({ status: "ok", markdown: "", meta: {
      statement_history_groups: url.includes("/financials") ? [fixtures[url.includes("/us/") ? "us" : "kr"], { id: "income_annual", granularity: "annual", periods: ["2025"], rows: [{ label: "매출액", values: [200] }], series: [{ label: "매출액", values: [200] }] }] : [],
    } }), { status: 200 });
  }) as typeof fetch;
  try {
    for (const market of ["kr", "us"] as const) {
      const [patch] = await Promise.all([fetchContextStockInfo(market, "RATIO-FIXTURE"), fetchContextFinancials(market, "RATIO-FIXTURE")]);
      const info = patch.overlay.stockInfo!;
      assert.equal(info.financials.find(row => row.label === "ROE")?.value, "10.00%");
      assert.equal(info.financials.find(row => row.label === "당좌비율")?.value, "-");
      assert.match(info.financialRatioBasis!, market === "kr" ? /사업연도 2025.*OpenDART/ : /2024-09-28 ~ 2025-09-27.*SEC/);
    }
    assert.equal(financialRequests, 2);
  } finally { globalThis.fetch = original; }
});

test("재무 표·차트는 실제 결산일과 날짜 없는 사업연도 라벨을 그대로 표시", async () => {
  const original = globalThis.fetch;
  try {
    for (const period of ["2026-03-31", "사업연도 2025"]) {
      globalThis.fetch = (async () => new Response(JSON.stringify({ status: "ok", meta: { statement_history_groups: [{
        id: "income_annual", granularity: "annual", periods: [period], series: [{ label: "매출액", values: [100] }], rows: [{ label: "매출액", values: [100] }],
      }] } }), { status: 200 })) as typeof fetch;
      const patch = await fetchContextFinancials("kr", `FISCAL-${period}`);
      assert.deepEqual(patch.overlay.financials5y?.years, [period]);
      assert.deepEqual(patch.overlay.financials?.byPeriod?.["연"].statements["손익계산서"].periods, [period]);
    }
  } finally { globalThis.fetch = original; }
});

test("B1: 3월 결산·결산일 미확정·12월 결산의 금액 YoY는 같은 사업연도 공시와 맞는다", async () => {
  const original = globalThis.fetch;
  try {
    for (const fixture of [
      { period: "2026-03-31", fiscal_calendar: { fiscal_end_month: 3, year_offset: 1 } },
      { period: "사업연도 2025", fiscal_calendar: { fiscal_end_month: null, year_offset: null } },
      { period: "2025", fiscal_calendar: { fiscal_end_month: 12, year_offset: 0 } },
    ]) {
      globalThis.fetch = (async () => new Response(JSON.stringify({ status: "ok", meta: { statement_history_groups: [
        { id: "income_annual", periods: [fixture.period], fiscal_calendar: fixture.fiscal_calendar, series: [], rows: [
          { label: "매출액", values: [200] }, { label: "영업이익", values: [40] }, { label: "순이익", values: [20] },
        ] }, fixtures.kr,
      ] } }), { status: 200 })) as typeof fetch;
      const info = (await fetchContextStockInfo("kr", `B1-${fixture.period}`)).overlay.stockInfo!;
      for (const label of ["매출액", "영업이익", "순이익"]) {
        assert.equal(info.financials.find(row => row.label === `${label} (${fixture.period})`)?.yoy, 100);
      }
    }
  } finally { globalThis.fetch = original; }
});

test("B1: 기존 12월 캐시의 성장률·직전기 대조·영업이익률 행을 보존", async () => {
  const original = globalThis.fetch;
  try {
    for (const hasGrowth of [true, false]) {
      globalThis.fetch = (async () => new Response(JSON.stringify({ status: "ok", meta: { statement_history_groups: [
        { id: "income_annual", periods: ["2024", "2025"], series: [], rows: [{ label: "매출액", values: [100, 200] }] },
        { id: "profitability_annual", periods: ["2024", "2025"], series: [], rows: [{ label: "영업이익률", values: [15, 20] }] },
        ...(hasGrowth ? [{ id: "growth_annual", periods: ["2024", "2025"], series: [], rows: [{ label: "매출 성장률", values: [null, 60] }] }] : []),
      ] } }), { status: 200 })) as typeof fetch;
      const info = (await fetchContextStockInfo("kr", `B1-LEGACY-${hasGrowth}`)).overlay.stockInfo!;
      assert.equal(info.financials.find(row => row.label === "매출액 (2025)")?.yoy, hasGrowth ? 60 : 100);
      assert.deepEqual(info.financials.find(row => row.label === "영업이익률 (2025)"), { label: "영업이익률 (2025)", value: "20.0%", yoy: 5 });
    }
  } finally { globalThis.fetch = original; }
});
