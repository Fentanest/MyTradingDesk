import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { IndexSeriesUnavailable } from "@/lib/boards/index-series";
import { fetchDomesticDailySeries } from "@/lib/boards/indices-data";

// 요구 7(복원): 국내 지수 주봉이 앞부분 일부가 없을 때 받은 점은 그대로 보이고, 일부 과거 자료가 없다는 사실이 사용자에게 알려진다.
// 원문: 82bddfe5^ index-series.test.ts 「LIVE4 domestic weekly missing prefix retains verified chart with an explicit partial notice」.
const kr = { stck_bsop_date: "20260903", bsop_hour: "153000", bstp_nmix_prpr: "102", bstp_nmix_oprc: "100", bstp_nmix_hgpr: "103", bstp_nmix_lwpr: "99", cntg_vol: "0", acml_vol: "100" };
test("verified fresh weekly with a missing prefix keeps its point and states the partial history", async () => {
  const prior = globalThis.fetch;
  globalThis.fetch = (async () => new Response(JSON.stringify({ status: "success", data: { output2: [kr], freshness: "fresh", cache_verified: true, cache_health: "provider_not_provided", history_partial: true } }), { status: 200, headers: { "content-type": "application/json" } })) as typeof fetch;
  try {
    let outcome: unknown;
    try { outcome = await fetchDomesticDailySeries("0001", undefined, "W"); } catch (e) { outcome = e; }
    assert.ok(outcome instanceof IndexSeriesUnavailable, "the partial history must be surfaced to the screen, not returned as a complete series");
    assert.equal((outcome as IndexSeriesUnavailable).displayPoints.length, 1);
    assert.equal((outcome as IndexSeriesUnavailable).message, "일부 과거 자료 없음");
  } finally { globalThis.fetch = prior; }
});
