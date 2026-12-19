import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import {
  domesticVenueFor,
  orderSubmissionTypeReason,
  overseasOrderExchangeForRoute,
  usRouteAt,
} from "./DeskTradePanel";

test("국장 주문 거래소는 세션과 브로커 능력으로 결정한다", () => {
  assert.equal(domesticVenueFor("sor_supported", "J", "NXT"), "KRX");
  assert.equal(domesticVenueFor("sor_supported", "NX", "KRX"), "NXT");
  assert.equal(domesticVenueFor("sor_supported", "UN", "KRX"), "SOR");
  assert.equal(domesticVenueFor("sor_supported", "UN", "KRX"), "SOR");
  assert.equal(domesticVenueFor("explicit_exchange", "UN", "KRX"), "KRX");
  assert.equal(domesticVenueFor("explicit_exchange", "UN", "NXT"), "NXT");
  assert.equal(domesticVenueFor("account_level", "UN", "KRX"), undefined);
  assert.equal(domesticVenueFor("account_level", "J", "KRX"), undefined);
  assert.equal(domesticVenueFor("account_level", "NX", "KRX"), undefined);
});

test("미장 신규·정정·취소 주문은 세션과 무관하게 KIS 주문 거래소 코드를 쓴다", () => {
  assert.equal(overseasOrderExchangeForRoute("NAS", "daytime-order"), "NASD");
  assert.equal(overseasOrderExchangeForRoute("NYS", "daytime-order"), "NYSE");
  assert.equal(overseasOrderExchangeForRoute("AMS", "daytime-order"), "AMEX");
  assert.equal(overseasOrderExchangeForRoute("BAQ", "daytime-order"), "NASD");
  assert.equal(overseasOrderExchangeForRoute("BAY", "daytime-order"), "NYSE");
  assert.equal(overseasOrderExchangeForRoute("BAA", "daytime-order"), "AMEX");
  assert.equal(overseasOrderExchangeForRoute("NAS", "order"), "NASD");
  assert.equal(overseasOrderExchangeForRoute("NYS", "order-resv"), "NYSE");
  assert.equal(overseasOrderExchangeForRoute("AMS", "order"), "AMEX");
});

import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { DeskOrderActivityPanel } from "./DeskFeaturePanels";
import { DeskAccountPanel } from "./DeskAccountPanel";
import { KR_PRESENTATION } from "./presentation";
import { mapAccountHoldings } from "./live/domain-factories";
import type { DeskAccount } from "./types";

test("SW-P1 DESK-42/P2: masked account and unknown cash/total with holding subtotal; complete zero and empty state", () => {
  const base: DeskAccount = { id: "fixture", broker: "합성", label: "합성", mode: "실전", accountNo: "1234567890", cash: null, cashState: "unavailable", totalEval: null, totalEvalStatus: "partial", buyAmount: 1000, evalAmount: 1200, unrealized: 200, unrealizedRate: 20, realized: null, stale: true, cachedAt: "2026-10-20T14:00:00Z" };
  const render = (account: DeskAccount) => renderToStaticMarkup(createElement(DeskAccountPanel, { presentation: KR_PRESENTATION, account, holdings: [] }));
  const html = render(base);
  assert.doesNotMatch(html, /1234567890|스냅샷|주문 액션|>0원</);
  assert.match(html, /\*{6}7890/); assert.match(html, /— · 일부 미조회/); assert.match(html, /1,200원/);
  assert.match(html, /계좌 조회 지연 · 이전 조회 자료/); assert.match(html, /10.*20/); assert.match(html, /보유종목 조회가 지연되고 있습니다/);
  assert.match(html, /실현손익<\/span><span[^>]*>—<\/span>/);
  const complete = render({ ...base, stale: false, cash: 0, cashState: "actual", totalEval: 0, totalEvalStatus: "complete", evalAmount: 0, realized: 0 });
  assert.match(complete, /실현손익<\/span><span[^>]*>0원<\/span>/); assert.match(complete, /보유종목이 없습니다/); assert.doesNotMatch(complete, /일부 미조회/);
});


test("F4 N4: missing holding amounts render dashes, and cannot become an aggregate zero", () => {
  const row = { code: "005930", name: "합성", qty: 1, avgPrice: null, lastPrice: null, evalAmount: null, pnl: null, pnlRate: null };
  const mapped = mapAccountHoldings([row], row => row.evalAmount, row => row);
  assert.equal(mapped.totalEval, null); assert.equal(mapped.holdings[0].weight, null);
  const account: DeskAccount = { id: "fixture", broker: "합성", label: "합성", mode: "실전", accountNo: "fixture", cash: null, buyAmount: null, evalAmount: null, totalEval: null, unrealized: null, unrealizedRate: null, realized: null };
  const html = renderToStaticMarkup(createElement(DeskAccountPanel, { presentation: KR_PRESENTATION, account, holdings: mapped.holdings }));
  assert.doesNotMatch(html, />0원</); assert.match(html, /실현손익<\/span><span[^>]*>—<\/span>/);
});


