import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { viFeedUnverified } from "./useMarketRealtimeAlerts";
import { VIBadge } from "./VIBadge";

// AU-W-LSREM-F1 B2: KIS H0STVIC0 is unmeasured, so an empty active-VI list is not
// "no VI" (모름≠0). The badge says so instead of rendering nothing.
test("VI absence is shown as unverified until the KRX VI axis is confirmed", () => {
  assert.equal(viFeedUnverified({ source: "redis", entry_safety: { vi: { krx: { state: "unconfirmed", measured: false } } } }), true);
  assert.equal(viFeedUnverified({ source: "redis", entry_safety: { vi: { krx: { state: "confirmed", measured: true } } }, entry_safety_query_failed: true }), true);
  assert.equal(viFeedUnverified({ source: "redis" }), true);
  assert.equal(viFeedUnverified({ source: "redis", entry_safety: { vi: { krx: { state: "confirmed", measured: true } } } }), false);

  assert.match(renderToStaticMarkup(createElement(VIBadge, { vi: null, unverified: true })), /VI 실시간 미검증/);
  assert.equal(renderToStaticMarkup(createElement(VIBadge, { vi: null })), "");
  const active = { code: "005930", market: "kospi", active: true, kind: "", vi_gubun: "", trg_price: "", static_ref: "", dynamic_ref: "", time: "", recv_ts: 0 };
  const html = renderToStaticMarkup(createElement(VIBadge, { vi: active, unverified: true }));
  assert.match(html, /VI 발동/);
  assert.doesNotMatch(html, /미검증/);
});
