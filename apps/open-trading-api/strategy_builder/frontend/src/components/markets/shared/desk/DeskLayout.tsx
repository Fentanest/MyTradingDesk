"use client";

/**
 * 공용 데스크 레이아웃 — 슬롯 골격.
 *
 * 실제 보드(`DomesticMainDesktopBoard` / `OverseasMainDesktopBoard`)의 슬롯과
 * 1:1로 맞춘다. 시장 분기는 `MarketPresentation` 과 주입되는 데이터에만 있고
 * **골격에는 없다** — 그게 "데이터만 다른 같은 페이지"의 실제 형태다.
 *
 * 슬롯:
 *   sidebar  → Domestic/OverseasWatchlistSidebar
 *   topbar   → Domestic/OverseasHeroSection 의 상단 요약
 *   tiles    → Hero 하위 시세 요약
 *   chart    → DomesticTradingChart / OverseasDetailChartPanel
 *   rail     → Orderbook + OrderActivity + Technical/Indicator
 *   footer   → 종목 기본 정보 (페이지 최하단 고정 아님, 스크롤 끝)
 */

import { type ReactNode } from "react";
import type { MarketId, ThemeName } from "@/generated/frontend-shared/design/tokens";
import { GlobalNavFrame } from "@/generated/frontend-shared/nav/GlobalNavRail";
import { SessionMenu } from "@/components/session/SessionMenu";

/** 모듈 상수 — 레일 memo 경계를 깨지 않는다. */
const SESSION_MENU = <SessionMenu />;

export function DeskLayout({
  theme, market, sidebar, topbar, tiles, tabs, chart, rail, footer,
}: {
  theme: ThemeName;
  /** 미장 서브트리에 `data-market="us"` 가 걸리면 `.ds-up`/`.ds-down` 이
   *  자동으로 미장 관행(초록↑/빨강↓)으로 뒤집힌다 — tokens.css 스코프 오버라이드. */
  market: MarketId;
  sidebar: ReactNode;
  topbar: ReactNode;
  tiles: ReactNode;
  /** 메인 영역 탭 바 — 차트/3분봉/지표/종목정보/수급/커뮤니티 */
  tabs?: ReactNode;
  chart: ReactNode;
  rail: ReactNode;
  /** 페이지 최하단 — 종목 기본 정보처럼 항상 보일 필요는 없는 참고 정보 */
  footer?: ReactNode;
}) {
  const globalNavigation = market === "kr" ? "market-kr" : "market-us";

  return (
    <GlobalNavFrame current={globalNavigation} theme={theme} market={market} footer={SESSION_MENU}>
      <div
        data-testid="market-desk"
        data-theme={theme}
        data-market={market}
        className="ds-root ds-desk-root"
        style={{ height: "100%", overflow: "hidden" }}
      >
        <div className="ds-shell ds-desk-shell" style={{ height: "100%" }}>
          {sidebar}
          <div className="ds-main ds-desk-main">
            <header className="ds-topbar ds-desk-topbar">{topbar}</header>
            <div className="ds-desk-body">
              <div className="ds-stack ds-desk-chart-column">
                {tiles}
                {tabs}
                {chart}
              </div>
              <div className="ds-stack ds-desk-rail">
                {rail}
              </div>
              {/* 데스크톱에서는 두 열 아래 가로 전체, 모바일에서는 차트·주문 레일을
                  모두 지난 실제 스크롤 끝에 놓인다. 루트 밖에 두면 모바일에서
                  화면 하단을 계속 덮는 고정 패널처럼 동작한다. */}
              {footer && <div className="ds-page-footer ds-desk-footer">{footer}</div>}
            </div>
          </div>
        </div>
      </div>
    </GlobalNavFrame>
  );
}
