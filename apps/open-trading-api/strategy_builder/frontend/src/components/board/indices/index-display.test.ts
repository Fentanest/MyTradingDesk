import "@/test-support/network-isolation";
import { toChartRows } from "./overlay-points";
import assert from "node:assert/strict";
import test from "node:test";
import { effectiveIndexIndicators, indexMovingAverage, indexDataNotice, retainIndexChart, indexRanges, indexRangeCount, resolveIndexSelectionTimeframe, visibleIndexChartSeries } from "./index-display";
import { MAJOR_INDICES, fetchDomesticTile } from "@/lib/boards/indices-data";

test("SW-P14-F1 ranges match the bar period and actual dates", () => {
  assert.deepEqual(indexRanges("intraday"), ["ALL"]);
  assert.deepEqual(indexRanges("Y"), ["5Y", "ALL"]);
  assert.ok(indexRanges("D").includes("1M"));
  const yearly = [2010, 2019, 2020, 2024, 2025].map(year => Date.UTC(year, 0, 1) / 1000);
  assert.equal(indexRangeCount(yearly, "5Y"), 3);
  assert.equal(indexRangeCount(yearly, "ALL"), 5);
  const daily = ["2024-02-28", "2024-02-29", "2024-03-30", "2024-03-31"].map(date => Date.parse(date + "T00:00:00Z") / 1000);
  assert.equal(indexRangeCount(daily, "1M"), 3);
});

test("UI-060 달력 미확정 오류는 당일 데이터 안내로 표시한다", () => {
  assert.equal(
    indexDataNotice("WTS market calendar has no finalized open day", true),
    "조회 실패",
  );
});

test("지수 차트의 다른 실패와 미확인 구간은 달력 오류로 단정하지 않는다", () => {
  assert.equal(indexDataNotice("LS index series is unavailable", false), "조회 실패");
  assert.equal(indexDataNotice(undefined, true), "데이터 없음");
});

test("UI-059 missing source minutes explain incomplete coverage without claiming a calendar failure", () => {
  assert.equal(indexDataNotice("시세 캐시 미확보: gap", true), "조회 실패");
});


test("SW-P14 quote refresh failure retains last chart; recovery replaces it", () => {
  const point = { timestamp: 1792463400, label: "15:30", value: 100, open: 100, high: 100, low: 100, close: 100, volume: 0 };
  const previous = { price: 100, change: 1, changePct: 1, points: [point], spark: [100], chartDataAsOf: "20261020", chartCurrent: true };
  const failed = { price: 101, change: 2, changePct: 2, points: [], spark: [], chartError: "Failed to fetch" };
  const retained = retainIndexChart(failed, previous);
  assert.equal(retained.price, 101);
  assert.equal(retained.chartDataAsOf, "20261020");
  assert.deepEqual(retained.points, previous.points);
  assert.equal(retained.chartCurrent, false);
  assert.equal(retained.chartFreshness, "stale");
  assert.equal(indexDataNotice(retained.chartStaleReason, true), "조회 실패");
  assert.equal(retainIndexChart(previous, retained), previous);
  assert.equal(retainIndexChart(failed, null), failed);
});


test("SW-P14-F2 short averages are unchecked while volume and saved preference survive", () => {
 const selected={ma20:true,ma50:true,ma100:false,ma200:false,volume:true};
 assert.deepEqual(effectiveIndexIndicators(selected,12),{...selected,ma20:false,ma50:false});
 assert.deepEqual(effectiveIndexIndicators(selected,250),selected);
 assert.equal(indexDataNotice("데이터 없음",true),"데이터 없음");
 assert.equal(indexDataNotice("network error",true),"조회 실패");
});

test("LIVE2-F1 supplier minute absence explains the daily alternative", () => {
  const note = "공급사 분봉 미제공 · 일봉을 선택하세요";
  assert.equal(indexDataNotice(undefined, true, true), "불러오는 중");
  assert.equal(indexDataNotice(note, true), "분봉 자료가 없습니다. 일봉을 선택해 주세요");
  assert.equal(indexDataNotice("network failure", true), "조회 실패");
});

// Partial provenance does not participate in availability; only received count does.
test("DEGATE indicators use their own required bars", () => {
 const selected = { ma20:true, ma50:true, ma100:false, ma200:false };
 assert.equal(effectiveIndexIndicators(selected, 25).ma20, true);
 assert.equal(effectiveIndexIndicators(selected, 25).ma50, false);
 assert.equal(effectiveIndexIndicators(selected, 12).ma20, false);
});

test("DEGATE received partial bars produce each SMA independently", () => {
 const rows = Array.from({length:25}, (_,i) => ({time:i, close:i+1}));
 assert.equal(indexMovingAverage(rows,20).at(-1)?.value, 15.5);
 assert.deepEqual(indexMovingAverage(rows.slice(0,12),20), []);
 assert.equal(indexMovingAverage(rows.slice(0,12),5).at(-1)?.value, 10);
});

test("W6 indicator readiness uses the same deduplicated rows as the chart", () => {
 const points = Array.from({length:19},(_,i)=>({time:1700000000+i*86400,value:i+1}));
 points.push({...points[18]});
 const rows = toChartRows(points,false);
 assert.equal(points.length,20);
 assert.equal(rows.length,19);
 assert.equal(effectiveIndexIndicators({ma20:true,ma50:false,ma100:false,ma200:false}, rows.length).ma20,false);
 assert.deepEqual(indexMovingAverage(rows,20),[]);
});

