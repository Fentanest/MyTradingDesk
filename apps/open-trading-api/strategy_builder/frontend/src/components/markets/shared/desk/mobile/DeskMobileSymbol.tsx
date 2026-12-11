"use client";

import { usExchangeLabel } from "../presentation";
import { useCallback, useEffect, useRef, useState } from "react";
import { ArrowLeft, Expand, Minimize2 } from "@/generated/frontend-shared/ui/icons";
import type { ThemeName } from "@/generated/frontend-shared/design/tokens";
import type { LsMarketStatus, LsRealtimeVI } from "@/lib/api/market";
import { useSheetHistory } from "@/hooks/useSheetHistory";
import { DsConfirmSheet } from "@/components/ui/DsConfirmSheet";
import { MarketStatusBanner } from "@/components/markets/shared/MarketStatusBanner";
import { VIBadge } from "@/components/markets/shared/VIBadge";
import { DeskAccountPanel } from "../DeskAccountPanel";
import { DeskChartPanel } from "../DeskChartPanel";
import { DeskEmptyCard } from "../DeskEmptyState";
import {
  DeskCommunityPanel,
  DeskIntradayPanel,
  DeskOrderActivityPanel,
  DeskStockInfoPanel,
  DeskTechnicalPanel,
  type DeskOrderMutationConfirmation,
} from "../DeskFeaturePanels";
import { DeskFinancialsPanel } from "../DeskFinancialsPanel";
import { isNonStockProductInfo } from "../DeskProductInfoSection";
import { DeskFlowPanel } from "../DeskFlowPanel";
import { DeskPanelBoundary } from "../DeskPanelBoundary";
import { DeskRetryButton, DeskOrderBook, DeskOrderbookMetaStrip, DeskTape, deskDirClass } from "../DeskPanels";
import type { DeskMobileTab, DeskMobileTabId } from "../types";
import type { DeskController } from "../useDeskController";
import { DeskMobileTabs } from "./DeskMobileTabs";
import { DeskMobileTicketSheet } from "./DeskMobileTicketSheet";
import { aftermarketSupportMessage } from "@/lib/api/aftermarket-support";

function DeskMobileOrders({ controller }: { controller: DeskController }) {
  const {
    open: confirmationOpen,
    openSheet: openConfirmation,
    closeSheet: closeConfirmation,
  } = useSheetHistory("desk-order-confirm");
  // 라이브·주문·세션 파생 상태가 아니라 동기 window.confirm을 시트 Promise로
  // 바꾸는 원 지시서 §5-4-15의 최소 표현 어댑터다.
  const [request, setRequest] = useState<DeskOrderMutationConfirmation | null>(null);
  const resolverRef = useRef<((accepted: boolean) => void) | null>(null);

  const requestConfirmation = useCallback((next: DeskOrderMutationConfirmation) => {
    resolverRef.current?.(false);
    return new Promise<boolean>((resolve) => {
      resolverRef.current = resolve;
      setRequest(next);
      openConfirmation();
    });
  }, [openConfirmation]);

  const settle = useCallback((accepted: boolean) => {
    const resolve = resolverRef.current;
    resolverRef.current = null;
    setRequest(null);
    resolve?.(accepted);
    closeConfirmation();
  }, [closeConfirmation]);

  useEffect(() => {
    if (confirmationOpen || !request) return;
    const resolve = resolverRef.current;
    resolverRef.current = null;
    resolve?.(false);
  }, [confirmationOpen, request]);

  useEffect(() => () => resolverRef.current?.(false), []);

  return (
    <>
      <DeskOrderActivityPanel
        presentation={controller.presentation}
        selectedCode={controller.selected}
        orders={controller.merged.orders}
        meta={controller.merged.orderMeta}
        status={controller.slot("orders")}
        historyStatus={controller.overlay.orderHistory ?? { phase: "pending", reason: "이력 동기화 중" }}
        onCancel={controller.orderController.cancel}
        onModify={controller.orderController.modify}
        mutationBusy={controller.orderController.state.actionBusy}
        mutationDisabledReason={controller.orderController.disabledReason}
        requestConfirmation={requestConfirmation}
        reconcileOperations={controller.orderController.reconcile?.status?.operations}
      />
      <DsConfirmSheet
        open={confirmationOpen && request != null}
        title={request?.title ?? "주문 확인"}
        description={request?.description}
        variant={request?.tone ?? "primary"}
        confirmLabel={request?.confirmLabel}
        cancelLabel="돌아가기"
        onConfirm={() => settle(true)}
        onClose={() => settle(false)}
      />
    </>
  );
}

