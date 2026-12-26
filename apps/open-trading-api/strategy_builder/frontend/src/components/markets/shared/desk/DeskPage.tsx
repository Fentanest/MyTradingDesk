"use client";

/**
 * 정식 국장/미장 데스크 조립부 — 공용 컴포넌트에 **실데이터만** 꽂는다.
 *
 * 레이아웃 로직은 여전히 없다. 사이드바·상단바·타일·차트·우측 레일은 전부
 * `components/markets/shared/desk` 의 실물이고, 이 파일은 상태(테마/선택
 * 종목/세션/기간)와 데이터만 넘긴다.
 *
 * ── 데이터 정책(중요) ──────────────────────────────────────────────────
 * 정식 화면은 **라이브 전용**이다:
 *   · 도착 전  → 스켈레톤/빈 골격 + "불러오는 중"
 *   · 조회 실패 → 그 자리에 사유
 *   · 소스 없음 → "소스 미제공" 명시
 * S5에서 design-preview와 그 목업 데이터 경로를 완전히 삭제했다.
 *
 * ── 세션 탭 ────────────────────────────────────────────────────────────
 * 국장 J/NX/UN(정규장/NXT/통합), 미장 주간거래/프리마켓/정규장/애프터 4개.
 * 탭 목록·id·축 라벨은 전부 `MarketPresentation.sessions` 한 곳에서 온다 —
 * 종전처럼 라벨 배열과 id 배열을 인덱스로 짝지으면 탭이 하나 늘어날 때 조용히
 * 어긋난다.
 *
 * "지금 열린 세션"은 상수가 아니라 **시계**가 답한다. 미장 경계는 ET 시각 창
 * 이고 시간표는 `shared/us-session.ts` 한 곳에만 있다(규칙 12 — KST 고정
 * 오프셋 하드코딩 금지). 국장 세션은 시각 창이 아니라 거래소 축이라 계산하지
 * 않는다.
 *
 * 국장 세션 규칙(CLAUDE.md 11·12·13)의 준수 — 통합을 J 로 강제 다운그레이드
 * 하지 않고, 선택 세션이 비면 그 세션의 unavailable 상태를 유지하는 일은
 * 어댑터(`live/kr.ts`)가 책임진다.
 *
 * ── 실시간 경로(중요) ──────────────────────────────────────────────────
 * 가격이 걸린 화면은 **전부 `live` 스냅샷(200ms flush = 5Hz)에서 온다.**
 *   · 상단바 현재가·등락, 사이드바 행/스파크라인 → `live.byCode` / `live.selected`
 *   · 호가 사다리·강도                          → `live.book`
 *   · 체결 테이프                                → `live.tape`
 *   · 차트 마지막 봉                             → `live.ticks`(구독, 리렌더 없음)
 * `overlay` 는 폴 산물이라 **폴백**으로만 쓴다(`live.x ?? overlay.x`). 종전에는
 * 폴 산물 하나(`overlay.watchlist[선택].price`)를 상단바·차트·호가·주문패널이
 * 공유해, 스트림이 초당 4~5프레임 들어오는데도 화면은 5초 계단으로 움직였다.
 *
 * 5Hz 리렌더는 `DeskWatchlistSidebar`/`DeskOrderBook`/`DeskTape`/`DeskChartPanel`/
 * `DeskOrderActivityPanel` 의 `memo` 경계에서 멈춘다(규칙 14 — 훅을 쪼개는 대신
 * 리렌더를 격리한다).
 *
 * N9-4: 실데이터 요약은 hover title만이 아니라 클릭으로 여는 명시적 패널을
 * 가진다. 터치에서 접근 불가능한 tooltip-only 상태는 기각했고, 같은 도메인별
 * 상태 문자열을 재사용해 두 설명이 갈리지 않게 한다.
 */

