import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { dateEpoch, domesticMinuteEpoch, IndexSeriesUnavailable } from "./index-series";
import {
  fetchCachedIndexSeries,
  fetchDomesticDailySeries,
  fetchOverseasDailySeries,
  fetchDomesticTile,
  fetchOverseasTile,
  fetchOlderIndexSeries,
  MAJOR_INDICES,
} from "./indices-data";

test("B5 older windows recover only supplied display points in both markets", async () => {
  const before = dateEpoch("20260907");
  for (const def of [MAJOR_INDICES[0], MAJOR_INDICES[3]]) {
    for (const stale of [false, true]) {
      await withFetch(() => def.region === "domestic"
        ? { status: "success", data: { freshness: stale ? "stale" : "fresh", cache_verified: true,
            output2: stale ? [] : [row("20260903", "103"), row("20260907", "107")],
            display_bars: stale ? [row("20260903", "103"), row("20260907", "107")] : undefined } }
        : { stale, unavailable: stale, candles: [], display_bars: stale ? [
            { ts: dateEpoch("20260903"), open: 103, high: 103, low: 103, close: 103, volume: 10 },
            { ts: before, open: 107, high: 107, low: 107, close: 107, volume: 10 },
          ] : undefined, ...(stale ? {} : { candles: [
            { ts: dateEpoch("20260903"), open: 103, high: 103, low: 103, close: 103, volume: 10 },
            { ts: before, open: 107, high: 107, low: 107, close: 107, volume: 10 },
          ] }) }, async () => {
        const points = await fetchOlderIndexSeries(def, "D", before);
        assert.deepEqual(points.map(point => point.close), [103]);
      });
    }
  }
});

test("B5 older window recovery does not swallow corrupt input", async () => {
  for (const def of [MAJOR_INDICES[0], MAJOR_INDICES[3]]) {
    await withFetch(() => def.region === "domestic"
      ? { status: "success", data: { freshness: "stale", cache_verified: true, output2: [row("20260230", "103")] } }
      : { stale: true, display_bars: [{ ts: 123, open: 1, high: 1, low: 1, close: 1, volume: 0 }] },
    () => assert.rejects(fetchOlderIndexSeries(def, "D", dateEpoch("20260907"))));
  }
});

const row = (date: string, close: string) => ({
  stck_bsop_date: date,
  bsop_hour: "093000",
  bstp_nmix_prpr: close,
  bstp_nmix_oprc: close,
  bstp_nmix_hgpr: close,
  bstp_nmix_lwpr: close,
  acml_vol: "10",
});

async function withFetch<T>(reply: (url: string) => unknown, run: () => Promise<T>): Promise<T> {
  const original = globalThis.fetch;
  globalThis.fetch = (async input => new Response(JSON.stringify(reply(String(input))), {
    status: 200,
    headers: { "content-type": "application/json" },
  })) as typeof fetch;
  try { return await run(); } finally { globalThis.fetch = original; }
}

test("N13 U9 Sep 3 stored daily and Sep 7 server row retain their own dates", async () => {
  await withFetch(() => ({ status: "success", data: { output2: [row("20260907", "107"), row("20260903", "103")] } }), async () => {
    const points = await fetchDomesticDailySeries("0001");
    assert.deepEqual(points.map(point => point.date), ["20260903", "20260907"]);
    assert.deepEqual(points.map(point => point.timestamp), [dateEpoch("20260903"), dateEpoch("20260907")]);
    assert.deepEqual(points.map(point => point.close), [103, 107]);
  });
  await withFetch(() => ({ status: "success", data: {
    chart_data_as_of: "20260907",
    live_quote: { bstp_nmix_prpr: "107" },
    output2: [row("20260903", "103"), row("20260907", "107")],
  } }), async () => {
    const tile = await fetchDomesticTile(MAJOR_INDICES[0]);
    assert.equal(tile.chartDataAsOf, "20260907");
    assert.deepEqual(tile.points.map(point => point.timestamp), [domesticMinuteEpoch("20260907", "093000")]);
  });
});

