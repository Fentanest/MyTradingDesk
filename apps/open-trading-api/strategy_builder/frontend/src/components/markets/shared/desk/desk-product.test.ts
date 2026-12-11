import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import {
  inferDeskProductType,
  inferDomesticDeskProductType,
  normalizeDeskOverseasSymbol,
  isNonStockProductInfo,
  isReadOnlyDeskProduct,
  normalizeDeskDomesticSymbol,
  resolveConfirmedDeskProductType,
  resolveDiscoveredReadOnlyProductType,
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

test("ELW 6자리 코드는 영문으로 시작해도 명시 상품군에서 그대로 보존된다", () => {
  assert.equal(normalizeDeskDomesticSymbol("57JBHH", "elw"), "57JBHH");
  assert.equal(normalizeDeskDomesticSymbol(" 57jbhh ", "elw"), "57JBHH");
  assert.equal(normalizeDeskDomesticSymbol("J12345", "elw"), "J12345");
  // 기존 주식·채권·선옵 정규화는 그대로다.
  assert.equal(normalizeDeskDomesticSymbol("005930", "elw"), "005930");
  assert.equal(normalizeDeskDomesticSymbol("KR2033022D33", "elw"), "KR2033022D33");
});

test("product-info 응답으로 조회 전용 상품군을 발견하되 이전 종목 응답은 무시한다", () => {
  const info = (over: Partial<{ market: string; symbol: string; productType: "elw" | "stock" | "etf"; orderSupported: boolean }> = {}) => ({
    market: "kr", symbol: "57JBHH", productType: "elw" as const, orderSupported: false, ...over,
  });
  assert.equal(resolveDiscoveredReadOnlyProductType("kr", "57JBHH", info()), "elw");
  assert.equal(resolveDiscoveredReadOnlyProductType("kr", " 57jbhh ", info({ symbol: "57jbhh " })), "elw");
  // 이전 종목·다른 시장 응답의 늦은 도착은 새 종목을 오염시키지 않는다.
  assert.equal(resolveDiscoveredReadOnlyProductType("kr", "005930", info()), undefined);
  assert.equal(resolveDiscoveredReadOnlyProductType("us", "57JBHH", info()), undefined);
  // 조회 전용 상품군이 아니더라도 서버가 주문 미지원이라 알리면 그 상품군을 따른다.
  assert.equal(resolveDiscoveredReadOnlyProductType("kr", "069500", info({ symbol: "069500", productType: "etf", orderSupported: false })), "etf");
  // 주식·주문 가능 ETF 는 건드리지 않는다.
  assert.equal(resolveDiscoveredReadOnlyProductType("kr", "005930", info({ symbol: "005930", productType: "stock", orderSupported: true })), undefined);
  assert.equal(resolveDiscoveredReadOnlyProductType("kr", "069500", info({ symbol: "069500", productType: "etf", orderSupported: true })), undefined);
  assert.equal(resolveDiscoveredReadOnlyProductType("kr", "57JBHH", undefined), undefined);
  assert.equal(resolveDiscoveredReadOnlyProductType("kr", "57JBHH", null), undefined);
});

test("resolveConfirmedDeskProductType 은 명시·추론·일치하는 product-info 순으로 확정하고 미확정이면 undefined", () => {
  assert.equal(resolveConfirmedDeskProductType("kr", "005930", "etf", null), "etf");
  assert.equal(resolveConfirmedDeskProductType("kr", "KR2033022D33", undefined, null), "domestic_bond");
  assert.equal(resolveConfirmedDeskProductType("kr", "57JBHH", undefined, null), undefined);
  assert.equal(resolveConfirmedDeskProductType("kr", "005930", undefined, { market: "kr", symbol: "005930", productType: "stock" }), "stock");
  assert.equal(resolveConfirmedDeskProductType("kr", "57jbhh", undefined, { market: "kr", symbol: "57JBHH", productType: "elw" }), "elw");
  // 다른 종목·다른 시장 응답, 상품군 없는 응답은 확정하지 않는다.
  assert.equal(resolveConfirmedDeskProductType("kr", "000660", undefined, { market: "kr", symbol: "005930", productType: "stock" }), undefined);
  assert.equal(resolveConfirmedDeskProductType("us", "005930", undefined, { market: "kr", symbol: "005930", productType: "stock" }), undefined);
  assert.equal(resolveConfirmedDeskProductType("kr", "005930", undefined, { market: "kr", symbol: "005930", productType: null }), undefined);
});

test("미장 종목코드 정규화는 해외선물·주식 코드를 받고 공백·주입 문자열은 거부한다", () => {
  for (const code of ["6EZ26", "CUSN23", "NQZ26", "AAPL", "BRK.B"]) {
    assert.equal(normalizeDeskOverseasSymbol(code), code);
  }
  assert.equal(normalizeDeskOverseasSymbol(" nqz26 ", "overseas_fo"), "NQZ26");
  for (const bad of ["", "  ", "A B", "NQ;DROP", "../x", ".AB", "A".repeat(17)]) {
    assert.equal(normalizeDeskOverseasSymbol(bad), "", JSON.stringify(bad));
  }
  assert.equal(normalizeDeskOverseasSymbol(undefined), "");
});

test("inferDeskProductType 은 미장에서 국내 8~9자리 패턴을 추론하지 않고 명시값만 확정한다", () => {
  assert.equal(inferDeskProductType("us", "NQZ26"), undefined);
  assert.equal(inferDeskProductType("us", "NQZ2600"), undefined);
  assert.equal(inferDeskProductType("us", "6EZ26", "overseas_fo"), "overseas_fo");
  assert.equal(inferDeskProductType("us", "AAPL", "bogus"), undefined);
  // 국장 동작은 그대로다.
  assert.equal(inferDeskProductType("kr", "KR2033022D33"), "domestic_bond");
  assert.equal(inferDeskProductType("kr", "A0169000"), "domestic_fo");
  assert.equal(inferDeskProductType("kr", "005930"), undefined);
  assert.equal(inferDeskProductType("kr", "005930", "etf"), "etf");
});

test("미장 resolveConfirmedDeskProductType 은 판정 전 undefined(확인 중 잠금), product-info 도착 뒤 overseas_fo 로 확정한다", () => {
  assert.equal(resolveConfirmedDeskProductType("us", "NQZ2600", undefined, null), undefined);
  assert.equal(resolveConfirmedDeskProductType("us", "NQZ26", undefined, { market: "us", symbol: "NQZ26", productType: "overseas_fo" }), "overseas_fo");
  assert.equal(resolveConfirmedDeskProductType("us", "NQZ26", undefined, { market: "kr", symbol: "NQZ26", productType: "overseas_fo" }), undefined);
  assert.equal(resolveConfirmedDeskProductType("us", "NQZ26", "overseas_fo", null), "overseas_fo");
});
