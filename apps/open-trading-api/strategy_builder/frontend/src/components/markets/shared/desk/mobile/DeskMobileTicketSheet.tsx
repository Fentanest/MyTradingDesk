"use client";

import { useEffect } from "react";
import { Minus, Plus, X } from "@/generated/frontend-shared/ui/icons";
import { DeskPanelBoundary } from "../DeskPanelBoundary";
import { DeskTradePanel } from "../DeskTradePanel";
import type { DeskController } from "../useDeskController";

export function DeskMobileTicketSheet({
  controller,
  open,
  onClose,
}: {
  controller: DeskController;
  open: boolean;
  onClose: () => void;
}) {
  useEffect(() => {
    if (!open) return;
    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    return () => {
      document.body.style.overflow = previousOverflow;
    };
  }, [open]);

  if (!open) return null;
  const { orderController, presentation: P } = controller;
  const parsedQuantity = Number.parseInt(orderController.state.quantity.replaceAll(",", ""), 10);
  const quantity = Number.isNaN(parsedQuantity) ? 0 : parsedQuantity;
  const bestAsk = controller.askLevels?.at(-1)?.px;
  const bestBid = controller.bidLevels?.[0]?.px;
  const selectPrice = (price: number) => {
    orderController.setPriceType("limit");
    orderController.setPrice(String(price));
  };

  return (
    <div className="ds-mobile-ticket-layer ds-m-sheet-layer" role="presentation" data-testid="desk-mobile-ticket">
      <button type="button" className="ds-mobile-menu-backdrop ds-m-sheet-backdrop" onClick={onClose} aria-label="주문 티켓 닫기" />
      <section className="ds-mobile-ticket-sheet ds-m-sheet" role="dialog" aria-modal="true" aria-label="주문 티켓">
        <header className="ds-mobile-menu-head">
          <div>
            <span className="ds-eyebrow">주문 티켓</span>
            <strong>{controller.active?.name ?? controller.selected} · {controller.selected}</strong>
          </div>
          <button type="button" className="ds-icon-btn" onClick={onClose} aria-label="주문 티켓 닫기">
            <X className="ds-icon ds-icon--md" />
          </button>
        </header>
        <div className="ds-mobile-ticket-scroll">
          {controller.orderController.orderUnsupported || controller.orderController.orderProductPending ? null : (
            <>
              <div className="ds-mobile-best-prices">
                {bestAsk != null ? <button type="button" className="ds-btn ds-btn--secondary" onClick={() => selectPrice(bestAsk)}>최우선 매도 {P.price(bestAsk)}</button> : null}
                {bestBid != null ? <button type="button" className="ds-btn ds-btn--secondary" onClick={() => selectPrice(bestBid)}>최우선 매수 {P.price(bestBid)}</button> : null}
              </div>
              <div className="ds-mobile-quantity-stepper" aria-label="주문 수량 조절">
                {/* 스테퍼가 만드는 수량은 항상 1주 이상이고, 빈 입력 표시는 제출 의미와 같은 0주다. */}
                <button type="button" className="ds-icon-btn" onClick={() => orderController.setQuantity(String(Math.max(1, quantity - 1)))} aria-label="수량 줄이기"><Minus className="ds-icon ds-icon--md" /></button>
                <span><small>현재 수량</small><strong>{P.qty(quantity)}주</strong></span>
                <button type="button" className="ds-icon-btn" onClick={() => orderController.setQuantity(String(Math.max(1, quantity + 1)))} aria-label="수량 늘리기"><Plus className="ds-icon ds-icon--md" /></button>
              </div>
            </>
          )}
          <DeskPanelBoundary label="주문 티켓" resetKey={controller.selected}>
            <DeskTradePanel presentation={P} controller={orderController} availableCash={controller.merged.account?.cash ?? null} />
          </DeskPanelBoundary>
        </div>
      </section>
    </div>
  );
}
