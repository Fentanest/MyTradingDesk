import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { DeskOrderNumberInput, formatOrderInput, normalizeOrderInput, parseOrderPrice } from "./DeskOrderNumberInput";
import { DeskTradePanel, DeskOrderConfirmation, type DeskOrderController } from "./DeskTradePanel";
import { KR_PRESENTATION, US_PRESENTATION } from "./presentation";

test("order input: comma display and numeric price preserve empty and decimal market rules", () => {
  assert.equal(normalizeOrderInput("1,461,000", false), "1461000");
  assert.equal(parseOrderPrice("1,461,000", "kr"), 1461000);
  assert.equal(formatOrderInput("1461000"), "1,461,000");
  assert.equal(normalizeOrderInput("", false), "");
  assert.equal(formatOrderInput(""), "");
  assert.equal(parseOrderPrice("", "kr"), 0);
  // KR rejects fractions instead of turning 1.25 into 125 or silently rounding it.
  assert.equal(normalizeOrderInput("1.25", false), null);
  assert.equal(parseOrderPrice("1.25", "kr"), 0);
  assert.equal(parseOrderPrice("1,234.50", "us"), 1234.5);
  assert.equal(formatOrderInput("1234."), "1,234.");
  assert.equal(formatOrderInput("1234.50"), "1,234.50");
  assert.equal(normalizeOrderInput("12.3.4", true), null);
  assert.equal(normalizeOrderInput("-100", false), null);
});

test("order input component: paste, middle edit, selection deletion and comma-adjacent deletion keep raw values and caret", () => {
  let raw = "1461000";
  const component = () => DeskOrderNumberInput({ value: raw, placeholder: "가격", onValueChange: (value) => { raw = value; } });
  const input = {
    value: "1,461,000", selectionStart: 9, selectionEnd: 9,
    setSelectionRange(start: number, end: number) { this.selectionStart = start; this.selectionEnd = end; },
  };
  const change = (value: string, caret = value.length) => {
    input.value = value; input.setSelectionRange(caret, caret);
    component().props.onChange({ currentTarget: input });
  };
  change("2,345,678"); // paste replaces selection
  assert.equal(raw, "2345678");
  assert.equal(input.value, "2,345,678");
  change("2,3945,678", 4); // insert in middle, away from the end
  assert.equal(raw, "23945678");
  assert.equal(input.value, "23,945,678");
  assert.equal(input.selectionStart, 4);
  const key = (key: string, caret: number) => {
    input.setSelectionRange(caret, caret);
    let prevented = false;
    component().props.onKeyDown({ currentTarget: input, key, preventDefault() { prevented = true; } });
    return prevented;
  };
  assert.equal(key("ArrowLeft", 4), false); // native navigation stays native
  change("1,234");
  assert.equal(key("Backspace", 2), true);
  assert.equal(input.value, "234");
  assert.equal(input.selectionStart, 0);
  change("1,234");
  assert.equal(key("Delete", 1), true);
  assert.equal(input.value, "134");
  assert.equal(input.selectionStart, 1);
  change(""); // select-all + delete
  assert.equal(raw, "");
  assert.equal(input.selectionStart, 0);
});

function controller(market: "kr" | "us" = "kr"): DeskOrderController {
  const noop = () => {};
  return {
    market, code: "", session: "UN", provider: "kis", providerLabel: "합성 계좌", route: null, routeLabel: "시험",
    supportedOrderTypes: ["limit", "market"], brokerCapabilities: undefined, sessionPolicy: null, selectSuggestedProvider: null,
    venue: "SOR", brokerReady: false, disabledReason: "시험", submitDisabledReason: "시험",
    maxQuantity: 2000, quantityPending: false, accountPending: false, effectivePrice: 1461000, estimatedAmount: 1461000000,
    keyboardShortcutsEnabled: true, transmissionVenue: "SOR",
    state: {
      instrumentKey: "", orderCapability: null, panelVenue: null, venueManual: false, venueInvalid: false,
      confirmation: null, skipConfirmation: false, side: "BUY", priceType: "limit",
      quantity: "1000", price: "1461000", dryRun: false, confirmLive: false, lsVenue: "",
      submitting: false, actionBusy: null, message: null, error: null, buyable: null,
      buyableLoading: false, buyableError: null, buyableRetry: 0, referenceRetry: 0, quantityTouched: false, orderInputTouched: false, clockMs: 0, usReference: null, usCapability: null,
    },
    resultLocked: false, checkingOrders: false, resultUnlockPending: false, confirmResultUnlock: noop, checkOrders: async () => {},
    retryBuyable: noop, retryReference: noop, setSide: noop, setPriceType: noop, setQuantity: noop, setPrice: noop, setDryRun: noop,
    setConfirmLive: noop, setLsVenue: noop, applyRatio: noop, confirmOrder: noop, setSkipConfirmation: noop,
    submit: async () => { throw new Error("Order submission is forbidden in this test"); },
    cancel: async () => { throw new Error("Order cancellation is forbidden in this test"); },
    modify: async () => { throw new Error("Order modification is forbidden in this test"); },
  };
}

