import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import DeskPage from "./DeskPage";
import { AuthProvider } from "@/contexts/AuthContext";
import { ExecutionBrokerProvider } from "@/contexts/ExecutionBrokerContext";
import { DeskAccountPanel } from "./DeskAccountPanel";
import { DeskHeroStatsBar, DeskIntradayPanel } from "./DeskFeaturePanels";
import { KR_PRESENTATION, US_PRESENTATION } from "./presentation";

test("P8 React 오류 418: 국장 데스크 첫 렌더는 서버와 클라이언트 시각 차이에 독립적", () => {
  const RealDate = Date;
  const renderAt = (iso: string) => {
    const at = RealDate.parse(iso);
    globalThis.Date = class extends RealDate {
      constructor(value?: string | number) { super(value ?? at); }
      static now() { return at; }
    } as DateConstructor;
    return renderToStaticMarkup(createElement(AuthProvider, null, createElement(ExecutionBrokerProvider, null, createElement(DeskPage, { market: "kr", otherMarketHref: "/markets/overseas-stock" }))));
  };
  try {
    // Same DeskPage serves /trading and /trading/markets. Compare different sessions.
    assert.equal(renderAt("2026-10-13T00:00:29Z"), renderAt("2026-10-13T07:00:00Z"));
  } finally { globalThis.Date = RealDate; }
});

test("P8 계좌·포지션 숫자 단위와 3분봉 빈 상태는 실제 컴포넌트에 반영", () => {
  const html = renderToStaticMarkup(createElement(DeskAccountPanel, { presentation: KR_PRESENTATION, holdings: [], account: {
    id: "fixture", broker: "한국투자증권", label: "KIS", mode: "실전", accountNo: "***", cash: 0,
    buyAmount: 0, evalAmount: 0, totalEval: 0, unrealized: 0, unrealizedRate: 0, realized: 0,
  } }));
  assert.match(html, /0원/);
  assert.match(html, /0\.00%/);
  const footer = renderToStaticMarkup(createElement(DeskHeroStatsBar, { presentation: KR_PRESENTATION, collapsed: false, onToggle() {}, position: {
    qty: 2, orderableQty: 2, avgPrice: 2045000, lastPrice: 1460000, pnl: -1170000, pnlRate: -28.61,
  } }));
  assert.match(footer, /2주/);
  assert.match(footer, /2,045,000원/);
  assert.match(footer, /-1,170,000원/);
  const empty = renderToStaticMarkup(createElement(DeskIntradayPanel, { presentation: KR_PRESENTATION, data: { points: [] }, status: { phase: "live", reason: "calendar_unverified" } }));
  assert.match(empty, /거래 내역을 불러오지 못했습니다/);
  const usEmpty = renderToStaticMarkup(createElement(DeskIntradayPanel, { presentation: US_PRESENTATION, data: { points: [] }, status: { phase: "live", reason: "calendar_unverified" } }));
  assert.equal(empty, usEmpty, "same cause uses the same empty component output");
  assert.doesNotMatch(empty, /calendar_unverified|ds-badge ds-badge--muted">―/);
});


test("empty today success stays separate from failed and pending reads in both markets", () => {
  for (const presentation of [KR_PRESENTATION, US_PRESENTATION]) {
    const render = (phase: "live" | "pending" | "failed") => renderToStaticMarkup(createElement(DeskIntradayPanel, {
      presentation, data: phase === "pending" ? undefined : { points: [] }, status: { phase, reason: "응답 지연" },
    }));
    assert.match(render("live"), /아직 표시할 거래가 없습니다/);
    assert.match(render("failed"), /당일 3분봉 조회 실패/);
    assert.match(render("pending"), /당일 3분봉 불러오는 중/);
    assert.doesNotMatch(render("failed") + render("pending"), /아직 표시할 거래가 없습니다/);
  }
});
