"use client";

import { useEffect, useState } from "react";
import type { ThemeName } from "@/generated/frontend-shared/design/tokens";
import { GlobalNavFrame } from "@/generated/frontend-shared/nav/GlobalNavRail";
import { SessionMenu } from "@/components/session/SessionMenu";
import type { LsMarketStatus, LsRealtimeVI } from "@/lib/api/market";
import { useSheetHistory } from "@/hooks/useSheetHistory";
import type { DeskMobileTab, DeskMobileTabId } from "../types";
import type { DeskProductType } from "@/lib/api/product-info";
import { inferDeskProductType, isReadOnlyDeskProduct } from "@/lib/desk-product";
import type { DeskController } from "../useDeskController";
import { DeskMobileHome } from "./DeskMobileHome";
import { DeskMobileSymbol } from "./DeskMobileSymbol";

/** 모듈 상수 — 레일 memo 경계를 깨지 않는다. */
const SESSION_MENU = <SessionMenu />;

/** 모바일 표현 셸의 상태는 화면(home|symbol)과 활성 탭 두 개뿐이다. */
export function DeskMobileShell({
  controller,
  theme,
  onToggleTheme,
  otherMarketHref,
  activeVIs,
  viUnverified = false,
  marketAlerts,
  marketUnverified = false,
  tabs,
  onOpenSettings,
}: {
  controller: DeskController;
  theme: ThemeName;
  onToggleTheme?: () => void;
  otherMarketHref: string;
  activeVIs: Map<string, LsRealtimeVI>;
  viUnverified?: boolean;
  marketAlerts: LsMarketStatus[];
  marketUnverified?: boolean;
  tabs: DeskMobileTab[];
  onOpenSettings: () => void;
}) {
  const symbolScreen = useSheetHistory("desk-symbol");
  const [activeTab, setActiveTab] = useState<DeskMobileTabId>("orderbook");
  const effectiveTab: DeskMobileTabId =
    controller.readOnlyProduct && activeTab !== "info" && activeTab !== "account" ? "info" : activeTab;
  // URL 직접 진입 후 product-info 로 조회 전용이 확정되면 주식 탭에 머물지 않고 정보 탭으로 맞춘다.
  // 반드시 아래 탭 매핑 effect 보다 앞에 둔다(mobile-tab.test.tsx 가 마지막 effect 를 추출해 실행).
  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- useDeskLiveData-readonly.test.ts AST 계약 보존
    if (controller.readOnlyProduct && activeTab !== "info" && activeTab !== "account") setActiveTab("info");
  }, [controller.readOnlyProduct, activeTab]);
  useEffect(() => {
    const idleTab = controller.readOnlyProduct ? "info" : "chart";
    controller.setEntryVisible(symbolScreen.open);
    controller.setTab(symbolScreen.open && (activeTab === "flow" || activeTab === "intraday" || activeTab === "info") ? activeTab : idleTab);
    return () => { controller.setEntryVisible(false); controller.setTab(idleTab); };
  }, [symbolScreen.open, activeTab, controller.setTab, controller.setEntryVisible, controller.readOnlyProduct]);

  const openSymbol = (code: string, exchange?: string, productType?: DeskProductType) => {
    controller.setSelected(code, exchange, productType);
    // 조회 전용 상품은 호가/차트가 아니라 정보 탭으로 진입한다.
    setActiveTab(isReadOnlyDeskProduct(inferDeskProductType(controller.presentation.id, code, productType)) ? "info" : "orderbook");
    symbolScreen.openSheet();
  };
  const openAccount = () => {
    setActiveTab("account");
    symbolScreen.openSheet();
  };

  return (
    <GlobalNavFrame
      current={controller.presentation.id === "kr" ? "market-kr" : "market-us"}
      theme={theme}
      market={controller.presentation.id}
      onNavigate={symbolScreen.open ? symbolScreen.replaceSheetForNavigation : undefined}
      footer={SESSION_MENU}
    >
      <div className="ds-desk-mobile-root" data-testid="market-desk" data-market={controller.presentation.id} data-mobile-screen={symbolScreen.open ? "symbol" : "home"}>
        {symbolScreen.open ? (
          <DeskMobileSymbol controller={controller} theme={theme} activeVIs={activeVIs} viUnverified={viUnverified} marketAlerts={marketAlerts} marketUnverified={marketUnverified} tabs={tabs} activeTab={effectiveTab} onSelectTab={setActiveTab} onBack={symbolScreen.closeSheet} />
        ) : (
          <DeskMobileHome controller={controller} theme={theme} onToggleTheme={onToggleTheme} otherMarketHref={otherMarketHref} activeVIs={activeVIs} onOpenSettings={onOpenSettings} onOpenSymbol={openSymbol} onOpenAccount={openAccount} />
        )}
      </div>
    </GlobalNavFrame>
  );
}