test("F4 N4: absent limit-order price is a dash; an actual zero remains zero", () => {
  const render = (price: number | null) => renderToStaticMarkup(createElement(DeskOrderActivityPanel, { presentation: KR_PRESENTATION, meta: { syncedAt: "09:00", authRequired: false, syncing: false }, status: { phase: "live" }, historyStatus: { phase: "live" }, orders: [{ time: "09:00", side: "매수", priceType: "지정가", price, qty: 1, openQty: 1, status: "접수" }] }));
  assert.doesNotMatch(render(null), /0원/); assert.match(render(null), /[—―]/); assert.match(render(0), /0원/);
});

test("unknown or empty exchange is never turned into NASD", () => {
  for (const value of [undefined, "", "XYZ"]) {
    assert.equal(overseasOrderExchangeForRoute(value, "order"), "");
  }
});

import { DeskTradePanel } from "./DeskTradePanel";
import { US_PRESENTATION } from "./presentation";

test("같은 주문 버튼은 시장 이름 대신 지원 주문유형 목록을 소비한다", () => {
  for (const presentation of [KR_PRESENTATION, US_PRESENTATION]) {
    for (const supportedOrderTypes of [["limit"], ["limit", "market"]]) {
      const controller = {
        state: { side: "BUY", priceType: "limit", quantity: "1", price: "100", dryRun: true },
        market: presentation.id, provider: "kiwoom", providerLabel: "키움", supportedOrderTypes,
        estimatedAmount: 100, effectivePrice: 100, displayBuyable: null, maxQuantity: 1,
      } as unknown as Parameters<typeof DeskTradePanel>[0]["controller"];
      const html = renderToStaticMarkup(createElement(DeskTradePanel, { presentation, controller }));
      assert.equal(html.includes(">시장가</button>"), supportedOrderTypes.includes("market"));
    }
  }
});

test("조회 전용 상품은 주문 입력 대신 잠금 카드만 그린다", () => {
  const controller = {
    orderUnsupported: true,
    symbolUnconfirmed: false,
    state: {},
  } as unknown as Parameters<typeof DeskTradePanel>[0]["controller"];
  const html = renderToStaticMarkup(createElement(DeskTradePanel, { presentation: KR_PRESENTATION, controller }));
  assert.match(html, /data-testid="order-ticket-unsupported"/);
  assert.match(html, /조회 전용/);
  assert.match(html, /이 상품군은 데스크 주문을 지원하지 않습니다/);
  assert.doesNotMatch(html, /주문 전송|주문 점검|매수가능|주문 가능/);
});

test("상품군 판정 전에는 확인 중 카드만 그리고 매수·매도 제출 버튼을 그리지 않으며 판정 뒤 해제된다", () => {
  const render = (orderProductPending: boolean) => renderToStaticMarkup(createElement(DeskTradePanel, {
    presentation: KR_PRESENTATION,
    controller: {
      orderProductPending, orderUnsupported: false, symbolUnconfirmed: false,
      market: "kr", provider: "kis", providerLabel: "한국투자증권", routeLabel: "자동 최선집행", supportedOrderTypes: ["limit"],
      estimatedAmount: 100, effectivePrice: 100, displayBuyable: null, maxQuantity: 1,
      state: { side: "BUY", priceType: "limit", quantity: "1", price: "100", dryRun: true },
    } as unknown as Parameters<typeof DeskTradePanel>[0]["controller"],
  }));
  const pending = render(true);
  assert.match(pending, /data-testid="order-ticket-product-pending"/);
  assert.match(pending, /확인 중/);
  assert.match(pending, /상품군 확인 중입니다/);
  assert.doesNotMatch(pending, /<button|매수|매도|주문 전송|주문 점검/);
  const released = render(false);
  assert.doesNotMatch(released, /order-ticket-product-pending|상품군 확인 중입니다/);
  assert.match(released, /<button/);
});

