import "@/test-support/network-isolation";
import test from "node:test";
import assert from "node:assert/strict";
import { fetchMarketNetBuy } from "../../app/markets/investor-aggregates/market-net-buy";

// Astra R1 반례: 실제 소비 함수에 KOSPI200 KIS 일별 응답을 전달한다.
test("KOSPI200 missing KIS investor amount must stay missing", async () => {
  const original = globalThis.fetch;
  globalThis.fetch = async (input) => {
    assert.match(String(input), /investor-daily-trend\?market=kospi200&exchange=K/);
    return Response.json({ status: "success", data: {
      source: "kis", tr: "FHPTJ04040000", market: "kospi200", period: "D",
      rows: [{ date: "20261002", amount: { individual: 100, foreign_total: null, institution_total: 0 } }],
      unavailable_reason: "blank provider fields remain null",
    } });
  };
  try {
    const data = await fetchMarketNetBuy("KOSPI200");
    assert.equal(data.basisDate, "20261002");
    assert.equal(data.stats.find(s => s.label === "외국인")?.amountEok, null,
      "missing foreign amount was fabricated as zero");
    assert.equal(data.stats.find(s => s.label === "외국인")?.unavailableReason, "blank provider fields remain null");
    assert.equal(data.stats.find(s => s.label === "기관계")?.amountEok, 0);
    assert.equal(data.stats.find(s => s.label === "개인")?.amountEok, 1);
  } finally {
    globalThis.fetch = original;
  }
});
