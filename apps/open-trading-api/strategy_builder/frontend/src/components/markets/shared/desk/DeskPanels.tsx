"use client";
import type { DeskLiveQuoteSnapshot } from "./live/types";
import type { TapeNote } from "./live/recent-trades";

/**
 * 공용 데스크 패널 — 국장/미장이 같은 컴포넌트를 쓰고 데이터만 갈아끼운다.
 *
 * 현재는 정식 국장·미장 데스크가 실데이터로 소비한다. 실 보드
 * (`DomesticMainDesktopBoard` / `OverseasMainDesktopBoard`)가 흡수할 때는
 * 이미 쓰고 있는 `orderbookProps` 같은 슬롯 번들을 이 props 모양에 맞추면 된다.
 *
 * 스타일은 전부 `.ds-*` 프리미티브라 앱이 `tokens.css` 를 로드하는 시점
 * (계획서 Phase 1)에 그대로 실 화면에 적용된다.
 *
 * SW-P11-F3: 좁은 호가 머리는 배지를 줄바꿈해 전체 상태를 읽을 수 있게 한다.
 * 축과 시각은 유지하고 카드의 자연 높이 측정을 따른다.
 * U7: 종목 코드·가격은 전폭 행을 쓴다. 고정 sparkline/등락률과 한 행에서
 * 남는 폭을 나누면 절대가격이 ellipsis 뒤로 사라지므로 그 배치는 기각했다.
 * 국장·미장 및 시세 없음 모두 같은 읽기 가능한 행을 보존한다.
 * N13: 저장 선호 높이와 별개로 이 카드의 header·20행·합계·현재 안내 자연
 * 높이를 DeskResizable이 관찰한다. 행 삭제/축소나 overflow 절단은 기각했다.
 */

import { memo, useEffect, useMemo, useRef, useState } from "react";
import type { DeskRealtimeState, DeskWatchlistInstrument } from "./live/types";
import { WATCHLIST_SYMBOL_UNCONFIRMED } from "@/lib/watchlist-normalize";
import { searchDeskSymbols, type DeskSearchProductFilter, type DeskSymbolSearch } from "@/lib/api/desk-symbols";
import { searchResultNotice } from "@/lib/api/search-results";
import { outsideNames } from "./outside-names";
import { usExchangeLabel } from "./presentation";
import type { LsRealtimeVI } from "@/lib/api/market";
import { VIBadge } from "@/components/markets/shared/VIBadge";
import {
  formatOrderbookSpread,
  ladderBarWidth,
  ladderPeakQty,
} from "./live/orderbook";
import type {
  DeskInstrument,
  DeskOrderbookMeta,
  DeskLevel,
  DeskPeerRow,
  DeskTile,
  DeskTrade,
  MarketId,
  MarketPresentation,
} from "./types";
import {
  DESK_SLOT_PENDING,
  DeskEmptyNote,
  deskUserReason,
  DeskSkeleton,
  DeskSkeletonRows,
  type DeskSlotStatus,
} from "./DeskEmptyState";
import {
  SPARK_H,
  SPARK_W,
  describeSparkGeometry,
  sparkDomainOf,
  sparkGeometry,
  type SparkDomain,
  type SparkInput,
} from "./spark-path";

/**
 * 시드 소스의 기록 간격(초). 트렌드 레코더가 30초마다 한 점을 쓴다
 * (api-gateway-go/handlers/market_trends.go `marketTrendTickInterval`).
 * 공백 임계가 이 값에서 파생되므로, 소스를 바꾸면 여기도 함께 바꿔야 한다.
 */
const SPARK_SOURCE_CADENCE_SEC = 30;

function isOldBookDate(syncedAt?: string): boolean {
  const m = syncedAt?.match(/^(\d{4})\. (\d{2})\. (\d{2})\./);
  if (!m) return false;
  const today = new Date().toLocaleDateString("sv-SE", { timeZone: syncedAt?.endsWith("ET") ? "America/New_York" : "Asia/Seoul" });
  return `${m[1]}-${m[2]}-${m[3]}` < today;
}

export const deskDirClass = (n: number | null) =>
  n != null && n > 0 ? "ds-up" : n != null && n < 0 ? "ds-down" : "ds-flat";

/* ── 스파크라인 ────────────────────────────────────────────────────────── */
/**
 * 사이드바 미니 곡선 — **실측 체결가 계열만** 그린다.
 *
 * 종전 구현은 등락률을 시드로 한 LCG 난수(`s = (s*1103515245+12345) % 2^31`)로
 * 16점을 만들어 그렸다. 라이브 모드에서도 그려졌고, 스트림이 붙어 rate 가 초당
 * 갱신되기 시작하자 곡선 모양이 매초 바뀌어 **실데이터처럼 보였다.**
 * 정지한 가짜보다 움직이는 가짜가 나쁘다 — 그래서 생성기를 통째로 지웠다.
 *
 * 지금 받는 `spark` 는 전부 실측값이다 — 그 세션 축의 당일 백필 계열이고,
 * 시드 소스와 축 근거(라이브 틱을 꼬리에 붙이지 않는 이유 포함)는
 * `live/spark.ts` 에 있다. 점이 2개 미만이면(=기록도 프레임도 아직 없으면)
 * 곡선을 그리지 않고 자리만 비운다 — 레이아웃이 흔들리지 않게 크기는 유지하고,
 * 왜 비었는지는 사이드바 상태 칩 사유로 나간다.
 *
 * 점 수 상한은 소비자(useDeskLiveData)가 정한다.
 *
 * ── 기록 공백 ────────────────────────────────────────────────────────────
 * 각 점이 시각(`ts`)을 들고 오므로 x축은 "몇 번째 점"이 아니라 **몇 시**다.
 * 기록이 끊긴 구간(국장 통합 계열 08:49:30 → 09:00:00, 미장 KST 09:00~10:00)은
 * 선을 끊고 그 자리에 세로 음영을 깐다 — 균등 x축에서 한 칸 계단으로 그리면
 * "한 틱 만에 튀었다"로 읽히는데, 실제로는 관측이 없던 구간이다. 좌표·임계값
 * 근거는 전부 `spark-path.ts` 에 있다.
 *
 * 시각 없는 `number[]` 호출자도 그대로 동작한다(공백 없는 계열은 종전과 같은
 * 좌표). 그림만으로 읽히지 않는 좁은 공백은 `title`/`aria-label` 로 나간다.
 */
