/**
 * 정정·취소 수량 계약 — 증권사 공식 명세 대조표(WTS #48)를 코드로 옮긴 입력표.
 * 명세에 없는 수량 의미는 추측하지 않고 전송 전에 막는다(fail-closed).
 */
import type { DeskOrder } from "./types";

export type OrderAmendCancelContract = {
  /** 미체결 잔량을 모르는 행도 전량 취소를 보낼 수 있는가(수량 생략·0=잔량 전부가 명세에 있는 경우) */
  cancelWithoutOpenQty: boolean;
  /** 정정 때 수량을 바꿀 수 있는가(false 면 가격만 정정) */
  modifySupportsQuantity: boolean;
  /** 부분체결된 주문도 정정할 수 있는가(명세가 부분체결 수량 기준을 밝히지 않으면 false) */
  modifyOnPartialFill: boolean;
};

const OPEN: OrderAmendCancelContract = { cancelWithoutOpenQty: true, modifySupportsQuantity: true, modifyOnPartialFill: true };

const TABLE: Record<string, OrderAmendCancelContract> = {
  "kr:kis": { cancelWithoutOpenQty: true, modifySupportsQuantity: true, modifyOnPartialFill: true },
  "kr:kiwoom": { cancelWithoutOpenQty: true, modifySupportsQuantity: true, modifyOnPartialFill: true },
  "kr:toss": { cancelWithoutOpenQty: true, modifySupportsQuantity: true, modifyOnPartialFill: false },
  "kr:ls": { cancelWithoutOpenQty: false, modifySupportsQuantity: true, modifyOnPartialFill: false },
  "us:kis": { cancelWithoutOpenQty: false, modifySupportsQuantity: true, modifyOnPartialFill: false },
  "us:ls": { cancelWithoutOpenQty: false, modifySupportsQuantity: false, modifyOnPartialFill: true },
  "us:kiwoom": { cancelWithoutOpenQty: true, modifySupportsQuantity: false, modifyOnPartialFill: true },
  "us:toss": { cancelWithoutOpenQty: true, modifySupportsQuantity: false, modifyOnPartialFill: true },
};

export function orderAmendCancelContract(market: "kr" | "us", provider?: string): OrderAmendCancelContract {
  if (!provider) return OPEN;
  // 알 수 없는 증권사는 명세가 없으므로 가장 보수적인 값으로 막는다.
  return TABLE[`${market}:${provider}`] ?? { cancelWithoutOpenQty: false, modifySupportsQuantity: false, modifyOnPartialFill: false };
}

/** 체결이 한 번도 없었음이 수량으로 확인된 주문(주문량 = 미체결 잔량 > 0). */
export function isOrderProvenUnfilled(order: Pick<DeskOrder, "qty" | "openQty" | "status">): boolean {
  return order.status !== "부분체결" && order.qty != null && order.openQty != null
    && order.openQty > 0 && order.openQty === order.qty;
}

/** 같은 주문번호가 거래소별로 나뉜 SOR 분할 주문의 행을 구분하는 키. */
export function deskOrderRowKey(order: Pick<DeskOrder, "orderNo" | "orderVenue">): string {
  const venue = order.orderVenue?.trim();
  return venue ? `${order.orderNo}:${venue.toUpperCase()}` : (order.orderNo ?? "");
}

export const CANCEL_NO_OPEN_QTY_MESSAGE = "미체결 잔량이 확인되지 않아 취소할 수 없습니다";
export const CANCEL_NOTHING_OPEN_MESSAGE = "취소할 미체결 수량이 없습니다";
export const MODIFY_PRICE_ONLY_MESSAGE = "이 증권사의 미국 정정은 가격만 변경할 수 있습니다";
export const MODIFY_PARTIAL_FILL_MESSAGE = "분할 체결된 주문은 정정할 수 없습니다. 전량 취소 후 다시 주문해 주세요";

/** 취소를 막는 이유(사용자용). 막지 않으면 null. */
export function cancelBlockReason(order: Pick<DeskOrder, "openQty">, contract: OrderAmendCancelContract): string | null {
  if (order.openQty == null) return contract.cancelWithoutOpenQty ? null : CANCEL_NO_OPEN_QTY_MESSAGE;
  return order.openQty <= 0 ? CANCEL_NOTHING_OPEN_MESSAGE : null;
}

export function canCancelOrder(order: Pick<DeskOrder, "openQty">, contract: OrderAmendCancelContract): boolean {
  return cancelBlockReason(order, contract) === null;
}

/** 정정 시작을 막는 이유(사용자용). 수량 변경 시도 검사는 modifyQuantityBlockReason. */
export function modifyBlockReason(order: Pick<DeskOrder, "qty" | "openQty" | "status">, contract: OrderAmendCancelContract): string | null {
  if (order.openQty == null) return "미체결 수량을 불러오지 못했습니다";
  if (!contract.modifyOnPartialFill && !isOrderProvenUnfilled(order)) return MODIFY_PARTIAL_FILL_MESSAGE;
  return null;
}

export function canModifyOrder(order: Pick<DeskOrder, "qty" | "openQty" | "status">, contract: OrderAmendCancelContract): boolean {
  return modifyBlockReason(order, contract) === null;
}

/** 가격만 정정하는 증권사에서 수량을 바꾸려는 시도를 막는 이유. */
export function modifyQuantityBlockReason(order: Pick<DeskOrder, "openQty">, nextQuantity: number, contract: OrderAmendCancelContract): string | null {
  return !contract.modifySupportsQuantity && order.openQty != null && nextQuantity !== order.openQty ? MODIFY_PRICE_ONLY_MESSAGE : null;
}
