import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import ts from "typescript";
import { ApiError, screenText } from "@/lib/api/client";
import { executionBrokerLabel, normalizeExecutionBrokerProvider } from "@/types/execution";
import { normalizeDomesticOrderCode, normalizeDomesticStockCode } from "@/lib/domestic-stock-code";
import { normalizeSymbol } from "@/lib/symbol-normalize";
import {
  buildAccountPatch, buildOrdersPatch, mapAccountHoldings, mergeOrderRows, mapDeskOrder, pendingDeskOrderStatus, orderTimeLabel,
  requireDeskOrderRows,
} from "./domain-factories";
import { errorMessage, type DeskDomainPatch, type DeskLiveContext } from "./types";

type Market = "kr" | "us";
type Call = [string, unknown[]];
// Compile the actual adapter read functions with request stubs. No API module requests,
// credentials, browser storage or network are needed, including on unexpected paths.
function harness(market: Market, broker?: string) {
  const path = `src/components/markets/shared/desk/live/${market}.ts`;
  const source = ts.createSourceFile(path, readFileSync(path, "utf8"), ts.ScriptTarget.Latest, true);
  const names = ["fetchAccount", "fetchOrders", "orderSide", "historyDeskStatus", "usHistoryDeskStatus", "normalizeSymbol"];
  const functions = source.statements.filter((node) =>
    ts.isFunctionDeclaration(node) && node.name && names.includes(node.name.text));
  assert.equal(functions.length, market === "kr" ? 4 : 3);
  const calls: Call[] = [];
  const responses: Record<string, unknown> = {};
  const errors: Record<string, unknown> = {};
  const request = (name: string) => (...args: unknown[]) => {
    calls.push([name, args]);
    if (name in errors) return Promise.reject(errors[name]);
    assert.ok(name in responses, `unexpected request: ${name}`);
    return Promise.resolve(responses[name]);
  };
  const deps = {
    normalizeSymbol,
    buildAccountPatch, buildOrdersPatch, mapAccountHoldings, mergeOrderRows, requireDeskOrderRows,
    mapDeskOrder, pendingDeskOrderStatus, orderTimeLabel, errorMessage, ApiError, screenText, normalizeDomesticOrderCode, normalizeDomesticStockCode, normalizeExecutionBrokerProvider,
    getStoredExecutionBroker: () => broker ?? (market === "kr" ? "ls" : "fixture"),
    executionBrokerLabel: market === "kr" ? executionBrokerLabel : () => "합성 브로커",
    nowTimeLabel: () => "10:11:12",
    // Deliberately different dates at one absolute instant: KST and ET must not mix.
    currentSeoulDateDigits: () => "20260925",
    recentNewYorkDateRange: (days: number) => {
      assert.equal(days, 1);
      return { start: "20260924", end: "20260924" };
    },
    orderExchangeOf: (code: string) => code.trim().toUpperCase() === "AAPL" ? "NASD" : null,
    ...Object.fromEntries([
      "getOrdersAccount", "getAccountInfo", "getPendingOrders", "getOrderHistory",
      "getOverseasBalanceSummary", "getOverseasPendingOrders", "getOverseasOrderHistory",
    ].map((name) => [name, request(name)])),
  };
  const sharedSource = ts.createSourceFile("domain-factories.ts", readFileSync("src/components/markets/shared/desk/live/domain-factories.ts", "utf8"), ts.ScriptTarget.Latest, true);
  const sharedReaders = sharedSource.statements.filter(node => ts.isFunctionDeclaration(node) && ["fetchAccountSources", "fetchDeskAccount", "fetchDeskOrders"].includes(node.name?.text ?? ""));
  assert.equal(sharedReaders.length, 3);
  const js = ts.transpileModule([...sharedReaders.map(node => node.getText(sharedSource).replace(/^export\s+/, "")), ...functions.map((node) => node.getText(source))].join("\n"), {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS },
  }).outputText;
  const readers = new Function(...Object.keys(deps), `${js}\nreturn { fetchAccount, fetchOrders };`)(
    ...Object.values(deps),
  ) as Record<"fetchAccount" | "fetchOrders", (ctx: DeskLiveContext) => Promise<DeskDomainPatch>>;
  const ctx = { code: market === "kr" ? "A005930" : " aapl ", session: market === "kr" ? "UN" : "pre", timeframe: "1m", signal: new AbortController().signal };
  const pending = market === "kr" ? "getPendingOrders" : "getOverseasPendingOrders";
  const history = market === "kr" ? "getOrderHistory" : "getOverseasOrderHistory";
  const account = market === "kr" ? "getOrdersAccount" : "getOverseasBalanceSummary";
  const envelope = (orders: unknown[]) => market === "kr" ? { data: { orders } } : { supported: true, orders };
  responses[pending] = envelope([]);
  responses[history] = envelope([]);
  responses.getAccountInfo = { data: { provider: "kiwoom", provider_display: "합성 표시명", account_no_full: "fixture-account", prod_code: "fixture-product" } };
  return { ...readers, calls, responses, errors, ctx, pending, history, account, envelope };
}

