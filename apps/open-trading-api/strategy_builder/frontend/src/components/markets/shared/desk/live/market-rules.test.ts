import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { krDeskLiveAdapter } from "./kr";
import { usDeskLiveAdapter } from "./us";
import { expectedQuoteAxis, quoteAxisContext } from "./useQuoteOnlyStream";
import { KR_RULES, US_RULES, marketRulesFor } from "./market-rules";
import { deskLiveAdapterFor } from "./registry";
import type { DeskLiveOverlay } from "./types";

test("규칙과 어댑터는 조회마다 같은 모듈 객체와 함수 참조를 돌려준다", () => {
  for (const [market, rules, adapter] of [
    ["kr", KR_RULES, krDeskLiveAdapter], ["us", US_RULES, usDeskLiveAdapter],
  ] as const) {
    assert.equal(marketRulesFor(market), rules);
    assert.equal(marketRulesFor(market), marketRulesFor(market));
    assert.equal(deskLiveAdapterFor(market), adapter);
    assert.equal(deskLiveAdapterFor(market).rules, rules);
    assert.equal(marketRulesFor(market).expectedAxis, rules.expectedAxis);
    assert.equal(deskLiveAdapterFor(market).openQuoteStream, adapter.openQuoteStream);
    assert.equal(deskLiveAdapterFor(market).fetchAgents, adapter.fetchAgents);
    assert.equal(deskLiveAdapterFor(market).fetchNews, adapter.fetchNews);
    assert.equal(deskLiveAdapterFor(market).fetchCommunity, adapter.fetchCommunity);
    assert.equal(deskLiveAdapterFor(market).fetchStockInfo, adapter.fetchStockInfo);
    assert.equal(deskLiveAdapterFor(market).fetchFinancials, adapter.fetchFinancials);
    assert.equal(deskLiveAdapterFor(market).openNoticeStream, adapter.openNoticeStream);
  }
});

test("데스크 초기 세션과 권위 거래소 선택은 시장 규칙을 따른다", () => {
  assert.equal(KR_RULES.initialSession("UN"), "UN");
  assert.equal(KR_RULES.initialSession("J"), "J");
  assert.equal(US_RULES.initialSession("regular"), "");
  assert.equal(KR_RULES.authorityExchange("", null), null);
  assert.equal(KR_RULES.authorityExchange("005930", "NAS"), null);
  assert.equal(KR_RULES.authorityExchange("", null, "J"), "KRX");
  assert.equal(KR_RULES.authorityExchange("", null, "NX"), "NXT");
  assert.equal(KR_RULES.authorityExchange("", null, "UN"), "UN");
  assert.equal(KR_RULES.authorityExchange("005930", "NAS", "UN"), "UN");
  assert.equal(KR_RULES.authorityExchange("", null, "bad"), null);
  assert.equal(US_RULES.authorityExchange("", null), "NAS");
  assert.equal(US_RULES.authorityExchange("", "NYS"), "NAS");
  assert.equal(US_RULES.authorityExchange("AAPL", "NAS"), "NAS");
  assert.equal(US_RULES.authorityExchange("IBM", "NYS"), "NYS");
  assert.equal(US_RULES.authorityExchange("AAPL", null), null);
  assert.equal(KR_RULES.requiresSessionAuthority, true);
  assert.equal(US_RULES.requiresSessionAuthority, true);
});

test("예상 축·권위 문맥·세션 인자는 기존 인라인 분기와 같다", () => {
  for (const session of ["J", "NX", "UN", "daytime", "pre", "regular", "after", "closed", "bad"]) {
    for (const market of ["kr", "us"] as const) {
      const rules = marketRulesFor(market);
      assert.equal(rules.expectedAxis(session), expectedQuoteAxis(market, session));
      assert.deepEqual(rules.quoteAxisContext(session), quoteAxisContext(market, session));
    }
  }
  const closed = { state: "closed", trading_date: "2026-09-23" } as Parameters<typeof quoteAxisContext>[2];
  assert.deepEqual(US_RULES.quoteAxisContext("regular", closed), quoteAxisContext("us", "regular", closed));
  assert.equal(KR_RULES.historySession("UN"), "UN");
  assert.equal(US_RULES.historySession("regular"), "all");
  assert.equal(US_RULES.candleSession("regular", "D"), "regular");
  assert.equal(US_RULES.candleSession("regular", "1m"), "all");
  assert.equal(KR_RULES.candleSession("NX", "1m"), "NX");
});

test("마지막 스냅샷 축과 국장 코드의 엄격 허용 범위를 고정한다", () => {
  assert.deepEqual(["krx", "nxt", "unified", "bad"].map(KR_RULES.lastKnownAxis), ["J", "NX", "UN", null]);
  assert.deepEqual(["daytime", "premarket", "regular", "after", "bad"].map(US_RULES.lastKnownAxis),
    ["daytime", "premarket", "regular", "after", null]);
  assert.deepEqual(["005930", "A005930", " a005930 ", "5930", "X005930", "A00593X", "0005D0"].map(KR_RULES.lastKnownCodeAccepted),
    [true, true, true, false, false, true, true]);
});

test("세션 변경 삭제·보존 필드와 입력 불변성을 유지한다", () => {
  const input = {
    asks: [], bids: [], tape: [], tiles: [], hero: {} as DeskLiveOverlay["hero"],
    orderbookMeta: {} as DeskLiveOverlay["orderbookMeta"],
    watchlist: [{ code: "005930", price: 100, rate: 2 }],
    intraday: { points: [] }, intradayHistory: { phase: "live" },
    sessionFormingBar: null,
    auction: { expected_price: "72400" },
    candles: [], indicators: {} as DeskLiveOverlay["indicators"],
    aftermarketSupport: {} as DeskLiveOverlay["aftermarketSupport"],
  } as unknown as DeskLiveOverlay;
  const original = structuredClone(input);
  const kr = KR_RULES.resetOverlayOnSessionChange(input);
  const us = US_RULES.resetOverlayOnSessionChange(input);
  assert.deepEqual(input, original);
  for (const out of [kr, us]) {
    for (const key of ["asks", "bids", "tape", "tiles", "hero", "orderbookMeta", "auction"]) assert.equal(key in out, false);
    assert.deepEqual(out.watchlist?.map(({ price, rate }) => ({ price, rate })), [{ price: 100, rate: 2 }]);
    assert.equal(out.watchlist?.[0].quoteDisplayOnly, true);
    assert.equal(out.watchlist?.[0].quoteFrame, undefined);
    assert.equal(out.aftermarketSupport, null);
    assert.equal(out.candles, input.candles);
    assert.equal(out.indicators, input.indicators);
  }
  for (const key of ["intraday", "intradayHistory"]) assert.equal(key in kr, false);
  assert.equal("sessionFormingBar" in us, false);
  assert.equal(us.intraday, input.intraday);
  assert.equal(us.intradayHistory, input.intradayHistory);
});
