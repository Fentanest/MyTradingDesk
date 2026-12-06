import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { getDeskHistorySeries } from "./desk-history";
import { getMinuteCandles } from "./market";
import { getOverseasLsChart } from "./overseas-market";

/** 응답 픽스처를 갈아 끼우는 최소 fetch. 실제 Response 로 원문 소비 경로를 지난다. */
function serve(payload: () => unknown) {
  const original = globalThis.fetch;
  globalThis.fetch = (async () =>
    new Response(JSON.stringify(payload()), { status: 200, headers: { "content-type": "application/json" } })) as typeof fetch;
  return () => { globalThis.fetch = original; };
}

test("미장 차트 응답이 다른 종목을 밝히면 거부하고 일치·생략 응답은 통과한다", async () => {
  let payload: Record<string, unknown> = { symbol: "MSFT", candles: [] };
  const restore = serve(() => payload);
  try {
    await assert.rejects(
      getOverseasLsChart({ symbol: "AAPL", exchange: "NAS", period: "D" }),
      { message: "해외 차트 응답 종목 불일치" },
    );
    payload = { symbol: "IBM", candles: [] };
    assert.ok(await getOverseasLsChart({ symbol: "IBM", exchange: "NYS", period: "D" }));
    payload = { candles: [] };
    assert.ok(await getOverseasLsChart({ symbol: "KO", exchange: "NYS", period: "D" }), "종목 필드가 생략된 구형 응답은 허용");
  } finally { restore(); }
});

test("국장 분봉 응답이 다른 종목을 밝히면 거부하고 일치·생략 응답은 통과한다", async () => {
  let payload: Record<string, unknown> = { venue: "unified", period: "3m", stock_code: "000660", candles: [] };
  const restore = serve(() => payload);
  try {
    await assert.rejects(getMinuteCandles("005930", "UN", 3), { message: "분봉 응답 확인 실패" });
    // 게이트웨이가 A 접두어로 답하는 같은 종목은 통과한다.
    payload = { venue: "unified", period: "3m", stock_code: "A005930", candles: [] };
    assert.ok(await getMinuteCandles("005930", "UN", 3));
    payload = { venue: "unified", period: "3m", candles: [] };
    assert.ok(await getMinuteCandles("005930", "UN", 3), "종목 필드가 생략된 구형 응답은 허용");
  } finally { restore(); }
});

test("국장 분봉 이력 응답이 다른 종목을 밝히면 거부하고 일치·생략 응답은 통과한다", async () => {
  let payload: Record<string, unknown> = { venue: "unified", stock_code: "000660", candles: [] };
  const restore = serve(() => payload);
  const args = { code: "005930", market: "kr" as const, session: "UN", timeframe: "5m", before: Date.parse("2026-10-02T06:00:00Z") / 1000 };
  try {
    await assert.rejects(getDeskHistorySeries(args), { message: "과거 시세 조회 실패" });
    payload = { venue: "unified", stock_code: "005930", candles: [] };
    assert.ok(await getDeskHistorySeries(args));
    payload = { venue: "unified", candles: [] };
    assert.ok(await getDeskHistorySeries(args), "종목 필드가 생략된 구형 응답은 허용");
  } finally { restore(); }
});
