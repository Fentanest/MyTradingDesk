import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { krDeskLiveAdapter } from "./kr";
import { fetchDeskRecentTrades } from "./recent-trades";

function serve(payload: () => unknown) {
  const original = globalThis.fetch;
  globalThis.fetch = (async () =>
    new Response(JSON.stringify(payload()), { status: 200, headers: { "content-type": "application/json" } })) as typeof fetch;
  return () => { globalThis.fetch = original; };
}

const okTrades = { status: "ok", trades: [{ time: "09:00:01", price: 1190000, qty: 1 }] };

test("체결 응답이 다른 종목을 밝히면 거부하고 일치·생략 응답은 통과한다", async () => {
  let payload: Record<string, unknown> = { ...okTrades, code: "000660" };
  const restore = serve(() => payload);
  try {
    await assert.rejects(
      fetchDeskRecentTrades({ session: "J", signal: undefined } as never, "kr", "005930"),
      { message: "체결 응답 종목 불일치" },
    );
    // 같은 종목의 게이트웨이 표기(A 접두어)는 통과한다.
    payload = { ...okTrades, code: "A005930" };
    assert.equal((await fetchDeskRecentTrades({ session: "J", signal: undefined } as never, "kr", "005930")).status, "ok");
    payload = { ...okTrades };
    assert.equal((await fetchDeskRecentTrades({ session: "J", signal: undefined } as never, "kr", "005930")).status, "ok",
      "종목 필드가 생략된 구형 응답은 허용");
  } finally { restore(); }
});

test("미장 체결 응답은 대소문자 무시로 비교하고 다른 종목은 거부한다", async () => {
  let payload: Record<string, unknown> = { ...okTrades, code: "msft" };
  const restore = serve(() => payload);
  try {
    await assert.rejects(
      fetchDeskRecentTrades({ session: "regular", signal: undefined } as never, "us", "AAPL"),
      { message: "체결 응답 종목 불일치" },
    );
    payload = { ...okTrades, code: "aapl" };
    assert.equal((await fetchDeskRecentTrades({ session: "regular", signal: undefined } as never, "us", "AAPL")).status, "ok");
  } finally { restore(); }
});

test("당일 분봉 응답이 다른 종목을 밝히면 거부하고 일치·생략 응답은 통과한다", async () => {
  let payload: Record<string, unknown> = {
    venue: "krx", period: "3m", stock_code: "000660",
    as_of: "2026-10-02T01:00:00Z", trading_date: "2026-10-02", candles: [],
  };
  const restore = serve(() => payload);
  try {
    await assert.rejects(
      krDeskLiveAdapter.fetchIntraday!({ code: "005930", session: "J", timeframe: "3m" } as never),
      { message: "당일 분봉 응답 종목 불일치" },
    );
    payload = { ...payload, stock_code: "A005930" };
    assert.ok(await krDeskLiveAdapter.fetchIntraday!({ code: "005930", session: "J", timeframe: "3m" } as never));
    payload = {
      venue: "krx", period: "3m",
      as_of: "2026-10-02T01:00:00Z", trading_date: "2026-10-02", candles: [],
    };
    assert.ok(await krDeskLiveAdapter.fetchIntraday!({ code: "005930", session: "J", timeframe: "3m" } as never),
      "종목 필드가 생략된 구형 응답은 허용");
  } finally { restore(); }
});

test("시세 상세 응답이 다른 종목을 밝히면 거부하고 일치·생략 응답은 통과한다", async () => {
  const base = { price: 1190000, change: 1000, change_rate: 0.08, open: 1180000, high: 1200000, low: 1170000, volume: 10, w52_high: null, w52_low: null };
  let payload: Record<string, unknown> = { status: "success", data: { ...base, stock_code: "000660" } };
  const restore = serve(() => payload);
  try {
    await assert.rejects(
      krDeskLiveAdapter.fetchHero!({ code: "005930", session: "J", timeframe: "D" } as never),
      { message: "시세 상세 응답 종목 불일치" },
    );
    payload = { status: "success", data: { ...base, stock_code: "A005930" } };
    assert.ok(await krDeskLiveAdapter.fetchHero!({ code: "005930", session: "NX", timeframe: "D" } as never));
    payload = { status: "success", data: { ...base } };
    assert.ok(await krDeskLiveAdapter.fetchHero!({ code: "005930", session: "UN", timeframe: "D" } as never),
      "종목 필드가 생략된 구형 응답은 허용");
  } finally { restore(); }
});
