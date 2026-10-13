import test from "node:test";
import assert from "node:assert/strict";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { MarketNetBuyCard } from "../../app/markets/investor-aggregates/market-net-buy-card";
import { fetchDomesticTile, MAJOR_INDICES } from "./indices-data";

test("market net buy card leaves missing amount empty with reason and displays actual zero", () => {
  const html = renderToStaticMarkup(createElement(MarketNetBuyCard, {
    scope: "코스피200",
    data: { scope: "KOSPI200", basisDate: "20261002", stats: [
      { label: "외국인", amountEok: null, unavailableReason: "blank provider fields remain null" },
      { label: "기관계", amountEok: 0 },
    ] },
  }));
  assert.match(html, /외국인<\/span><span class="ds-data-lg "[^>]*>—<\/span>/);
  assert.match(html, /미제공 · blank provider fields remain null/);
  assert.match(html, /기관계<\/span><span class="ds-data-lg ds-flat"[^>]*>0<\/span>/);
  assert.doesNotMatch(html, /ds-up|ds-down|NaN|LS t1665/);
  const unavailable = renderToStaticMarkup(createElement(MarketNetBuyCard, {
    scope: "코스피200", data: null, error: "한투 원천 조회 실패",
  }));
  assert.match(unavailable, /한투 0404 응답 없음/);
  assert.match(unavailable, /한투 원천 조회 실패/);
});

test("restored index quote keeps missing change and actual zero rate distinct", async () => {
  const original = globalThis.fetch;
  globalThis.fetch = async () => Response.json({ status: "success", data: {
    live_quote: {
      bstp_nmix_prpr: 100, bstp_nmix_prdy_vrss: null, bstp_nmix_prdy_ctrt: 0,
      unavailable_reason: "blank provider fields remain null",
    },
    output: [],
  } });
  try {
    const tile = await fetchDomesticTile(MAJOR_INDICES[2]);
    assert.equal(tile.price, 100);
    assert.equal(tile.change, null);
    assert.equal(tile.changePct, 0);
    assert.equal(tile.unavailableReason, "blank provider fields remain null");
  } finally {
    globalThis.fetch = original;
  }
});
