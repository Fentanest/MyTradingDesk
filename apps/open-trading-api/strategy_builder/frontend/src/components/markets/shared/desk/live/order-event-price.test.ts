import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { receiveSessionAuthority, SessionAuthorityLifetime, type SessionAuthority } from "@/lib/api/session-authority";
import type { DeskLiveQuoteSnapshot } from "./types";
import { deskOrderEventPrice, sessionAuthorityGatesPrice } from "./order-event-price";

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

test("US server remainder and monotonic send instant bound eventPrice without a wall clock", async () => {
  let mono = 0;
  const raw = { ...byId("open"), server_remaining_ms: 1000 };
  const lifetime = new SessionAuthorityLifetime(() => mono, undefined, async () => raw);
  assert.equal((await lifetime.refresh("NAS")).state, "available");
  assert.equal(deskOrderEventPrice({ ...quote, orderAuthority: lifetime.orderValue(), nowMono: mono }), 351);
  mono = 1000;
  assert.equal(lifetime.orderValue().state, "unavailable");
  assert.equal(deskOrderEventPrice({ ...quote, orderAuthority: lifetime.orderValue(), nowMono: mono }), null);
});

test("US normal receive permits a live eventPrice; monotonic reversal and TTL exhaustion keep the order fence", async () => {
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

test("KR price path is not gated by the session confirmation lifetime", () => {
  const kr = { ...byId("kr_un_regular"), server_remaining_ms: 29_000 } as unknown as SessionAuthority;
  const krQuote = {
    market: "kr" as const, requiresSessionAuthority: true, displayAuthority: kr, session: "UN",
    selectedQuote: { ...live, code: "005930", price: 129_000, axis: "UN" as const, tradingDate: "2026-09-14" },
    quoteStreamFresh: true,
  };
  // The KR order price/display is pre-E2 behavior: a missing or expired session
  // confirmation does not hide a fresh KR quote (so sell/cancel paths are not
  // blocked). KR order permission is decided by OrderAuthority/capability.
  assert.equal(sessionAuthorityGatesPrice("kr", true), false);
  assert.equal(deskOrderEventPrice({ ...krQuote, orderAuthority: { state: "unavailable", reason: "authority_request_failed" }, nowMono: 100 }), 129_000);
  const expired = receiveSessionAuthority({ ...kr, server_remaining_ms: 100 }, "UN", 0, 100);
  assert.equal(expired.state, "unavailable");
  assert.equal(deskOrderEventPrice({ ...krQuote, orderAuthority: expired, nowMono: 100 }), 129_000);
  // US keeps the server-lifetime gate.
  assert.equal(sessionAuthorityGatesPrice("us", true), true);
  assert.equal(deskOrderEventPrice({ ...quote, orderAuthority: { state: "unavailable", reason: "authority_request_failed" }, nowMono: 0 }), null);
});

test("retained cross-session KR list values cannot supply order prices", () => {
  assert.equal(deskOrderEventPrice({ market: "kr", requiresSessionAuthority: false, orderAuthority: { state: "unavailable", reason: "fixture" }, nowMono: 0, session: "NX", selectedQuote: null, quoteStreamFresh: false, polledQuote: { price: 1_290_000, quoteDisplayOnly: true } }), null);
});