function accountFixture(market: Market, orderableQty?: number) {
  return market === "kr" ? {
    deposit: { deposit: 100, purchase_amount: 300, eval_amount: 450 as number | null, total_eval: 550, profit_loss: 150 },
    holdings: [100, 200].map((value, i) => ({ stock_code: i ? "000660" : "A005930", stock_name: `합성${i}`, quantity: 2, avg_price: 40, current_price: 50, eval_amount: value as number | null, profit_loss: 20, profit_rate: 25 })),
  } : {
    totalBuyAmount: 300, totalProfitLoss: 150, totalProfitRate: 50, realizedProfitLoss: 12,
    holdings: [100, 200].map((value, i) => ({ symbol: i ? "MSFT" : "aapl", quantity: 2, orderableQty, avgPrice: 40, currentPrice: 50, evalAmount: value as number | null, profitLoss: 20, profitRate: 25 })),
  };
}
function orderFixture(market: Market, id: string, time: string, pending = false) {
  return market === "kr" ? {
    ...(pending ? { venue: "KRX" } : { order_date: "20260925" }),
    order_no: id, order_time: time, order_type: "01", order_price: 50, order_qty: 3,
    unfilled_qty: pending ? 2 : 0, filled_qty: pending ? 1 : 3, stock_code: "A005930", status: "filled",
    order_venue: "fixture-venue", exchname: "fixture-fallback", requested_venue: "fixture-requested",
    orgordno: "fixture-original", hogagb: "fixture-price", resolved_order_type_label: "합성 유형", org_no: "fixture-org",
  } : {
    orderDate: "20260924", orderNo: id, orderTime: time, sideCode: "01", sideLabel: "매도", orderedPrice: 50, orderPrice: 50,
    orderedQty: 3, remainingQty: pending ? 2 : 0, filledQty: pending ? 1 : 3, symbol: "aapl",
    exchange: "NASD", orderBranchNo: "fixture-org", reviseCancelLabel: "", rejectReason: "",
  };
}

// SW-INT2 (원장 96): a Kiwoom deposit-only failure is 200 + unknown cash, not 0원.
test("kr: deposit-only failure shows unknown cash and partial total", async () => {
  const h = harness("kr");
  h.responses[h.account] = { provider: "kiwoom", holdings: [], deposit: { deposit: null, total_eval: null, purchase_amount: 300, eval_amount: 450, profit_loss: 150, cash_state: "unavailable", valuation_status: "partial" } };
  const patch = await h.fetchAccount(h.ctx);
  assert.equal(patch.overlay.account?.cash, null);
  assert.equal(patch.overlay.account?.cashState, "unavailable");
  assert.equal(patch.overlay.account?.totalEvalStatus, "partial");
  h.responses[h.account] = { provider: "kiwoom", holdings: [], deposit: { deposit: 100, total_eval: 550, purchase_amount: 300, eval_amount: 450, profit_loss: 150, cash_state: "actual", valuation_status: "complete" } };
  assert.equal((await h.fetchAccount(h.ctx)).overlay.account?.totalEvalStatus, undefined);
});

