import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { usDeskLiveAdapter } from "./us";

test("미장 기록 보기는 목록·세션·거래소를 확인한 뒤 ET 가격점을 만들고 결손·실패를 유지한다", async () => {
  const calls: string[] = [];
  let listReady = false;
  let historyMode: "points" | "empty" | "error" = "points";
  globalThis.fetch = ((input: RequestInfo | URL) => {
    const url = String(input);
    calls.push(url);
    let payload: unknown;
    if (url.includes("/watchlists/overseas")) {
      payload = listReady
        ? { status: "success", data: { entries: [{ symbol: "AAPL", name: "Apple", exchange: "NAS" }] } }
        : { status: "error", message: "구독 목록 실패" };
    } else if (url.includes("/symbols/overseas/search")) {
      payload = { items: [{ symbol: "AAPL", exchange: "NAS" }] };
    } else if (url.includes("/trends/history")) {
      payload = historyMode === "error"
        ? { status: "error", message: "기록 조회 실패" }
        : {
            status: "success",
            data: {
              market: "overseas",
              symbol: "AAPL",
              dates: ["2026-08-11"],
              series: historyMode === "empty" ? null : {
                date: "2026-08-11",
                points: [
                  { timestamp: Date.parse("2026-08-11T08:00:00Z"), price: 221.25 },
                  { timestamp: Date.parse("2026-08-11T08:01:00Z"), price: 0 },
                  { timestamp: null, price: 222 },
                ],
              },
            },
          };
    } else {
      throw new Error(`예상하지 않은 요청: ${url}`);
    }
    return Promise.resolve(new Response(JSON.stringify(payload), {
      status: 200,
      headers: { "content-type": "application/json" },
    }));
  }) as typeof fetch;

  const ctx = { code: "aapl", session: "pre", timeframe: "3m" };
  await assert.rejects(
    () => usDeskLiveAdapter.fetchIntradayHistory!(ctx, "2026-08-11"),
    /구독 종목 목록 조회 실패/,
  );
  assert.equal(calls.filter((url) => url.includes("/trends/history")).length, 0);

  listReady = true;
  const result = await usDeskLiveAdapter.fetchIntradayHistory!(ctx, "2026-08-11");
  assert.deepEqual(result, {
    dates: ["2026-08-11"],
    selectedDate: "2026-08-11",
    points: [{ t: "04:00", value: 221.25 }],
  });
  const historyCall = calls.find((url) => url.includes("/trends/history"));
  assert.ok(historyCall);
  assert.ok(historyCall.includes("market=overseas"), historyCall);
  assert.ok(historyCall.includes("symbol=AAPL"), historyCall);
  assert.ok(historyCall.includes("session=premarket"), historyCall);
  assert.ok(historyCall.includes("exchange=NAS"), historyCall);
  assert.ok(historyCall.includes("date=2026-08-11"), historyCall);

  historyMode = "empty";
  assert.deepEqual(await usDeskLiveAdapter.fetchIntradayHistory!(ctx), {
    dates: ["2026-08-11"], selectedDate: null, points: null,
  });

  historyMode = "error";
  await assert.rejects(
    () => usDeskLiveAdapter.fetchIntradayHistory!(ctx),
    /기록 조회 실패/,
  );
});
