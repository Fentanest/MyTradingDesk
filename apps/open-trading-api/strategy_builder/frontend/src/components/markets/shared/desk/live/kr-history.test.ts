import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { krDeskLiveAdapter } from "./kr";

test("국장 기록 보기는 선택 세션·날짜를 레코더에 넘기고 KST 가격점으로 바꾼다", async () => {
  const calls: string[] = [];
  globalThis.fetch = ((input: RequestInfo | URL) => {
    const url = String(input);
    calls.push(url);
    return Promise.resolve({
      ok: true,
      status: 200,
      json: () =>
        Promise.resolve({
          status: "success",
          data: {
            market: "domestic",
            session: "nxt",
            symbol: "A005930",
            selected_date: "2026-08-11",
            dates: ["2026-08-11"],
            series: {
              date: "2026-08-11",
              points: [{ timestamp: Date.parse("2026-08-11T00:00:00Z"), price: 81200 }],
            },
          },
        }),
      text: () => Promise.resolve(""),
    } as unknown as Response);
  }) as typeof fetch;

  const result = await krDeskLiveAdapter.fetchIntradayHistory!(
    { code: "005930", session: "NX", timeframe: "3m" },
    "2026-08-11",
  );

  assert.deepEqual(result.points, [{ t: "09:00", value: 81200 }]);
  assert.ok(calls[0].includes("market=domestic"), calls[0]);
  assert.ok(calls[0].includes("symbol=005930"), calls[0]);
  assert.ok(calls[0].includes("session=nxt"), calls[0]);
  assert.ok(calls[0].includes("date=2026-08-11"), calls[0]);
});