test("kr: Toss orderable cash label and unavailable reason follow provider", async () => {
  const h = harness("kr");
  const base = { deposit: { deposit: 100, purchase_amount: 300, eval_amount: 450, total_eval: 550, profit_loss: 150 }, holdings: [] };
  h.responses[h.account] = { ...base, provider: "toss", deposit: { ...base.deposit, deposit: 250, total_eval: 700, cash_state: "actual" } };
  const complete = await h.fetchAccount(h.ctx);
  assert.equal(complete.overlay.account?.cash, 250);
  assert.equal(complete.overlay.account?.cashState, "actual");
  assert.equal(complete.overlay.account?.totalEvalStatus, "complete");
  assert.equal(complete.overlay.account?.cashLabel, "주문가능 현금");
  assert.match(complete.partialNote ?? "", /주문가능 현금 기준/);

  h.responses[h.account] = { ...base, provider: "toss", deposit: { ...base.deposit, deposit: undefined, cash_state: "unavailable", cash_reason: "KRW buying power request failed" } };
  const partial = await h.fetchAccount(h.ctx);
  assert.equal(partial.overlay.account?.cash, null);
  assert.equal(partial.overlay.account?.cashState, "unavailable");
  assert.equal(partial.overlay.account?.cashReason, "KRW buying power request failed");
  assert.equal(partial.overlay.account?.totalEvalStatus, "partial");
  assert.equal(partial.overlay.account?.totalEval, 550);
  assert.match(partial.partialNote ?? "", /주문가능 현금 확인 불가/);
});