test("상품군 판정 조회 실패는 확인 실패 카드와 다시 확인 버튼만 그리고 제출 버튼은 그리지 않는다", () => {
  let retried = 0;
  const onRetryProductCheck = () => { retried += 1; };
  const render = (withRetry: boolean) => renderToStaticMarkup(createElement(DeskTradePanel, {
    presentation: KR_PRESENTATION,
    controller: {
      orderProductPending: true, orderProductError: "상품군 확인 실패", orderUnsupported: false, symbolUnconfirmed: false,
      market: "kr", provider: "kis", providerLabel: "한국투자증권", routeLabel: "자동 최선집행", supportedOrderTypes: ["limit"],
      estimatedAmount: 100, effectivePrice: 100, displayBuyable: null, maxQuantity: 1,
      state: { side: "BUY", priceType: "limit", quantity: "1", price: "100", dryRun: true },
      ...(withRetry ? { onRetryProductCheck } : {}),
    } as unknown as Parameters<typeof DeskTradePanel>[0]["controller"],
  }));
  const html = render(true);
  assert.match(html, /data-testid="order-ticket-product-error"/);
  assert.match(html, /확인 실패/);
  assert.match(html, /상품군을 확인하지 못했습니다/);
  assert.match(html, /다시 확인/);
  assert.equal((html.match(/<button/g) ?? []).length, 1);
  assert.doesNotMatch(html, /주문 전송|주문 점검|매수가능|order-ticket-product-pending/);
  assert.doesNotMatch(render(false), /<button/);
  // 버튼은 컨트롤러가 내려준 콜백에 그대로 연결된다.
  const tree = DeskTradePanel({ presentation: KR_PRESENTATION, controller: {
    orderProductPending: true, orderProductError: "x", onRetryProductCheck,
  } as unknown as Parameters<typeof DeskTradePanel>[0]["controller"] }) as { props: { children: unknown } };
  const found: Array<{ type?: unknown; props?: { onClick?: () => void } }> = [];
  const walk = (node: unknown): void => {
    if (!node || typeof node !== "object") return;
    if (Array.isArray(node)) { node.forEach(walk); return; }
    const element = node as { type?: unknown; props?: { children?: unknown; onClick?: () => void } };
    if (element.type === "button") found.push(element);
    walk(element.props?.children);
  };
  walk(tree);
  assert.equal(found.length, 1);
  found[0].props?.onClick?.();
  assert.equal(retried, 1);
});

test("미장 상품 기본정보(CTPF1702R) 502 실패 시 오류 문구와 다시 조회 버튼을 숨기지 않고 표시한다", () => {
  const controller = {
    orderUnsupported: false,
    symbolUnconfirmed: false,
    market: "us",
    provider: "kis",
    providerLabel: "한국투자증권",
    supportedOrderTypes: ["limit"],
    estimatedAmount: 0,
    effectivePrice: 0,
    displayBuyable: null,
    maxQuantity: 0,
    state: {
      side: "BUY",
      priceType: "limit",
      quantity: "1",
      price: "100",
      dryRun: true,
      usReference: {
        key: "k",
        daytimeSupported: null,
        holiday: false,
        note: "해외 상품 기본정보 조회 실패",
      },
    },
    retryReference: () => {},
  } as unknown as Parameters<typeof DeskTradePanel>[0]["controller"];
  const html = renderToStaticMarkup(createElement(DeskTradePanel, { presentation: US_PRESENTATION, controller }));
  assert.match(html, /data-testid="us-reference-info-error"/);
  assert.match(html, /해외 상품 기본정보 조회 실패/);
  assert.match(html, />다시 조회<\/button>/);
});

test("주간거래 시간대에 CTPF1702R 조회가 실패하면 주간주문 경로를 차단한다", () => {
  // 2026-12-11 12:00 KST (금요일 미국 주간거래 창)
  const daytimeMs = Date.parse("2026-12-11T03:00:00Z");
  const blocked = usRouteAt(
    daytimeMs,
    { key: "k", daytimeSupported: null, holiday: false, note: "해외 상품 기본정보 조회 실패" },
    true,
    "kis",
  );
  assert.equal(blocked.route, null);
  assert.equal(blocked.label, "주간거래 지원 여부 확인 실패");

  const allowed = usRouteAt(
    daytimeMs,
    { key: "k", daytimeSupported: true, holiday: false, note: null },
    true,
    "kis",
  );
  assert.equal(allowed.route, "daytime-order");
});