test("N13 U9 absent current authority keeps Sep 3 without attaching browser Sep 7", async () => {
  const originalNow = Date.now;
  Date.now = () => Date.parse("2026-09-07T06:00:00Z");
  try {
    await withFetch(() => ({ status: "success", data: {
      chart_data_as_of: "20260903",
      live_quote: { bstp_nmix_prpr: "999" },
      output2: [row("20260903", "103")],
    } }), async () => {
      const tile = await fetchDomesticTile(MAJOR_INDICES[0]);
      assert.equal(tile.price, 999);
      assert.equal(tile.chartDataAsOf, "20260903");
      assert.equal(tile.dataAsOf, undefined);
      assert.deepEqual(tile.points.map(point => point.timestamp), [domesticMinuteEpoch("20260903", "093000")]);
    });
  } finally { Date.now = originalNow; }
});

test("N13 U9 cache keys separate mode and timeframe; force replaces failed promise", async () => {
  const def = { ...MAJOR_INDICES[3], code: "N13U9CACHEMODES" };
  let calls = 0;
  let fail = true;
  await withFetch(url => {
    calls++;
    assert.match(url, /N13U9CACHEMODES/);
    return fail ? { unavailable: true } : {
      candles: [{ ts: dateEpoch("20260903"), open: 1, high: 1, low: 1, close: 1, volume: 0 }],
    };
  }, async () => {
    const first = fetchCachedIndexSeries(def, "D", "prod");
    await assert.rejects(first);
    assert.equal(fetchCachedIndexSeries(def, "D"), first);
    await assert.rejects(first);
    assert.equal(calls, 1);
    fail = false;
    const alternate = fetchCachedIndexSeries(def, "D", "paper");
    assert.notEqual(alternate, first);
    await alternate;
    assert.equal(calls, 2);
    const forced = fetchCachedIndexSeries(def, "D", "prod", { force: true });
    assert.notEqual(forced, first);
    await forced;
    assert.equal(fetchCachedIndexSeries(def, "D"), forced);
    assert.equal(calls, 3);
    await fetchCachedIndexSeries(def, "W", "prod");
    assert.equal(calls, 4);
  });
});

test("P8 T2 US provider quote survives absent intraday series and keeps signed previous-close change", async () => {
  const { fetchOverseasTile } = await import("./indices-data");
  await withFetch(url => url.includes("index-quote")
    ? { data: { t3521OutBlock: { close: "7807.24", date: "20261012", sign: "5", change: "4.30", diff: "0.06" } } }
    : { unavailable: true, candles: [] }, async () => {
    const tile = await fetchOverseasTile(MAJOR_INDICES[3]);
    assert.equal(tile.price, 7807.24);
    assert.equal(tile.change, -4.3); assert.equal(tile.changePct, -0.06);
    assert.equal(tile.dataAsOf, "20261012");
    assert.deepEqual(tile.points, []); assert.equal(tile.chartFreshness, "unavailable");
    assert.match(tile.chartError!, /지수 시계열/);
  });
});

test("SW-P14-F1 date-only t3521 updates retain the source date without claiming a stored close or live freshness", async () => {
  const { fetchOverseasTile } = await import("./indices-data");
  let price = "26474.50";
  await withFetch(url => url.includes("index-quote")
    ? { data: { t3521OutBlock: { close: price, date: "20261020", sign: "2", change: "43.61", diff: "0.16" } } }
    : { unavailable: true, candles: [] }, async () => {
    const first = await fetchOverseasTile(MAJOR_INDICES[4]);
    price = "26475.10";
    const next = await fetchOverseasTile(MAJOR_INDICES[4]);
    assert.equal(first.price, 26474.50);
    assert.equal(next.price, 26475.10);
    assert.equal(next.dataAsOf, "20261020");
    assert.equal(next.quoteSource, "observed");
    assert.equal(next.freshness, undefined);
    assert.equal(next.chartFreshness, "unavailable");
  });
});

