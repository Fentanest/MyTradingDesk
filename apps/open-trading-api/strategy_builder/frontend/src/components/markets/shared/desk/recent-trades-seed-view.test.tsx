import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { DeskTape } from "./DeskPanels";
import { KR_PRESENTATION, US_PRESENTATION } from "./presentation";
import { fetchDeskRecentTrades, tapeSeedNote, TAPE_SEED_FAILED, TAPE_SEED_NOTE } from "./live/recent-trades";
import { createTapeReducer } from "./live/stream";
import type { DeskLiveContext } from "./live/types";

// [검수 반례 C2] 게이트웨이가 연속 여부를 확인하지 못한(헤더 누락·예상 밖 값) 응답 본문을 실제 조회 함수 →
// 훅과 같은 규칙(tapeSeedNote·리듀서 seed) → 체결 패널에 넣는다. 「체결 없음」 문구가 나오면 안 된다.
const NO_TRADES = ["아직 체결이 없습니다", "조회된 최근 체결이 없습니다"];
const markets = [
  { market: "kr" as const, code: "010950", exchange: undefined, session: "NX", axis: "nxt", source: "ls-t8454", P: KR_PRESENTATION,
    trade: { time: "14:17:15", price: 60600, qty: 1 } },
  { market: "us" as const, code: "TSLA", exchange: "NAS", session: "regular", axis: "regular", source: "ls-g3102", P: US_PRESENTATION,
    trade: { time: "15:45:00", price: 283.95, qty: 20, trading_date: "2025-04-28" } },
];

async function screen(m: (typeof markets)[number], body: Record<string, unknown>) {
  const original = globalThis.fetch;
  globalThis.fetch = (async () => Response.json(body)) as typeof fetch;
  try {
    const ctx = { code: m.code, exchange: m.exchange, session: m.session, timeframe: "1m", signal: new AbortController().signal } as unknown as DeskLiveContext;
    const result = await fetchDeskRecentTrades(ctx, m.market, m.code, m.exchange);
    // 훅(useDeskLiveData)과 같은 규칙: 얻은 행이 있으면 seed, 없으면 목록을 건드리지 않고(진입 직후 null) 안내만.
    const reducer = createTapeReducer();
    if (result.rows.length) reducer.seed(result.rows);
    const trades = result.rows.length ? reducer.rows() : undefined;
    const note = tapeSeedNote(result);
    return { result, html: renderToStaticMarkup(createElement(DeskTape, { presentation: m.P, trades, note, status: { phase: "pending" } as never })) };
  } finally {
    globalThis.fetch = original;
  }
}

for (const m of markets) {
  for (const withRows of [false, true]) {
    test(`${m.market} 연속 여부 불명 응답(행 ${withRows ? "있음" : "없음"})은 「체결 없음」이 아니라 불명 사유를 고정 문구로 보인다`, async () => {
      const body = { market: m.market, axis: m.axis, code: m.code, status: "incomplete", reason: "continuation_unknown", source: m.source, trades: withRows ? [m.trade] : [] };
      const { result, html } = await screen(m, body);
      assert.equal(result.status, "incomplete");
      assert.equal(result.rows.length, withRows ? 1 : 0);
      assert.ok(html.includes(TAPE_SEED_NOTE.continuation_unknown), html);
      assert.ok(html.includes("이전 체결이 더 있을 수 있습니다"), html);
      for (const text of NO_TRADES) assert.ok(!html.includes(text), `${text} in ${html}`);
      if (withRows) assert.ok(html.includes(m.trade.time), html);
    });
  }
  test(`${m.market} 증권사가 더 있다고 알린 응답은 얻은 행과 함께 「이전 체결이 더 있다」고 밝힌다`, async () => {
    const body = { market: m.market, axis: m.axis, code: m.code, status: "incomplete", reason: "more_available", source: m.source, trades: [m.trade] };
    const { html } = await screen(m, body);
    assert.ok(html.includes(m.trade.time) && html.includes(TAPE_SEED_NOTE.more_available), html);
    assert.ok(html.includes("이전 체결이 더 있다고 알렸습니다"), html);
    for (const text of NO_TRADES) assert.ok(!html.includes(text), html);
  });
}

test("사유 없는 incomplete 는 무엇이 불완전한지 추정하지 않고 조회 실패로 처리한다", async () => {
  const original = globalThis.fetch;
  globalThis.fetch = (async () => Response.json({ market: "kr", axis: "nxt", code: "010950", status: "incomplete", trades: [] })) as typeof fetch;
  try {
    const ctx = { code: "010950", session: "NX", timeframe: "1m", signal: new AbortController().signal } as unknown as DeskLiveContext;
    await assert.rejects(fetchDeskRecentTrades(ctx, "kr", "010950"), /형식 오류/);
  } finally {
    globalThis.fetch = original;
  }
});

// [검수 반례 C3] 정상 안내와 조회 실패는 문구가 아니어도 구별된다: 역할·양식 class·색이 다르다(국장·미장 공용 DeskTape).
test("정상 안내(중립 캡션 role=status)와 조회 실패(공용 실패 양식 role=alert)는 역할·양식이 다르다", () => {
  for (const P of [KR_PRESENTATION, US_PRESENTATION]) {
    const trades = [{ t: "14:17:15", px: 60600, qty: 1, side: "매수" }] as never; // 실패 때도 실시간 행은 보인다
    const tag = (note: Parameters<typeof DeskTape>[0]["note"]) => {
      const html = renderToStaticMarkup(createElement(DeskTape, { presentation: P, trades, note, status: { phase: "live" } as never }));
      const m = html.match(/<p[^>]*data-desk-tape-note="[^"]*"[^>]*>/);
      assert.ok(m, html);
      return m[0];
    };
    const notice = tag(tapeSeedNote({ status: "incomplete", reason: "more_available", rows: [] }));
    const failed = tag(TAPE_SEED_FAILED);
    assert.match(notice, /role="status"/); assert.match(notice, /class="ds-caption"/); assert.doesNotMatch(notice, /ds-down-text/);
    assert.match(failed, /role="alert"/); assert.match(failed, /class="ds-data-md"/); assert.match(failed, /color:var\(--ds-down-text\)/);
  }
});