test("fixed public notices (last observation time, partial year) reach the screen; raw reasons still do not", () => {
  const failure = "조회 실패 · 마지막 확인 2026-09-03T15:00:00Z";
  const partial = "연봉 2026 은(는) 받은 월봉만으로 만든 부분값입니다(일부 월 누락)";
  assert.equal(indexDataNotice(failure, false), failure);
  assert.equal(indexDataNotice("조회 실패 · 마지막 확인 시각 미상", false), "조회 실패 · 마지막 확인 시각 미상");
  assert.equal(indexDataNotice(partial, false), partial);
  assert.equal(indexDataNotice(`${failure} · ${partial}`, false), `${failure} · ${partial}`);
  assert.equal(indexDataNotice("조회 실패 · 마지막 확인 x · LS upstream HTTP 503: rate limited", false), "조회 실패");
});

test("R2-2 holiday domestic tile: fresh 79-bar response and cached display reply are current without a false failure notice", async () => {
  const rows = Array.from({ length: 79 }, (_, i) => ({
    stck_bsop_date: "20261218",
    bsop_hour: `${String(9 + Math.floor(i / 60)).padStart(2, "0")}${String(i % 60).padStart(2, "0")}00`,
    bstp_nmix_prpr: String(2500 + i),
    bstp_nmix_oprc: String(2499 + i),
    bstp_nmix_hgpr: String(2502 + i),
    bstp_nmix_lwpr: String(2498 + i),
    acml_vol: "100",
  }));
  const metadata = {
    freshness: "fresh",
    chart_freshness: "fresh",
    chart_data_as_of: "20261218",
    chart_expected_data_as_of: "20261218",
    live_quote: { bstp_nmix_prpr: "2578.50", bstp_nmix_prdy_vrss: "1.20", bstp_nmix_prdy_ctrt: "0.05" },
  };
  const payloads = [
    { status: "success", data: { ...metadata, output: rows } },
    { status: "success", data: { ...metadata, output: [], display_bars: rows } },
  ];
  for (const payload of payloads) {
    const prior = globalThis.fetch;
    globalThis.fetch = (async () => new Response(JSON.stringify(payload), {
      status: 200,
      headers: { "content-type": "application/json" },
    })) as typeof fetch;
    try {
      const tile = await fetchDomesticTile(MAJOR_INDICES[0]);
      assert.equal(tile.points.length, 79);
      assert.equal(tile.chartDataAsOf, "20261218");
      assert.equal(tile.chartCurrent, true);
      assert.equal(tile.chartError, undefined);
      assert.equal(tile.chartStaleReason, undefined);
      assert.notEqual(indexDataNotice(tile.chartError ?? tile.chartStaleReason, false), "조회 실패");
    } finally {
      globalThis.fetch = prior;
    }
  }
});

test("R2-2 real stale chart response still preserves stale reason and fail-closed failure notice", async () => {
  const metadata = {
    freshness: "fresh",
    chart_freshness: "stale",
    chart_stale_reason: "KIS history query failed",
    chart_data_as_of: "20261218",
    chart_expected_data_as_of: "20261218",
    live_quote: { bstp_nmix_prpr: "2578.50" },
    output: [{
      stck_bsop_date: "20261218",
      bsop_hour: "153000",
      bstp_nmix_prpr: "2578.50",
      bstp_nmix_oprc: "2570.00",
      bstp_nmix_hgpr: "2580.00",
      bstp_nmix_lwpr: "2565.00",
      acml_vol: "100",
    }],
  };
  const prior = globalThis.fetch;
  globalThis.fetch = (async () => new Response(JSON.stringify({ status: "success", data: metadata }), {
    status: 200,
    headers: { "content-type": "application/json" },
  })) as typeof fetch;
  try {
    const tile = await fetchDomesticTile(MAJOR_INDICES[0]);
    assert.equal(tile.points.length, 1);
    assert.equal(tile.chartCurrent, false);
    assert.equal(tile.chartFreshness, "stale");
    assert.equal(tile.chartStaleReason, "KIS history query failed");
    assert.equal(indexDataNotice(tile.chartStaleReason, false), "조회 실패");
  } finally {
    globalThis.fetch = prior;
  }
});

test("BB-WTS-UI-003 overseas intraday selection switches to daily and intradayEmpty clears stale domestic overlays", () => {
  assert.equal(resolveIndexSelectionTimeframe("overseas", "intraday", false), "D");
  assert.equal(resolveIndexSelectionTimeframe("overseas", "intraday", true), "intraday");
  assert.equal(resolveIndexSelectionTimeframe("domestic", "intraday", false), "intraday");
  assert.equal(resolveIndexSelectionTimeframe("overseas", "W", false), "W");

  const staleDomestic = [{ key: "major:kospi" }, { key: "major:kosdaq" }];
  assert.deepEqual(visibleIndexChartSeries(staleDomestic, true), []);
  assert.deepEqual(visibleIndexChartSeries(staleDomestic, false), staleDomestic);
});