export function DeskSparkline({
  rate, points, domain,
}: {
  rate: number | null;
  points?: SparkInput;
  /** 사이드바 전 행이 공유하는 시간축. 없으면 자기 구간을 도메인으로 쓴다. */
  domain?: SparkDomain | null;
}) {
  // 기하와 라벨을 한 memo 에 묶는다 — 둘은 같은 입력에서 나오고, 훅을 쪼개면
  // 사이드바가 5Hz 로 리렌더될 때 의존성만 두 벌이 된다(규칙 14).
  const view = useMemo(() => {
    // 소스 박자를 알려준다. 모듈 기본값(180초)은 3분봉 전제라 절대하한이 12분인데,
    // 지금 시드는 **30초 간격 트렌드 레코더**(market_trends.go marketTrendTickInterval)
    // 라서 그 하한이면 실제 공백을 놓친다 — 실측된 국장 세션 경계 공백이
    // 08:49:30 → 09:00:00 의 10.5분이라 12분 하한 바로 아래로 빠져나간다.
    // 30초를 주면 하한이 2분이 되어 "레코더가 두 번 이상 걸렀다"를 공백으로 본다.
    const geometry = sparkGeometry(points, { domain, bucketSec: SPARK_SOURCE_CADENCE_SEC });
    return geometry ? { geometry, label: describeSparkGeometry(geometry) } : null;
  }, [points, domain]);
  const color =
    rate != null && rate > 0 ? "var(--ds-up)" : rate != null && rate < 0 ? "var(--ds-down)" : "var(--ds-flat)";
  return (
    <svg
      width={SPARK_W}
      height={SPARK_H}
      viewBox={`0 0 ${SPARK_W} ${SPARK_H}`}
      style={{ flex: "none" }}
      role={view ? "img" : undefined}
      aria-label={view?.label}
      aria-hidden={view == null}
    >
      {view && <title>{view.label}</title>}
      {/* 공백 음영을 **선보다 먼저** 깐다. 폭이 1px 남짓이라 선 구멍만으로는
          stroke(1.5px)에 묻히는데, 높이 20px 를 다 쓰는 세로 띠면 읽힌다.
          `crispEdges` 로 픽셀 경계에 스냅해 1px 띠가 2픽셀 50% 로 번져
          사라지는 것을 막는다. 폭은 실제 시간 비율 그대로라 과장이 없다. */}
      {view?.geometry.gaps.map((gap, i) =>
        gap.drawn ? (
          <rect
            key={`gap-${i}`}
            x={gap.x}
            y={0}
            width={gap.w}
            height={SPARK_H}
            fill="var(--ds-ink-faint)"
            opacity={0.45}
            shapeRendering="crispEdges"
          />
        ) : null,
      )}
      {view?.geometry.segments.map((pts, i) => (
        <polyline key={`seg-${i}`} points={pts} fill="none" stroke={color} strokeWidth="1.5" />
      ))}
      {/* 양옆이 모두 공백인 단독 관측 — 선이 못 되지만 실측값이라 버리지 않는다. */}
      {view?.geometry.dots.map((dot, i) => (
        <circle key={`dot-${i}`} cx={dot.x} cy={dot.y} r={0.9} fill={color} />
      ))}
    </svg>
  );
}

/* ── 관심종목 사이드바 ─────────────────────────────────────────────────── */
/**
 * ⚠️ 아래 4개 패널(사이드바·호가·체결·차트/주문)은 전부 `memo` 로 내보낸다.
 * 페이지가 200ms flush(5Hz)의 라이브 스냅샷을 소비하기 시작하면서 상위 렌더가
 * 초당 최대 5회 돌기 때문이다. memo 경계가 없으면 그 5회가 호가 20행 + 체결
 * 60행을 포함한 ~20개 패널 JSX 전체 재조정으로 번진다(CLAUDE.md 규칙 14 —
 * 훅을 쪼개는 대신 **리렌더를 격리**한다).
 */
function RealtimeStateBadges({ state }: { state?: DeskRealtimeState }) {
  if (!state) return null;
  const subscription = {
    subscribed_live: null, axis_pending: "구독 대기", demand_overflow: "한도 초과",
    unsupported_venue: "거래소 미지원", feed_disconnected: "연결 끊김", closed_session: "장 마감",
  }[state.subscription_state];
  return <span data-subscription-state={state.subscription_state} data-data-state={state.data_state}>
    {subscription && <span className="ds-badge ds-badge--muted">{subscription}</span>}
    {state.tradeUnconfirmed && <span className="ds-badge ds-badge--muted">체결 불완전</span>}
  </span>;
}

const KR_PRODUCT_FILTERS: ReadonlyArray<{ id: DeskSearchProductFilter; label: string }> = [
  { id: "all", label: "전체" },
  { id: "stock", label: "주식" },
  { id: "etf_etn", label: "ETF·ETN" },
  { id: "domestic_bond", label: "채권" },
  { id: "domestic_fo", label: "선옵" },
  { id: "elw", label: "ELW" },
];
const US_PRODUCT_FILTERS: ReadonlyArray<{ id: DeskSearchProductFilter; label: string }> = [
  { id: "all", label: "전체" },
  { id: "stock", label: "주식" },
  { id: "etf_etn", label: "ETF·ETN" },
  { id: "overseas_fo", label: "해외선물" },
];