test("미장도 상품군 판정 전에는 같은 공용 확인 중 카드만 그리고 주문 버튼을 그리지 않는다", () => {
  const html = renderToStaticMarkup(createElement(DeskTradePanel, {
    presentation: US_PRESENTATION,
    controller: {
      orderProductPending: true, orderUnsupported: false, symbolUnconfirmed: false,
      market: "us", provider: "ls", providerLabel: "LS증권", routeLabel: "자동 최선집행", supportedOrderTypes: ["limit"],
      estimatedAmount: 100, effectivePrice: 100, displayBuyable: null, maxQuantity: 1,
      state: { side: "BUY", priceType: "limit", quantity: "1", price: "100", dryRun: true },
    } as unknown as Parameters<typeof DeskTradePanel>[0]["controller"],
  }));
  assert.match(html, /data-testid="order-ticket-product-pending"/);
  assert.match(html, /상품군 확인 중입니다/);
  assert.doesNotMatch(html, /<button|주문 전송|주문 점검/);
});


test("P2-1 holiday supported_order_types=[] reports holiday/block reason before order-type error and still blocks submit", () => {
  const disabled = orderSubmissionTypeReason({
    market: "us", priceType: "limit", supportedOrderTypes: [], disabledReason: "미국 거래일 기준 주말 휴장",
    blockReason: null, venueTypeInvalid: false,
  });
  assert.equal(disabled, "미국 거래일 기준 주말 휴장");
  assert.doesNotMatch(disabled ?? "", /주문유형/);
  const blocked = orderSubmissionTypeReason({
    market: "kr", priceType: "limit", supportedOrderTypes: [], disabledReason: null,
    blockReason: "session_unavailable", venueTypeInvalid: false,
  });
  assert.equal(blocked, "현재 거래 시간에는 주문할 수 없습니다.");
  const defaultBlocked = orderSubmissionTypeReason({
    market: "us", priceType: "limit", supportedOrderTypes: [], disabledReason: null,
    blockReason: null, venueTypeInvalid: false,
  });
  assert.equal(defaultBlocked, "현재 주문 가능한 시간이 아닙니다");
  // Real order-type mismatch (when order types are available) still keeps its message.
  assert.equal(orderSubmissionTypeReason({
    market: "kr", priceType: "market", supportedOrderTypes: ["limit"], disabledReason: null,
    blockReason: null, venueTypeInvalid: false,
  }), "현재 주문유형을 사용할 수 없습니다. 다시 선택해 주세요");
});

test("P2-1 order panel renders holiday reason without order-type error and never freezes 주문 가능 on 확인 중", () => {
  const base = {
    orderProductPending: false, orderProductError: null, orderUnsupported: false, symbolUnconfirmed: false,
    market: "us", provider: "kis", providerLabel: "한국투자증권", routeLabel: "미국 주문",
    estimatedAmount: 0, effectivePrice: 0, displayBuyable: null, maxQuantity: 0,
    transmissionVenue: "", sessionPolicy: null, liveConsentRequired: false, accountPending: false,
    resultLocked: false, resultUnlockPending: false, checkingOrders: false,
    state: {
      side: "BUY", priceType: "limit", quantity: "1", price: "100", dryRun: true, confirmLive: false,
      buyableLoading: false, buyableError: null as string | null, orderCapability: null, usReference: null,
    },
  };
  const render = (override: Record<string, unknown>) => renderToStaticMarkup(createElement(DeskTradePanel, {
    presentation: US_PRESENTATION,
    controller: { ...base, ...override } as unknown as Parameters<typeof DeskTradePanel>[0]["controller"],
  }));
  const weekend = render({
    supportedOrderTypes: [], disabledReason: "미국 거래일 기준 주말 휴장",
    submitDisabledReason: "미국 거래일 기준 주말 휴장", quantityPending: true, buyableEligible: false,
  });
  assert.doesNotMatch(weekend, /현재 주문유형을 사용할 수 없습니다/);
  assert.match(weekend, /미국 거래일 기준 주말 휴장/);
  assert.match(weekend, /주문 가능<\/span><span[^>]*>주문 불가<\/span>/);
  assert.match(weekend, /disabled=""/);
  const failed = render({
    supportedOrderTypes: ["limit"], disabledReason: null, submitDisabledReason: null,
    quantityPending: true, buyableEligible: true,
    state: { ...base.state, buyableError: "매수 가능 수량 조회 실패" },
  });
  assert.match(failed, /주문 가능<\/span><span[^>]*>조회 실패<\/span>/);
  const ineligible = render({
    supportedOrderTypes: ["limit"], disabledReason: null, submitDisabledReason: null,
    quantityPending: true, buyableEligible: false,
  });
  assert.match(ineligible, /주문 가능<\/span><span[^>]*>—<\/span>/);
  assert.doesNotMatch(ineligible, /주문 가능<\/span><span[^>]*>확인 중/);
});