import { usExchangeLabel } from "@/components/markets/shared/desk/presentation";
import { usBlueOceanQuoteNotice } from "@/components/markets/shared/us-blueocean-notice";
import { useEffect, useRef, useState } from "react";
import Link from "next/link";
import { Bot, Globe2, Moon, Search, Settings, Sun } from "@/generated/frontend-shared/ui/icons";
import { useMounted } from "@/generated/frontend-shared/hooks/use-mounted";
import { useDsTheme } from "@/components/board/use-ds-theme";
import {
  DeskCommunityPanel,
  DeskHeroStatsBar,
  DeskIntradayPanel,
  DeskOrderActivityPanel,
  DeskStockInfoPanel,
  DeskTechnicalPanel,
} from "./DeskFeaturePanels";
import {
  DeskOrderBook,
  DeskOrderbookMetaStrip,
  DeskPeerPanel,
  DeskQuoteTiles,
  DeskTape,
  DeskWatchlistSidebar,
  DeskRetryButton,
  deskDirClass,
} from "./DeskPanels";
import { DeskChartPanel } from "./DeskChartPanel";
import { DeskAccountPanel } from "./DeskAccountPanel";
import {
  DeskSkeleton,
  deskUserReason,
  DeskEmptyCard,
} from "./DeskEmptyState";
import { DeskFinancialsPanel } from "./DeskFinancialsPanel";
import { isNonStockProductInfo } from "./DeskProductInfoSection";
import { DeskFlowPanel } from "./DeskFlowPanel";
import { DeskLayout } from "./DeskLayout";
import { DeskPanelBoundary } from "./DeskPanelBoundary";
import { DeskResizable } from "./DeskResizable";
import { DeskSettingsModal } from "./DeskSettingsModal";
import { DeskTradePanel, DeskOrderConfirmation } from "./DeskTradePanel";
import type { DeskMobileTab, DeskTabId, MarketId } from "./types";
import type { DeskProductType } from "@/lib/api/product-info";
import { US_SESSION_WINDOW_NOTICE } from "@/components/markets/shared/us-session";
import {
  useActiveVIs,
  viUnverifiedFor,
  useMarketStatus,
  marketStatusUnverifiedFor,
  marketStatusDetailLabelFor,
} from "@/components/markets/shared/useMarketRealtimeAlerts";
import { MarketStatusBanner } from "@/components/markets/shared/MarketStatusBanner";
import { VIBadge } from "@/components/markets/shared/VIBadge";
import { useDeskController } from "./useDeskController";
import { deskEntryReady } from "./live/entry-load";
import { DeskMobileShell } from "./mobile";
import { useViewportMode } from "@/hooks/useViewportMode";
import { aftermarketSupportMessage } from "@/lib/api/aftermarket-support";
import { describeServerMarketStatus } from "@/lib/markets/domestic-market-time";
import { buildBacktestDeskUrl } from "./desk-backtest-link";

export { buildBacktestDeskUrl } from "./desk-backtest-link";

/**
 * 실제 보드의 패널 구성과 같은 탭.
 * **수급은 국장 전용** — 미장에는 투자자별 순매수 개념이 없어 탭 자체를 빼야
 * 한다. 빈 탭을 남기면 "미장 수급"이라는 없는 개념을 만들어낸다.
 */
export function tabsFor(hasFlow: boolean, mode: "mobile"): DeskMobileTab[];
export function tabsFor(hasFlow: boolean, mode?: "desktop"): { id: DeskTabId; label: string }[];
export function tabsFor(
  hasFlow: boolean,
  mode: "desktop" | "mobile" = "desktop",
): { id: DeskTabId; label: string }[] | DeskMobileTab[] {
  if (mode === "mobile") {
    return [
      { id: "orderbook", label: "호가" },
      { id: "tape", label: "체결" },
      { id: "orders", label: "주문" },
      { id: "intraday", label: "3분봉" },
      { id: "technical", label: "지표" },
      ...(hasFlow ? [{ id: "flow" as const, label: "종목수급" }] : []),
      { id: "info", label: "정보" },
      { id: "community", label: "커뮤니티" },
      { id: "account", label: "계좌" },
    ];
  }
  return [
    { id: "chart" as const, label: "차트" },
    { id: "intraday" as const, label: "당일 3분봉" },
    { id: "technical" as const, label: "계산 지표" },
    { id: "info" as const, label: "종목 정보" },
    ...(hasFlow ? [{ id: "flow" as const, label: "종목수급" }] : []),
    { id: "community" as const, label: "커뮤니티" },
    { id: "account" as const, label: "계좌" },
  ];
}