for (const market of ["kr", "us"] as const) {
  test(`${market}: account requests preserve exact arguments and account/holding/position values`, async () => {
    const h = harness(market);
    h.responses[h.account] = accountFixture(market, 0);
    const result = await h.fetchAccount(h.ctx);
    assert.deepEqual(h.calls, [[h.account, market === "kr" ? [] : ["NASD", "USD", undefined, "pre"]], ["getAccountInfo", []]]);
    assert.deepEqual(result.overlay.holdings, [100, 200].map((value, i) => ({
      code: market === "kr" ? (i ? "000660" : "005930") : (i ? "MSFT" : "AAPL"),
      name: market === "kr" ? `합성${i}` : (i ? "MSFT" : "aapl"), qty: 2, avgPrice: 40,
      lastPrice: 50, evalAmount: value, pnl: 20, pnlRate: 25, weight: i ? 66.7 : 33.3,
    })));
    assert.deepEqual(result.overlay.myPosition, { qty: 2, orderableQty: market === "kr" ? 2 : 0, avgPrice: 40, lastPrice: 50, pnl: 20, pnlRate: 25 });
    assert.deepEqual(result.overlay.account, {
      id: market === "kr" ? "kis-real" : "fixture-us", broker: market === "kr" ? "키움증권" : "합성 표시명",
      label: market === "kr" ? "키움증권" : "합성 브로커 해외", mode: "실전",
      accountNo: "fixture-account", productCode: "fixture-product", cash: market === "kr" ? 100 : null,
      buyAmount: 300, evalAmount: market === "kr" ? 450 : 300, totalEval: market === "kr" ? 550 : null,
      unrealized: 150, unrealizedRate: 50, realized: market === "kr" ? null : 12,
      ...(market === "us" ? { cashState: "unavailable", totalEvalStatus: "partial", cachedAt: undefined, stale: undefined, staleReason: undefined } : {}),
    });
    assert.equal(result.partialNote, market === "kr" ? "실현손익 자료 없음" : "현금 미조회 · 일부 평가");
  });

  test(`${market}: account fallback, empty holdings and source failure remain unchanged`, async () => {
    const h = harness(market);
    const fixture = accountFixture(market, undefined);
    h.responses[h.account] = fixture;
    h.errors.getAccountInfo = new Error("합성 정보 실패");

    assert.equal((await h.fetchAccount(h.ctx)).overlay.myPosition?.orderableQty, 2);
    fixture.holdings = [];
    const empty = await h.fetchAccount(h.ctx);
    assert.deepEqual(empty.overlay.holdings, []);
    assert.equal(empty.overlay.myPosition, null);
    assert.equal(empty.overlay.account?.broker, market === "kr" ? "LS증권" : "합성 브로커");
    assert.equal(empty.overlay.account?.accountNo, "—");
    const failure = new Error("합성 잔고 실패");
    h.errors[h.account] = failure;
    await assert.rejects(h.fetchAccount(h.ctx), (error) => error === failure);
  });

  test(`${market}: order request arguments/date/PDNO and pending precedence/anonymous rows survive`, async () => {
    const h = harness(market);
    h.responses[h.history] = h.envelope([orderFixture(market, "same", "090000"), orderFixture(market, "", "100000")]);
    h.responses[h.pending] = h.envelope([orderFixture(market, "same", "110000", true), orderFixture(market, "", "120000", true)]);
    const result = await h.fetchOrders(h.ctx);
    assert.deepEqual(h.calls, market === "kr"
      ? [[h.pending, []], [h.history, [{ dateFrom: "20260925", dateTo: "20260925" }]]]
      : [[h.pending, ["%", undefined, "pre"]], [h.history, ["", "%", "20260924", "20260924", undefined, "pre"]]]);
    const orders = result.overlay.orders!;
    // Domestic date-less pending rows belong to the requested KST day.
    // Both markets merge the same dated identity, keeping pending venue/quantity.
    assert.deepEqual(orders.map((row) => [row.orderNo, row.time, row.status, row.openQty]), [["", "12:00:00", "부분체결", 2], ["same", "11:00:00", "부분체결", 2], ["", "10:00:00", "체결", 0]]);
    assert.deepEqual(orders[1], {
      time: "11:00:00", side: "매도", priceType: "지정가", price: 50, qty: 3, openQty: 2,
      status: "부분체결", orderNo: "same", orderDate: market === "kr" ? "20260925" : "20260924", code: market === "kr" ? "005930" : "AAPL",
      ...(market === "kr" ? { orderVenue: "KRX", requestedVenue: "fixture-requested", originalOrderNo: "fixture-original", brokerPriceType: "fixture-price", priceTypeLabel: "합성 유형", orgNo: "fixture-org" } : { orderVenue: "NASD", fromPending: true }),
    });
    assert.deepEqual(result.overlay.orderMeta, { authRequired: false, syncing: false, syncedAt: "10:11:12 동기화" });
    assert.deepEqual(result.overlay.orderHistory, { phase: "live" });
    assert.equal(result.partialNote, market === "kr" ? undefined : "");
  });

  test(`${market}: empty, partial and total failure retain messages and failure identity`, async () => {
    const h = harness(market);
    assert.deepEqual((await h.fetchOrders(h.ctx)).overlay.orders, []);
    const failure = new Error("합성 실패");
    h.errors[h.pending] = failure;
    assert.equal((await h.fetchOrders(h.ctx)).partialNote, "미체결 조회 실패 — 당일 이력만 표시 (합성 실패)");
    h.errors[h.history] = new Error("이력 실패");
    await assert.rejects(h.fetchOrders(h.ctx), (error) => error === failure);
    delete h.errors[h.pending];
    const partial = await h.fetchOrders(h.ctx);
    assert.equal(partial.partialNote, "당일 이력 조회 실패 — 미체결만 표시 (이력 실패)");
    assert.deepEqual(partial.overlay.orderHistory, { phase: "failed", reason: "당일 이력 조회 실패 — 이력 실패" });
    delete h.errors[h.history];
    h.responses[h.pending] = market === "kr" ? {} : { supported: false, message: "합성 미지원" };
    assert.equal((await h.fetchOrders(h.ctx)).partialNote, market === "kr"
      ? "미체결 조회 실패 — 당일 이력만 표시 (미체결 조회 응답이 비어 있습니다)"
      : "미체결 조회 실패 — 당일 이력만 표시 (합성 미지원)");
  });

  test(`${market}: 401/403 preserve each market's existing authentication policy`, async () => {
    for (const status of [401, 403]) {
      for (const side of ["pending", "history"] as const) {
        const h = harness(market);
        const failure = new ApiError(status, "합성 인증 실패");
        h.errors[h[side]] = failure;
        const result = await h.fetchOrders(h.ctx);
        if (market === "kr") {
          assert.deepEqual(result, { overlay: { orderMeta: { authRequired: true, syncing: false, syncedAt: "10:11:12 인증 필요" }, orderHistory: { phase: "failed", reason: "인증 필요" } }, partialNote: "인증 오류 — 주문 목록 표시 불가" });
        } else {
          assert.equal(result.overlay.orderMeta?.authRequired, false);
          assert.deepEqual(result.overlay.orders, []);
          assert.match(result.partialNote!, /합성 인증 실패/);
          h.errors[h[side === "pending" ? "history" : "pending"]] = failure;
          await assert.rejects(h.fetchOrders(h.ctx), (error) => error === failure);
        }
      }
    }
  });
}

