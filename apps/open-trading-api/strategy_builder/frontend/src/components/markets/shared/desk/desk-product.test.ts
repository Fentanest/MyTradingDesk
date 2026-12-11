import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import {
  inferDomesticDeskProductType,
  isNonStockProductInfo,
  isReadOnlyDeskProduct,
  normalizeDeskDomesticSymbol,
} from "@/lib/desk-product";

test("비주식 상품 판별은 ETF·ETN·채권·선옵·ELW·해외선옵만 true", () => {
  for (const productType of ["etf", "etn", "domestic_bond", "domestic_fo", "elw", "overseas_fo"] as const) {
    assert.equal(isNonStockProductInfo({ productType }), true, productType);
  }
  assert.equal(isNonStockProductInfo({ productType: "stock" }), false);
  assert.equal(isNonStockProductInfo({ productType: null }), false);
  assert.equal(isNonStockProductInfo(undefined), false);
  assert.equal(isNonStockProductInfo(null), false);
});

test("조회 전용 잠금 대상은 채권·선옵·ELW·해외선옵뿐이다", () => {
  for (const productType of ["domestic_bond", "domestic_fo", "elw", "overseas_fo"] as const) {
    assert.equal(isReadOnlyDeskProduct(productType), true, productType);
  }
  for (const productType of ["stock", "etf", "etn", null, undefined] as const) {
    assert.equal(isReadOnlyDeskProduct(productType), false, String(productType));
  }
});

test("국장 코드 정규화는 채권 12자리·선옵 8~9자리·기존 6자리를 함께 다룬다", () => {
  assert.equal(normalizeDeskDomesticSymbol("KR2033022D33"), "KR2033022D33");
  assert.equal(normalizeDeskDomesticSymbol(" 201W09440 "), "201W09440");
  assert.equal(normalizeDeskDomesticSymbol("A0169000"), "A0169000");
  assert.equal(normalizeDeskDomesticSymbol("101W09"), "101W09");
  assert.equal(normalizeDeskDomesticSymbol("005930"), "005930");
  assert.equal(normalizeDeskDomesticSymbol("069500"), "069500");
  // 명시 선옵이면 6자리 파생코드도 그대로 둔다.
  assert.equal(normalizeDeskDomesticSymbol("A01609", "domestic_fo"), "A01609");
  assert.equal(normalizeDeskDomesticSymbol("201W09440", "domestic_fo"), "201W09440");
  assert.equal(normalizeDeskDomesticSymbol(""), "");
  assert.equal(normalizeDeskDomesticSymbol("!!"), "");
});

test("URL 직접 진입 상품군은 명시 우선, 없으면 코드 패턴으로 추론한다", () => {
  assert.equal(inferDomesticDeskProductType("KR2033022D33"), "domestic_bond");
  assert.equal(inferDomesticDeskProductType("201W09440"), "domestic_fo");
  assert.equal(inferDomesticDeskProductType("005930"), undefined);
  assert.equal(inferDomesticDeskProductType("101W09"), undefined);
  // 명시가 있으면 코드 패턴보다 우선한다.
  assert.equal(inferDomesticDeskProductType("201W09440", "domestic_fo"), "domestic_fo");
  assert.equal(inferDomesticDeskProductType("005930", "domestic_bond"), "domestic_bond");
  assert.equal(inferDomesticDeskProductType("005930", "etf"), "etf");
  // 알 수 없는 명시값은 무시하고 코드로 추론한다.
  assert.equal(inferDomesticDeskProductType("KR2033022D33", "bogus"), "domestic_bond");
});
