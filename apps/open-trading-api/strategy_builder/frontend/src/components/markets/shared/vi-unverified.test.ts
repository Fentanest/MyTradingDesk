import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { viFeedUnverified, viUnverifiedFor } from "./useMarketRealtimeAlerts";
import { VIBadge } from "./VIBadge";

// AU-W-LSREM-F1 B2 / AU-W-GATE: an empty active-VI list is "no VI" only on an axis
// whose KIS VI registration is confirmed (모름≠0). The display does not expose this internal state.
test("VI safety still tracks unverified axes while the badge shows only active VI", () => {
  const ok = { state: "confirmed", measured: true };
  assert.equal(viFeedUnverified({ source: "redis", entry_safety: { vi: { krx: { state: "unconfirmed", measured: false } } } }, "krx"), true);
  assert.equal(viFeedUnverified({ source: "redis", entry_safety: { vi: { krx: ok } }, entry_safety_query_failed: true }, "krx"), true);
  assert.equal(viFeedUnverified({ source: "redis" }, "krx"), true);
  assert.equal(viFeedUnverified({ source: "redis", entry_safety: { vi: { krx: ok } } }, "krx"), false);
  // r2 비차단 1: KRX confirmed must not hide an unconfirmed NXT axis on the NX tab.
  const krxOnly = { byCode: new Map(), verifiedAxes: new Set(["krx"]) };
  assert.equal(viUnverifiedFor(krxOnly, "J"), false);
  assert.equal(viUnverifiedFor(krxOnly, "NX"), true);
  assert.equal(viUnverifiedFor(krxOnly, "UN"), true);
  assert.equal(viUnverifiedFor(krxOnly, undefined), true);

  assert.equal(renderToStaticMarkup(createElement(VIBadge, { vi: null, unverified: true })), "");
  assert.equal(renderToStaticMarkup(createElement(VIBadge, { vi: null })), "");
  const active = { code: "005930", market: "kospi", active: true, kind: "", vi_gubun: "", trg_price: "", static_ref: "", dynamic_ref: "", time: "", recv_ts: 0 };
  const html = renderToStaticMarkup(createElement(VIBadge, { vi: active, unverified: true }));
  assert.equal(renderToStaticMarkup(createElement(VIBadge, { vi: { ...active, active: false }, unverified: true })), "");
  assert.match(html, /VI 발동/);
  assert.doesNotMatch(html, /미검증/);
});
