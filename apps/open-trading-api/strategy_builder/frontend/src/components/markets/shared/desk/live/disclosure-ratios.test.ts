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
