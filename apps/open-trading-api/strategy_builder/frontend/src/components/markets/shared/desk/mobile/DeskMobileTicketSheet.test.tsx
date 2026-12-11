import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { KR_PRESENTATION } from "../presentation";
import { DeskMobileTicketSheet } from "./DeskMobileTicketSheet";
import type { DeskController } from "../useDeskController";

test("조회 전용 모바일 티켓은 최우선 호가·수량 스테퍼를 숨기고 잠금 카드만 그린다", () => {
  const orderController = {
    orderUnsupported: true,
    state: { quantity: "0" },
    setPriceType() {},
    setPrice() {},
    setQuantity() {},
  };
  const controller = {
    orderController,
    presentation: KR_PRESENTATION,
    active: { name: "국고채" },
    selected: "KR2033022D33",
    askLevels: [{ px: 100 }],
    bidLevels: [{ px: 99 }],
    merged: { account: null },
  } as unknown as DeskController;
  const html = renderToStaticMarkup(createElement(DeskMobileTicketSheet, {
    controller,
    open: true,
    onClose() {},
  }));
  assert.doesNotMatch(html, /최우선 매도|최우선 매수|현재 수량|수량 줄이기|수량 늘리기/);
  assert.match(html, /data-testid="order-ticket-unsupported"/);
  assert.match(html, /이 상품군은 데스크 주문을 지원하지 않습니다/);
});

test("상품군 확인 중 모바일 티켓은 호가·수량 스테퍼를 숨기고 확인 중 카드만 그린다", () => {
  const orderController = {
    orderUnsupported: false,
    orderProductPending: true,
    state: { quantity: "1" },
    setPriceType() {},
    setPrice() {},
    setQuantity() {},
  };
  const controller = {
    orderController,
    presentation: KR_PRESENTATION,
    active: { name: "57JBHH" },
    selected: "57JBHH",
    askLevels: [{ px: 100 }],
    bidLevels: [{ px: 99 }],
    merged: { account: null },
  } as unknown as DeskController;
  const html = renderToStaticMarkup(createElement(DeskMobileTicketSheet, { controller, open: true, onClose() {} }));
  assert.doesNotMatch(html, /최우선 매도|최우선 매수|현재 수량|수량 줄이기|수량 늘리기/);
  assert.match(html, /data-testid="order-ticket-product-pending"/);
  assert.match(html, /확인 중/);
});

test("상품군 확인 실패 모바일 티켓은 스테퍼·최우선가를 숨기고 확인 실패 카드만 그린다", () => {
  const orderController = {
    orderUnsupported: false,
    orderProductPending: true,
    orderProductError: "상품군 확인 실패",
    onRetryProductCheck() {},
    state: { quantity: "1" },
    setPriceType() {},
    setPrice() {},
    setQuantity() {},
  };
  const controller = {
    orderController,
    presentation: KR_PRESENTATION,
    active: { name: "57JBHH" },
    selected: "57JBHH",
    askLevels: [{ px: 100 }],
    bidLevels: [{ px: 99 }],
    merged: { account: null },
  } as unknown as DeskController;
  const html = renderToStaticMarkup(createElement(DeskMobileTicketSheet, { controller, open: true, onClose() {} }));
  assert.doesNotMatch(html, /최우선 매도|최우선 매수|현재 수량|수량 줄이기|수량 늘리기/);
  assert.match(html, /data-testid="order-ticket-product-error"/);
  assert.match(html, /상품군을 확인하지 못했습니다/);
  assert.match(html, /다시 확인/);
});
