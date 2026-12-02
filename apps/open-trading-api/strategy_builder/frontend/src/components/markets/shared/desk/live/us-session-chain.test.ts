/**
 * W#20 — 미장 차트 조회 체인은 웹 세션 세대가 바뀌면 멈춘다.
 * 이전 세션의 체인이 새 세션의 chartCache 를 만들거나 응답을 되돌려주면 안 된다.
 */
import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { clearSharedExecutionReads } from "@/lib/api/client";
import { checkWebSession, endWebSession } from "@/lib/api/web-session";
import { usDeskLiveAdapter } from "./us";

const BARS = [{ ts: 1785888000, local_date: "20260805", local_time: "", trading_date: "2026-08-05", session: "",
  o: 1, h: 2, l: 1, c: 2, v: 10, amount: 0 }];
const chartBody = (period: string) => ({
  source: "ls-overseas-chart", symbol: "CHAIN1", exchange: "NAS", period, session: "all",
  bar_labeling: "interval_start", total_count: 1, truncated: false, stale: false, error: "", live_error: "",
  live_leg_outcome: "bars", live_leg_rows: 1, empty_reason: "", count: 1, candles: BARS,
  current_bar_state: "present", current_bar_ts: BARS[0].ts, expected_bucket: "2026-08-05",
  cache: { expires_at: Math.floor(Date.now() / 1000) + 300, client_ttl_sec: 300 },
});
const WATCHLIST = { status: "success", data: { market: "overseas", configured: true, count: 1,
  entries: [{ symbol: "CHAIN1", name: "CHAIN1", exchange: "NAS" }] } };

/** 세션을 끝냈다가 다시 인증된 상태로 돌린다(세대 +1, 등록 캐시 비움). */
async function cycleSession() {
  endWebSession("logout");
  const real = globalThis.fetch;
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    if (String(input).includes("/auth/status")) {
      return Response.json({ authenticated: true, configured: true, expires_at: new Date(Date.now() + 60000).toISOString() });
    }
    return real(input);
  }) as typeof fetch;
  await checkWebSession();
  globalThis.fetch = real;
}

type Gate = { promise: Promise<void>; release: () => void };
const gate = (): Gate => {
  let release!: () => void;
  const promise = new Promise<void>((r) => { release = r; });
  return { promise, release };
};

const abortError = (error: unknown) => (error as { name?: string })?.name === "AbortError";
const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });

test("W20-①: 목록 대기 중 세션이 끝나 AbortError 가 오면 fetchCandles/Intraday/Technical 은 차트를 조회하지 않고 중단한다", async () => {
  const realFetch = globalThis.fetch;
  try {
    for (const name of ["fetchCandles", "fetchIntraday", "fetchTechnical"] as const) {
      clearSharedExecutionReads();
      const hold = gate();
      let chartCalls = 0;
      const fetchMock = (async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.includes("/api/markets/watchlists/overseas")) {
          await hold.promise;
          throw new DOMException("세션이 종료되었습니다", "AbortError");
        }
        if (url.includes("/api/markets/overseas/candles/")) { chartCalls++; return json(chartBody("D")); }
        return json({});
      }) as typeof fetch;
      globalThis.fetch = fetchMock;
      const run = usDeskLiveAdapter[name]!({ code: "CHAIN1", session: "regular", timeframe: name === "fetchCandles" ? "D" : "3m", exchange: "NAS" } as never);
      const settled = run.then(() => null, (error: unknown) => error);
      await new Promise<void>((r) => setImmediate(r));
      // 세션이 끝났다가 새 세션으로 돌아온 뒤 이전 체인의 목록 대기가 AbortError 로 끝난다.
      await cycleSession();
      globalThis.fetch = fetchMock;
      hold.release();
      const error = await settled;
      assert.ok(abortError(error), `${name}: AbortError 로 끝나야 한다: ${String(error)}`);
      assert.equal(chartCalls, 0, `${name}: 차트 조회 0건`);
    }
  } finally {
    globalThis.fetch = realFetch;
  }
});

test("W20-②: loadUsChart 가 거래소 확인 대기 중 세션이 바뀌면 이전 체인은 AbortError 로 끝나고 새 세션 캐시를 만들지 않는다", async () => {
  const realFetch = globalThis.fetch;
  try {
    clearSharedExecutionReads();
    await cycleSession();
    const hold = gate();
    let chartCalls = 0;
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/api/markets/watchlists/overseas")) return json(WATCHLIST);
      if (url.includes("/api/symbols/overseas/search")) {
        await hold.promise;
        return json({ items: [{ symbol: "CHAIN1", exchange: "NAS" }] });
      }
      if (url.includes("/api/markets/overseas/candles/")) { chartCalls++; return json(chartBody("D")); }
      return json({});
    }) as typeof fetch;
    // 거래소 미지정 → actualExchangeOf 가 검색 응답을 기다린다.
    const old = usDeskLiveAdapter.fetchCandles({ code: "CHAIN1", session: "regular", timeframe: "D" } as never)
      .then(() => null, (error: unknown) => error);
    await new Promise<void>((r) => setTimeout(r, 20));
    await cycleSession();
    hold.release();
    const error = await old;
    assert.ok(abortError(error), `이전 체인은 AbortError: ${String(error)}`);
    assert.equal(chartCalls, 0, "이전 세션 체인은 새 HTTP 요청을 보내지 않는다");

    // 새 세션에서 같은 종목을 조회하면 이전 체인의 흔적 없이 새로 요청한다.
    clearSharedExecutionReads();
    const fresh = await usDeskLiveAdapter.fetchCandles({ code: "CHAIN1", session: "regular", timeframe: "D", exchange: "NAS" } as never);
    assert.equal(chartCalls, 1);
    assert.equal(fresh.overlay.candles?.length, 1);
  } finally {
    globalThis.fetch = realFetch;
  }
});

test("W20-②b: 차트 응답 대기 중 세션이 바뀌면 이전 체인은 응답을 돌려주지 않고 새 세션이 같은 응답을 재사용하지 않는다", async () => {
  const realFetch = globalThis.fetch;
  try {
    clearSharedExecutionReads();
    await cycleSession();
    const hold = gate();
    let chartCalls = 0;
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/api/markets/watchlists/overseas")) return json(WATCHLIST);
      if (url.includes("/api/markets/overseas/candles/")) {
        chartCalls++;
        if (chartCalls === 1) await hold.promise;
        return json(chartBody("D"));
      }
      return json({});
    }) as typeof fetch;
    const old = usDeskLiveAdapter.fetchCandles({ code: "CHAIN1", session: "regular", timeframe: "D", exchange: "NAS" } as never)
      .then(() => null, (error: unknown) => error);
    await new Promise<void>((r) => setTimeout(r, 20));
    assert.equal(chartCalls, 1);
    await cycleSession();
    hold.release();
    const error = await old;
    assert.ok(abortError(error), `이전 체인은 AbortError: ${String(error)}`);
    const fresh = await usDeskLiveAdapter.fetchCandles({ code: "CHAIN1", session: "regular", timeframe: "D", exchange: "NAS" } as never);
    assert.equal(chartCalls, 2, "새 세션은 이전 체인의 응답을 재사용하지 않고 새로 요청한다");
    assert.equal(fresh.overlay.candles?.length, 1);
  } finally {
    globalThis.fetch = realFetch;
  }
});