function DeskWatchlistSidebarImpl({
  presentation, items, selected, selectedExchange, onSelect, icon,
  filterVisible = false, autoFocusOnOpen = false, onCloseFilter, filter = "", onFilterChange,
  status = DESK_SLOT_PENDING, note = null, viByCode,
}: {
  presentation: MarketPresentation;
  /** 구독 목록이 아직 없으면 `undefined` — **목업 목록으로 채우지 않는다.** */
  items?: DeskWatchlistInstrument[];
  selected: string;
  selectedExchange?: string | null;
  onSelect: (code: string, exchange?: string, productType?: DeskSymbolSearch["items"][number]["productType"]) => void;
  icon?: React.ReactNode;
  /** 상단바 Search 토글과 연동되는 종목 필터 입력 표시 여부. */
  filterVisible?: boolean;
  /** 데스크톱 Search 버튼으로 닫힘→열림 전환 시에만 1회 포커스한다(모바일 진입 자동 포커스 금지). */
  autoFocusOnOpen?: boolean;
  /** Escape 키로 빈 필터를 닫을 때 호출한다. */
  onCloseFilter?: () => void;
  filter?: string;
  onFilterChange?: (value: string) => void;
  /** items 가 없을 때 무엇을 그릴지 결정한다(대기/실패/미제공). */
  status?: DeskSlotStatus;
  /**
   * 곡선(스파크라인)에 대한 사유 — **목록이 차 있어도** 보여야 한다.
   * `status.reason` 은 목록 자체가 비었을 때만 그려지므로, "종목은 있는데 곡선만
   * 비었다"거나 "곡선 값의 축이 이 세션 전용이 아니다"(규칙 11 근거 표기)를
   * 담을 자리가 따로 필요하다. 지어낸 곡선으로 메우지 않는 대신 사유를 남긴다.
   */
  note?: string | null;
  /**
   * 활성 VI(코드→VI) — 국장 전용 8초 폴 산물. **memo 계약**: 상위는 이 Map 의
   * 참조를 그대로 내리고(행에서 조회), 파생 배열·객체로 바꿔 내리지 말 것 —
   * 5Hz 경로 값과 섞어 매 렌더 새 identity 를 만들면 이 memo 경계가 무력화된다.
   * Map identity 는 폴 tick(8초)마다만 바뀌므로 재조정 부담은 tick 당 1회다.
   */
  viByCode?: Map<string, LsRealtimeVI>;
}) {
  // 곡선의 시간축을 **행끼리 공유**한다. 행마다 자기 구간으로 64px 를 꽉 채우면
  // 모든 곡선이 같은 폭이 되어 "이 종목은 NXT 구간에 기록이 없다"가 화면에서
  // 사라진다. 필터가 아니라 `items` 전체로 계산하는 이유는 두 가지다 — 타이핑
  // 중에 축이 흔들리지 않고, 필터가 바뀔 때마다 재계산하지 않는다.
  // (스칼라 두 개를 deps 로 써서 객체 identity 를 고정한다. 상위가 5Hz 로 새
  //  배열을 만들어도 곡선 memo 가 깨지지 않는다.)
  const domain = sparkDomainOf(items?.filter(w => !w.symbolUnconfirmed).map(w => w.spark) ?? []);
  const domainT0 = domain?.t0 ?? 0;
  const domainT1 = domain?.t1 ?? 0;
  const sparkDomain = useMemo(
    () => (domainT1 > domainT0 ? { t0: domainT0, t1: domainT1 } : null),
    [domainT0, domainT1],
  );

  const keyword = filter.trim().toLowerCase();
  const market = presentation.id;
  // 통합 검색 상품군 필터 — 시장이 바뀌면 그 시장의 기본값(전체)으로 되돌린다.
  const [productFilterState, setProductFilterState] = useState<{ market: MarketId; value: DeskSearchProductFilter }>({ market, value: "all" });
  const productFilter: DeskSearchProductFilter = productFilterState.market === market ? productFilterState.value : "all";
  const setProductFilter = (value: DeskSearchProductFilter) => setProductFilterState({ market, value });
  const productFilters = market === "kr" ? KR_PRODUCT_FILTERS : US_PRODUCT_FILTERS;
  // 관심 종목 밖 검색도 같은 결과·취소·선택 경로를 쓴다.
  const searchKey = `${market}|${productFilter}|${keyword}`;
  const [searchState, setSearchState] = useState<{
    key: string;
    result: DeskSymbolSearch | null;
    settled: boolean;
  } | null>(null);
  const currentSearch = searchState?.key === searchKey ? searchState : null;
  const outsideResult = keyword ? currentSearch?.result ?? null : null;
  const searchSettled = Boolean(keyword && currentSearch?.settled);
  useEffect(() => {
    if (!keyword) return;
    let live = true;
    let gotResult = false;
    const timer = window.setTimeout(() => {
      void searchDeskSymbols(market, keyword, 8, {
        onResult: result => {
          if (live) {
            gotResult = true;
            setSearchState({ key: searchKey, result, settled: true });
          }
        },
        isCancelled: () => !live,
      }, productFilter).then(() => {
        if (live && !gotResult) setSearchState({ key: searchKey, result: null, settled: true });
      }).catch(() => {
        if (live) setSearchState({ key: searchKey, result: null, settled: true });
      });
    }, 250);
    return () => { live = false; window.clearTimeout(timer); };
  }, [keyword, market, productFilter, searchKey]);
  const filterInputRef = useRef<HTMLInputElement>(null);
  const prevFilterVisibleRef = useRef(filterVisible);
  useEffect(() => {
    const opened = autoFocusOnOpen && filterVisible && !prevFilterVisibleRef.current;
    prevFilterVisibleRef.current = filterVisible;
    if (opened) filterInputRef.current?.focus();
  }, [autoFocusOnOpen, filterVisible]);
  const outsideItems = outsideResult?.items.filter((o) => !items?.some((w) => w.code === o.code && (!o.exchange || w.exchange === o.exchange))) ?? [];
  const searchNotice = searchResultNotice(outsideResult);
  const searchPartial = outsideResult?.partial || Boolean(outsideResult?.warning);
  const visibleItems = !items
    ? []
    : keyword
      ? items.filter(
          (w) =>
            w.name.toLowerCase().includes(keyword) ||
            w.code.toLowerCase().includes(keyword),
        )
      : items;
  const sidebarRef = useRef<HTMLElement>(null);
  useEffect(() => {
    const sidebar = sidebarRef.current;
    const row = Array.from(sidebar?.querySelectorAll<HTMLElement>("[data-desk-symbol], [data-desk-search-result]") ?? [])
      .find(node => node.dataset.deskSymbol === selected || node.dataset.deskSearchResult === selected);
    if (!sidebar || !row) return;
    const reveal = () => {
      const box = sidebar.getBoundingClientRect(), item = row.getBoundingClientRect();
      if (item.top < box.top) sidebar.scrollTop -= Math.ceil(box.top - item.top);
      else if (item.bottom > box.bottom) sidebar.scrollTop += Math.ceil(item.bottom - box.bottom);
    };
    reveal();
    // Quote/date labels can expand earlier rows after the initial selection.
    const observer = new ResizeObserver(reveal);
    observer.observe(sidebar);
    sidebar.querySelectorAll("[data-desk-symbol], [data-desk-search-result]").forEach(node => observer.observe(node));
    return () => observer.disconnect();
  }, [selected, items?.length, outsideItems.length]);
  return (
    <aside ref={sidebarRef} className="ds-sidebar" style={{ overflow: "auto" }}>
      <div className="ds-sidebar-brand">
        {icon}
        <span>{presentation.deskLabel}</span>
      </div>
      <div className="ds-sidebar-group" style={{ color: "var(--ds-ink-muted)" }}>관심 종목</div>
      {note && (
        <div
          className="ds-data-sm"
          style={{
            padding: "0 var(--ds-space-md) var(--ds-space-xs)",
            color: "var(--ds-ink-muted)",
            lineHeight: 1.35,
          }}
          title="시세 기록이 쌓이면 추이가 표시됩니다"
          data-desk-spark-note=""
        >
          {note}
        </div>
      )}
      <div
        className={`ds-watchlist-filter ${filterVisible ? "is-visible" : ""}`}
        style={{ padding: "0 var(--ds-space-sm) var(--ds-space-xs)" }}
      >
          <input
            ref={filterInputRef}
            className="ds-input"
            style={{ width: "100%" }}
            placeholder="이름·코드 필터"
            value={filter}
            onChange={(e) => onFilterChange?.(e.target.value)}
            onKeyDown={(e) => {
              if (e.key !== "Escape") return;
              e.preventDefault();
              if (filter) {
                onFilterChange?.("");
              } else {
                onCloseFilter?.();
              }
            }}
          />
          <div className="ds-row" style={{ flexWrap: "wrap", gap: 4, marginTop: 4 }} role="group" aria-label="상품군 필터">
            {productFilters.map((option) => (
              <button
                key={option.id}
                type="button"
                aria-pressed={productFilter === option.id}
                data-desk-product-filter={option.id}
                className={`ds-btn ds-btn--sm ${productFilter === option.id ? "ds-btn--primary" : "ds-btn--utility"}`}
                style={{ padding: "0 8px", height: 24 }}
                onClick={() => setProductFilter(option.id)}
              >
                {option.label}
              </button>
            ))}
          </div>
      </div>
      {/* 목록이 아직 없다 — 행 스켈레톤(대기) 또는 사유(실패/미제공).
          목업 종목을 대신 세우면 없는 구독 목록을 지어내는 것이 된다. */}
      {!items && (
        <div style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
          {status.phase === "pending"
            ? <DeskSkeletonRows rows={6} height={30} />
            : <DeskEmptyNote subject="구독 종목" status={status} align="left" style={{ padding: "var(--ds-space-md) 0" }} />}
        </div>
      )}
      {items && status.phase === "failed" && <p className="ds-data-sm" role="status">목록 조회 실패{items.length > 0 ? " · 이전 목록" : ""}</p>}
      {items && items.length === 0 && (
        <div className="ds-data-sm" style={{ color: "var(--ds-ink-muted)", padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
          구독 중인 종목이 없습니다
        </div>
      )}
      {searchNotice && (
        <div className="ds-data-sm" role="status" style={{ color: "var(--ds-ink-muted)", padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
          {searchNotice}
        </div>
      )}
      {keyword && searchSettled && !searchPartial && visibleItems.length === 0 && outsideItems.length === 0 && (
        <div className="ds-data-sm" style={{ color: "var(--ds-ink-muted)", padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
          일치하는 종목이 없습니다
        </div>
      )}
      {outsideItems.length > 0 && (
        <div className="ds-caption" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)", color: "var(--ds-ink-muted)" }}>관심 종목 밖 검색 결과</div>
      )}
      {outsideItems.map((o) => (
        <button key={`out-${o.exchange ?? ""}-${o.productType ?? ""}-${o.code}`} data-desk-search-result={o.code} onClick={() => { outsideNames.set(o.code, o.name); onSelect(o.code, o.exchange ?? undefined, o.productType); }}
          className={`ds-nav-row ${o.code === selected ? "ds-nav-row--active" : ""}`}>
          <span className="ds-data-md" style={{ fontWeight: 600 }}>
            {o.name}
            {o.productLabel && o.productType !== "stock" ? <span className="ds-badge ds-badge--muted ml-1" data-desk-product-badge={o.productType ?? o.productLabel}>{o.productLabel}</span> : null}
          </span>
          <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{o.code}</span>
        </button>
      ))}
      {visibleItems.map((w) => (
        <button
          key={`${w.exchange ?? ""}|${w.code}`}
          data-desk-symbol={w.code}
          data-desk-exchange={w.exchange}
          data-desk-list-source={w.source}
          disabled={w.symbolUnconfirmed}
          onClick={() => onSelect(w.code, w.exchange)}
          className={`ds-nav-row ${w.code === selected && (!selectedExchange || w.exchange === selectedExchange) ? "ds-nav-row--active" : ""}`}
          /* 종목명에 **한 줄을 통째로** 내어준다.
             종전에는 [이름+코드·가격 | 추세선 | 등락률]을 한 줄에 나란히 눕혔는데,
             사이드바 폭에서 추세선(고정폭)과 등락률(52px)을 빼고 남는 자리가 좁아
             이름이 글자 단위로 쪼개졌다("SK/하이/닉스", "LIG/디펜/스앤/에어/로스/페이/스").
             이름 줄을 추세선 위로 올려 폭을 다 쓰게 하고, 그래도 넘치는 긴 이름은
             줄바꿈 대신 말줄임(title 로 전문 노출)으로 처리한다. */
          style={{
            background: "none", border: "none", width: "100%", textAlign: "left",
            flexDirection: "column", alignItems: "stretch", gap: 4, flexShrink: 0, minHeight: 84,
          }}
        >
          <span
            style={{
              display: "block", fontWeight: 600, flexShrink: 0,
              whiteSpace: "nowrap", overflow: "hidden", textOverflow: "ellipsis",
            }}
            title={w.name}
          >
            {w.name}
            {/* 활성 VI 식별 — 해당 코드에 VI 가 없으면 자기침묵(null)이라
                평시 행 레이아웃에 아무 영향이 없다. 표시 전용. */}
            {w.botTier && <span className="ds-badge ds-badge--muted ml-1">{w.botTier === "live" ? "실전봇" : "모의봇"}</span>}
            {!w.symbolUnconfirmed && <VIBadge vi={viByCode?.get(w.code)} className="ml-1 align-middle" />}
          </span>
          {w.symbolUnconfirmed ? (
            <span data-desk-list-value className="ds-data-sm">{w.code} · {WATCHLIST_SYMBOL_UNCONFIRMED}</span>
          ) : <>
          <span style={{ display: "flex", flexWrap: "wrap", justifyContent: "space-between", alignItems: "center", gap: "var(--ds-space-sm)" }}>
            <span
              data-desk-list-value
              className="ds-data-sm"
              style={{
                color: "var(--ds-ink-muted)", flex: "1 0 100%", minWidth: 0,
                whiteSpace: "normal", overflowWrap: "anywhere",
              }}
            >
              {w.code}{w.exchange && items?.some(item => item.code === w.code && item.exchange !== w.exchange)
                ? ` · ${usExchangeLabel(w.exchange) ?? w.exchange}` : ""} · {w.price == null ? (w.quotePending ? "확인 중" : "시세 없음") : presentation.price(w.price)}
            </span>
            <DeskSparkline rate={w.rate} points={w.spark} domain={sparkDomain} />
            <span
              className={`ds-data-sm ${deskDirClass(w.rate)}`}
              style={{ width: 52, textAlign: "right", flex: "none" }}
            >
              {w.rate == null ? "―" : `${w.rate > 0 ? "+" : ""}${w.rate.toFixed(2)}%`}
            </span>
          </span>
          <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)", minHeight: "2.8em" }}>
            {/* 지난 세션 마지막 값은 출처와 무관하게 표기한다 — 종가도 거래일을 함께
                보여야 한다. 날짜·시각·시장 존 형식은 quoteSourceLabel 이 정한다. */}
            {w.quoteLabel}
            {w.secondaryQuoteLabel ? (
              <span data-desk-secondary-quote>{" / "}{w.secondaryQuoteLabel}</span>
            ) : null}
            <RealtimeStateBadges state={w.realtimeState} />
            {w.sparkLabel ? <span style={{display:"block"}}>{w.sparkLabel}</span> : null}
          </span>
          </>}
        </button>
      ))}
    </aside>
  );
}
export const DeskWatchlistSidebar = memo(DeskWatchlistSidebarImpl);

/* ── 시세 타일 ─────────────────────────────────────────────────────────── */
/**
 * 타일 라벨(시/고/저/거래량)은 시장별 어댑터가 값과 함께 준다 — 값이 없는데
 * 라벨만 세우면 그 라벨이 목업에서 온다는 뜻이라, 미도착 상태에서는 라벨 없이
 * 카드 골격 4칸만 남긴다(P2: 높이 유지, P1: 숫자 없음).
 */
export function DeskQuoteTiles({
  tiles, status = DESK_SLOT_PENDING,
}: {
  tiles?: DeskTile[];
  status?: DeskSlotStatus;
}) {
  if (!tiles?.length) {
    return (
      <div className="ds-grid-4 ds-desk-kpi-grid">
        {Array.from({ length: 4 }, (_, i) => (
          <div key={i} className="ds-card ds-desk-kpi-card" style={{ padding: "var(--ds-space-sm) var(--ds-space-md)" }}>
            <div className="ds-stat">
              {status.phase === "pending" ? (
                <>
                  <DeskSkeleton width={52} height={9} />
                  <DeskSkeleton width="72%" height={17} />
                </>
              ) : (
                <>
                  <span className="ds-stat-label">{["시가", "고가", "저가", "거래량"][i]}</span>
                  <span className="ds-data-lg ds-desk-kpi-value" style={{ fontWeight: 700, color: "var(--ds-ink-muted)" }}>―</span>
                </>
              )}
            </div>
          </div>
        ))}
      </div>
    );
  }
  return (
    <div className="ds-grid-4 ds-desk-kpi-grid">
      {tiles.map((t) => (
        <div key={t.label} className="ds-card ds-desk-kpi-card" style={{ padding: "var(--ds-space-sm) var(--ds-space-md)" }}>
          <div className="ds-stat">
            <span className="ds-stat-label">{t.label}</span>
            <span className={`ds-data-lg ds-desk-kpi-value ${t.tone ?? ""}`} style={{ fontWeight: 700 }}>{t.value}</span>
          </div>
        </div>
      ))}
    </div>
  );
}

/* ── 호가 메타 스트립 ──────────────────────────────────────────────────── */

/**
 * 강도(%) 표시 가드 — 잔량 0 나눗셈 등으로 비정상 값이 흘러오면(비유한·음수·
 * 1,000% 이상) 값을 고치지 않고 **표시만** null(―) 처리한다. 상식 범위는
 * "0 ~ 수백%"로 잡는다.
 */
const strengthText = (v: number | null): string | null =>
  v != null && Number.isFinite(v) && v >= 0 && v < 1000 ? `${v.toFixed(1)}%` : null;

/** 호가 사다리의 거래소 축 라벨(J/NX/UN). */
const ORDERBOOK_AXIS_LABEL: Record<"J" | "NX" | "UN", string> = {
  J: "KRX 호가",
  NX: "NXT 호가",
  UN: "통합 호가",
};

/**
 * 체결강도·호가강도·예상체결가/량·스프레드 — 호가 카드 안에 세로로 끼우면
 * 사다리(10호가)가 잘리므로, 메인 영역 탭 줄의 남는 가로 공간에 얹는
 * 컴팩트 한 줄 스트립이다. 좁은 화면에서는 항목 단위로 줄바꿈된다.
 */
export function DeskOrderbookMetaStrip({
  presentation, meta, auction, quote, status = DESK_SLOT_PENDING,
}: {
  presentation: MarketPresentation;
  meta?: DeskOrderbookMeta;
  quote?: DeskLiveQuoteSnapshot | null;
  auction?: Pick<DeskOrderbookMeta, "expectedPrice" | "expectedVolume" | "auctionNote"> | null;
  status?: DeskSlotStatus;
}) {
  const quoteTrade = quote?.strength == null ? null : strengthText(quote.strength);
  const restoredTrade = quoteTrade != null && quote?.ts === 0;
  // 호가 응답이 없어도 별도 예상체결 값은 표시한다. 호가 강도와 스프레드는
  // 원천 없이 숫자를 그리면 실제 호가가 있다는 진술이 되므로 `―`로 남긴다.
  if (!meta) {
    const auctionValues: Record<string, string | null> = {
      체결강도: quoteTrade,
      예상체결가: auction?.expectedPrice != null ? presentation.price(auction.expectedPrice) : null,
      예상체결량: auction?.expectedVolume != null ? `${presentation.qty(auction.expectedVolume)}주` : null,
    };
    return (
      <div className="ds-row" style={{ flexWrap: "wrap", gap: "var(--ds-space-xxs) var(--ds-space-md)" }}>
        {["체결강도", "호가강도", "예상체결가", "예상체결량", "스프레드"].map((label) => (
          <span key={label} className="ds-row" style={{ gap: 4, whiteSpace: "nowrap" }}>
            <span className="ds-stat-label">{label}</span>
            {auctionValues[label] != null
              ? <span className="ds-data-sm" style={{ fontWeight: 700 }}>{auctionValues[label]}{label === "체결강도" && restoredTrade ? " · 마지막" : ""}</span>
              : status.phase === "pending"
              ? <DeskSkeleton width={40} height={11} />
              : <span className="ds-data-sm" style={{ fontWeight: 700, color: "var(--ds-ink-muted)" }}>―</span>}
          </span>
        ))}
        <span className="ds-data-sm" style={{ color: status.phase === "failed" ? "var(--ds-down-text)" : "var(--ds-ink-muted)" }}>
          {status.phase === "pending" ? "호가 불러오는 중…" : deskUserReason(status.reason) || "호가 없음"}
        </span>
      </div>
    );
  }
  const trade = strengthText(meta.tradeStrength);
  const useQuoteTrade = quoteTrade != null && (quote?.ts !== 0 || meta.tradeStrengthStatus !== "live" || trade == null);
  const book = strengthText(meta.orderbookStrength);
  const items: { label: string; value: string; tone?: string }[] = [
    useQuoteTrade
      ? { label: "체결강도", value: `${quoteTrade}${restoredTrade ? " · 마지막" : ""}`, tone: quote!.strength! >= 100 ? "ds-up" : "ds-down" }
      : meta.tradeStrengthStatus === "idle" || meta.tradeStrength == null
        ? { label: "체결강도", value: "수신 중" }
        : { label: "체결강도", value: trade ?? "―", tone: trade == null ? undefined : meta.tradeStrength >= 100 ? "ds-up" : "ds-down" },
    { label: "호가강도", value: book ?? "―", tone: book == null || meta.orderbookStrength == null ? undefined : meta.orderbookStrength >= 100 ? "ds-up" : "ds-down" },
    { label: "예상체결가", value: meta.expectedPrice != null ? presentation.price(meta.expectedPrice) : "—" },
    { label: "예상체결량", value: meta.expectedVolume != null ? `${presentation.qty(meta.expectedVolume)}주` : "—" },
    { label: "스프레드", value: formatOrderbookSpread(meta.spread, presentation.price) },
  ];
  return (
    <div className="ds-row" style={{ flexWrap: "wrap", gap: "var(--ds-space-xxs) var(--ds-space-md)" }}>
      {items.map((it) => (
        <span key={it.label} className="ds-row" style={{ gap: 4, whiteSpace: "nowrap" }}>
          <span className="ds-stat-label">{it.label}</span>
          <span className={`ds-data-sm ds-direction-info ${it.tone ?? ""}`} style={{ fontWeight: 700 }}>{it.value}</span>
        </span>
      ))}
    </div>
  );
}

/* ── 호가창 ────────────────────────────────────────────────────────────── */
/** 호가 카드 폭(~280px)보다 긴 마감 호가·실패·오래된 호가 배지는 카드 안에서 줄바꿈한다(카드 overflow:hidden 에 잘리지 않게). */
const ORDERBOOK_BADGE_FIT = { maxWidth: "100%", minWidth: 0, whiteSpace: "normal", overflowWrap: "anywhere" } as const;

function DeskOrderBookImpl({
  presentation, asks, bids, lastPrice, meta, auction, retainedBookAfterFailure = false, onSelectPrice, status = DESK_SLOT_PENDING,
}: {
  presentation: MarketPresentation;
  /** 사다리가 아직 없으면 `undefined` — 목업 호가로 채우지 않는다. */
  asks?: DeskLevel[];
  bids?: DeskLevel[];
  /** 체결가가 아직 없으면 `null` — 0 을 그리지 않는다. */
  lastPrice: number | null;
  meta?: DeskOrderbookMeta;
  auction?: Pick<DeskOrderbookMeta, "auctionNote"> | null;
  retainedBookAfterFailure?: boolean;
  /** 실제 카드처럼 가격을 눌러 주문 가격으로 넣을 수 있다 */
  onSelectPrice?: (price: number) => void;
  status?: DeskSlotStatus & { realtimeState?: DeskRealtimeState };
}) {
  // 막대 기준은 표시된 20행의 최대 잔량이다(`ladderPeakQty` 주석 참고).
  const peakQty = ladderPeakQty(asks ?? [], bids ?? []);
  const barPct = (qty: number) => ladderBarWidth(qty, peakQty);
  // 총잔량은 사다리가 있을 때만 합산한다 — 없을 때 0 은 "잔량이 0"이라는 진술이다.
  const askSum = asks ? asks.reduce((a, l) => a + l.qty, 0) : null;
  const bidSum = bids ? bids.reduce((a, l) => a + l.qty, 0) : null;
  const ladderMissing = !asks || !bids;
  const closingBookLabel = meta?.closingSession === "after" ? "애프터마켓 마감 호가"
    : meta?.closingSession === "regular" ? "정규장 마감 호가" : "마감 호가";
  const usBestOnly = presentation.id === "us" && asks && bids && asks.length > 0 && bids.length > 0 && asks.length + bids.length > 2 &&
    asks.slice(0, -1).every(level => level.qty === 0) && bids.slice(1).every(level => level.qty === 0);
  return (
    <div className="ds-card ds-card--flush">
      <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)", flexWrap: "wrap" }}>
        <div className="ds-row" data-desk-orderbook-badges="" style={{ flex: "1 1 auto", minWidth: 0, maxWidth: "100%", flexWrap: "wrap" }}>
          <span className="ds-data-lg" style={{ fontWeight: 600 }}>호가</span>
          {/* 배지는 데이터 상태다. 하트비트만 살아 있으면 수신 멎음으로 표시한다. */}
          {!meta ? (
            <span style={ORDERBOOK_BADGE_FIT} className={`ds-badge ds-direction-info ${status.phase === "failed" ? "ds-badge--down" : "ds-badge--muted"}`}>
              {status.phase === "pending" ? "연결 대기" : status.phase === "failed" ? "조회 실패" : "미제공"}
            </span>
          ) : retainedBookAfterFailure || meta.queryFailed ? (
            <span style={ORDERBOOK_BADGE_FIT} className="ds-badge ds-direction-info ds-badge--down" data-desk-orderbook-source={meta.dataState === "stalled" ? "stalled" : "stale"}>{meta.error ? deskUserReason(meta.error) : meta.dataState === "stalled" ? "호가 수신 멎음 · 보조 조회 실패" : "조회 실패 · 이전 호가"}</span>
          ) : meta.closingBook ? (
            <span style={ORDERBOOK_BADGE_FIT} className="ds-badge ds-badge--muted" data-desk-orderbook-source="rest-fallback">
              {closingBookLabel} · {meta.syncedAt}
            </span>
          ) : meta.origin === "sample" ? (
            <span className="ds-badge ds-badge--muted" title="예시 호가입니다">샘플</span>
          ) : (
            <span
              className={`ds-badge ds-direction-info ${meta.connected ? "ds-badge--up" : "ds-badge--muted"}`}
              style={ORDERBOOK_BADGE_FIT}
              data-desk-orderbook-source={meta.dataState === "live" || meta.connected && !meta.displayOnly ? "stream" : meta.dataState === "stalled" ? "stalled" : "rest-fallback"}
              title={meta.error ? deskUserReason(meta.error) : `${meta.sessionLabel ?? ""} · ${meta.source === "feed_snapshot" ? "마지막 관측" : "호가 조회"} · ${meta.syncedAt}`}
            >
              {meta.dataState === "live" || meta.connected && !meta.displayOnly ? "실시간" : meta.dataState === "stalled" ? "호가 수신 멎음 · 보조 조회" : "보조 조회 · 마지막 호가"}
            </span>
          )}
          <RealtimeStateBadges state={status.realtimeState} />
          {meta?.closingBook && (retainedBookAfterFailure || meta.queryFailed) && (
            <span style={ORDERBOOK_BADGE_FIT} className="ds-badge ds-badge--muted">{closingBookLabel} · {meta.syncedAt}</span>
          )}
          {meta && !meta.closingBook && !(meta.connected && !meta.displayOnly) && isOldBookDate(meta.syncedAt) && (
            <span style={ORDERBOOK_BADGE_FIT} className="ds-badge ds-badge--warning" data-desk-orderbook-old="" title={`마지막으로 받은 호가는 ${meta.syncedAt} 기준입니다`}>
              오래된 호가 · {meta.syncedAt.slice(0, 14)}
            </span>
          )}
        </div>
        <div className="ds-row" style={{ flex: "0 0 auto", maxWidth: "100%", justifyContent: "flex-end", flexWrap: "wrap", gap: "var(--ds-space-xs)" }}>
          {/* **지금 어느 축 사다리인지**를 카드에 드러낸다. 통합 호가는 KRX 마감 후
              NXT 잔량만 남는 것이 정상인데(unt_ = krx_ + nxt_), 표기가 없으면
              사용자에게는 "통합인데 NXT 호가가 보인다"로만 읽힌다 — 실제 제보가
              그것이었다. axisNote 는 축별 폴백이 일어났을 때 그 사유다(규칙 11). */}
          {(meta?.axis || meta?.sessionLabel) && (
            <span
              className="ds-badge ds-badge--muted"
              title={meta.axisNote ? deskUserReason(meta.axisNote) : `이 사다리는 ${(meta.axis ? ORDERBOOK_AXIS_LABEL[meta.axis] : meta.sessionLabel)} 잔량입니다`}
            >
              {(meta.axis ? ORDERBOOK_AXIS_LABEL[meta.axis] : meta.sessionLabel)}
            </span>
          )}
          {meta?.axisNote && (
            <span
              className="ds-data-sm"
              data-desk-orderbook-axis-note=""
              title={deskUserReason(meta.axisNote)}
              style={{
                flex: "1 1 auto",
                minWidth: 0,
                overflow: "hidden",
                color: "var(--ds-ink-muted)",
                textOverflow: "ellipsis",
                whiteSpace: "nowrap",
              }}
            >
              {deskUserReason(meta.axisNote)}
            </span>
          )}
          <span className="ds-data-sm" style={{ flex: "0 0 auto", color: "var(--ds-ink-muted)", whiteSpace: "nowrap" }}>{meta?.syncedAt ?? "―"}</span>
        </div>
      </div>

      {/* 사다리 미도착 — 표 자체를 그리지 않는다(빈 가격 행은 가짜 호가다). */}
      {ladderMissing && (
        <div style={{ padding: "var(--ds-space-md)" }}>
          {status.phase === "pending" && <DeskSkeletonRows rows={10} height={12} gap={5} />}
          <DeskEmptyNote subject="호가" status={status} />
        </div>
      )}

      {/* 체결강도·호가강도·예상체결·스프레드는 `DeskOrderbookMetaStrip` 으로
          분리 — 탭 줄의 남는 가로 공간에 얹어 사다리 세로 공간을 확보한다.
          연결 상태 뱃지·동기화 시각은 호가 카드 헤더에 남긴다. */}
      {(auction?.auctionNote ?? meta?.auctionNote) && <div className="ds-ob-note" data-auction-note>{auction?.auctionNote ?? meta?.auctionNote}</div>}
      {meta?.orderEntryOnly && !(auction?.auctionNote ?? meta.auctionNote) && (
        <div className="ds-ob-note">주문 접수 제한 구간 — 현재 세션의 체결 상태를 확인하세요</div>
      )}
      {meta?.error && <div className="ds-ob-note ds-down">{deskUserReason(meta.error)}</div>}
      {/* 10호가 20행을 스크롤 없이 한 눈에 — 컴팩트 밀도.

          열은 `매도잔량 | 호가 | 매수잔량` 3열을 **유지한다.** 잔량 막대를
          별도 열에서 잔량 셀 배경으로 옮겼지만 2열로 줄이면 안 된다 — 매도행은
          [잔량][가격], 매수행은 [가격][잔량]이 되어 **가격이 세로로 어긋난다.**
          비는 쪽 칸(`ds-ob-void`)이 한국 HTS 의 좌우 분리 그대로다. */}
      {usBestOnly && <div className="ds-caption" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
        최우선 잔량 · 매도 {presentation.qty(asks!.at(-1)!.qty)}주 · 매수 {presentation.qty(bids![0].qty)}주<br />
        나머지 호가 잔량은 0주로 제공됩니다.
      </div>}
      {asks && bids && (
      <table className="ds-table ds-ob-table">
        <tbody>
          {asks.map((a, index) => (
            <tr key={a.px}>
              <td
                className="ds-data-sm ds-ob-qty ds-ob-qty--ask"
                data-desk-best-ask-qty={index === asks.length - 1 ? "" : undefined}
              >
                {a.qty > 0 && <span className="ds-ob-qty-bar" style={{ width: barPct(a.qty) }} />}
                <span className="ds-ob-qty-num">{presentation.qty(a.qty)}주</span>
              </td>
              <td className="ds-ob-price-cell ds-down" style={{ fontWeight: 600 }}>
                <button className="ds-ob-price" onClick={() => !meta?.displayOnly && onSelectPrice?.(a.px)}>{presentation.price(a.px)}</button>
              </td>
              <td className="ds-ob-void" />
            </tr>
          ))}
          <tr className="ds-ob-last">
            <td colSpan={3} className="ds-data-lg ds-down"
                style={{ background: "var(--ds-surface-sunken)", textAlign: "center", fontWeight: 700 }}>
              {/* 체결가 미수신은 `―` — 0 원 체결가를 그리지 않는다 */}
              {lastPrice == null ? "―" : presentation.price(lastPrice)} <span className="ds-data-sm">체결가</span>
            </td>
          </tr>
          {bids.map((b, index) => (
            <tr key={b.px}>
              <td className="ds-ob-void" />
              <td className="ds-ob-price-cell ds-up" style={{ fontWeight: 600 }}>
                <button className="ds-ob-price" onClick={() => !meta?.displayOnly && onSelectPrice?.(b.px)}>{presentation.price(b.px)}</button>
              </td>
              <td
                className="ds-data-sm ds-ob-qty ds-ob-qty--bid"
                data-desk-best-bid-qty={index === 0 ? "" : undefined}
              >
                {b.qty > 0 && <span className="ds-ob-qty-bar" style={{ width: barPct(b.qty) }} />}
                <span className="ds-ob-qty-num">{presentation.qty(b.qty)}주</span>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      )}
      {/* 총잔량 — 실제 사다리도 상·하단 합계를 함께 준다 */}
      <div className="ds-ob-total">
        <span className="ds-data-sm ds-direction-info ds-down">매도 총잔량 {askSum == null ? "―" : `${presentation.qty(askSum)}주`}</span>
        <span className="ds-data-sm ds-direction-info ds-up">매수 총잔량 {bidSum == null ? "―" : `${presentation.qty(bidSum)}주`}</span>
      </div>
    </div>
  );
}
export const DeskOrderBook = memo(DeskOrderBookImpl);

/* ── 체결 tape ─────────────────────────────────────────────────────────── */
function DeskTapeImpl({
  presentation, trades, status = DESK_SLOT_PENDING, note,
}: {
  presentation: MarketPresentation;
  /** 초기 체결 목록 안내(고정 문구). 목록이 있어도 함께 보인다. 종류가 양식을 정한다. */
  note?: TapeNote | null;
  /** 체결이 아직 없으면 `undefined`. 빈 배열은 "연결됐는데 체결이 없음"이다. */
  trades?: DeskTrade[];
  status?: DeskSlotStatus;
}) {
  return (
    <div className="ds-card ds-card--flush" data-desk-tape>
      <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
        <span className="ds-data-lg" style={{ fontWeight: 600 }}>체결</span>
        {!trades && (
          <span className={`ds-badge ds-direction-info ${status.phase === "failed" ? "ds-badge--down" : "ds-badge--muted"}`}>
            {status.phase === "pending" ? "새 체결 대기" : status.phase === "failed" ? "연결 실패" : "미제공"}
          </span>
        )}
      </div>
      {/* 표 헤더는 남긴다(P2) — 행만 비운다 */}
      <table className="ds-table">
        <thead>
          <tr><th>시각 ({presentation.id === "us" ? "ET" : "KST"})</th><th className="ds-t-right">체결가</th><th className="ds-t-right">수량</th></tr>
        </thead>
        <tbody>
          {(trades ?? []).map((t, i) => (
            <tr key={i}>
              <td className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{t.t} {presentation.id === "us" ? "ET" : "KST"}</td>
              <td className={`ds-t-right ${t.side === "매수" ? "ds-up" : "ds-down"}`} style={{ fontWeight: 600 }}>
                {presentation.price(t.px)}
              </td>
              <td className="ds-t-right">{presentation.qty(t.qty)}주</td>
            </tr>
          ))}
        </tbody>
      </table>
      {!trades && (
        <div style={{ padding: "0 var(--ds-space-md) var(--ds-space-sm)" }}>
          {status.phase === "pending"
            ? <p className="ds-caption">새 체결을 기다리고 있습니다. 장 마감 후에는 체결이 없을 수 있습니다.</p>
            : <DeskEmptyNote subject="체결" status={status} />}
        </div>
      )}
      {trades && trades.length === 0 && (
        <div className="ds-ob-note">아직 체결이 없습니다</div>
      )}
      {/* 정상 안내는 중립 캡션(role=status), 조회 실패는 데스크 공용 실패 양식(DeskEmptyNote 의 실패와 같은
          ds-data-md + --ds-down-text, role=alert) — 문구가 아니어도 두 상태가 구별된다. */}
      {note && (note.kind === "failed"
        ? <p className="ds-data-md" role="alert" data-desk-tape-note="failed" style={{ color: "var(--ds-down-text)", padding: "0 var(--ds-space-md) var(--ds-space-sm)" }}>{note.text}</p>
        : <p className="ds-caption" role="status" data-desk-tape-note="notice" style={{ padding: "0 var(--ds-space-md) var(--ds-space-sm)" }}>{note.text}</p>)}
    </div>
  );
}
export const DeskTape = memo(DeskTapeImpl);

/* ── 시장별 보조 패널 (국장=투자자별 수급, 미장=연장거래/파생) ──────────── */
export function DeskPeerPanel({
  presentation, rows, status = DESK_SLOT_PENDING,
}: {
  presentation: MarketPresentation;
  rows?: DeskPeerRow[];
  status?: DeskSlotStatus;
}) {
  if (!rows?.length) {
    return (
      <div className="ds-card ds-card--flush">
        <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
          <span className="ds-data-lg" style={{ fontWeight: 600 }}>{presentation.peerLabel}</span>
        </div>
        <div style={{ padding: "var(--ds-space-md)" }}>
          {status.phase === "pending" && <DeskSkeletonRows rows={4} height={12} gap={6} />}
          <DeskEmptyNote subject={presentation.peerLabel} status={status.phase === "live" ? { phase: "empty" } : status} />
        </div>
      </div>
    );
  }
  return (
    <div className="ds-card ds-card--flush">
      <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
        <span className="ds-data-lg" style={{ fontWeight: 600 }}>{presentation.peerLabel}</span>
      </div>
      <table className="ds-table">
        <tbody>
          {rows.map((p) => (
            <tr key={p.label}>
              <td className="ds-data-md" style={{ color: "var(--ds-ink-muted)" }}>{p.label}</td>
              <td className={`ds-t-right ${p.rate == null ? "" : deskDirClass(p.rate)}`} style={{ fontWeight: 600 }}>{p.value}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** The same recovery control in both desk layouts. */
export function DeskRetryButton({ available, onRetry }: { available: boolean; onRetry: () => void }) {
  return available ? <button type="button" className="ds-btn ds-btn--sm ds-btn--utility" onClick={onRetry}>다시 불러오기</button> : null;
}