test("US: missing exchange prevents account request while account-wide orders still run (D519)", async () => {
  const h = harness("us");
  await assert.rejects(h.fetchAccount({ ...h.ctx, code: "UNKNOWN" }), /거래소 확인 필요/);
  assert.deepEqual(h.calls, []);
  const ordersPatch = await h.fetchOrders({ ...h.ctx, code: "UNKNOWN" });
  assert.equal(ordersPatch.partialNote, "");
  assert.deepEqual(h.calls, [
    [h.pending, ["%", undefined, "pre"]],
    [h.history, ["", "%", "20260924", "20260924", undefined, "pre"]],
  ]);
  h.responses[h.account] = null;
  await assert.rejects(h.fetchAccount(h.ctx), /해외 잔고 조회 실패/);
});

test("US: kiwoom sends the same ET range without a +1 day branch (gateway adds the KST covering day), keeps account-wide scope and drops wildcard venue (D519)", async () => {
  const h = harness("us", "kiwoom");
  h.responses[h.pending] = h.envelope([{ ...orderFixture("us", "k1", "100000", true), exchange: "%", symbol: "MSFT" }]);
  h.responses[h.history] = h.envelope([{ ...orderFixture("us", "k2", "090000"), exchange: "ALL", symbol: "NVDA" }]);
  const patch = await h.fetchOrders(h.ctx);
  assert.deepEqual(h.calls, [
    [h.pending, ["%", undefined, "pre"]],
    [h.history, ["", "%", "20260924", "20260924", undefined, "pre"]],
  ]);
  assert.equal(patch.partialNote, "");
  assert.deepEqual(patch.overlay.orders?.map((row) => [row.code, row.orderVenue]), [
    ["MSFT", undefined],
    ["NVDA", undefined],
  ]);
});

test("holdings mapping preserves zero/negative total weights and input rows", () => {
  for (const values of [[0, 0], [-100, 50]]) {
    const rows = values.map((evalAmount) => Object.freeze({ evalAmount }));
    const before = structuredClone(rows);
    const result = mapAccountHoldings(rows, (row) => row.evalAmount, (row) => ({ code: "fixture", name: "합성", qty: 1, avgPrice: 1, lastPrice: 1, evalAmount: row.evalAmount, pnl: 0, pnlRate: 0 }));
    assert.deepEqual(result.holdings.map((row) => row.weight), [0, 0]);
    assert.deepEqual(rows, before);
  }
});


test("us: Toss includes verified cash and keeps stock total when cash is unavailable", async () => {
 const h = harness("us");
 h.responses.getAccountInfo = { data: { provider: "toss", provider_display: "토스증권" } };
 h.responses[h.account] = { ...accountFixture("us", 0), cashAmount: 250.5, totalEvaluation: 550.5, totalEvaluationStatus: "complete" };
 let result = await h.fetchAccount(h.ctx);
 assert.equal(result.overlay.account?.cash, 250.5);
 assert.equal(result.overlay.account?.evalAmount, 300);
 assert.equal(result.overlay.account?.totalEval, 550.5);
 assert.equal(result.overlay.account?.totalEvalStatus, "complete");
 h.responses[h.account] = { ...accountFixture("us", 0), cashAmount: null, totalEvaluation: 300, totalEvaluationStatus: "partial" };
 result = await h.fetchAccount(h.ctx);
 assert.equal(result.overlay.account?.cash, null);
 assert.equal(result.overlay.account?.totalEval, 300);
 assert.equal(result.overlay.account?.totalEvalStatus, "partial");
});


