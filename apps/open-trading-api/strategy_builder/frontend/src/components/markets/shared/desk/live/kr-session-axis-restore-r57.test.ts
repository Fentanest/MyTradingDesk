import "@/test-support/network-isolation";
/**
 * R57 행 8·9 복원 — 국장 선택 세션(J/NX/UN) 축은 시세·상세 요약에서 다른 축 값으로 바뀌지 않고,
 * 20초 공유 캐시도 (종목|세션) 로 갈린다.
 * 원문(85191759^ ui_components_contracts.py): selectedSessionMarket 단일 반환, sessionFallbackMarkets 부재,
 * `${code}|${session}` 캐시 키 — 소스 문자열이던 것을 실제 HTTP 호출·표시 값으로 단언한다.
 */
import assert from "node:assert/strict";
import test from "node:test";

import { krDeskLiveAdapter } from "./kr";

function installFetch(route: (url: string) => unknown): string[] {
  const calls: string[] = [];
  globalThis.fetch = ((input: RequestInfo | URL) => {
    const url = String(input);
    calls.push(url);
    return Promise.resolve(new Response(JSON.stringify(route(url)), {
      status: 200, headers: { "content-type": "application/json" },
    }));
  }) as typeof fetch;
  return calls;
}
const marketOf = (url: string) => new URL(url, "http://x").searchParams.get("market");
const WATCHLIST = { status: "success", data: { market: "domestic", configured: true, count: 0, entries: [] } };

test("R57-8: 상세 요약은 선택 세션별로 따로 조회·캐시되어 다른 축 거래량이 섞이지 않는다", async () => {
  const volumeByMarket: Record<string, number> = { J: 5_432_833, NX: 1_111_111, UN: 9_174_994 };
  const calls = installFetch((url) => {
    if (url.includes("/api/domestic-stock/quote/price/")) {
      return { status: "success", data: { volume: volumeByMarket[marketOf(url) ?? ""] ?? -1 } };
    }
    return {};
  });
  const code = "005930";
  const volumeShown = async (session: string) => {
    const patch = await krDeskLiveAdapter.fetchHero!({ code, session, timeframe: "D" } as never);
    return patch.overlay?.hero?.rows.find((row) => row.label === "거래량")?.value;
  };
  const format = (n: number) => n.toLocaleString("ko-KR");
  assert.match(String(await volumeShown("J")), new RegExp(format(5_432_833).replace(/,/g, ",?")));
  assert.match(String(await volumeShown("UN")), new RegExp(format(9_174_994).replace(/,/g, ",?")));
  assert.match(String(await volumeShown("NX")), new RegExp(format(1_111_111).replace(/,/g, ",?")));
  // 20초 안 재조회: 캐시는 (종목|세션) 키라 J 로 돌아와도 UN/NX 값이 아닌 J 값이다.
  assert.match(String(await volumeShown("J")), new RegExp(format(5_432_833).replace(/,/g, ",?")));
  const priceCalls = calls.filter((url) => url.includes("/quote/price/"));
  assert.deepEqual(priceCalls.map(marketOf), ["J", "UN", "NX"]);
});

test("R57-9: 선택 세션 시세는 그 축만 조회하고, 비어 있어도 다른 축 값으로 대신하지 않는다", async () => {
  const calls = installFetch((url) => {
    if (url.includes("/api/markets/watchlists")) return WATCHLIST;
    if (url.includes("/api/markets/realtime/prices")) {
      // NX 축은 비어 있고 J/UN 에는 값이 있다 — 폴백하면 값이 보일 것이다.
      return marketOf(url) === "NX"
        ? { source: "ls", quotes: [] }
        : { source: "ls", quotes: [{ code: "005930", market: "J", feed_mode: "krx", price: 70_000, present: true }] };
    }
    return {};
  });
  const patch = await krDeskLiveAdapter.fetchQuote({ code: "005930", session: "NX", timeframe: "D" } as never);
  const priceCalls = calls.filter((url) => url.includes("/realtime/prices"));
  assert.deepEqual(priceCalls.map(marketOf), ["NX"], priceCalls.join("\n"));
  assert.equal(patch.quoteError, "시세 조회 실패");
  assert.equal(patch.overlay?.tiles, undefined);
});