function DeskMobileTabContent({
  controller,
  activeTab,
  theme,
  storagePrefix,
  onOpenTicketAtPrice,
}: {
  controller: DeskController;
  activeTab: DeskMobileTabId;
  theme: ThemeName;
  storagePrefix: string;
  onOpenTicketAtPrice: (price: number) => void;
}) {
  const P = controller.presentation;
  if (activeTab === "orderbook") {
    return (
      <DeskPanelBoundary label="호가" resetKey={`${controller.selected}|${controller.session}`}>
        <DeskOrderbookMetaStrip presentation={P} meta={controller.orderbookMeta} auction={controller.auctionMeta} status={controller.slot("orderbook")} />
        <DeskOrderBook presentation={P} asks={controller.askLevels} bids={controller.bidLevels} lastPrice={controller.livePrice} meta={controller.orderbookMeta} auction={controller.auctionMeta} retainedBookAfterFailure={controller.retainedBookAfterFailure} status={controller.slot("orderbook")} onSelectPrice={onOpenTicketAtPrice} />
      </DeskPanelBoundary>
    );
  }
  if (activeTab === "tape") {
    return <DeskTape presentation={P} trades={controller.tape} status={controller.slot("tape")} note={controller.tapeNote} />;
  }
  if (activeTab === "orders") return <DeskMobileOrders controller={controller} />;
  if (activeTab === "intraday") {
    return <DeskIntradayPanel presentation={P} data={controller.merged.intraday} status={controller.slot("intraday")} historyStatus={controller.overlay.intradayHistory ?? { phase: "pending", reason: "저장 기록 동기화 중" }} onSelectDate={controller.selectIntradayHistoryDate} />;
  }
  if (activeTab === "technical") {
    return controller.merged.technical
      ? <DeskTechnicalPanel data={controller.merged.technical} storagePrefix={storagePrefix} resizable={false} />
      : <DeskEmptyCard title="계산 지표" subject="계산 지표" status={controller.slot("technical")} rows={6} fill />;
  }
  if (activeTab === "flow") {
    return (controller.merged.flow || P.id === "kr")
      ? <DeskFlowPanel code={controller.selected} session={controller.session} data={controller.merged.flow ?? {}} theme={theme} presentation={P} status={controller.slot("flow")} storagePrefix={storagePrefix} resizable={false} />
      : <DeskEmptyCard title="종목수급" subject="투자자별 수급" status={controller.slot("flow")} rows={6} fill />;
  }
  if (activeTab === "info") {
    return (
      <div className="ds-stack ds-desk-mobile-info">
        <DeskStockInfoPanel data={controller.merged.stockInfo} financials={controller.merged.financials5y} news={controller.merged.news} agentReports={controller.merged.agentReports} theme={theme} infoStatus={controller.slot("stockInfo")} financialsStatus={controller.slot("financials")} newsStatus={controller.slot("news")} agentsStatus={controller.slot("agents")} onRetryInfo={controller.retryStockInfo} />
        {!(isNonStockProductInfo(controller.merged.stockInfo?.productInfo) || controller.readOnlyProduct) && (
          controller.merged.financials
            ? <DeskFinancialsPanel data={controller.merged.financials} theme={theme} storagePrefix={storagePrefix} resizable={false} />
            : <DeskEmptyCard title="재무제표" subject="재무제표" status={controller.slot("financials")} rows={6} />
        )}
      </div>
    );
  }
  if (activeTab === "account") {
    return controller.merged.account && controller.merged.holdings
      ? <DeskAccountPanel presentation={P} account={controller.merged.account} holdings={controller.merged.holdings} />
      : <DeskEmptyCard title="계좌" subject="계좌 잔고·보유종목" status={controller.slot("account")} rows={5} fill />;
  }
  return controller.merged.community
    ? <DeskCommunityPanel data={controller.merged.community} />
    : <DeskEmptyCard title="커뮤니티" subject="커뮤니티 수집" status={controller.slot("community")} rows={4} fill />;
}

