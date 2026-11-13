import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import type { DeskAccount, DeskHolding } from "../types";
import { deskPortfolioQuoteCodes, revalueDeskPortfolio } from "./account-live";
import type { DeskLiveQuoteSnapshot } from "./types";

const account: DeskAccount = {
  id: "test",
  broker: "LS",
  label: "LS",
  mode: "실전",
  accountNo: "***",
  cash: 1_000,
  buyAmount: 2_000,
  evalAmount: 2_200,
  totalEval: 3_200,
  unrealized: 200,
  unrealizedRate: 10,
  realized: 0,
};

const holdings: DeskHolding[] = [
  {
    code: "005930",
    name: "삼성전자",
    qty: 2,
    avgPrice: 1_000,
    lastPrice: 1_100,
    evalAmount: 2_200,
    pnl: 200,
    pnlRate: 10,
    weight: 100,
  },
];

function quote(axis: DeskLiveQuoteSnapshot["axis"], price: number): DeskLiveQuoteSnapshot {
  return {
    kind: "live_tick",
    code: "005930",
    price,
    change: 0,
    changeRate: 0,
    strength: null,
    tradeTime: "",
    ts: 1,
    axis,
    tradingDate: null,
    source: "ls_sse",
    priceDate: "",
    quotedAt: 1,
    observedAt: null,
    staleReason: "",
    durableAt: null,
  };
}

test("워치리스트 밖 보유종목도 기존 quote 연결 구독 집합에 포함한다", () => {
  assert.deepEqual(
    deskPortfolioQuoteCodes(
      [{ code: "000660" }, { code: "005930" }],
      [{ code: "AAPL" }, { code: "005930" }],
      "TSLA",
    ),
    ["000660", "005930", "AAPL", "TSLA"],
  );
});

test("보유 수량은 유지하고 같은 국장 세션 틱으로 평가와 계좌 delta를 갱신한다", () => {
  const result = revalueDeskPortfolio({
    market: "kr",
    session: "UN",
    account,
    holdings,
    myPosition: { qty: 2, orderableQty: 1, avgPrice: 1_000, lastPrice: 1_100, pnl: 200, pnlRate: 10 },
    selectedCode: "005930",
    quotes: { "005930": quote("UN", 1_200) },
    streamAlive: true,
  });

  assert.equal(result.holdings?.[0].qty, 2);
  assert.equal(result.holdings?.[0].evalAmount, 2_400);
  assert.equal(result.holdings?.[0].pnl, 400);
  assert.ok(Math.abs((result.holdings?.[0].pnlRate ?? 0) - 20) < 1e-9);
  assert.equal(result.account?.totalEval, 3_400);
  assert.equal(result.account?.unrealized, 400);
  assert.equal(result.account?.valuationLive, true);
  assert.equal(result.myPosition?.orderableQty, 1);
  assert.equal(result.myPosition?.lastPrice, 1_200);
});

test("다른 거래소 축과 죽은 스트림은 계좌 스냅샷을 덮지 않는다", () => {
  for (const [axis, alive] of [["NX", true], ["UN", false]] as const) {
    const result = revalueDeskPortfolio({
      market: "kr",
      session: "UN",
      account,
      holdings,
      myPosition: null,
      selectedCode: "005930",
      quotes: { "005930": quote(axis, 1_500) },
      streamAlive: alive,
    });
    assert.equal(result.holdings, holdings);
    assert.equal(result.account, account);
  }
});

test("공식 종가 REST snapshot은 스트림이 살아도 계좌 평가로 승격하지 않는다", () => {
  const close = {
    ...quote("UN", 1_500),
    kind: "snapshot" as const,
    source: "daily_close",
    ts: 0,
    priceDate: "2026-09-18",
    quotedAt: null,
  };
  const result = revalueDeskPortfolio({
    market: "kr",
    session: "UN",
    account,
    holdings,
    myPosition: null,
    selectedCode: "005930",
    quotes: { "005930": close },
    streamAlive: true,
  });
  assert.equal(result.holdings, holdings);
  assert.equal(result.account, account);
});

test("미장 pre 탭은 premarket 자기서술 프레임만 받는다", () => {
  const usHolding = [{ ...holdings[0], code: "AAPL" }];
  const result = revalueDeskPortfolio({
    market: "us",
    session: "pre",
    account,
    holdings: usHolding,
    myPosition: null,
    selectedCode: "AAPL",
    quotes: { AAPL: { ...quote("premarket", 1_250), code: "AAPL" } },
    streamAlive: true,
  });

  assert.equal(result.holdings?.[0].lastPrice, 1_250);
  assert.equal(result.account?.valuationLive, true);
});


test("P8 UI-044: 보유목록이 비거나 선택 종목이 바뀌면 이전 포지션을 표시하지 않는다", () => {
  const old = { qty: 2, orderableQty: 1, avgPrice: 1_000, lastPrice: 1_100, pnl: 200, pnlRate: 10 };
  for (const [rows, selected] of [[[], "005930"], [holdings, "000660"]] as const) {
    const result = revalueDeskPortfolio({ market: "kr", session: "UN", account, holdings: [...rows], myPosition: old, selectedCode: selected, quotes: {}, streamAlive: false });
    assert.equal(result.myPosition, null);
    assert.deepEqual(result.holdings, rows);
  }
});


test("F4 N4: absent holding amounts and aggregate deltas remain unknown after live quote", () => {
  const missing = { ...holdings[0], avgPrice: null, lastPrice: null, evalAmount: null, pnl: null, pnlRate: null, weight: null };
  const result = revalueDeskPortfolio({ market: "kr", session: "UN", account: { ...account, evalAmount: null, unrealized: null }, holdings: [missing], myPosition: null, selectedCode: "005930", quotes: { "005930": quote("UN", 1_200) }, streamAlive: true });
  assert.equal(result.holdings?.[0].lastPrice, 1_200);
  assert.equal(result.holdings?.[0].pnl, null);
  assert.equal(result.holdings?.[0].pnlRate, null);
  assert.equal(result.account?.evalAmount, null);
  assert.equal(result.account?.unrealized, null);
  assert.equal(result.account?.totalEval, null);
});
