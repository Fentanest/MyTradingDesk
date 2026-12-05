import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { receiveSessionAuthority, SessionAuthorityLifetime, type SessionAuthority } from "@/lib/api/session-authority";
import type { DeskLiveQuoteSnapshot } from "./types";
import { deskOrderEventPrice } from "./order-event-price";

const cases = JSON.parse(readFileSync("../../contracts/fixtures/session-authority-v1/wire.json", "utf8")).cases as { id: string; response: Record<string, unknown> }[];
const byId = (id: string) => cases.find((c) => c.id === id)!.response;
const authority = { ...byId("open"), server_remaining_ms: 29_000 } as unknown as SessionAuthority;
const live: DeskLiveQuoteSnapshot = {
  kind: "live_tick", code: "AAPL", price: 351, change: 4, changeRate: 1.15,
  strength: null, tradeTime: "10:00:00", ts: 1000, axis: "regular",
  tradingDate: "2026-09-14", source: "ls_sse", priceDate: "2026-09-14",
  quotedAt: 1_789_394_400_000, observedAt: null, staleReason: "", durableAt: null,
};
const quote = { market: "us" as const, requiresSessionAuthority: true, displayAuthority: authority,
  session: "regular", selectedQuote: live, quoteStreamFresh: true };

test("server remainder and monotonic send instant bound eventPrice without a wall clock", async () => {
  let mono = 0;
  const raw = { ...byId("open"), server_remaining_ms: 1000 };
  const lifetime = new SessionAuthorityLifetime(() => mono, undefined, async () => raw);
  assert.equal((await lifetime.refresh("NAS")).state, "available");
  assert.equal(deskOrderEventPrice({ ...quote, orderAuthority: lifetime.orderValue(), nowMono: mono }), 351);
  mono = 1000;
  assert.equal(lifetime.orderValue().state, "unavailable");
  assert.equal(deskOrderEventPrice({ ...quote, orderAuthority: lifetime.orderValue(), nowMono: mono }), null);
});

test("normal receive permits a live eventPrice; monotonic reversal and TTL exhaustion keep the order fence", async () => {
  let mono = 100;
  const lifetime = new SessionAuthorityLifetime(() => mono, undefined, async () => authority);
  await lifetime.refresh("NAS");
  assert.equal(deskOrderEventPrice({ ...quote, orderAuthority: lifetime.orderValue(), nowMono: mono }), 351);
  mono = 99;
  assert.equal(lifetime.orderValue().state, "unavailable");
  mono = 200;
  assert.equal(deskOrderEventPrice({ ...quote, orderAuthority: lifetime.orderValue(), nowMono: mono }), null);
  const strict = receiveSessionAuthority(authority, "NAS", 100, 100);
  assert.equal(strict.state, "available");
  if (strict.state === "available") {
    assert.equal(deskOrderEventPrice({ ...quote, orderAuthority: strict, nowMono: strict.expiresMono }), null);
  }
});

test("display snapshot ts=0 never becomes eventPrice with accepted or rejected authority", () => {
  const snapshot = { ...live, kind: "snapshot" as const, ts: 0, source: "feed_snapshot" };
  for (const orderAuthority of [
    receiveSessionAuthority(authority, "NAS", 100, 100),
    receiveSessionAuthority({ ...authority, server_remaining_ms: 1000 }, "NAS", 0, 1000),
  ]) {
    assert.equal(deskOrderEventPrice({ ...quote, selectedQuote: snapshot, polledQuote: { price: snapshot.price }, orderAuthority, nowMono: 200 }), null);
  }
});

test("KR state=open is not an order permission: an unavailable venue authority stays blocked", () => {
  const kr = { ...byId("kr_un_regular"), server_remaining_ms: 29_000 } as unknown as SessionAuthority;
  const krQuote = {
    market: "kr" as const, requiresSessionAuthority: true, displayAuthority: kr, session: "UN",
    selectedQuote: { ...live, code: "005930", price: 129_000, axis: "UN" as const, tradingDate: "2026-09-14" },
    quoteStreamFresh: true,
  };
  // The session authority says "open" (KRX 통합 정규장) but the reachable order
  // authority (venueOpen=false, e.g. restricted_order_entry) is unavailable.
  assert.equal(deskOrderEventPrice({ ...krQuote, orderAuthority: { state: "unavailable", reason: "venue_closed" }, nowMono: 100 }), null);
  const venueOpen = receiveSessionAuthority(kr, "UN", 0, 0);
  assert.equal(venueOpen.state, "available");
  assert.equal(deskOrderEventPrice({ ...krQuote, orderAuthority: venueOpen, nowMono: 0 }), 129_000);
});

test("retained cross-session KR list values cannot supply order prices", () => {
  assert.equal(deskOrderEventPrice({ market: "kr", requiresSessionAuthority: false, orderAuthority: { state: "unavailable", reason: "fixture" }, nowMono: 0, session: "NX", selectedQuote: null, quoteStreamFresh: false, polledQuote: { price: 1_290_000, quoteDisplayOnly: true } }), null);
});