test("SW-P14 newer US observation keeps its price/date and excludes prior-day change", async () => {
  const { fetchOverseasTile, fetchOverseasDailySeries } = await import("./indices-data");
  await withFetch(url => url.includes("index-quote")
    ? { data: { t3521OutBlock: { close: "100", date: "20261019", sign: "2", change: "1", diff: "1" } } }
    : { candles: [{ ts: Date.parse("2026-10-20T15:00:00Z") / 1000, open: 102, high: 103, low: 101, close: 102, volume: 0 }] },
  async () => {
    const tile = await fetchOverseasTile(MAJOR_INDICES[3]);
    assert.equal(tile.price, 102);
    assert.equal(tile.dataAsOf, "20261020");
    assert.equal(tile.change, null);
    assert.equal(tile.changePct, null);
    assert.equal(tile.quoteSource, "observed");
  });
  await withFetch(url => {
    assert.match(url, /timeframe=1y/);
    return { candles: [{ ts: dateEpoch("20250101"), open: 100, high: 120, low: 90, close: 110, volume: 0 }] };
  }, async () => {
    const points = await fetchOverseasDailySeries("SPX", undefined, "Y");
    assert.equal(points[0].date, "20250101");
    assert.equal(points[0].close, 110);
  });
});

test("domestic tile: today's chart is current only for a fresh, same-date server chart; cache proof flags do not matter", async () => {
  const complete = {
    freshness: "fresh", chart_freshness: "fresh", chart_data_as_of: "20261013", chart_expected_data_as_of: "20261013",
    live_quote: { bstp_nmix_prpr: "6035.35" }, output: [row("20261013", "6035.34")],
  };
  for (const [override, expected] of [
    [{}, true],
    [{ chart_cache_health: "gap", chart_cache_verified: false, chart_intraday_verified: false }, true], // proof flags are ignored
    [{ freshness: "stale" }, false],
    [{ chart_freshness: "stale" }, false],
    [{ chart_expected_data_as_of: "20261014" }, false],
    [{ output: [] }, false],
  ] as const) {
    await withFetch(() => ({ ...complete, ...override }), async () => {
      const tile = await fetchDomesticTile(MAJOR_INDICES[0]);
      assert.equal(tile.chartCurrent, expected);
      assert.equal(tile.price, 6035.35);
      if (override.output === undefined) assert.equal(tile.points.length, 1, "received points are shown whatever the cache health says");
    });
  }
});

test("LIVE2-F1 provider no_data keeps quote and offers daily bars", async () => {
  const def = MAJOR_INDICES.find(item => item.code === "SPX")!;
  await withFetch(url => url.includes("index-series")
    ? { unavailable: true, series_status: "no_data" }
    : { data: { t3521OutBlock: { close: "6000", date: "20261023", change: "1", diff: "0.1" } } }, async () => {
      const tile = await fetchOverseasTile(def);
      assert.equal(tile.price, 6000);
      assert.equal(tile.points.length, 0);
      assert.equal(tile.chartError, "공급사 분봉 미제공 · 일봉을 선택하세요");
    });
});

test("Q16 absent minute series uses a labelled daily spark without changing the quote date", async () => {
  await withFetch(url => url.includes("index-quote")
    ? { data: { t3521OutBlock: { close: "100", date: "20261102", sign: "2", change: "1", diff: "1" } } }
    : url.includes("timeframe=15m") ? { unavailable: true, reason: "no_data" }
    : (() => { assert.match(url, /timeframe=1d&count=30/); return { candles: [
      { ts: dateEpoch("20261102"), open: 99, high: 101, low: 98, close: 100, volume: 0 },
      { ts: dateEpoch("20261030"), open: 98, high: 100, low: 97, close: 99, volume: 0 },
    ] }; })(), async () => {
    const tile = await fetchOverseasTile(MAJOR_INDICES[3]);
    assert.equal(tile.dataAsOf, "20261102");
    assert.equal(tile.sparkDailyAsOf, "20261102");
    assert.deepEqual(tile.spark, [99, 100]);
    assert.deepEqual(tile.points, []);
  });
});