export default function DeskPage({
  market,
  otherMarketHref,
  initialCode = "",
  initialProductType,
}: {
  market: MarketId;
  otherMarketHref: string;
  initialCode?: string;
  initialProductType?: DeskProductType;
}) {
  const [theme, toggleTheme] = useDsTheme();
  const mounted = useMounted();
  const [heroCollapsed, setHeroCollapsed] = useState(false);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const viewportMode = useViewportMode();
  const controller = useDeskController(market, {
    keyboardShortcuts: viewportMode === "desktop",
    viewportMode,
    initialCode,
    initialProductType,
  });
  const {
    presentation: P,
    selected,
    setSelected,
    readOnlyProduct,
    tab,
    setTab,
    timeframe,
    setTimeframe,
    session,
    setSession,
    feedEnabled,
    filterVisible,
    setFilterVisible,
    filter,
    setFilter,
    requestPrefill,
    handleBrokerChange,
    authorityResult,
    authority,
    krSupplementText,
    liveSessionId,
    clockMs,
    activeSession,
    overlay,
    live,
    selectIntradayHistoryDate,
    slot,
    watchlist,
    merged,
    candles,
    indicators,
    rsSeries,
    active,
    livePrice,
    liveRate,
    livePriceLabel,
    displayEventPrice,
    orderController,
    quoteSlot,
    listSlot,
    quoteStreamFresh,
    quoteStreamConnected,
    askLevels,
    bidLevels,
    orderbookMeta,
    auctionMeta,
    retainedBookAfterFailure,
    tape,
    tapeNote,
    liveDomains,
    lastSync,
  } = controller;
  const displayRef = useRef<HTMLDivElement>(null);
  const entryKey = controller.entry.key;
  const entryComplete = deskEntryReady(controller.entry);
  const reportEntryDisplay = controller.reportEntryDisplay;
  useEffect(() => {
    if (entryComplete) return;
    const root = displayRef.current;
    if (!root) return;
    let frame: number | null = null;
    const check = () => {
      frame = null;
      const meta = root.querySelector<HTMLElement>("[data-desk-selected-code]");
      if (meta?.dataset.deskSelectedCode !== selected || meta.dataset.deskSelectedSession !== session) return;
      for (const [attribute, kind] of [["data-desk-candles-applied", "chart"], ["data-desk-price-evidence", "quote"]] as const) {
        const node = root.querySelector<HTMLElement>(`[${attribute}]`);
        if (!node || !node.getBoundingClientRect().width) continue;
        try {
          const data = JSON.parse(node.getAttribute(attribute) ?? "null");
          if (kind === "chart" && !node.querySelector("canvas")) continue;
          if (kind === "quote" && Number(node.textContent?.replace(/[^\d.]/g, "")) !== data?.value) continue;
          if (data) reportEntryDisplay(entryKey, kind, data);
        } catch { /* Missing diagnostics never count as display evidence. */ }
      }
    };
    const schedule = () => { if (frame == null) frame = requestAnimationFrame(check); };
    const observer = new MutationObserver(schedule);
    observer.observe(root, { attributes: true, childList: true, subtree: true,
      attributeFilter: ["data-desk-candles-applied", "data-desk-price-evidence"] });
    schedule();
    return () => { observer.disconnect(); if (frame != null) cancelAnimationFrame(frame); };
  }, [P.id, selected, session, entryKey, entryComplete, reportEntryDisplay]);
  const [dataStatusOpen, setDataStatusOpen] = useState(false);
  // 리사이즈 높이 저장 키의 시장 네임스페이스 — KR 에서 조절한 높이가 US 를
  // 덮지 않는다. 신 UI 전용 프리픽스라 구 UI 의 무프리픽스 키와도 섞이지 않는다.
  const storagePrefix = `ds:${P.id}:`;

  /* ── 국장 리스크 감시(VI · 사이드카/서킷) — 조회·표시 전용 ────────────────
   * 실계좌 판단 정보라 데스크에도 있어야 한다 — 데스크는 Navigation 셸을 타지
   * 않아 종전에는 이 경보가 화면 어디에도 없었다.
   *
   * 두 폴 훅은 이 페이지 **최상위 한 곳**에만 둔다(규칙 14 — 파편화 금지, 이미
   * 5Hz 리렌더 페이지라 8/10초 폴 setState 는 추가 부담이 없다). LS 경보 버스는
   * 국장 전용이므로 미장 데스크에서는 enabled=false 로 폴 자체를 끈다 — 응답이
   * 항상 비는 헛폴이 된다(규칙 7). 꺼진 동안 두 값은 모듈 상수(빈 Map/배열)라
   * identity 가 고정돼 사이드바 memo 경계도 깨지 않는다.
   *
   * jstatus 기반 장운영(개장/마감 등) 배너는 구 UI에도 미구현(타입만 존재)이라
   * 이번에 신설하지 않는다 — 스코프 밖.
   */
  const backtestDeskUrl = buildBacktestDeskUrl({
    symbol: selected || undefined,
    market: P.id,
    theme,
    envOverride: process.env.NEXT_PUBLIC_BACKTEST_URL,
    currentLocation: mounted && typeof window !== "undefined" ? window.location : undefined,
  });
  const isKrDesk = P.id === "kr";
  /* 국장 배지는 서버 세션 권위가 정본이다. 브라우저 시계로 30초마다 장 구분을
   * 다시 계산하지 않는다 — 공휴일·조기폐장에서 브라우저가 정규장이어도 서버가
   * 휴장/미확인이라고 하면 그대로 표시한다. 권위가 일시 장애면 "미확인"으로
   * 남기고 이미 받은 행/가격 표시 계약은 건드리지 않는다. */
  const domesticMarketStatus = isKrDesk ? describeServerMarketStatus(authority) : null;
  const aftermarketNote = isKrDesk
    ? aftermarketSupportMessage(session, overlay.aftermarketSupport)
    : null;
  // 키움 블루오션 시세 미제공 구간 안내 — 미장 전용, 표시 전용. 구간 밖·비대상
  // 종목이면 null 이라 상단바에 공간을 차지하지 않는다. 데스크 시계(기존 1초
  // tick)를 쓰며 새 타이머를 만들지 않는다.
  const blueOceanNotice =
    !isKrDesk && clockMs > 0
      ? usBlueOceanQuoteNotice(selected, new Date(clockMs))
      : null;
  const activeVIs = useActiveVIs(undefined, isKrDesk);
  // 장운영 폴은 데스크가 한 번만 소유한다(배너·모바일 공용) — 중복 폴 금지.
  const marketStatus = useMarketStatus(undefined, isKrDesk);
  const marketUnverified = isKrDesk && marketStatusUnverifiedFor(marketStatus, session);
  // 구독 ACK만 받고 운영 프레임을 기다리는 정상 상태 — 상단 칩이 아니라
  // 실데이터 상태 상세(펼침)에만 한 줄로 표기한다.
  const marketStatusDetail = isKrDesk ? marketStatusDetailLabelFor(marketStatus, session) : null;

  return (
    <div ref={displayRef} className="ds-root ds-desk-page-scope" data-theme={theme} data-market={P.id}>
      <DeskOrderConfirmation controller={orderController} />
      {viewportMode === "mobile" ? (
        <DeskMobileShell
          controller={controller}
          theme={theme}
          onToggleTheme={toggleTheme}
          otherMarketHref={otherMarketHref}
          activeVIs={activeVIs.byCode}
          viUnverified={isKrDesk && viUnverifiedFor(activeVIs, session)}
          marketAlerts={marketStatus.alerts}
          marketUnverified={marketUnverified}
          tabs={tabsFor(P.hasFlow, "mobile")}
          onOpenSettings={() => setSettingsOpen(true)}
        />
      ) : (
      <DeskLayout
      theme={theme}
      market={P.id}
      sidebar={
        <DeskWatchlistSidebar
          presentation={P}
          items={watchlist}
          status={listSlot}
          note={live.sparkNote}
          selected={selected}
          selectedExchange={controller.selectedExchange}
          onSelect={setSelected}
          icon={<Globe2 className="ds-icon ds-icon--md" style={{ color: "var(--ds-primary)" }} />}
          filterVisible={filterVisible}
          autoFocusOnOpen
          onCloseFilter={() => setFilterVisible(false)}
          filter={filter}
          onFilterChange={setFilter}
          /* 활성 VI Map — 8초 폴 산물을 **Map 참조 그대로** 내려 행에서 조회한다.
             identity 는 폴 tick(8초)마다만 바뀌므로 memo 경계 재조정은 tick 당
             1회다(5Hz 경로와 무관). 미장은 폴이 꺼져 모듈 상수 빈 Map 고정. */
          viByCode={activeVIs.byCode}
        />
      }
      topbar={
        <>
          {/* 종목명은 구독 목록에서 온다 — 도착 전에는 코드만 정직하게 남긴다. */}
          <h1 className="ds-topbar-title ds-desk-symbol-title">{active?.name ?? "―"}</h1>
          {readOnlyProduct ? (
            <span className="ds-badge ds-badge--muted" data-testid="desk-readonly-badge" style={{ flex: "none", whiteSpace: "nowrap" }}>조회 전용</span>
          ) : null}
          {/* 선택 종목 VI 발동 배지 — 활성 VI 가 없으면 자기침묵(null)이라 항상
              놓아 둔다. 미장은 폴이 꺼져 있어 Map 이 항상 비므로 저절로 침묵.
              표시 전용 — 주문 차단 같은 동작은 없다(전송은 계속 disabled). */}
          <VIBadge vi={activeVIs.byCode.get(selected)} unverified={isKrDesk && viUnverifiedFor(activeVIs, session)} className="flex-none" />
          {/* 국장은 선택한 세션의 시세 축을, 미장은 확인된 종목 거래소와 현재
              세션을 표시한다. 미장 거래소가 미확인이면 확인 필요를 그대로 보여 준다. */}
          <span
            className="ds-data-md ds-desk-symbol-meta"
            data-desk-selected-code={selected}
            data-desk-selected-session={session}
            style={{ color: "var(--ds-ink-muted)" }}
          >
            <span className="ds-desk-symbol-code">{selected}</span> · {P.id === "us"
              ? `${usExchangeLabel(active?.exchange) ?? "거래소 확인 필요"}${activeSession ? ` · ${activeSession.label}` : ""}`
              : activeSession?.axisLabel ?? P.exchange}
          </span>
          {/* 현재가·등락은 시세 SSE 가 1순위다. 선택 종목이 구독 목록에 없어도
              (`active` 가 없어도) 스트림 프레임만 있으면 그린다. */}
          {livePrice != null ? (
            <>
              <span
                className={`ds-data-lg ${deskDirClass(liveRate)}`}
                data-desk-current-price=""
                data-desk-price-evidence={JSON.stringify(controller.priceEvidence)}
                style={{ fontWeight: 700, whiteSpace: "nowrap", flex: "none" }}
              >
                {P.price(livePrice)}
              </span>
              <span style={{ whiteSpace: "nowrap", flex: "none" }} className={`ds-badge ${liveRate != null && liveRate > 0 ? "ds-badge--up" : liveRate != null && liveRate < 0 ? "ds-badge--down" : "ds-badge--muted"}`}>
                {liveRate == null ? "등락률 없음" : `${liveRate > 0 ? "▲" : liveRate < 0 ? "▼" : "―"} ${Math.abs(liveRate).toFixed(2)}%`}
              </span>
            </>
          ) : quoteSlot.phase === "pending" ? (
            <>
              <DeskSkeleton width={96} height={18} />
              <DeskSkeleton width={54} height={16} />
            </>
          ) : (
            <>
              <span
                className="ds-data-lg"
                data-desk-current-price=""
                style={{ fontWeight: 700, color: "var(--ds-ink-muted)", whiteSpace: "nowrap", flex: "none" }}
              >―</span>
              <span className="ds-badge ds-badge--muted" title={deskUserReason(quoteSlot.reason)}>
                {quoteSlot.phase === "failed" ? "시세 조회 실패" : "시세 없음"}
              </span>
            </>
          )}
          {/* 세션 탭 — 국장 J/NX/UN(정규장/NXT/통합), 미장 주간거래/프리마켓/
              정규장/애프터. 국장 id 는 시세·호가·분봉의 market 파라미터로 그대로
              전달되고, 통합→J 강제 다운그레이드는 어댑터가 금지한다(규칙 11).

              종전에는 라벨 배열(`P.sessions`)과 id 배열(`SESSION_IDS`)을 **인덱스로**
              짝지어서, 미장에 주간거래 탭을 하나 넣으면 라벨과 id 가 한 칸씩 조용히
              어긋나는 구조였다. 이제 짝은 계약 안에 있다.

              **닫힌 세션도 계속 누를 수 있다.** 세션 탭은 "지금 거래되는 곳"이
              아니라 "어느 구간을 보는가"라서, 마감된 프리마켓을 못 보게 막으면
              오늘 아침에 무슨 일이 있었는지 확인할 방법이 사라진다(규칙 15).
              지금 열려 있는 세션은 점 하나로만 구분한다. */}
          {(P.id === "kr" ? P.sessions : []).map((s) => {
            const isLive = s.id === liveSessionId;
            return (
              <button
                key={s.id}
                onClick={() => setSession(s.id)}
                className={`ds-badge ${session === s.id ? "ds-badge--solid" : "ds-badge--muted"}`}
                /* 상단바(`.ds-topbar`)는 고정 높이 non-wrap flex 라, 탭이 3→4개로
                   늘면 남는 폭이 줄어 라벨이 배지 안에서 두 줄로 접히고 잘린다.
                   탭은 줄이지 않는다 — 여유는 `ds-topbar-spacer` 가 먼저 내놓는다. */
                style={{ border: "none", cursor: "pointer", flex: "none", whiteSpace: "nowrap" }}
                title={
                  P.id === "us"
                    ? `${s.axisLabel} · ${US_SESSION_WINDOW_NOTICE}${isLive ? " · 지금 이 세션이 열려 있습니다" : ""}`
                    : `${s.axisLabel}${isLive ? " · 지금 이 세션" : ""}`
                }
              >
                {/* 지금 열린 세션 표식. `.ds-badge` 가 inline-flex + gap 6px 라
                    간격은 CSS 가 잡는다. 색은 배지 전경색을 그대로 따라가
                    선택(solid)/비선택(muted) 어느 쪽에서도 대비가 유지된다. */}
                {isLive ? (
                  <span
                    aria-hidden
                    style={{
                      width: 6,
                      height: 6,
                      borderRadius: "50%",
                      background: "currentColor",
                      flex: "none",
                    }}
                  />
                ) : null}
                {s.label}
              </button>
            );
          })}
          {/* 마감이면 어느 탭에도 점이 없다 — 그 이유를 적어 둔다. 탭 자체는
              계속 눌린다(과거 구간 조회). 국장은 `nowUs` 가 null 이라 안 뜬다. */}
          {P.id === "us" ? (
            <span
              data-desk-us-authority-state={authorityResult.state === "available" ? authority?.state : "unavailable"}
              className={`ds-badge ds-direction-info ${authority?.state === "open" ? "ds-badge--up" : "ds-badge--muted"}`}
              style={{ flex: "none", whiteSpace: "nowrap" }}
              title={authorityResult.state === "available"
                ? `${authority?.trading_date ?? "—"} · ET`
                : "거래 시간 조회 실패"}
            >
              {authorityResult.state !== "available"
                ? "현재 세션 확인 불가"
                : authority?.state === "open"
                  ? `현재 ${activeSession?.label ?? authority.active_session}`
                  : authority?.state === "closed"
                    ? "미장 휴장"
                    : "거래 시간 조회 실패"}
            </span>
          ) : null}
          {domesticMarketStatus ? (
            <>
              <span
                className="ds-badge ds-badge--muted"
                data-testid="domestic-session-label"
                style={{ flex: "none", whiteSpace: "nowrap" }}
                title={domesticMarketStatus.hint}
              >
                {domesticMarketStatus.label}
              </span>
              {krSupplementText ? (
                <span
                  className="ds-badge ds-badge--muted"
                  data-testid="domestic-session-supplement"
                  style={{ flex: "none", whiteSpace: "nowrap" }}
                  title="통합 권위 미확인 — 개별 거래소 서버 확인"
                >
                  {krSupplementText}
                </span>
              ) : null}

            </>
          ) : null}
          {aftermarketNote && domesticMarketStatus?.state !== "closed" ? (
            <span
              className="ds-badge ds-badge--muted"
              data-testid="aftermarket-support-note"
              style={{ flex: "none", whiteSpace: "nowrap" }}
            >
              {aftermarketNote}
            </span>
          ) : null}
          {blueOceanNotice ? (
            <span
              className="ds-badge ds-badge--muted"
              data-testid="us-blueocean-quote-notice"
              title={blueOceanNotice.detail}
              style={{ flex: "none", whiteSpace: "nowrap" }}
            >
              {blueOceanNotice.shortLabel}
            </span>
          ) : null}
          {/* 시장 경보 배너(사이드카/서킷) — 국장 전용, 경보 없으면 자기침묵
              (null)이라 고정 높이 non-wrap 상단바에서도 공간을 차지하지 않는다.
              폴 산물은 위 최상위 훅에서 내려준다(배너 내부 중복 폴 없음). */}
          {isKrDesk ? <MarketStatusBanner alerts={marketStatus.alerts} unverified={marketUnverified} /> : null}
          {/* 실데이터 상태 칩 — hover title과 클릭/터치 펼침이 같은 문자열을 쓴다. */}
          <div style={{ position: "relative", flex: "none" }}>
            <button
              type="button"
              className={`ds-badge ds-direction-info ds-desk-live-status ${quoteStreamConnected ? "ds-badge--up" : "ds-badge--muted"}`}
              title="시세 연결 및 조회 상태"
              aria-expanded={dataStatusOpen}
              aria-controls="desk-live-data-status"
              onClick={() => setDataStatusOpen((open) => !open)}
              style={{ cursor: "pointer" }}
            >
              {quoteStreamConnected ? "실시간 연결됨" : liveDomains.length > 0 ? "최근 조회" : "연결 대기"}
              {lastSync ? ` · ${lastSync}` : ""}
            </button>
            {slot("account").phase === "failed" && merged.account ? (
              <span role="status" className="ds-caption ds-direction-info ds-down" style={{ display: "block" }}>
                잔고 갱신 실패 — 이전 잔고를 표시합니다.
                {controller.status.account.syncedAt ? ` (마지막 성공 ${controller.status.account.syncedAt})` : ""}
              </span>
            ) : null}
            {dataStatusOpen ? (
              <pre
                id="desk-live-data-status"
                role="status"
                className="ds-card ds-data-sm"
                style={{ position: "absolute", zIndex: 80, top: "calc(100% + 6px)", left: 0, minWidth: 330, maxWidth: "min(560px, 80vw)", maxHeight: 360, overflow: "auto", margin: 0, padding: 12, whiteSpace: "pre-wrap" }}
              >
                시세 {quoteStreamConnected ? "실시간" : livePrice != null ? "마지막 조회" : "미조회"} · 호가 {orderbookMeta?.connected ? "실시간" : orderbookMeta ? "마지막 호가" : "미조회"}
                {marketStatusDetail ? `\n${marketStatusDetail}` : ""}
              </pre>
            ) : null}
          </div>
          <div className="ds-topbar-spacer" />
          <Link href={otherMarketHref} data-testid="desk-other-market" className="ds-btn ds-btn--utility ds-desk-mobile-hide">
            <Globe2 className="ds-icon ds-icon--sm" />{P.id === "kr" ? "미장으로" : "국장으로"}
          </Link>
          <a data-testid="desk-backtest-link" className="ds-btn ds-btn--utility ds-desk-mobile-hide" target="_blank" rel="noreferrer" href={backtestDeskUrl}>백테스트 ↗</a>
          {/* 투자자 집계는 데스크와 동급 메뉴다 */}
          <Link href="/markets/investor-aggregates" className="ds-btn ds-btn--utility ds-desk-mobile-hide">투자자 집계</Link>
          {/* Search = 사이드바 종목 검색 토글 */}
          <button
            className="ds-icon-btn ds-desk-mobile-hide"
            aria-label="종목 검색"
            title="종목 검색"
            onClick={() => setFilterVisible((v) => !v)}
            style={filterVisible ? { background: "var(--ds-surface-sunken)" } : undefined}
          >
            <Search className="ds-icon ds-icon--sm" />
          </button>
          <Link href="/markets/agents" className="ds-icon-btn ds-desk-mobile-hide" aria-label="AI 분석 에이전트" title="AI 분석 에이전트">
            <Bot className="ds-icon ds-icon--sm" />
          </Link>
          <button className="ds-btn ds-btn--utility" onClick={toggleTheme}>
            {theme === "light" ? <Moon className="ds-icon ds-icon--sm" /> : <Sun className="ds-icon ds-icon--sm" />}
            {theme === "light" ? "다크" : "라이트"}
          </button>
          {/* 설정 — 구 셸의 설정 모달(연결 계좌/마스터파일/인증)의 새 디자인
              버전. 모달은 ds-root 서브트리 안에서 렌더돼 테마 토큰을 상속한다. */}
          <button
            className="ds-icon-btn"
            aria-label="설정"
            title="설정 — 연결 계좌 · 마스터파일 · 인증"
            onClick={() => setSettingsOpen(true)}
            style={settingsOpen ? { background: "var(--ds-surface-sunken)" } : undefined}
          >
            <Settings className="ds-icon ds-icon--sm" />
          </button>
        </>
      }
      tiles={
        <>
          {livePriceLabel ? (
            <div className="ds-data-sm" data-desk-price-source="" style={{ color: "var(--ds-ink-muted)" }}>
              {livePriceLabel}
            </div>
          ) : null}
          <DeskQuoteTiles tiles={merged.tiles} status={quoteSlot} />
        </>
      }
      tabs={
        <div className="ds-row" style={{ flexWrap: "wrap" }}>
          {/* 탭 존재 여부는 **시장 능력**이다(수급=국장 전용) — 데이터 도착
              여부로 탭이 나타났다 사라지면 안 된다. */}
          {tabsFor(P.hasFlow).map((t) => (
            <button
              key={t.id}
              onClick={() => setTab(t.id)}
              className={`ds-btn ds-btn--sm ${tab === t.id ? "ds-btn--primary" : "ds-btn--utility"}`}
            >
              {t.label}
            </button>
          ))}
          <DeskRetryButton available={controller.retryAvailable} onRetry={handleBrokerChange} />
          {/* 호가 메타는 탭 줄의 남는 가로 공간에 — 우측 레일 호가 카드에서
              빼서 사다리(10호가)가 세로로 더 길게 보이게 한다. 좁은 화면에서는
              spacer 가 0 으로 줄며 스트립이 다음 줄로 wrap 된다. */}
          <span style={{ flex: 1 }} />
          {!readOnlyProduct ? (
            <DeskOrderbookMetaStrip presentation={P} meta={orderbookMeta} quote={live.selected} auction={auctionMeta} status={slot("orderbook")} />
          ) : null}
        </div>
      }
      chart={
        tab === "chart" ? (
          /* 실계좌 감시 화면의 핵심 패널은 경계로 격리한다 — 차트 하나가 던져도
             호가·주문·테이프는 살아 있어야 한다. 경계는 memo 컴포넌트 **바깥**
             이라 5Hz 경로의 memo 재조정 차단은 그대로다. */
          <DeskPanelBoundary label="차트" resetKey={`${selected}|${timeframe}|${session}`}>
          <DeskChartPanel
            presentation={P}
            instrument={{ code: selected, name: active?.name ?? selected, exchange: active?.exchange }}
            theme={theme}
            candles={candles}
            officialCandles={overlay.officialCandles}
            indicators={indicators}
            rsSeries={rsSeries}
            rsNote={overlay.rsNote}
            livePrice={displayEventPrice}
            /* 프레임 시각 — 분봉 버킷 판정 근거. 렌더에서 시계를 읽지 않는다.
               **스트림이 신선할 때만** 넘긴다: 죽은 스트림의 오래된 recv_ts 로
               버킷을 계산하면 이미 마감된 분봉을 "진행 중"으로 오판한다. */
            liveTs={quoteStreamFresh ? live.selected?.ts ?? null : null}
            /* 5Hz 틱 버스 — 차트는 이걸 구독해 마지막 봉만 update() 한다.
               identity 가 마운트 동안 고정이라 memo 가 깨지지 않는다.
               목업 모드에서는 버스를 내리지 않는다(폴백 livePrice 경로 사용). */
            ticks={feedEnabled ? live.ticks : undefined}
            /* 봉을 만든 세션 축. 거래소 축(국장)이면 축이 달라도 가격은 쓰고
               거래량만 막는다. 시각 창 축(미장 세션)이면 계열이 그 창으로 이미
               잘려 있어 다른 세션 표본은 통째로 버린다(규칙 12). */
            selectedSession={session}
            candleAxis={feedEnabled ? overlay.candleAxis : undefined}
            candleAuthority={feedEnabled ? overlay.candleAuthority : undefined}
            persistenceCoverage={feedEnabled ? overlay.persistenceCoverage : undefined}
            deskChart={feedEnabled ? overlay.deskChart : undefined}
            sessionFormingBar={feedEnabled ? overlay.sessionFormingBar : undefined}
            liveBarPolicy={feedEnabled ? overlay.liveBarPolicy : undefined}
            /* `livePrice` 를 실어 온 프레임의 축 — 헤더 readout 과 폴백 입력이
               캔버스와 같은 게이트를 타게 한다. `liveTs` 와 **같은 조건**으로
               넘긴다: 스트림이 죽었으면 그 가격은 폴 값이라 축이 없다(직전
               프레임의 축을 붙이면 없는 사실을 라벨로 만드는 것이다). */
            liveAxis={feedEnabled && quoteStreamFresh ? live.selected?.axis ?? null : null}
            onRetry={controller.retryCandles}
            status={slot("candles")}
            timeframe={timeframe}
            onTimeframeChange={setTimeframe}
          />
          </DeskPanelBoundary>
        ) : tab === "intraday" ? (
          <DeskIntradayPanel
            presentation={P}
            data={merged.intraday}
            status={slot("intraday")}
            historyStatus={
              overlay.intradayHistory ?? {
                phase: "pending",
                reason: "저장 기록 동기화 중",
              }
            }
            onSelectDate={selectIntradayHistoryDate}
          />
        ) : tab === "technical" ? (
          merged.technical
            ? <DeskTechnicalPanel data={merged.technical} storagePrefix={storagePrefix} />
            : <DeskEmptyCard title="계산 지표" subject="계산 지표" status={slot("technical")} rows={6} fill />
        ) : tab === "info" ? (
          <div className="ds-stack" style={{ flex: 1, minHeight: 0, overflow: "auto" }}>
            <DeskStockInfoPanel
              data={merged.stockInfo}
              financials={merged.financials5y}
              news={merged.news}
              agentReports={merged.agentReports}
              theme={theme}
              /* 종목 개요·공시·증권사 리포트는 context-service 패널
                 (`company-overview` / `official` / `reports`)이 소스다.
                 재무 요약은 이미 받아둔 재무 응답을 패널이 재사용한다. */
              infoStatus={slot("stockInfo")}
              financialsStatus={slot("financials")}
              newsStatus={slot("news")}
              agentsStatus={slot("agents")}
              onRetryInfo={controller.retryStockInfo}
            />
            {!(isNonStockProductInfo(merged.stockInfo?.productInfo) || readOnlyProduct) && (
              merged.financials
                ? <DeskFinancialsPanel data={merged.financials} theme={theme} storagePrefix={storagePrefix} />
                : <DeskEmptyCard title="재무제표" subject="재무제표" status={slot("financials")} rows={6} />
            )}
          </div>
        ) : tab === "flow" ? (
          (merged.flow || P.id === "kr")
            ? <DeskFlowPanel code={selected} session={session} symbolExchange={active?.exchange} data={merged.flow ?? {}} theme={theme} presentation={P} status={slot("flow")} storagePrefix={storagePrefix} />
            : <DeskEmptyCard title="종목수급" subject="투자자별 수급" status={slot("flow")} rows={6} fill />
        ) : tab === "account" ? (
          merged.account && merged.holdings
            ? <DeskAccountPanel presentation={P} account={merged.account} holdings={merged.holdings} />
            : <DeskEmptyCard title="계좌" subject="계좌 잔고·보유종목" status={slot("account")} rows={5} fill />
        ) : (
          merged.community
            ? <DeskCommunityPanel data={merged.community} />
            : <DeskEmptyCard title="커뮤니티" subject="커뮤니티 수집" status={slot("community")} rows={4} fill />
        )
      }
      rail={
        <>
          {/* 주문 티켓 — 호가 클릭이 가격으로 들어오고 공용 controller가 주문·
              안전 확인·매수가능 조회·사후 재동기화를 한 덩어리로 소유한다. */}
          <div data-desk-order-ticket="" style={{ flexShrink: 0 }}>
            <DeskPanelBoundary label="주문 티켓" resetKey={selected}>
              <DeskTradePanel
                presentation={P}
                controller={orderController}
                availableCash={merged.account?.cash ?? null}
              />
            </DeskPanelBoundary>
          </div>
          {/* 조회 전용 상품은 주식 호가·체결 스켈레톤을 숨기고 잠금 카드·계좌 미체결만 유지한다. */}
          {!readOnlyProduct ? (
            <>
              <DeskResizable storageKey="rail-orderbook" storagePrefix={storagePrefix} initial={askLevels?.length ? 360 : 120} min={120} contentMinimum>
                <DeskPanelBoundary label="호가" resetKey={`${selected}|${session}`}>
                  <DeskOrderBook
                    presentation={P}
                    asks={askLevels}
                    bids={bidLevels}
                    lastPrice={livePrice}
                    meta={orderbookMeta}
                    auction={auctionMeta}
                    retainedBookAfterFailure={retainedBookAfterFailure}
                    status={slot("orderbook")}
                    onSelectPrice={requestPrefill}
                  />
                </DeskPanelBoundary>
              </DeskResizable>
              <DeskResizable storageKey="rail-tape" storagePrefix={storagePrefix} initial={300} min={120}>
                <DeskPanelBoundary label="체결" resetKey={`${selected}|${session}`}>
                  <DeskTape presentation={P} trades={tape} status={slot("tape")} note={tapeNote} />
                </DeskPanelBoundary>
              </DeskResizable>
            </>
          ) : null}
          <DeskResizable storageKey="rail-orders" storagePrefix={storagePrefix} initial={420} min={160}>
            <DeskOrderActivityPanel
              presentation={P}
              selectedCode={selected}
              orders={merged.orders}
              meta={merged.orderMeta}
              status={slot("orders")}
              historyStatus={
                // 어댑터가 이력 조회를 실제로 시도한 결과만 쓴다 — 상수 주입 금지.
                // 이력 도착=live, 실패=failed(+사유), 첫 응답 전=pending.
                overlay.orderHistory ?? {
                  phase: "pending",
                  reason: "이력 동기화 중",
                }
              }
              onCancel={orderController.cancel}
              onModify={orderController.modify}
              mutationBusy={orderController.state.actionBusy}
              mutationDisabledReason={orderController.disabledReason}
              reconcileOperations={orderController.reconcile?.status?.operations}
              provider={orderController.provider}
            />
          </DeskResizable>
          {!readOnlyProduct && P.hasFlow && <DeskResizable storageKey="rail-peers" storagePrefix={storagePrefix} initial={240} min={120}>
            <DeskPeerPanel presentation={P} rows={merged.peers} status={slot("flow")} />
          </DeskResizable>}
        </>
      }
      /* 종목 기본 정보는 페이지 최하단으로 — 위쪽 세로 공간을 차트에 준다. */
      footer={merged.hero?.rows.length ?
        <DeskHeroStatsBar
          stats={merged.hero}
          status={slot("hero")}
          position={merged.myPosition}
          presentation={P}
          collapsed={heroCollapsed}
          onToggle={() => setHeroCollapsed((v) => !v)}
          variant="footer"
        /> : undefined
      }
      />
      )}
      <DeskSettingsModal
        open={settingsOpen}
        onClose={() => setSettingsOpen(false)}
        onBrokerChange={handleBrokerChange}
      />
    </div>
  );
}
