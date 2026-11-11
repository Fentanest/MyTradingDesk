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