test("N1 both markets reach the chart as closed bars plus a marked forming bar", async () => {
  // 국내: 확정 봉은 output2, 형성 중 봉은 forming_bars. 해외: 둘 다 candles 에 오고 forming_bars 가 형성 중을 알린다.
  const candle = (date: string, close: number) => ({ ts: dateEpoch(date), open: close, high: close, low: close, close, volume: 10 });
  const domestic = await withFetch(() => ({ status: "success", data: { freshness: "fresh", cache_verified: true,
    output2: [row("20260903", "103")], forming_bars: [row("20260904", "104")] } }),
  () => fetchDomesticDailySeries(MAJOR_INDICES[0].code, undefined, "D"));
  const overseas = await withFetch(() => ({ stale: false, candles: [candle("20260903", 103), candle("20260904", 104)],
    forming_bars: [candle("20260904", 104)] }),
  () => fetchOverseasDailySeries(MAJOR_INDICES[3].code, undefined, "D"));
  for (const points of [domestic, overseas]) {
    assert.deepEqual(points.map(point => [point.close, point.forming === true]), [[103, false], [104, true]]);
  }
});

test("B1 overseas failure and partial-year notices come from structured fields", async () => {
  const candle = { ts: dateEpoch("20260103"), open: 5, high: 5, low: 5, close: 5, volume: 0 };
  const observed = "2026-09-03T15:00:00Z";
  const failure = await withFetch(() => ({ stale: true, unavailable: true, candles: [], display_bars: [candle], observed_at: observed,
    stale_reason: "LS upstream HTTP 503: rate limited" }),
  () => fetchOverseasDailySeries(MAJOR_INDICES[3].code, undefined, "D").catch(error => error));
  assert.equal(failure.message, `조회 실패 · 마지막 확인 ${observed}`);
  assert.equal(failure.displayPoints.length, 1);
  const partial = await withFetch(() => ({ stale: true, candles: [candle], partial_periods: ["2026"], stale_reason: "history cache note" }),
  () => fetchOverseasDailySeries(MAJOR_INDICES[3].code, undefined, "Y").catch(error => error));
  assert.equal(partial.message, "연봉 2026 은(는) 받은 월봉만으로 만든 부분값입니다(일부 월 누락)");
});

test("B4 domestic closed-bar shortage still shows the received forming bar", async () => {
  const original = globalThis.fetch;
  globalThis.fetch = (async () => new Response(JSON.stringify({ unavailable: true, output2: [], forming_bars: [row("20260904", "104")] }), {
    status: 503, headers: { "content-type": "application/json" },
  })) as typeof fetch;
  try {
    const error: unknown = await fetchDomesticDailySeries(MAJOR_INDICES[0].code, undefined, "D").catch((e: unknown) => e);
    assert.ok(error instanceof IndexSeriesUnavailable);
    assert.deepEqual(error.displayPoints.map((point) => [point.close, point.forming]), [[104, true]]);
  } finally { globalThis.fetch = original; }
});

test("N1 failed refresh with bars states the last confirmation time, or that it is unknown", async () => {
  const candle = { ts: dateEpoch("20260103"), open: 5, high: 5, low: 5, close: 5, volume: 0 };
  const known = await withFetch(() => ({ stale: true, cache_health: "query_failed", candles: [candle], observed_at: "2026-09-03T15:00:00Z" }),
  () => fetchOverseasDailySeries(MAJOR_INDICES[3].code, undefined, "D").catch(error => error));
  assert.equal(known.message, "조회 실패 · 마지막 확인 2026-09-03T15:00:00Z");
  const unknown = await withFetch(() => ({ stale: true, unavailable: true, candles: [], display_bars: [candle] }),
  () => fetchOverseasDailySeries(MAJOR_INDICES[3].code, undefined, "D").catch(error => error));
  assert.equal(unknown.message, "조회 실패 · 마지막 확인 시각 미상");
});
