import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { receiveDisplaySessionAuthority, receiveSessionAuthority, SessionAuthorityLifetime, type SessionAuthority } from "@/lib/api/session-authority";
import type { DeskLiveQuoteSnapshot } from "./types";
import { deskOrderEventPrice } from "./order-event-price";

const authority = JSON.parse(readFileSync("../../contracts/fixtures/session-authority-v1/wire.json", "utf8")).cases[0].response as SessionAuthority;
const wall = authority.as_of * 1000;
const live: DeskLiveQuoteSnapshot = {
  kind: "live_tick", code: "AAPL", price: 351, change: 4, changeRate: 1.15,
  strength: null, tradeTime: "10:00:00", ts: 1000, axis: authority.active_session,
  tradingDate: authority.trading_date, source: "ls_sse", priceDate: authority.trading_date!,
  quotedAt: wall, observedAt: null, staleReason: "", durableAt: null,
};
const quote = { requiresSessionAuthority: true, displayAuthority: authority,
  session: authority.active_session!, selectedQuote: live, quoteStreamFresh: true };

test("receive-time rejected slow/fast authority cannot open eventPrice when a later wall clock catches up", async () => {
  const savedNow = Date.now;
  try {
    for (const skew of [-5000, 40000]) {
      let mono = 100, browserWall = wall + skew;
      const lifetime = new SessionAuthorityLifetime(() => mono, () => browserWall, async () => authority, receiveDisplaySessionAuthority);
      assert.equal((await lifetime.refresh("NAS")).state, "available");
      assert.equal(lifetime.orderValue().state, "unavailable");
      // Both late renders now have an apparently acceptable wall clock. They must
      // keep the receive-time rejection, rather than evaluate that response anew.
      mono = 6100; browserWall = wall + 1000; Date.now = () => browserWall;
      assert.equal(lifetime.value().state, "available");
      assert.equal(deskOrderEventPrice({ ...quote, orderAuthority: lifetime.orderValue(), nowMono: mono }), null);
    }
  } finally { Date.now = savedNow; }
});

test("normal receive permits a live eventPrice; monotonic reversal and TTL exhaustion keep the original order fence", async () => {
  let mono = 100;
  const lifetime = new SessionAuthorityLifetime(() => mono, () => wall + 1000, async () => authority, receiveDisplaySessionAuthority);
  await lifetime.refresh("NAS");
  assert.equal(deskOrderEventPrice({ ...quote, orderAuthority: lifetime.orderValue(), nowMono: mono }), 351);
  mono = 99;
  assert.equal(lifetime.orderValue().state, "unavailable");
  mono = 200;
  assert.equal(deskOrderEventPrice({ ...quote, orderAuthority: lifetime.orderValue(), nowMono: mono }), null);
  const strict = receiveSessionAuthority(authority, "NAS", 100, 100, wall + 1000);
  assert.equal(strict.state, "available");
  if (strict.state === "available") {
    assert.equal(deskOrderEventPrice({ ...quote, orderAuthority: strict, nowMono: strict.expiresMono }), null);
  }
});

test("display snapshot ts=0 never becomes eventPrice with accepted or rejected authority", () => {
  const snapshot = { ...live, kind: "snapshot" as const, ts: 0, source: "feed_snapshot" };
  for (const orderAuthority of [receiveSessionAuthority(authority, "NAS", 100, 100, wall + 1000), receiveSessionAuthority(authority, "NAS", 100, 100, wall - 5000)]) {
    assert.equal(deskOrderEventPrice({ ...quote, selectedQuote: snapshot, polledQuote: { price: snapshot.price }, orderAuthority, nowMono: 200 }), null);
  }
});

test("retained cross-session KR list values cannot supply order prices", () => {
  assert.equal(deskOrderEventPrice({requiresSessionAuthority:false,orderAuthority:{state:"unavailable",reason:"fixture"},nowMono:0,session:"NX",selectedQuote:null,quoteStreamFresh:false,polledQuote:{price:1290000,quoteDisplayOnly:true}}),null);
});
