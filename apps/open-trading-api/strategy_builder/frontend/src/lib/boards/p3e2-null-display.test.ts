import "@/test-support/network-isolation";
import test from "node:test";
import assert from "node:assert/strict";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { MarketNetBuyCard } from "../../app/markets/investor-aggregates/market-net-buy-card";
import { fetchDomesticTile, MAJOR_INDICES } from "./indices-data";

test("market net buy card leaves missing amount empty and displays actual zero", () => {
  const html = renderToStaticMarkup(createElement(MarketNetBuyCard, {
    scope: "코스피200",
    data: { scope: "KOSPI200", basisDate: "20261002", stats: [
      { label: "외국인", amountEok: null, unavailableReason: "blank provider fields remain null" },
      { label: "기관계", amountEok: 0 },
    ] },
  }));
  assert.match(html, /외국인<\/span><span class="ds-data-lg "[^>]*>—<\/span>/);
  assert.match(html, /미제공/);
  // SW-P16 D42: 공급 원문 사유(영문)·TR 번호는 화면에 내지 않는다(데이터 계층은 사유를 보존).
  assert.doesNotMatch(html, /blank provider fields|0404/);
  assert.match(html, /기관계<\/span><span class="ds-data-lg ds-flat"[^>]*>0<\/span>/);
  assert.doesNotMatch(html, /ds-up|ds-down|NaN|LS t1665/);
  const unavailable = renderToStaticMarkup(createElement(MarketNetBuyCard, {
    scope: "코스피200", data: null,
  }));
  assert.match(unavailable, /조회 실패/);
  assert.match(unavailable, /투자자별 순매수를 불러오지 못했습니다/);
  assert.doesNotMatch(unavailable, /unavailable|0404|샘플/);
  // 첫 응답 전에는 실패로 표시하지 않는다(로딩·실패 구분).
  const pending = renderToStaticMarkup(createElement(MarketNetBuyCard, {
    scope: "코스피200", data: null, loading: true,
  }));
  assert.match(pending, /불러오는 중/);
  assert.doesNotMatch(pending, /조회 실패|불러오지 못했습니다/);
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