export function DeskMobileSymbol({
  controller,
  theme,
  activeVIs,
  viUnverified = false,
  marketAlerts,
  marketUnverified = false,
  tabs,
  activeTab,
  onSelectTab,
  onBack,
}: {
  controller: DeskController;
  theme: ThemeName;
  activeVIs: Map<string, LsRealtimeVI>;
  viUnverified?: boolean;
  marketAlerts: LsMarketStatus[];
  marketUnverified?: boolean;
  tabs: DeskMobileTab[];
  activeTab: DeskMobileTabId;
  onSelectTab: (tab: DeskMobileTabId) => void;
  onBack: () => void;
}) {
  const ticket = useSheetHistory("desk-ticket");
  const more = useSheetHistory("desk-more-tabs");
  const fullscreen = useSheetHistory("desk-chart-fullscreen");
  const P = controller.presentation;
  const active = controller.active;
  const position = controller.merged.myPosition;
  const positionPending = !controller.merged.account || controller.merged.account.stale;
  const storagePrefix = `ds:${P.id}:`;
  const aftermarketNote = P.id === "kr"
    ? aftermarketSupportMessage(controller.session, controller.overlay.aftermarketSupport)
    : null;

  useEffect(() => {
    if (!fullscreen.open) return;
    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    document.body.classList.add("ds-chart-fullscreen-open");
    return () => {
      document.body.style.overflow = previousOverflow;
      document.body.classList.remove("ds-chart-fullscreen-open");
    };
  }, [fullscreen.open]);

  const openTicket = (side: "BUY" | "SELL") => {
    if (controller.orderController.symbolUnconfirmed || controller.orderController.orderUnsupported || controller.orderController.orderProductPending) return;
    controller.orderController.setSide(side);
    ticket.openSheet();
  };
  const openTicketAtPrice = (price: number) => {
    if (controller.orderController.symbolUnconfirmed || controller.orderController.orderUnsupported || controller.orderController.orderProductPending) return;
    controller.requestPrefill(price);
    ticket.openSheet();
  };

  return (
    <main className="ds-desk-mobile-symbol" data-testid="desk-mobile-symbol">
      <section className="ds-desk-mobile-symbol-scroll">
        <header className="ds-desk-mobile-symbol-hero">
          <div className="ds-desk-mobile-symbol-title-row">
            <button type="button" className="ds-icon-btn" onClick={onBack} aria-label="관심 종목으로 돌아가기"><ArrowLeft className="ds-icon ds-icon--md" /></button>
            <div className="ds-stack ds-desk-mobile-symbol-copy">
              <strong className="ds-prose-title">{active?.name ?? controller.selected ?? "종목 선택"}</strong>
              {controller.readOnlyProduct ? <span className="ds-badge ds-badge--muted" data-testid="desk-readonly-badge">조회 전용</span> : null}
              <span className="ds-data-sm" data-desk-selected-code={controller.selected} data-desk-selected-session={controller.session}>{controller.selected || "―"} · {P.id === "us" ? `${usExchangeLabel(active?.exchange) ?? "거래소 확인 필요"}${controller.activeSession ? ` · ${controller.activeSession.label}` : ""}` : controller.activeSession?.axisLabel ?? P.exchange}</span>
            </div>
            <div className="ds-topbar-spacer" />
          </div>
          <div className="ds-desk-mobile-price-row">
            <strong className={`ds-desk-mobile-price ${deskDirClass(controller.liveRate ?? 0)}`} data-desk-current-price="" data-desk-price-evidence={JSON.stringify(controller.priceEvidence)}>{controller.livePrice == null ? "―" : P.price(controller.livePrice)}</strong>
            {controller.liveRate == null && controller.livePriceLabel ? <span className="ds-badge ds-badge--muted" data-desk-price-source="">{controller.livePriceLabel}</span> : <span className={`ds-badge ${controller.liveRate == null ? "ds-badge--muted" : controller.liveRate > 0 ? "ds-badge--up" : controller.liveRate < 0 ? "ds-badge--down" : "ds-badge--muted"}`}>{controller.liveRate == null ? (controller.livePrice != null ? "등락률 없음" : controller.quoteSlot.phase === "pending" ? "시세 대기" : controller.quoteSlot.phase === "failed" ? "시세 조회 실패" : "시세 없음") : `${controller.liveRate > 0 ? "▲" : controller.liveRate < 0 ? "▼" : "―"} ${Math.abs(controller.liveRate).toFixed(2)}%`}</span>}
            {controller.liveRate != null && controller.livePriceLabel ? <span className="ds-data-sm" data-desk-price-source="">{controller.livePriceLabel}</span> : null}
            <VIBadge vi={activeVIs.get(controller.selected)} unverified={viUnverified} />
          </div>
          <div className="ds-row" style={{ flexWrap: "wrap" }}>
            {positionPending ? <span className="ds-mobile-position-chip">보유 확인 중</span> : position ? <span className="ds-mobile-position-chip">보유 {P.qty(position.qty)}주 · <strong className={deskDirClass(position.pnl)}>{position.pnlRate === null ? "—" : `${position.pnlRate > 0 ? "+" : ""}${position.pnlRate.toFixed(2)}%`}</strong></span> : <span className="ds-mobile-position-chip">미보유</span>}
            <DeskRetryButton available={controller.retryAvailable} onRetry={controller.handleBrokerChange} />
            {P.id === "kr" ? <MarketStatusBanner alerts={marketAlerts} unverified={marketUnverified} /> : null}
          </div>
        </header>

        <div className="ds-desk-mobile-sessions" role={P.id === "kr" ? "tablist" : "status"} aria-label="거래 세션">
          {(P.id === "kr" ? P.sessions : []).map((session) => (
            <button key={session.id} type="button" role="tab" aria-selected={controller.session === session.id} className={controller.session === session.id ? "is-active" : ""} onClick={() => controller.setSession(session.id)}>{session.label}</button>
          ))}
          {P.id === "us" ? (
            <span className={`ds-badge ds-direction-info ${controller.authority?.state === "open" ? "ds-badge--up" : "ds-badge--muted"}`} data-desk-us-authority-state={controller.authorityResult.state === "available" ? controller.authority?.state : "unavailable"}>
              {controller.authorityResult.state !== "available"
                ? "현재 세션 확인 불가"
                : controller.authority?.state === "open"
                  ? `현재 ${controller.activeSession?.label ?? controller.authority.active_session}`
                  : controller.authority?.state === "closed"
                    ? "미국 주식 휴장"
                    : "거래 시간 조회 실패"}
            </span>
          ) : null}
        </div>
        {aftermarketNote ? <div className="ds-ob-note" data-testid="aftermarket-support-note">{aftermarketNote}</div> : null}

        {!controller.readOnlyProduct ? (
          <div className={`ds-desk-mobile-chart ${fullscreen.open ? "is-fullscreen" : ""}`}>
            <button type="button" className="ds-mobile-chart-expand ds-btn ds-btn--secondary" onClick={fullscreen.open ? fullscreen.closeSheet : fullscreen.openSheet}>
              {fullscreen.open ? <Minimize2 className="ds-icon ds-icon--sm" /> : <Expand className="ds-icon ds-icon--sm" />}{fullscreen.open ? "축소" : "확대"}
            </button>
            <DeskPanelBoundary label="차트" resetKey={`${controller.selected}|${controller.timeframe}|${controller.session}`}>
              <DeskChartPanel selectedSession={controller.session} presentation={P} instrument={{ code: controller.selected, name: active?.name ?? controller.selected, exchange: active?.exchange }} theme={theme} candles={controller.candles} officialCandles={controller.officialCandles} indicators={controller.indicators} rsSeries={controller.rsSeries} rsNote={controller.overlay.rsNote} livePrice={controller.displayEventPrice} liveTs={controller.quoteStreamFresh ? controller.live.selected?.ts ?? null : null} ticks={controller.feedEnabled ? controller.live.ticks : undefined} candleAxis={controller.feedEnabled ? controller.overlay.candleAxis : undefined} candleAuthority={controller.feedEnabled ? controller.overlay.candleAuthority : undefined} persistenceCoverage={controller.feedEnabled ? controller.overlay.persistenceCoverage : undefined} deskChart={controller.feedEnabled ? controller.overlay.deskChart : undefined} sessionFormingBar={controller.feedEnabled ? controller.overlay.sessionFormingBar : undefined} liveBarPolicy={controller.feedEnabled ? controller.overlay.liveBarPolicy : undefined} liveAxis={controller.feedEnabled && controller.quoteStreamFresh ? controller.live.selected?.axis ?? null : null} onRetry={controller.retryCandles} status={controller.slot("candles")} timeframe={controller.timeframe} onTimeframeChange={controller.setTimeframe} />

            </DeskPanelBoundary>
          </div>
        ) : null}

        <DeskMobileTabs tabs={tabs} active={activeTab} onSelect={onSelectTab} moreOpen={more.open} onOpenMore={more.openSheet} onCloseMore={more.closeSheet} />
        <div className="ds-desk-mobile-tab-content" data-mobile-desk-tab={activeTab}>
          <DeskMobileTabContent controller={controller} activeTab={activeTab} theme={theme} storagePrefix={storagePrefix} onOpenTicketAtPrice={openTicketAtPrice} />
        </div>
      </section>

      <div className="ds-desk-mobile-cta ds-m-cta" data-testid="desk-mobile-cta">
        {controller.orderController.orderUnsupported ? (
          <p className="ds-ob-note" role="status" data-testid="order-ticket-unsupported" style={{ margin: 0, gridColumn: "1 / -1", textAlign: "center" }}>
            이 상품군은 데스크 주문을 지원하지 않습니다
          </p>
        ) : controller.orderController.orderProductPending && controller.orderController.orderProductError ? (
          <div data-testid="order-ticket-product-error" role="alert" style={{ gridColumn: "1 / -1", display: "flex", alignItems: "center", justifyContent: "center", gap: 8 }}>
            <p className="ds-ob-note" style={{ margin: 0 }}>상품군 확인 실패</p>
            {controller.orderController.onRetryProductCheck ? (
              <button type="button" className="ds-btn ds-btn--secondary" onClick={controller.orderController.onRetryProductCheck}>다시 확인</button>
            ) : null}
          </div>
        ) : (
          <>
            <span className="ds-mobile-position-chip">{controller.orderController.orderProductPending ? "상품군 확인 중" : positionPending ? "보유 확인 중" : position ? `보유 ${P.qty(position.qty)}주` : "미보유"}</span>
            <button type="button" className="is-sell" disabled={controller.orderController.symbolUnconfirmed || controller.orderController.orderProductPending} onClick={() => openTicket("SELL")}>매도</button>
            <button type="button" className="is-buy" disabled={controller.orderController.symbolUnconfirmed || controller.orderController.orderProductPending} onClick={() => openTicket("BUY")}>매수</button>
          </>
        )}
      </div>

      <DeskMobileTicketSheet controller={controller} open={ticket.open} onClose={ticket.closeSheet} />
    </main>
  );
}
