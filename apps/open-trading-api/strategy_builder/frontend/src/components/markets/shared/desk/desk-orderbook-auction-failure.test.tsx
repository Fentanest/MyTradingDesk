import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import { DeskOrderBook, DeskOrderbookMetaStrip } from "./DeskPanels";
import type { DeskOrderbookMeta, MarketPresentation } from "./types";

const presentation = {
  price: (value: number) => `${value.toLocaleString("ko-KR")}원`,
  qty: (value: number) => `${value.toLocaleString("ko-KR")}주`,
} as MarketPresentation;
const auction = { expectedPrice: 72400, expectedVolume: 0, auctionNote: "시가 단일가 접수 중" };
const prior: DeskOrderbookMeta = {
  tradeStrength: null, tradeStrengthStatus: "idle", orderbookStrength: 100,
  expectedPrice: null, expectedVolume: null, spread: 100, origin: "live",
  connected: false, syncedAt: "10:00:00", orderEntryOnly: false,
};
const failed = { phase: "failed" as const, reason: "LS 호가 데이터가 없습니다" };

function card(meta?: DeskOrderbookMeta, retainedBookAfterFailure = false, withAuction = true) {
  return renderToStaticMarkup(createElement(DeskOrderBook, {
    presentation, asks: meta ? [{ px: 72500, qty: 5 }] : undefined,
    bids: meta ? [{ px: 72400, qty: 4 }] : undefined,
    lastPrice: null, meta, auction: withAuction ? auction : null,
    retainedBookAfterFailure, status: failed,
  }));
}

test("OS-1 최초 호가 실패에도 예상체결과 단일가 안내를 표시하고 성공 배지를 만들지 않는다", () => {
  const rendered = card();
  const strip = renderToStaticMarkup(createElement(DeskOrderbookMetaStrip, {
    presentation, auction, status: failed,
  }));
  assert.match(rendered, /조회 실패/);
  assert.match(rendered, /시가 단일가 접수 중/);
  assert.doesNotMatch(rendered, /data-desk-orderbook-source="(?:stream|rest-fallback)"/);
  assert.match(strip, /예상체결가<\/span><span[^>]*>72,400원/);
  assert.match(strip, /예상체결량<\/span><span[^>]*>0주/);
  assert.match(strip, /호가강도<\/span><span[^>]*>―/);
});

test("OS-1 정상 SSE 호가는 성공 배지, 실패 뒤 남은 호가는 이전 값 배지로 구분한다", () => {
  const current = card({ ...prior, connected: true, expectedPrice: auction.expectedPrice }, false);
  const retained = card(prior, true);
  assert.match(current, /data-desk-orderbook-source="stream"/);
  assert.match(current, />실시간<\/span>/);
  assert.match(retained, /data-desk-orderbook-source="stale"/);
  assert.match(retained, /조회 실패 · 이전 호가/);
  assert.match(retained, /시가 단일가 접수 중/);
  assert.doesNotMatch(retained, /data-desk-orderbook-source="rest-fallback"/);
});

test("OS-1 off 표시에는 별도 예상체결 입력이 영향을 주지 않는다", () => {
  assert.equal(card(undefined, false, false), renderToStaticMarkup(createElement(DeskOrderBook, {
    presentation, lastPrice: null, status: failed,
  })));
  const strip = renderToStaticMarkup(createElement(DeskOrderbookMetaStrip, { presentation, status: failed }));
  assert.doesNotMatch(strip, /72,400원|0주/);
  assert.match(strip, /예상체결가<\/span><span[^>]*>―/);
});

test("N48 긴 호가 배지는 카드 안에서 줄바꿈되고 잘리지 않는다", () => {
  const closing = card({ ...prior, closingBook: true, closingSession: "after", syncedAt: "2026. 11. 30. 20:00:00 KST" } as DeskOrderbookMeta);
  const old = card({ ...prior, syncedAt: "2026. 11. 11. 15:30:00" });
  const failedBadge = card(undefined);
  assert.match(closing, /애프터마켓 마감 호가 · 2026\. 11\. 30\. 20:00:00 KST/);
  assert.match(old, /오래된 호가 · 2026\. 11\. 11\./);
  for (const html of [closing, old, failedBadge]) {
    assert.match(html, /data-desk-orderbook-badges="" style="[^"]*flex-wrap:wrap[^"]*"/);
    assert.match(html, /data-desk-orderbook-badges="" style="[^"]*max-width:100%/);
  }
  assert.match(closing, /<span style="max-width:100%;min-width:0;white-space:normal;overflow-wrap:anywhere" class="ds-badge ds-badge--muted"|class="ds-badge ds-badge--muted"[^>]*style="[^"]*white-space:normal/);
  assert.doesNotMatch(old, /white-space:nowrap[^>]*data-desk-orderbook-old|data-desk-orderbook-old[^>]*white-space:nowrap/);
});