test("order guidance: background buyable states preserve messages; input changes still update them", () => {
  for (const market of ["kr", "us"] as const) {
    const ticket = controller(market);
    ticket.disabledReason = null;
    ticket.state.quantityTouched = true;
    ticket.displayBuyable = { amount: 10000, quantity: 100 };
    const render = () => renderToStaticMarkup(createElement(DeskTradePanel, { controller: ticket, presentation: market === "kr" ? KR_PRESENTATION : US_PRESENTATION }));
    const reason = () => render().match(/data-testid="desk-submit-reason"[^>]*>(.*?)<\/div>/)?.[1].replace(/<[^>]*>/g, "");
    for (const choice of ["none", "confirm", "check"]) for (const excess of [false, true]) {
      ticket.state.confirmLive = choice === "confirm";
      ticket.state.dryRun = choice === "check";
      ticket.liveConsentRequired = choice === "none";
      ticket.state.quantity = excess ? "101" : "1";
      ticket.state.buyable = ticket.displayBuyable;
      ticket.state.buyableLoading = false;
      ticket.submitDisabledReason = excess ? "매수 가능 수량을 초과했습니다" : choice === "none" ? "실전 주문 동의 또는 주문 점검을 선택해 주세요" : null;
      const expected = reason();
      for (const error of [null, "매수 가능 조회 지연", "매수 가능 수량 조회 실패"]) {
        ticket.state.buyable = null;
        ticket.state.buyableLoading = error === null;
        ticket.state.buyableError = error;
        ticket.submitDisabledReason = "매수 가능 수량 확인 중";
        assert.equal(reason(), expected, `${market}/${choice}/${excess}/${error}`);
        assert.match(render(), /class="ds-btn ds-btn--primary"[^>]*disabled=""/, "display retention never enables submission");
        assert.equal(ticket.submitDisabledReason, "매수 가능 수량 확인 중");
        if (error) assert.ok(render().includes(error), "an independent read warning remains visible");
      }
    }
    ticket.displayBuyable = null;
    ticket.state.buyable = null;
    ticket.state.buyableLoading = true;
    assert.match(reason()!, /매수 가능 수량 확인 중/, "a never-confirmed value is not invented");
    ticket.state.buyableLoading = false;
    ticket.submitDisabledReason = null;
    ticket.state.confirmLive = true;
    assert.equal(reason(), "");
    assert.doesNotMatch(render(), /class="ds-btn ds-btn--primary"[^>]*disabled=""/);
    ticket.liveConsentRequired = true;
    for (const backgroundReason of ["주문 거래소 정책 확인 중", "보유 수량 확인 중", "실시간 현재가 동기화 후 주문할 수 있습니다", "실전 주문 설정 확인 중"]) {
      ticket.submitDisabledReason = backgroundReason;
      const html = render();
      assert.match(html, /data-testid="desk-live-consent">실전 주문 동의 또는 주문 점검을 선택해 주세요/);
      assert.ok(html.includes(backgroundReason));
      assert.match(html, /class="ds-btn ds-btn--primary"[^>]*disabled=""/);
    }
  }
});

test("order ticket component: price, quantity, available and total amounts group digits; market price stays disabled", () => {
  const ticket = controller();
  const render = () => renderToStaticMarkup(createElement(DeskTradePanel, { controller: ticket, presentation: KR_PRESENTATION, availableCash: 2000000000 }));
  const html = render();
  assert.match(html, /value="1,461,000"/);
  assert.match(html, /value="1,000"/);
  assert.match(html, /2,000주/);
  assert.match(html, /1,461,000,000/);
  assert.match(html, /2,000,000,000/);
  ticket.state.priceType = "market";
  assert.match(render(), /<input[^>]*disabled=""[^>]*placeholder="시장가 체결"[^>]*value=""/);
  ticket.state.priceType = "limit";
  assert.match(render(), /value="1,461,000"/);
  const us = controller("us");
  us.state.price = "1234.50";
  assert.match(renderToStaticMarkup(createElement(DeskTradePanel, { controller: us, presentation: US_PRESENTATION })), /inputMode="decimal"[^>]*value="1,234.50"/);
});

test("order confirmation component: quantity joins existing currency grouping", () => {
  const ticket = controller();
  ticket.state.confirmation = {
    title: "합성 확인", name: "합성 종목", code: "TEST", side: "BUY", quantity: 1000,
    price: 1461000, amount: 1461000000, allowSkip: false,
    resolution: { capability: { basis: "confirmed" }, resolved_venue: "SOR", resolved_order_type_label: "지정가", resolved_order_type_code: "00" } as NonNullable<DeskOrderController["state"]["confirmation"]>["resolution"],
  };
  const html = renderToStaticMarkup(createElement(DeskOrderConfirmation, { controller: ticket }));
  assert.match(html, /1,000주/);
  assert.match(html, /1,461,000/);
  assert.match(html, /1,461,000,000/);
});