test("F3 B1: domestic pending with no date replaces same-day history and keeps original venue", async () => {
  const h = harness("kr");
  h.responses[h.history] = h.envelope([{ ...orderFixture("kr", "7", "090000"), unfilled_qty: 3 }]);
  h.responses[h.pending] = h.envelope([{ ...orderFixture("kr", "7", "090000", true), venue: "NXT", unfilled_qty: 3 }]);
  const rows = (await h.fetchOrders(h.ctx)).overlay.orders!;
  assert.equal(rows.length, 1);
  assert.equal(rows.filter(row => (row.openQty ?? 0) > 0).length, 1);
  assert.equal(rows[0].orderVenue, "NXT");
  assert.equal(rows[0].orderDate, "20260925");
  const us = harness("us");
  us.responses[us.history] = us.envelope([{ ...orderFixture("us", "7", "090000"), orderDate: "20260923" }]);
  us.responses[us.pending] = us.envelope([orderFixture("us", "7", "090000", true)]);
  assert.equal((await us.fetchOrders(us.ctx)).overlay.orders!.length, 2);
});

test("read pipeline keeps stale KR rejection and US partial rows with cached time", async () => {
  const kr = harness("kr");
  kr.responses[kr.pending] = { ...kr.envelope([orderFixture("kr", "stale", "090000", true)]), stale: true, stale_reason: "이전 자료" };
  const domestic = await kr.fetchOrders(kr.ctx);
  assert.deepEqual(domestic.overlay.orders, []);
  assert.equal(domestic.retainOrders, true);
  assert.match(domestic.partialNote!, /미체결 조회 지연/);

  const us = harness("us");
  us.responses[us.pending] = { ...us.envelope([orderFixture("us", "partial", "090000", true)]), partial: true, cachedAt: "09:01:00" };
  us.responses[us.history] = { supported: false, message: "합성 미지원" };
  const overseas = await us.fetchOrders(us.ctx);
  assert.equal(overseas.overlay.orders?.[0].orderNo, "partial");
  assert.equal(overseas.retainOrders, true);
  assert.equal(overseas.overlay.orderMeta?.syncedAt, "09:01:00 일부 조회 확인 중");
  assert.equal(overseas.overlay.orderHistory?.phase, "unsupported");
});


test("normalized account inputs preserve missing valuation and explicit null totals", async () => {
  for (const market of ["kr", "us"] as const) {
    const h = harness(market);
    const fixture = accountFixture(market);
    if ("deposit" in fixture) {
      fixture.deposit!.eval_amount = null;
      (fixture.holdings[0] as { eval_amount: number | null }).eval_amount = null;
    } else {
      fixture.holdings[0].evalAmount = null;
    }
    h.responses[h.account] = fixture;
    const patch = await h.fetchAccount(h.ctx);
    assert.equal(patch.overlay.account?.evalAmount, null);
    assert.deepEqual(patch.overlay.holdings?.map(row => row.weight), [null, null]);
    assert.equal(patch.overlay.myPosition?.orderableQty, 2);
  }
});

test("normalized US orders keep unknown quantities and rejection ahead of fills", async () => {
  const h = harness("us");
  h.responses[h.pending] = h.envelope([
    { ...orderFixture("us", "unknown", "100000", true), orderedQty: null, remainingQty: null, filledQty: null, orderPrice: 0 },
    { ...orderFixture("us", "rejected", "110000", true), remainingQty: 0, filledQty: 3, rejectReason: "fixture rejection" },
  ]);
  const orders = (await h.fetchOrders(h.ctx)).overlay.orders!;
  assert.equal(orders[0].status, "거부");
  assert.equal(orders[1].status, "접수");
  assert.equal(orders[1].qty, null);
  assert.equal(orders[1].openQty, null);
  assert.equal(orders[1].price, null);
  assert.equal(orders[1].priceType, "시장가");
  assert.equal(orders[1].fromPending, true);
  assert.equal("orderPrice" in orders[1], false);
});
