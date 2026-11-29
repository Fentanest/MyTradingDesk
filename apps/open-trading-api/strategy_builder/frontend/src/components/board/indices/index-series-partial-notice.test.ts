import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { fetchRelativeStrengthIndex } from "@/components/markets/shared/desk/live/relative-strength-source";
import { IndexSeriesUnavailable, dateEpoch } from "@/lib/boards/index-series";
import { fetchDomesticDailySeries } from "@/lib/boards/indices-data";
import { indexDataNotice } from "./index-display";

// 요구 7(복원): 국내 지수 주봉이 앞부분 일부가 없을 때 받은 점은 그대로 보이고, 일부 과거 자료가 없다는 사실이 사용자에게 알려진다.
// 원문: 82bddfe5^ index-series.test.ts 「LIVE4 domestic weekly missing prefix retains verified chart with an explicit partial notice」.
const kr = { stck_bsop_date: "20260903", bsop_hour: "153000", bstp_nmix_prpr: "102", bstp_nmix_oprc: "100", bstp_nmix_hgpr: "103", bstp_nmix_lwpr: "99", cntg_vol: "0", acml_vol: "100" };
const partialWeekly = () => Response.json({
  status: "success",
  data: {
    output2: [kr],
    forming_bars: [{ ...kr, stck_bsop_date: "20260910", bstp_nmix_prpr: "103" }],
    freshness: "fresh",
    cache_verified: true,
    cache_health: "provider_not_provided",
    history_partial: true,
  },
});

test("fresh weekly with a missing prefix preserves closed and forming points and exposes the notice", async (t) => {
  t.mock.method(globalThis, "fetch", async () => partialWeekly());
  await assert.rejects(fetchDomesticDailySeries("0001", undefined, "W"), (notice: unknown) => {
    assert.ok(notice instanceof IndexSeriesUnavailable);
    assert.equal(notice.latestFresh, true);
    assert.equal(notice.message, "일부 과거 자료 없음");
    assert.equal(indexDataNotice(notice.message, false), "일부 과거 자료 없음");
    assert.deepEqual(notice.displayPoints.map(point => [point.timestamp, point.close, point.forming === true]), [
      [dateEpoch("20260903"), 102, false],
      [dateEpoch("20260910"), 103, true],
    ]);
    return true;
  });
});

test("relative strength uses the confirmed close from the requested partial weekly series", async (t) => {
  const fetch = t.mock.method(globalThis, "fetch", async (input: RequestInfo | URL) => {
    const params = new URL(String(input), "http://127.0.0.1:1").searchParams;
    assert.equal(params.get("FID_INPUT_ISCD"), "0001");
    assert.equal(params.get("FID_PERIOD_DIV_CODE"), "W");
    return partialWeekly();
  });
  assert.deepEqual(await fetchRelativeStrengthIndex("kospi", "W"), {
    points: [{ time: dateEpoch("20260903"), close: 102 }],
    note: "일부 과거 자료 없음",
  });
  assert.equal(fetch.mock.callCount(), 1);
});
