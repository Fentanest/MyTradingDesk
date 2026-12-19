"use client";

/**
 * 데스크 기능 패널 — 실제 보드의 패널들과 1:1 대응.
 *
 *   DeskIntradayPanel      ← Domestic/OverseasIntradayTrendPanel (당일 3분봉)
 *   DeskTechnicalPanel     ← DomesticTechnicalCard / OverseasIndicatorPanel
 *   DeskOrderActivityPanel ← Domestic/OverseasOrderActivityCard (미체결/체결)
 *   DeskStockInfoPanel     ← shared/stock-info/* (개요·재무·공시·리포트)
 *   DeskFlowPanel          ← DomesticInvestorFlowCard (수급)
 *   DeskCommunityPanel     ← SharedCommunityPanel
 *
 * 전부 데이터를 props 로 받는다. 프리뷰는 목업, 실 보드는 라이브를 넣는다.
 * 방향색은 `.ds-up`/`.ds-down` 이므로 `data-market` 스코프가 알아서 뒤집는다.
 */

import { cancelBlockReason, deskOrderRowKey, modifyBlockReason, orderAmendCancelContract } from "./orderQtyContract";
import { categoricalColor, type ThemeName } from "@/generated/frontend-shared/design/tokens";
import { ExternalLink } from "@/generated/frontend-shared/ui/icons";
import { memo, useState, type CSSProperties, type ReactNode } from "react";
import type {
  DeskAgentReport,
  DeskFinancialSeries,
  DeskNewsItem,
  DeskCommunity,
  DeskCommunitySource,
  DeskHeroStats,
  DeskMyPosition,
  DeskIntraday,
  DeskIntradayPoint,
  DeskOrder,
  DeskOrderMeta,
  DeskStockInfo,
  DeskTechnical,
  MarketPresentation,
} from "./types";
import { COMMUNITY_SOURCE_ORDER, deskCommunityHay, sortCommunitySources } from "./community-order";
import { deskDirClass } from "./DeskPanels";
import { DeskFinancialSourceBadges } from "./DeskFinancialSourceBadges";
import { DeskProductInfoSection, isNonStockProductInfo } from "./DeskProductInfoSection";
import { DeskResizable } from "./DeskResizable";
import { DeskOrderNumberInput } from "./DeskOrderNumberInput";
import {
  DESK_SLOT_PENDING,
  DeskEmptyNote,
  deskUserReason,
  DeskSkeleton,
  DeskSkeletonRows,
  type DeskSlotStatus,
} from "./DeskEmptyState";
import { normalizeDomesticOrderCode } from "@/lib/domestic-stock-code";
import type { ReconcileOperationDTO } from "@/lib/api/order-reconcile";
import { deskReconcileRows } from "./order-reconcile-view";
import { DeskReconcileOperations } from "./order-reconcile-ui";
import { todayPlot } from "./live/today-intraday";
import { ChartTooltip, useChartTooltip } from "./useChartTooltip";
import { emptySeriesNote, emptyTodaySeriesNote } from "./live/series-empty";

/* ── 당일 3분봉 ────────────────────────────────────────────────────────── */
export function intradayVolumeBarWidth(point: DeskIntradayPoint, startTs: number, endTs: number) {
  if (!Number.isFinite(startTs) || !Number.isFinite(endTs) || endTs <= startTs) {
    return { width: "2px", transform: "translateX(-50%)" };
  }
  const width = Math.max(0, ((point.tsEnd ?? point.ts ?? 0) - (point.plotTs ?? point.ts ?? 0)) / (endTs - startTs) * 100);
  // 단일 체결은 슬롯 길이가 0이지만 거래량은 실제 값이다. 끝 좌표에서도 보이도록 중심에 둔다.
  return width <= 0 ? { width: "2px", transform: "translateX(-50%)" } : { width: `${width}%` };
}
/**
 * `data` 는 **Partial** 이다. 오늘 3분봉과 저장 기록은 서로 다른 소스라 각자
 * 도착하며, 기록 날짜는 사용자가 고를 때 lazy 조회한다. 없는 섹션은 목업으로
 * 메우지 않고 자리에 사유를 적는다.
 */
export function DeskIntradayPanel({
  presentation, data, status = DESK_SLOT_PENDING, historyStatus, onSelectDate,
}: {
  presentation: MarketPresentation;
  data?: Partial<DeskIntraday>;
  status?: DeskSlotStatus;
  /** 저장 기록(기록 보기) 전용 상태 — 본 추세와 소스가 다르다. */
  historyStatus?: DeskSlotStatus;
  /** 캐시에 없는 날짜를 골랐을 때만 호출된다. */
  onSelectDate?: (date: string) => void;
}) {
  // 실 패널은 `오늘 추세` / `기록 보기` 2탭이고, 기록 탭에서 저장 날짜 칩을 고른다.
  const [tab, setTab] = useState<"live" | "history">("live");
  const [pickedDate, setPickedDate] = useState("");

  // 저장 날짜가 뒤늦게 도착하면 첫 칩을 고른다(파생 상태 리셋 패턴 —
  // effect 왕복 없이 렌더 중 즉시 반영).
  const firstRecorded = data?.recordedDates?.[0] ?? "";
  const [lastFirstRecorded, setLastFirstRecorded] = useState(firstRecorded);
  if (lastFirstRecorded !== firstRecorded) {
    setLastFirstRecorded(firstRecorded);
    setPickedDate(firstRecorded);
  }

  const recordedDates = data?.recordedDates;
  const historySlot: DeskSlotStatus = historyStatus ?? status;
  const points = tab === "live" ? data?.points : data?.recorded?.[pickedDate];
  const { tip, containerWidth, onPointerDown, onPointerMove, onLeave } = useChartTooltip(points?.length ?? 0);
  const clock = (ts: number) => new Intl.DateTimeFormat("ko-KR", {
    timeZone: presentation.id === "us" ? "America/New_York" : "Asia/Seoul", ...(presentation.id === "us" ? { month: "2-digit" as const, day: "2-digit" as const } : {}), hour: "2-digit", minute: "2-digit", hourCycle: "h23",
  }).format(new Date(ts * 1000)) + (presentation.id === "us" ? " ET" : " KST");
  const prevClose = data?.prevClose;
  const vwap = data?.vwap;
  const todayAsOfDay = data?.today && Number.isFinite(Date.parse(data.today.asOf))
    ? new Intl.DateTimeFormat("en-CA", { timeZone: presentation.id === "us" ? "America/New_York" : "Asia/Seoul", year: "numeric", month: "2-digit", day: "2-digit" }).format(new Date(Date.parse(data.today.asOf)))
    : "";
  const todayIsPriorDay = !!data?.today && todayAsOfDay > data.today.tradingDate;

  const head = (
    <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
      <div className="ds-row" style={{ flexWrap: "wrap" }}>
        <span className="ds-data-lg" style={{ fontWeight: 600 }}>당일 3분봉</span>
        <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
          {data?.today ? "거래량 가중평균(3분 종가)" : "거래량 가중평균"} {vwap != null ? presentation.price(vwap) : "―"} · 전일종가{" "}
          {prevClose != null ? presentation.price(prevClose) : "―"}
        </span>
      </div>
      {data?.today && <span data-testid="today-coverage-info" className="ds-data-sm whitespace-nowrap" style={{ whiteSpace: "nowrap" }}>{data.today.status === "last_recorded" || todayIsPriorDay ? "마지막 거래일 · " : ""}{data.today.tradingDate}{presentation.id === "us" ? " · 전 세션" : ""}{status.phase === "failed" ? " · 조회 실패" : ""}</span>}
      <div className="ds-row" style={{ flexWrap: "wrap" }}>
        {/* 오늘 추세 / 기록 보기 */}
        <button onClick={() => setTab("live")}
                className={`ds-btn ds-btn--sm ${tab === "live" ? "ds-btn--primary" : "ds-btn--utility"}`}>
          오늘 추세
        </button>
        <button onClick={() => setTab("history")}
                className={`ds-btn ds-btn--sm ${tab === "history" ? "ds-btn--primary" : "ds-btn--utility"}`}>
          기록 보기
        </button>
        {tab === "history" && (
          <button onClick={() => setTab("live")} className="ds-btn ds-btn--sm ds-btn--ghost">기록 종료</button>
        )}
        {/* 등락 배지는 전일종가와 마지막 값이 **둘 다** 있을 때만 — 하나라도
            없으면 `▼ NaN` 이 나온다. */}
        {points && points.length > 0 && prevClose != null ? (() => {
          const lastVal = points[points.length - 1].value;
          const up = lastVal >= prevClose;
          return (
            <span className={`ds-badge ${up ? "ds-badge--up" : "ds-badge--down"}`}>
              {up ? "▲" : "▼"} {presentation.price(Math.abs(lastVal - prevClose))}
            </span>
          );
        })() : null}
      </div>
    </div>
  );

  // 저장 날짜 칩 — 기록 탭에서만. 목록 자체가 없으면 사유를 적는다.
  const historyChips = tab === "history" && (
    <div className="ds-row" style={{ flexWrap: "wrap", padding: "var(--ds-space-xs) var(--ds-space-md) 0" }}>
      {recordedDates && recordedDates.length > 0
        ? recordedDates.map((d) => (
            <button key={d} onClick={() => {
                      setPickedDate(d);
                      if (!(d in (data?.recorded ?? {}))) onSelectDate?.(d);
                    }}
                    className="ds-legend-chip"
                    style={{ opacity: d === pickedDate ? 1 : 0.45 }}>
              {d}
            </button>
          ))
        : (
          <span className="ds-data-sm" style={{ color: historySlot.phase === "failed" ? "var(--ds-down-text)" : "var(--ds-ink-muted)" }}>
            {historySlot.phase === "pending"
              ? "저장 날짜 불러오는 중…"
              : historySlot.phase === "live"
                ? "저장된 기록이 없습니다"
                : `저장 기록 조회 불가${historySlot.reason ? ` — ${deskUserReason(historySlot.reason)}` : ""}`}
          </span>
        )}
    </div>
  );

  // 그릴 점이 없으면 **선을 그리지 않는다** — 목업 곡선으로 메우지 않는다.
  if (!points || points.length === 0) {
    const slot = tab === "history" ? historySlot : status;
    return (
      <div className="ds-card ds-card--flush" style={{ flex: 1, minHeight: 0, display: "flex", flexDirection: "column" }}>
        {head}
        {historyChips}
        <div style={{ flex: 1, minHeight: 0, padding: "var(--ds-space-md)" }}>
          {tab === "live" && data?.today?.startTs != null && data.today.endTs != null && <div data-testid="today-empty-window" className="ds-row" style={{justifyContent:"space-between"}}>{[data.today.startTs,data.today.endTs].map((ts,i)=><span key={i}>{clock(ts)}</span>)}</div>}
          {points == null || (tab === "live" && status.phase === "failed") ? (
            <>
              {slot.phase === "pending" && <DeskSkeletonRows rows={5} height={18} />}
              <DeskEmptyNote subject={tab === "history" ? "저장된 추세" : "당일 3분봉"} status={slot} />
            </>
          ) : (
            /* 응답은 왔는데 봉이 0개 — "못 불러왔다"가 아니라 "이 구간에 봉이
               없다"다. 문형은 국장·미장 공용 헬퍼에서 온다(`live/series-empty`) —
               같은 사실을 화면마다 다른 문장으로 말하지 않기 위해서다. */
            <div className="ds-data-md"
                 style={{
                   color: "var(--ds-ink-muted)",
                   padding: "var(--ds-space-lg) var(--ds-space-md)",
                   textAlign: "center",
                   maxWidth: "34ch",
                   margin: "0 auto",
                   lineHeight: 1.5,
                   wordBreak: "keep-all",
                 }}>
              {tab === "live" ? emptyTodaySeriesNote(data?.today?.status, slot.reason)
                : emptySeriesNote({ unitLabel: "3분봉", detail: deskUserReason(slot.reason) })}
            </div>
          )}
        </div>
      </div>
    );
  }

  const vals = points.map((p) => p.value);
  // 기준선이 없으면(전일종가/VWAP 미수신) 스케일에도 넣지 않는다.
  const bounds = [...vals, ...(prevClose != null ? [prevClose] : [])];
  const min = Math.min(...bounds);
  const max = Math.max(...bounds);
  const span = max - min || 1;
  const axisLabels = [max,(min+max)/2,min].map(value=>presentation.price(value));
  const axisChars = Math.max(...axisLabels.map(label=>Array.from(label).reduce((width,char)=>width+(char.charCodeAt(0)>255?2:1),0)));
  const axisGutter = `calc(${axisChars}ch + 16px)`;
  const W = 100, H = 100;
  const y = (v: number) => H - ((v - min) / span) * H;

  const todayWindow = tab === "live" ? data?.today : null;
  const epochWindow = todayWindow?.startTs != null && todayWindow.endTs != null && todayWindow.endTs > todayWindow.startTs ? todayWindow : null;
  const plot = todayPlot(points, epochWindow, y);
  const x = plot.x;
  const lastVal = vals[vals.length - 1];
  const up = prevClose == null ? true : lastVal >= prevClose;
  const stroke = up ? "var(--ds-up)" : "var(--ds-down)";
  const hasVolume = points.some(
    (point) => typeof point.volume === "number" && Number.isFinite(point.volume),
  );
  const maxVol = hasVolume
    ? Math.max(...points.map((point) => point.volume ?? 0), 1)
    : 1;

  return (
    <div className="ds-card ds-card--flush" style={{ flex: 1, minHeight: 0, display: "flex", flexDirection: "column" }}>
      {head}
      {historyChips}

      <div style={{ flex: 1, minHeight: 0, padding: "var(--ds-space-md)", display: "flex", flexDirection: "column", gap: 8 }}>
        <div style={{ flex: 1, minHeight: 120, position: "relative", marginLeft: axisGutter, touchAction: "pan-y" }}
             onPointerDown={onPointerDown} onPointerMove={onPointerMove} onPointerLeave={onLeave} data-testid="today-chart-hover">
          <div data-testid="today-price-axis" style={{ position: "absolute", right: "calc(100% + 8px)", top: 0, bottom: 0, display: "flex", flexDirection: "column", justifyContent: "space-between", whiteSpace: "nowrap" }}>
            {[max, (min + max) / 2, min].map((value, i) => <span key={i} className="ds-data-sm">{presentation.price(value)}</span>)}
          </div>
          <svg viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" style={{ width: "100%", height: "100%" }}>
            <defs>
              <linearGradient id="ds-intraday-fill" x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor={stroke} stopOpacity="0.18" />
                <stop offset="100%" stopColor={stroke} stopOpacity="0" />
              </linearGradient>
            </defs>
            {/* 전일종가 기준선 — 실 보드도 이 선을 기준으로 등락을 읽는다.
                값이 없으면 선을 그리지 않는다(0 선을 그리면 가짜 기준선이다). */}
            {prevClose != null && (
              <line x1="0" x2={W} y1={y(prevClose)} y2={y(prevClose)}
                    stroke="var(--ds-ink-faint)" strokeWidth="0.4" strokeDasharray="2 2" vectorEffect="non-scaling-stroke" />
            )}
            {vwap != null && (
              <line x1="0" x2={W} y1={y(vwap)} y2={y(vwap)}
                    stroke="var(--ds-primary)" strokeWidth="0.4" strokeDasharray="4 2" vectorEffect="non-scaling-stroke" />
            )}
            {plot.areas.map((area,i)=><path key={`area-${i}`} data-testid="today-area" d={area} fill="url(#ds-intraday-fill)" />)}
            {plot.paths.map((path,i)=><path key={`line-${i}`} data-testid="today-line" d={path} fill="none" stroke={stroke} strokeWidth="1.5" vectorEffect="non-scaling-stroke" />)}
          </svg>
          {tip && (() => {
            const pct = containerWidth > 0 ? (tip.x / containerWidth) * 100 : 0;
            let idx = 0;
            points.forEach((_, i) => { if (Math.abs(x(i) - pct) < Math.abs(x(idx) - pct)) idx = i; });
            const pt = points[idx];
            const base = prevClose != null && prevClose > 0 ? prevClose : idx > 0 ? points[idx - 1].value : null;
            const chg = base != null && base > 0 ? ((pt.value - base) / base) * 100 : null;
            return (
              <>
                <div className="ds-chart-cursor" style={{ left: `${x(idx)}%` }} />
                <ChartTooltip tip={{ ...tip, x: (x(idx) / 100) * containerWidth }} width={containerWidth}>
                  <div className="ds-tip-head">{pt.t}</div>
                  {pt.open != null && <div className="ds-tip-row"><span>시가</span><strong>{presentation.price(pt.open)}</strong></div>}
                  {pt.high != null && <div className="ds-tip-row"><span>고가</span><strong>{presentation.price(pt.high)}</strong></div>}
                  {pt.low != null && <div className="ds-tip-row"><span>저가</span><strong>{presentation.price(pt.low)}</strong></div>}
                  <div className="ds-tip-row"><span>종가</span><strong>{presentation.price(pt.value)}</strong></div>
                  {chg != null && <div className="ds-tip-row"><span>{prevClose != null ? "전일종가 대비" : "직전 봉 대비"}</span><strong className={chg > 0 ? "ds-up" : chg < 0 ? "ds-down" : undefined}>{chg > 0 ? "+" : ""}{chg.toFixed(2)}%</strong></div>}
                  {pt.volume != null && <div className="ds-tip-row"><span>거래량</span><strong>{presentation.qty(pt.volume)}주</strong></div>}
                </ChartTooltip>
              </>
            );
          })()}
          {epochWindow && points.map((point, i) => point.attribution === "unconfirmed" || plot.singles.includes(i) ? (
            <span key={i} data-testid={point.attribution === "unconfirmed" ? "today-unconfirmed" : "today-single"}
              title={`${point.t} · ${presentation.price(point.value)}`}
              style={{ position: "absolute", left: `${x(i)}%`, top: `${y(point.value)}%`, width: 4, height: 4, borderRadius: "50%", transform: "translate(-50%, -50%)", background: point.attribution === "unconfirmed" ? "var(--ds-warning)" : stroke }} />
          ) : null)}
        </div>
        {epochWindow && hasVolume && (
          <div className="ds-row ds-data-sm" data-testid="today-volume-legend" style={{ gap: "var(--ds-space-md)", color: "var(--ds-ink-muted)" }}>
            <span className="ds-row" style={{ gap: 4 }}><span aria-hidden="true" style={{ width: 10, height: 10, background: "var(--ds-ink-faint)", opacity: 0.6, borderRadius: 1 }} />오래된 분봉</span>
            <span className="ds-row" style={{ gap: 4 }}><span aria-hidden="true" style={{ width: 10, height: 10, background: "var(--ds-primary)", opacity: 0.75, borderRadius: 1 }} />새 분봉</span>
          </div>
        )}
        {hasVolume ? (
          /* 오늘 3분봉에는 거래량이 있으므로 실제 값만 막대로 그린다. */
          <div style={{ display: epochWindow ? "block" : "flex", position: "relative", alignItems: "flex-end", gap: 1, height: 40 }}>
            {points.map((p, i) => (
              p.volume == null ? null : <div key={i} className={epochWindow ? p.stale ? "ds-today-volume--stale" : "ds-today-volume--fresh" : undefined} data-testid="today-volume" data-today-bar-stale={epochWindow ? p.stale ? "true" : "false" : undefined} data-ts={p.ts} title={`${p.t} · ${presentation.qty(p.volume)}주${p.stale ? ` · 오래된 분봉${p.sourceAcquiredAt ? ` · 취득 ${p.sourceAcquiredAt}` : ""}` : ""}`}
                   style={{
                     ...(epochWindow ? { position: "absolute", left: `${x(i)}%`, bottom: 0, ...intradayVolumeBarWidth(p, epochWindow.startTs!, epochWindow.endTs!) } : { flex: 1 }),
                     height: `${epochWindow ? (p.volume / maxVol) * 100 : Math.max(4, (p.volume / maxVol) * 100)}%`,
                     background: p.attribution === "unconfirmed" ? "var(--ds-warning)" : epochWindow && !p.stale ? "var(--ds-primary)" : "var(--ds-ink-faint)", opacity: epochWindow && p.stale ? 0.6 : p.attribution === "unconfirmed" ? 0.7 : epochWindow ? 0.75 : 0.45, borderRadius: 1,
                   }} />
            ))}
          </div>
        ) : (
          <div className="ds-data-sm" style={{ color: "var(--ds-ink-muted)", minHeight: 40 }}>
            저장 기록은 가격만 제공합니다(거래량 미기록)
          </div>
        )}
        <div className="ds-row" style={{ justifyContent: "space-between" }}>
          {/* 봉이 1~2개뿐이면 세 인덱스가 겹쳐 React 중복 key 가 난다 — 중복 제거. */}
          {epochWindow?.startTs != null && epochWindow.endTs != null ? [epochWindow.startTs, (epochWindow.startTs+epochWindow.endTs)/2, epochWindow.endTs].map((ts,i)=>(
            <span key={i} className="ds-data-sm">{clock(ts)}</span>
          )) : [...new Set([0, Math.floor(points.length / 2), points.length - 1])].map((i) => (
            <span key={i} className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{points[i]?.t}</span>
          ))}
        </div>
      </div>
    </div>
  );
}

/* ── 계산 지표 ─────────────────────────────────────────────────────────── */
export function DeskTechnicalPanel({ data, storagePrefix, resizable = true }: {
  data: DeskTechnical;
  /**
   * 리사이즈 높이 저장 키 네임스페이스 — KR/US 데스크의 그룹 제목이 동일
   * (추세/모멘텀/변동성/거래량)해서 프리픽스 없이는 `tech-*` 키가 시장 간에
   * 충돌한다. 신 데스크(DeskPage)만 넘긴다. 마이그레이션 없음.
   */
  storagePrefix?: string;
  /** 모바일 데스크는 바깥 단일 스크롤만 사용하므로 내부 높이 조절을 끈다. */
  resizable?: boolean;
}) {
  return (
    <div className="ds-stack" style={{ flex: 1, minHeight: 0, overflow: "auto" }}>
      {/* 오실레이터는 게이지로 — 구간(과매도/중립/과열)을 함께 칠한다 */}
      <div className="ds-grid-2">
        {data.gauges.map((g) => {
          const pct = ((g.value - g.min) / (g.max - g.min)) * 100;
          const [lo, hi] = g.zones;
          const tone = g.value <= lo ? "ds-down" : g.value >= hi ? "ds-up" : "";
          const zone = g.value <= lo ? g.zoneLabels[0] : g.value >= hi ? g.zoneLabels[2] : g.zoneLabels[1];
          return (
            <div key={g.label} className="ds-card ds-stack" style={{ gap: 8 }}>
              <div className="ds-row">
                <span className="ds-stat-label">{g.label}</span>
                <div className="ds-topbar-spacer" />
                <span className={`ds-data-lg ${tone}`} style={{ fontWeight: 700 }}>{g.value.toFixed(2)}</span>
              </div>
              <div style={{ position: "relative", height: 6, borderRadius: 3, background: "var(--ds-surface-sunken)" }}>
                <div style={{ position: "absolute", left: 0, width: `${((lo - g.min) / (g.max - g.min)) * 100}%`, height: "100%", background: "var(--ds-down-soft)", borderRadius: 3 }} />
                <div style={{ position: "absolute", right: 0, width: `${((g.max - hi) / (g.max - g.min)) * 100}%`, height: "100%", background: "var(--ds-up-soft)", borderRadius: 3 }} />
                <div style={{ position: "absolute", left: `calc(${Math.min(100, Math.max(0, pct))}% - 3px)`, width: 6, height: 6, borderRadius: 3, background: "var(--ds-primary)" }} />
              </div>
              <div className="ds-row ds-data-sm" style={{ justifyContent: "space-between", color: "var(--ds-ink-muted)" }}>
                <span>{g.zoneLabels[0]} ≤{lo}</span>
                <span className={`ds-direction-info ${tone}`} style={{ fontWeight: 600 }}>{zone}</span>
                <span>≥{hi} {g.zoneLabels[2]}</span>
              </div>
            </div>
          );
        })}
      </div>

      {/* 4그룹 — 실제 카드가 추세/모멘텀/변동성/거래량으로 묶고
          지표마다 "무엇을 보는 값인지"를 함께 적는다 */}
      {data.groups.map((g) => (
        // 그룹마다 지표 수가 다르다(추세 5, 거래량 2). 기본 높이는 행 수로
        // 잡고, 모자라면 사용자가 손잡이로 늘린다.
        <DeskResizable key={g.title} storageKey={`tech-${g.title}`} storagePrefix={storagePrefix} disabled={!resizable}
                       initial={Math.min(420, 96 + g.rows.length * 38)} min={96}>
          <div className="ds-card ds-card--flush">
            <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
              <span className="ds-data-lg" style={{ fontWeight: 600 }}>{g.title}</span>
              <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{g.caption}</span>
            </div>
            <table className="ds-table">
              <thead><tr><th>지표</th><th className="ds-t-right">값</th><th>역할</th></tr></thead>
              <tbody>
                {g.rows.map((r) => (
                  <tr key={r.label}>
                    <td style={{ fontWeight: 600 }}>{r.label}</td>
                    <td className={`ds-t-right ${r.tone ?? ""}`} style={{ fontWeight: 600 }}>{r.value}</td>
                    <td className="ds-data-md" style={{ color: "var(--ds-ink-muted)" }}>{r.role}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </DeskResizable>
      ))}
    </div>
  );
}

/* ── 미체결 / 주문 활동 ────────────────────────────────────────────────── */
/**
 * 실제 `DomesticOrderActivityCard` 는 **두 섹션**이다.
 *   ① 미체결내역   — 아직 잔량이 남은 주문 (취소/정정 대상)
 *   ② 최근 주문/체결 내역 — 체결·거부·취소·예약까지 전부
 * 그리고 인증 필요 / 동기화 중 / 체결통보(H0STCNI0·H0STCNI9) 연결 상태를 머리에 단다.
 */
function orderStatusDot(status: DeskOrder["status"]) {
  if (status === "체결") return "ds-dot--idle";
  if (status === "거부") return "ds-dot--danger";
  if (status === "취소") return "ds-dot--danger";
  return "ds-dot--warn";
}

function OrderPrice({ o, presentation }: { o: DeskOrder; presentation: MarketPresentation }) {
  if (o.priceType === "시장가") return <span className="ds-badge ds-badge--muted">시장가</span>;
  return <>{presentation.price(o.price)}</>;
}

export type DeskOrderMutationConfirmation = {
  title: string;
  description: string;
  confirmLabel: string;
  tone: "danger" | "primary";
};

/** 정정창만 앞자리 0을 정리한다. 소수부·입력 중인 끝 점은 그대로 둔다. */
export function DeskAmendNumberInput({ value, decimals = false, label, width, onValueChange }: {
  value: string;
  decimals?: boolean;
  label: string;
  width: number;
  onValueChange: (raw: string) => void;
}) {
  return (
    <label style={{ width }}>
      <span className="sr-only">{label}</span>
      <DeskOrderNumberInput
        value={value.replace(/^0+(?=\d)/, "")}
        decimals={decimals}
        placeholder={label}
        onValueChange={(raw) => onValueChange(raw.replace(/^0+(?=\d)/, ""))}
      />
    </label>
  );
}

function orderReadUnsupported(reason?: string): boolean {
  return !!reason && /모의.*(미지원|지원하지|TR 이 아닙니다)/.test(reason);
}

function normalizeOrderScopeCode(code: string | undefined, marketId: MarketPresentation["id"]): string {
  const trimmed = (code ?? "").trim().toUpperCase();
  if (!trimmed) return "";
  if (marketId === "kr") {
    return normalizeDomesticOrderCode(trimmed) || trimmed;
  }
  return trimmed;
}

// memo — 우측 레일 상시 표시 패널이다. 페이지가 라이브 스냅샷(5Hz)을 소비하는
// 지금, 주문 목록은 15초 폴로만 바뀌므로 그 사이 재조정을 막는다(규칙 14).
function DeskOrderActivityPanelImpl({
  presentation,
  selectedCode,
  orders,
  meta,
  status = DESK_SLOT_PENDING,
  historyStatus,
  onCancel,
  onModify,
  mutationBusy,
  mutationDisabledReason,
  requestConfirmation,
  reconcileOperations,
  provider,
}: {
  presentation: MarketPresentation;
  /** 현재 선택된 종목 코드. '이 종목만' 공용 필터(D519)에 사용한다. */
  selectedCode?: string;
  /** 주문 목록이 아직 없으면 `undefined`. 빈 배열은 "주문이 없음"이다. */
  orders?: DeskOrder[];
  meta?: DeskOrderMeta;
  status?: DeskSlotStatus;
  /**
   * ② 최근 주문/체결 내역 전용 상태. 어댑터가 이력(/order/history·inquire-ccnl)
   * 조회를 실제로 시도한 결과다 — 도착=live, 실패=failed(+사유). live 가 아니면
   * 그 사실을 카드에 적는다(미체결만 보이면서 "체결 내역"이라 적으면 거짓말).
   */
  historyStatus?: DeskSlotStatus;
  /** 주문번호가 있는 미체결 행만 취소할 수 있다. 실제 전송 안전성은 controller가 재검증한다. */
  onCancel?: (order: DeskOrder) => Promise<void>;
  /** 주문번호·조직번호·종목코드를 보존해 정정 API에 넘긴다. */
  onModify?: (order: DeskOrder, quantity: number, price: number) => Promise<void>;
  mutationBusy?: string | null;
  mutationDisabledReason?: string | null;
  /** 모바일 확인 시트 어댑터. 미지정(데스크톱)이면 기존 window.confirm을 유지한다. */
  requestConfirmation?: (request: DeskOrderMutationConfirmation) => Promise<boolean>;
  /** D1·D3 영속 대사 동작 — 서버 DTO 표시 전용(수량 합계 미포함). */
  reconcileOperations?: ReconcileOperationDTO[];
  /** 실행 증권사 — 주면 증권사별 정정·취소 수량 계약(orderQtyContract)으로 버튼을 막는다. */
  provider?: string;
}) {
  const [scope, setScope] = useState<"all" | "symbol">("all");
  const [editingOrderNo, setEditingOrderNo] = useState<string | null>(null);
  const [editQuantity, setEditQuantity] = useState("");
  const [editPrice, setEditPrice] = useState("");

  // 주문 목록이 아직 없다 — 표를 목업 주문으로 채우지 않는다.
  if (!orders || !meta) {
    // 계좌/종목 전환 후 같은 주문번호가 와도 이전 정정 입력을 이어 쓰지 않는다.
    if (editingOrderNo !== null) setEditingOrderNo(null);
    return (
      <div className="ds-card ds-card--flush">
        <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
          <span className="ds-data-lg" style={{ fontWeight: 600 }}>미체결 / 주문</span>
          <span className={`ds-badge ds-direction-info ${status.phase === "failed" ? "ds-badge--down" : "ds-badge--muted"}`}>
            {status.phase === "pending" ? "동기화 중" : status.phase === "failed" ? "조회 실패" : "미제공"}
          </span>
        </div>
        <div style={{ padding: "var(--ds-space-md)" }}>
          {status.phase === "pending" && <DeskSkeletonRows rows={4} height={14} />}
          {orderReadUnsupported(status.reason) ? <div className="ds-ob-note">모의 계좌 미지원</div> : <DeskEmptyNote subject="주문 내역" status={status} />}
        </div>
        <DeskReconcileOperations rows={deskReconcileRows(reconcileOperations, undefined)} presentation={presentation} />
      </div>
    );
  }

  const normalizedSelected = normalizeOrderScopeCode(selectedCode, presentation.id);
  const effectiveScope: "all" | "symbol" = scope === "symbol" && normalizedSelected ? "symbol" : "all";
  const scopedOrders = effectiveScope === "symbol"
    ? orders.filter((o) => normalizeOrderScopeCode(o.code, presentation.id) === normalizedSelected)
    : orders;
  const reconcileRows = deskReconcileRows(
    reconcileOperations,
    scopedOrders,
    effectiveScope === "symbol" ? { symbol: normalizedSelected } : {},
  );

  // 미체결 수량 미확인(null) 행은 미체결 조회가 확인한 접수·부분체결 행만 미체결로 둔다(취소 가능).
  // 이력에만 있는 미확인 행은 체결됐을 수도 있으므로 미체결 표에 올리지 않는다.
  const open = scopedOrders.filter((o) => (o.openQty == null
    ? o.fromPending === true && (o.status === "접수" || o.status === "부분체결")
    : o.openQty > 0)
    && o.status !== "취소" && o.status !== "거부");
  const qtyText = (value: number | null) => value == null ? "—" : `${presentation.qty(value)}주`;
  const symbolText = (code: string | undefined) => normalizeOrderScopeCode(code, presentation.id) || "—";
  // 폴 전체 실패는 남아 있는 목록의 이전 성공 상태보다 우선한다.
  const pendingState = status.phase === "failed" ? status : meta.pendingStatus;
  const historyState = status.phase === "failed" ? status : historyStatus;
  const pendingUncertain = pendingState && pendingState.phase !== "live";
  const historyUncertain = historyState && historyState.phase !== "live";
  const pendingNote = orderReadUnsupported(pendingState?.reason) ? "모의 계좌 미지원" : "미체결 조회 지연 · 확인 중";
  const historyNote = orderReadUnsupported(historyState?.reason) ? "모의 계좌 미지원" : "주문 이력 조회 지연 · 확인 중";

  const contract = orderAmendCancelContract(presentation.id, provider);
  const startModify = (order: DeskOrder) => {
    // 수량을 모르면 수량을 전제로 한 정정을 시작하지 않는다(취소는 가능).
    if (!order.orderNo || order.openQty == null) return;
    setEditingOrderNo(deskOrderRowKey(order));
    setEditQuantity(String(Math.max(1, order.openQty)));
    setEditPrice(order.price != null ? String(order.price) : "");
  };

  const confirmCancel = async (order: DeskOrder) => {
    if (!onCancel || !order.orderNo) return;
    const description = `${order.code ?? "선택 종목"} 주문 ${order.orderNo}의 미체결 ${order.openQty == null ? "수량을 확인하지 못한 주문" : `${presentation.qty(order.openQty)}주`}를 취소할까요? 원주문 거래소: ${order.orderVenue ?? "확인 불가"}`;
    const accepted = requestConfirmation
      ? await requestConfirmation({ title: "주문 취소 확인", description, confirmLabel: "취소 실행", tone: "danger" })
      : window.confirm(description);
    if (accepted) await onCancel(order);
  };

  const confirmModify = async (order: DeskOrder) => {
    if (!onModify || !order.orderNo) return;
    // 가격만 정정하는 증권사는 수량 입력이 없으므로 잔량 전부로 고정한다.
    const quantity = contract.modifySupportsQuantity ? Number.parseInt(editQuantity, 10) : (order.openQty ?? 0);
    const price = Number(editPrice.replaceAll(",", ""));
    if (order.openQty == null || !(quantity > 0 && quantity <= order.openQty) || !(price > 0)) return;
    // N6: controller snapshots and previews before opening structured confirmation.
    await onModify(order, quantity, price);
    setEditingOrderNo(null);
  };

  if (meta.authRequired) {
    return (
      <div className="ds-card ds-stack" style={{ alignItems: "flex-start" }}>
        <span className="ds-data-lg" style={{ fontWeight: 600 }}>미체결 / 주문</span>
        {/* 인증 진입 버튼은 인증 플로우가 배선될 때 함께 — 눌러도 아무 일 없는
            버튼은 두지 않는다. */}
        <span className="ds-data-md" style={{ color: "var(--ds-ink-muted)" }}>
          계좌 인증이 필요합니다. 인증 후 미체결·체결 내역이 표시됩니다.
        </span>
      </div>
    );
  }

  return (
    <div className="ds-stack">
      {/* 국장·미장 공용 범위 필터 (D519: 기본 계좌 전체, '이 종목만' 토글) */}
      <div className="ds-row" style={{ justifyContent: "space-between", alignItems: "center", gap: 6, flexWrap: "wrap" }} data-order-scope-filter="">
        <div className="ds-row" role="group" aria-label="주문 내역 범위" style={{ gap: 4 }}>
          <button
            type="button"
            className={`ds-btn ds-btn--sm ${effectiveScope === "all" ? "ds-btn--primary" : "ds-btn--utility"}`}
            aria-pressed={effectiveScope === "all"}
            onClick={() => setScope("all")}
          >
            계좌 전체
          </button>
          <button
            type="button"
            className={`ds-btn ds-btn--sm ${effectiveScope === "symbol" ? "ds-btn--primary" : "ds-btn--utility"}`}
            aria-pressed={effectiveScope === "symbol"}
            disabled={!normalizedSelected}
            onClick={() => { if (normalizedSelected) setScope("symbol"); }}
          >
            이 종목만
          </button>
        </div>
        {effectiveScope === "symbol" && normalizedSelected && (
          <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{normalizedSelected}</span>
        )}
      </div>

      {/* ① 미체결내역 */}
      <div className="ds-card ds-card--flush">
        <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)", flexWrap: "wrap" }}>
          <div className="ds-row">
            <span className="ds-data-lg" style={{ fontWeight: 600 }}>미체결내역</span>
            <span className={`ds-badge ${open.length ? "ds-badge--solid" : "ds-badge--muted"}`}>{pendingUncertain ? (orderReadUnsupported(pendingState?.reason) ? "모의 계좌 미지원" : "확인 중") : `${open.length}건`}</span>
            <span className={`ds-badge ds-direction-info ${meta.noticeConnected ? "ds-badge--up" : "ds-badge--muted"}`}>
              {meta.noticeConnected ? "체결통보 연결됨" : "체결통보 대기"}
            </span>
            {meta.syncing && <span className="ds-badge ds-badge--muted">동기화 중</span>}
          </div>
          <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{pendingUncertain || historyUncertain ? `이전 조회 자료 · ${meta.syncedAt?.replace(/ 동기화$/, "") ?? "—"}` : meta.syncedAt}</span>
        </div>
        {pendingUncertain && <div className="ds-ob-note">{pendingNote}</div>}
        {open.length === 0 ? (
          pendingUncertain ? null : (
            <div className="ds-ob-note">
              {effectiveScope === "symbol" ? "선택 종목의 미체결 주문이 없습니다." : "미체결 주문이 없습니다."}
            </div>
          )
        ) : (
          <div className="ds-table-scroll">
            <table className="ds-table">
              <thead>
                <tr>
                  <th>시각 ({presentation.id === "us" ? "ET" : "KST"})</th><th>종목</th><th>구분</th>
                  <th className="ds-t-right">주문가</th>
                  <th className="ds-t-right">주문량</th>
                  <th className="ds-t-right">미체결</th>
                  <th>상태</th>
                  <th>관리</th>
                </tr>
              </thead>
              <tbody>
                {open.map((o, i) => {
                const rowKey = deskOrderRowKey(o);
                const orderKey = o.orderNo ? rowKey : `open-${i}`;
                const editing = Boolean(o.orderNo && editingOrderNo === rowKey);
                const busy = Boolean(o.orderNo && mutationBusy === rowKey);
                const cancelBlocked = provider ? cancelBlockReason(o, contract) : null;
                const modifyBlocked = provider ? modifyBlockReason(o, contract) : (o.openQty == null ? "미체결 수량을 불러오지 못했습니다" : null);
                const actionsDisabled = busy || Boolean(mutationDisabledReason) || Boolean(pendingUncertain || historyUncertain) || Boolean(o.fromNotice && !o.orderDate);
                return (
                <tr key={orderKey}>
                  <td className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{o.time}</td>
                  <td className="ds-data-sm" style={{ fontWeight: 600 }}>{symbolText(o.code)}</td>
                  <td><span className={`ds-badge ds-direction-info ${o.side === "매수" ? "ds-badge--up" : "ds-badge--down"}`}>{o.side} {o.orderVenue ? `· ${o.orderVenue}` : o.requestedVenue ? `· 요청 ${o.requestedVenue}` : ""}{o.splitVenues ? " · 분할" : ""}</span></td>
                  <td className="ds-t-right"><OrderPrice o={o} presentation={presentation} /></td>
                  <td className="ds-t-right">{qtyText(o.qty)}</td>
                  <td className="ds-t-right" style={{ fontWeight: 700, color: "var(--ds-warning)" }}>
                    {qtyText(o.openQty)}
                  </td>
                  <td className="ds-data-sm">
                    <span className="ds-row" style={{ gap: 6 }}>
                      <span className={`ds-dot ${orderStatusDot(o.status)}`} />{o.status}
                    </span>
                  </td>
                  <td>
                    {!o.orderNo ? (
                      <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>식별자 없음</span>
                    ) : editing ? (
                      <div className="ds-stack" style={{ gap: 4, minWidth: 150 }}>
                        <div className="ds-row" style={{ gap: 4 }}>
                          {contract.modifySupportsQuantity ? (
                            <DeskAmendNumberInput
                              label="정정 수량"
                              value={editQuantity}
                              onValueChange={setEditQuantity}
                              width={64}
                            />
                          ) : (
                            <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>전량 · 가격만 정정</span>
                          )}
                          <DeskAmendNumberInput
                            label="정정 가격"
                            decimals={presentation.id === "us"}
                            value={editPrice}
                            onValueChange={setEditPrice}
                            width={82}
                          />
                        </div>
                        {o.openQty != null && Number.parseInt(editQuantity, 10) > o.openQty && <span className="ds-ob-note">마지막 확인 미체결 수량을 초과했습니다.</span>}
                        <div className="ds-row" style={{ gap: 4 }}>
                          <button
                            type="button"
                            className="ds-btn ds-btn--sm ds-btn--primary"
                            disabled={actionsDisabled || (contract.modifySupportsQuantity && !(Number.parseInt(editQuantity, 10) > 0 && Number.parseInt(editQuantity, 10) <= (o.openQty ?? 0))) || !(Number(editPrice) > 0)}
                            onClick={() => void confirmModify(o)}
                          >
                            {busy ? "처리 중" : "확인"}
                          </button>
                          <button
                            type="button"
                            className="ds-btn ds-btn--sm ds-btn--utility"
                            disabled={busy}
                            onClick={() => setEditingOrderNo(null)}
                          >
                            닫기
                          </button>
                        </div>
                      </div>
                    ) : (
                      <div className="ds-row" style={{ gap: 4 }} title={mutationDisabledReason ?? undefined}>
                        <button
                          type="button"
                          className="ds-btn ds-btn--sm ds-btn--utility"
                          disabled={!onModify || actionsDisabled || modifyBlocked !== null}
                          title={modifyBlocked ?? undefined}
                          onClick={() => startModify(o)}
                        >
                          정정
                        </button>
                        <button
                          type="button"
                          className="ds-btn ds-btn--sm ds-btn--utility"
                          disabled={!onCancel || actionsDisabled || cancelBlocked !== null}
                          title={cancelBlocked ?? undefined}
                          onClick={() => void confirmCancel(o)}
                        >
                          {busy ? "처리 중" : "취소"}
                        </button>
                      </div>
                    )}
                  </td>
                </tr>
                );
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {/* ② 최근 주문/체결 내역 */}
      <div className="ds-card ds-card--flush">
        <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
          <span className="ds-data-lg" style={{ fontWeight: 600 }}>최근 주문/체결 내역</span>
          <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{historyUncertain ? (orderReadUnsupported(historyState?.reason) ? "모의 계좌 미지원" : "확인 중") : `${scopedOrders.length}건`}</span>
          {/* 체결 이력 소스가 없는 구성이면 그 사실을 카드 안에 남긴다 —
              미체결만 보이면서 "최근 체결 내역"이라고 적으면 거짓말이 된다. */}
          {historyUncertain && (
            <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
              {historyNote}
            </span>
          )}
        </div>
        {scopedOrders.length === 0 ? (
          historyUncertain ? null : (
            <div className="ds-ob-note">
              {effectiveScope === "symbol" ? "선택 종목의 주문/체결 내역이 없습니다." : "주문/체결 내역이 없습니다."}
            </div>
          )
        ) : (
        <div className="ds-table-scroll">
          <table className="ds-table">
            <thead>
              <tr>
                <th>시각 ({presentation.id === "us" ? "ET" : "KST"})</th><th>종목</th><th>구분</th><th>유형</th>
                <th className="ds-t-right">주문가</th>
                <th className="ds-t-right">주문량</th>
                <th className="ds-t-right">체결량</th>
                <th>상태</th>
              </tr>
            </thead>
            <tbody>
              {scopedOrders.map((o, i) => (
                // 주문번호가 있는 행은 그것이 identity — 병합/재정렬에도 행이 유지된다.
                <tr key={o.orderNo ? deskOrderRowKey(o) : `i-${i}`}>
                  <td className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
                    {o.time}
                    {o.fromNotice && <span className="ds-badge ds-badge--muted" style={{ marginLeft: 4 }}>실시간</span>}
                  </td>
                  <td className="ds-data-sm" style={{ fontWeight: 600 }}>{symbolText(o.code)}</td>
                  <td><span className={`ds-badge ds-direction-info ${o.side === "매수" ? "ds-badge--up" : "ds-badge--down"}`}>{o.side} {o.orderVenue ? `· ${o.orderVenue}` : o.requestedVenue ? `· 요청 ${o.requestedVenue}` : ""}</span></td>
                  <td className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{o.priceTypeLabel || o.priceType}</td>
                  <td className="ds-t-right"><OrderPrice o={o} presentation={presentation} /></td>
                  <td className="ds-t-right">{qtyText(o.qty)}</td>
                  <td className="ds-t-right">{qtyText(o.qty != null && o.openQty != null ? o.qty - o.openQty : null)}</td>
                  <td className="ds-data-sm">
                    <span className="ds-row" style={{ gap: 6 }}>
                      <span className={`ds-dot ${orderStatusDot(o.status)}`} />{o.status}
                    </span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        )}
      </div>

      {/* D1·D3 — 영속 대사 동작. 실제 주문 행과 같은 order_no 는 위에서 병합돼 중복 표시하지 않는다. */}
      <DeskReconcileOperations rows={reconcileRows} presentation={presentation} />
    </div>
  );
}
export const DeskOrderActivityPanel = memo(DeskOrderActivityPanelImpl);

/* ── 종목 정보 ─────────────────────────────────────────────────────────── */

/**
 * 원문 링크 — 새 탭 + `rel="noopener noreferrer"`.
 * `noopener` 가 새 탭의 `window.opener` 탈취를, `noreferrer` 가 리퍼러 유출을
 * 막는다. 공시·리포트·뉴스·커뮤니티는 전부 이 한 규약만 쓴다.
 */
function DeskSourceLink({ href, children, className = "ds-link", style }: {
  href: string;
  children: ReactNode;
  className?: string;
  /** `ds-link` 를 벗는 변형(예: 뱃지형 링크)이 UA 기본 밑줄을 끌 때만 쓴다. */
  style?: CSSProperties;
}) {
  return (
    <a href={href} target="_blank" rel="noopener noreferrer" className={className} style={style}>
      {children}
    </a>
  );
}

/**
 * 「원문 열기」 — 기존 데스크 공시/리포트/헤드라인 패널과 같은 어휘.
 * URL 이 없는 건에는 기존 헤드라인 카드가 쓰던 `요약 다이제스트` 칩을 그대로
 * 붙인다(링크가 있는 척하는 죽은 버튼을 만들지 않는다).
 *
 * `hub` 는 **링크는 살아 있지만 목적지가 글 원문이 아니라 목록/허브 페이지**인
 * 경우다(미장 브로커 액션의 Yahoo 커버리지, 국장 씽크풀 종목 허브). 여기에
 * 「원문 열기」를 그리면 KIS 헤드라인을 걷어낸 이유와 똑같은 결함이 되므로
 * 어휘를 바꾸고 muted 칩으로 낮춰 눌렀을 때의 기대를 맞춘다.
 */
function DeskOpenSource({ href, hub = false }: { href?: string; hub?: boolean }) {
  if (!href) return <span className="ds-badge ds-badge--muted">요약 다이제스트</span>;
  if (hub) {
    return (
      <DeskSourceLink
        href={href}
        className="ds-badge ds-badge--muted"
        // `ds-link` 를 벗으면 UA 기본 밑줄이 살아난다 — 뱃지에는 밑줄을 두지 않는다.
        style={{ textDecoration: "none" }}
      >
        <span
          style={{ display: "inline-flex", alignItems: "center", gap: 4, whiteSpace: "nowrap" }}
          title="목록 페이지 열기"
        >
          목록 페이지<ExternalLink className="ds-icon ds-icon--sm" />
        </span>
      </DeskSourceLink>
    );
  }
  return (
    <DeskSourceLink href={href}>
      <span style={{ display: "inline-flex", alignItems: "center", gap: 4, whiteSpace: "nowrap" }}>
        원문 열기<ExternalLink className="ds-icon ds-icon--sm" />
      </span>
    </DeskSourceLink>
  );
}

/**
 * 섹션 하나의 빈 자리 — (a) 로딩 스켈레톤 (b) 실패 사유 (c) 소스 미제공.
 * 섹션마다 소스가 달라 **한 섹션이 늦어도 나머지는 그대로 보인다.**
 */
function DeskInfoSectionEmpty({ subject, status, rows = 4, onRetry }: {
  subject: string;
  status: DeskSlotStatus;
  rows?: number;
  onRetry?: () => void;
}) {
  return (
    <div style={{ padding: "0 var(--ds-space-md)" }}>
      {status.phase === "pending" && <DeskSkeletonRows rows={rows} height={13} />}
      <DeskEmptyNote subject={subject} status={status} onRetry={onRetry} />
    </div>
  );
}

/** 카드 머리 — 제목 + 부제. 표 골격(헤더)은 빈 상태에서도 남긴다(P2). */
function DeskInfoCardHead({ title, caption, badges }: { title: string; caption?: ReactNode; badges?: ReactNode }) {
  return (
    <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)", flexWrap: "wrap" }}>
      {badges != null ? (
        <div className="ds-row" style={{ flexWrap: "wrap", gap: 6 }}>
          <span className="ds-data-lg" style={{ fontWeight: 600 }}>{title}</span>
          {badges}
        </div>
      ) : (
        <span className="ds-data-lg" style={{ fontWeight: 600 }}>{title}</span>
      )}
      {caption != null && (
        <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{caption}</span>
      )}
    </div>
  );
}

/**
 * 재무 요약 — **이미 받아둔 5개년 재무 응답을 재사용한다**(새 소스를 따로 부르지
 * 않는다: 규칙 7). 최신 연도 값과 전년 대비 증감률만 뽑는다.
 *
 * 전년 값이 없거나 0 이면 YoY 를 만들지 않는다 — 0 으로 메우면 "전년과 같다"는
 * 없는 진술이 된다.
 */
function summarizeFinancialSeries(
  series: DeskFinancialSeries | undefined,
): { label: string; value: string; yoy?: number }[] | undefined {
  if (!series || series.years.length === 0 || series.series.length === 0) return undefined;
  const last = series.years.length - 1;
  return series.series.map((s) => {
    const cur = s.values[last];
    const prev = last > 0 ? s.values[last - 1] : undefined;
    return {
      label: s.label,
      value: cur == null ? "―" : `${cur.toLocaleString("ko-KR")} ${s.unit}`,
      yoy:
        cur != null && prev != null && prev !== 0
          ? ((cur - prev) / Math.abs(prev)) * 100
          : undefined,
    };
  });
}

/**
 * 섹션마다 소스가 다르다.
 *   · 종목 개요 / 공시 / 증권사 리포트 → `data`(context `company-overview`,
 *     `official`, `reports` 패널)
 *   · 재무 요약                        → `data.financials` 가 없으면 이미 받아둔
 *                                        `financials`(5개년) 응답을 재사용
 *   · 뉴스                             → `news`(원문 링크 보유 헤드라인)
 *   · AI 보고서                        → `agentReports`
 *
 * 어느 섹션도 목업으로 메우지 않는다. 실존 증권사 명의의 가짜 목표주가나 가짜
 * rcpNo DART 링크는 최악의 목업이라, 없으면 그 자리에 사유만 남긴다.
 *
 * 배치(중요): 뉴스가 5개년 재무 막대 아래로 밀려 첫 화면에서 보이지 않았다.
 * 이제 **종목 개요 → 뉴스 → 공시·리포트 → 재무 → AI 보고서** 순이고, 목록형
 * 카드는 `ds-table-tall`(자체 스크롤)이라 한 섹션이 길어도 아래 섹션을 밀지
 * 않는다. 루트에서 `overflow:auto` 를 뺀 것도 같은 이유다 — 스크롤 문맥이
 * 탭 컨테이너 하나로 합쳐져 페이지가 통째로 굴러간다.
 */
export function DeskStockInfoPanel({
  data, financials, news, agentReports, theme,
  infoStatus = DESK_SLOT_PENDING,
  financialsStatus = DESK_SLOT_PENDING,
  newsStatus = DESK_SLOT_PENDING,
  agentsStatus = DESK_SLOT_PENDING,
  onRetryInfo,
}: {
  /**
   * 종목 개요·재무 요약·공시·증권사 리포트. **Partial** 이다 — 섹션마다 소스가
   * 달라 하나만 먼저 도착할 수 있고, 없는 섹션은 자리에 사유만 남는다.
   */
  data?: Partial<DeskStockInfo>;
  financials?: DeskFinancialSeries;
  news?: DeskNewsItem[];
  agentReports?: DeskAgentReport[];
  theme: ThemeName;
  /**
   * 종목 개요·재무 요약·공시·증권사 리포트 공통 상태 — 네 조각이 한 도메인
   * (`stockInfo`)으로 함께 온다. 뉴스·5개년 재무·AI 보고서는 각자 다른 도메인
   * 이라 상태가 따로 들어오고, 그래서 **한 섹션이 늦어도 나머지는 그려진다.**
   */
  infoStatus?: DeskSlotStatus;
  financialsStatus?: DeskSlotStatus;
  newsStatus?: DeskSlotStatus;
  agentsStatus?: DeskSlotStatus;
  /** 개요·공시·리포트 조회 실패 때 「다시 시도」. */
  onRetryInfo?: () => void;
}) {
  const facts = data?.facts;
  const filings = data?.filings;
  const reports = data?.reports;
  // 비주식 상품(ETF·ETN 등)은 주식 전용 4섹션 대신 공용 상품 정보 카드를 쓴다.
  // 뉴스·AI 분석 보고서는 상품과 무관하게 유지한다.
  const productInfo = data?.productInfo;
  const isNonStock = isNonStockProductInfo(productInfo);

  // 재무 요약: `stockInfo.financials` 가 1순위, 없으면 이미 받아둔 5개년 재무
  // 응답을 그대로 재사용한다(같은 값을 두 번 부르지 않는다 — 규칙 7).
  //
  // **빈 배열은 1순위가 아니다.** 기업정보 도메인 안에서 재무 패널만 실패하면
  // 그 조각이 `[]` 로 오는데, 그때도 5개년 재무 도메인은 따로 살아 있을 수 있다
  // — `??` 로 받으면 `[]` 가 이겨 살아 있는 값을 가린다.
  const derivedFin = summarizeFinancialSeries(financials);
  const ownFin = data?.financials?.length ? data.financials : undefined;
  const finRows = ownFin ?? derivedFin ?? data?.financials;
  const finStatus = ownFin ? infoStatus : financialsStatus;
  const finCaption =
    !ownFin && financials?.years.length
      ? `${financials.years[financials.years.length - 1]} 기준 · 전년 대비`
      : undefined;
  // 재무 요약 배지: 5개년 재무가 먼저 도착해 derivedFin 을 그리는 동안에도 같은
  // 캐시의 배지를 쓰고, stockInfo 가 도착해 ownFin 으로 바뀌어도 같은 배지가
  // 유지된다(문구 깜빡임 방지).
  const finSourceBadges = ownFin ? data?.financialSourceBadges : financials?.sourceBadges;

  // 목표가/괴리 열은 리포트가 실제로 실을 때만 만든다. 전부 빈 열은 "소스가
  // 없다"는 사실을 감추기만 한다(종전 뉴스표의 상방/중립/주의 열이 그랬다).
  const hasTarget = (reports ?? []).some((r) => r.target);
  const hasRate = (reports ?? []).some((r) => r.rate != null);
  // 뉴스 부제의 `원문 없음 N건` 과 같은 규약 — 목록 페이지로 대체한 건수를
  // 카드 부제에 그대로 밝힌다. 「목록 페이지」 칩만으로는 전체 중 몇 건인지가
  // 안 보인다.

  // 뉴스 부제는 실제 응답에서 센다 — "국내 매체 · 해외 와이어" 같은 고정 문구는
  // 소스와 무관하게 찍히던 부정확한 라벨이었다.
  const newsMediaCount = news ? new Set(news.map((n) => n.source).filter(Boolean)).size : 0;
  const newsNoLink = news ? news.filter((n) => !n.href).length : 0;

  return (
    <div className="ds-stack">
      {isNonStock && productInfo && <DeskProductInfoSection info={productInfo} />}
      {/* ① 종목 개요 — context `company-overview` 의 key_facts */}
      {!isNonStock && (
      <div className="ds-card">
        <span className="ds-data-lg" style={{ fontWeight: 600 }}>종목 개요</span>
        {facts ? (
          facts.length > 0 ? (
            <div className="ds-grid-4" style={{ marginTop: "var(--ds-space-md)" }}>
              {facts.map((f) => (
                <div key={f.label} className="ds-stat">
                  <span className="ds-stat-label">{f.label}</span>
                  <span className="ds-data-lg" style={{ fontWeight: 700 }}>{f.value}</span>
                </div>
              ))}
            </div>
          ) : (
            <div className="ds-ob-note">아직 표시할 종목 정보가 없습니다.</div>
          )
        ) : (
          <>
            {infoStatus.phase === "pending" && (
              <div className="ds-grid-4" style={{ marginTop: "var(--ds-space-md)" }}>
                {Array.from({ length: 8 }, (_, i) => (
                  <div key={i} className="ds-stat">
                    <DeskSkeleton width={56} height={9} />
                    <DeskSkeleton width="70%" height={16} />
                  </div>
                ))}
              </div>
            )}
            <DeskEmptyNote subject="종목 개요" status={infoStatus} align="left" onRetry={onRetryInfo} />
          </>
        )}
      </div>
      )}

      {/* ② 뉴스 헤드라인 — **원문 링크가 있는** 매체 헤드라인.
          종전 KIS 헤드라인은 제목만 주고 URL 이 없어 기사를 열 수 없었다.
          목록은 자체 스크롤이라 21건이 와도 아래 섹션을 밀지 않는다. */}
      <div className="ds-card ds-card--flush">
        <DeskInfoCardHead
          title="뉴스 헤드라인"
          caption={
            news
              ? `${news.length}건 · 매체 ${newsMediaCount}곳${newsNoLink > 0 ? ` · 원문 없음 ${newsNoLink}건` : ""}`
              : undefined
          }
        />
        <div className="ds-table-tall ds-news-list">
          <table className="ds-table">
            <thead>
              <tr>
                <th style={{ width: 116 }}>발행</th>
                <th style={{ width: 120 }}>매체</th>
                <th>제목</th>
                <th className="ds-t-right" style={{ width: 108 }}>기사·자료 보기</th>
              </tr>
            </thead>
            <tbody>
              {(news ?? []).map((n, i) => (
                <tr key={`${n.at}-${i}`}>
                  <td className="ds-data-sm" style={{ color: "var(--ds-ink-muted)", whiteSpace: "nowrap" }}>{n.at}</td>
                  <td className="ds-data-sm" style={{ color: "var(--ds-ink-secondary)" }}>{n.source || "―"}</td>
                  {/* 제목·발췌는 줄바꿈시킨다 — 표 기본 `nowrap` 이면 헤드라인
                      한 줄이 표를 가로로 무한정 늘린다. */}
                  <td style={{ whiteSpace: "normal", minWidth: 240 }}>
                    {n.href
                      ? <DeskSourceLink href={n.href}>{n.title}</DeskSourceLink>
                      : <span style={{ fontWeight: 500 }}>{n.title}</span>}
                    {n.excerpt && (
                      <p
                        className="ds-data-sm"
                        style={{
                          margin: "2px 0 0", color: "var(--ds-ink-muted)",
                          display: "-webkit-box", WebkitLineClamp: 2, WebkitBoxOrient: "vertical", overflow: "hidden",
                        }}
                      >
                        {n.excerpt}
                      </p>
                    )}
                    {!n.href && (
                      <p className="ds-data-sm" style={{ margin: "2px 0 0", color: "var(--ds-ink-muted)" }}>
                        기사 링크 없음
                      </p>
                    )}
                  </td>
                  <td className="ds-t-right"><DeskOpenSource href={n.href} /></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {!news && <DeskInfoSectionEmpty subject="뉴스 헤드라인" status={newsStatus} />}
        {news && news.length === 0 && <div className="ds-ob-note">등록된 뉴스가 없습니다.</div>}
      </div>

      {/* ③ 공시 / 원문 · 증권사 리포트 — 둘 다 원문 링크 목록이라 나란히 둔다 */}
      {!isNonStock && (
      <div className="ds-grid-2" style={{ alignItems: "start" }}>
        <div className="ds-card ds-card--flush">
          <DeskInfoCardHead title="공시 / 원문" caption={filings ? `${filings.length}건` : undefined} />
          <div className="ds-table-tall">
            <table className="ds-table">
              <thead>
                <tr>
                  <th style={{ width: 76 }}>일자</th>
                  <th>제목</th>
                  <th style={{ width: 84 }}>출처</th>
                  <th className="ds-t-right" style={{ width: 108 }}>기사·자료 보기</th>
                </tr>
              </thead>
              <tbody>
                {(filings ?? []).map((f, i) => (
                  <tr key={`${f.date}-${i}`}>
                    <td className="ds-data-sm" style={{ color: "var(--ds-ink-muted)", whiteSpace: "nowrap" }}>{f.date}</td>
                    <td style={{ whiteSpace: "normal", minWidth: 200 }}>
                      {/* 공시는 원문(DART/SEC)으로 바로 갈 수 있어야 한다 */}
                      {f.href ? <DeskSourceLink href={f.href}>{f.title}</DeskSourceLink> : f.title}
                    </td>
                    <td className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{f.source}</td>
                    <td className="ds-t-right"><DeskOpenSource href={f.href} /></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {/* 링크가 살아 있는 가짜 공시는 최악의 목업이다 — 없으면 아예 안 그린다. */}
          {!filings && <DeskInfoSectionEmpty subject="공시" status={infoStatus} onRetry={onRetryInfo} />}
          {filings && filings.length === 0 && (
            <div className="ds-ob-note">아직 표시할 공시 항목이 없습니다.</div>
          )}
        </div>

        <div className="ds-card ds-card--flush">
          <DeskInfoCardHead
            title="증권사 리포트"
            caption={
              reports
                ? `최근 리포트 ${reports.length}건`
                : undefined
            }
          />
          <div className="ds-table-tall">
            <table className="ds-table">
              <thead>
                <tr>
                  <th style={{ width: 76 }}>발행일</th>
                  <th style={{ width: 96 }}>증권사</th>
                  <th>제목</th>
                  {/* 목표가·괴리는 소스가 실을 때만 열을 만든다 */}
                  {hasTarget && <th className="ds-t-right" style={{ width: 92 }}>목표가</th>}
                  {hasRate && <th className="ds-t-right" style={{ width: 72 }}>괴리</th>}
                  <th className="ds-t-right" style={{ width: 108 }}>기사·자료 보기</th>
                </tr>
              </thead>
              <tbody>
                {(reports ?? []).map((r, i) => (
                  <tr key={`${r.date}-${i}`}>
                    <td className="ds-data-sm" style={{ color: "var(--ds-ink-muted)", whiteSpace: "nowrap" }}>{r.date}</td>
                    <td style={{ fontWeight: 600 }}>{r.broker}</td>
                    {/* 목적지가 목록 페이지인 건은 **제목을 링크로 만들지 않는다** —
                        제목 링크는 "이 글로 간다"는 약속이라 허브로 보내면 거짓말이
                        된다. 대신 오른쪽 칸에 muted `목록 페이지` 칩만 남긴다. */}
                    <td className="ds-data-md" style={{ whiteSpace: "normal", minWidth: 200 }}>
                      {r.href && !r.hrefIsHub
                        ? <DeskSourceLink href={r.href}>{r.title}</DeskSourceLink>
                        : r.title}
                    </td>
                    {hasTarget && <td className="ds-t-right">{r.target ?? "―"}</td>}
                    {hasRate && (
                      <td className={`ds-t-right ${r.rate != null ? deskDirClass(r.rate) : ""}`}>
                        {r.rate != null ? `${r.rate > 0 ? "+" : ""}${r.rate.toFixed(1)}%` : "―"}
                      </td>
                    )}
                    <td className="ds-t-right"><DeskOpenSource href={r.href} hub={r.hrefIsHub} /></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {/* 실존 증권사 명의의 투자의견은 절대 지어내지 않는다 — 소스가 없으면 빈다. */}
          {!reports && <DeskInfoSectionEmpty subject="증권사 리포트" status={infoStatus} onRetry={onRetryInfo} />}
          {reports && reports.length === 0 && (
            <div className="ds-ob-note">아직 표시할 리포트 항목이 없습니다.</div>
          )}
        </div>
      </div>
      )}

      {/* ④ 재무 요약(표) · 최근 5개년 재무(막대) — 같은 재무 응답의 두 얼굴 */}
      {!isNonStock && (
      <div className="ds-grid-2" style={{ alignItems: "start" }}>
        <div className="ds-card ds-card--flush">
          <DeskInfoCardHead
            title="재무 요약"
            caption={finCaption}
            badges={finSourceBadges?.length ? <DeskFinancialSourceBadges badges={finSourceBadges} /> : undefined}
          />
          {data?.financialRatioBasis && <div className="ds-ob-note" data-disclosure-ratio-basis>{data.financialRatioBasis}</div>}
          {/* 표 헤더는 남기고 행만 비운다(P2) */}
          <div className="ds-table-scroll">
            <table className="ds-table" style={{ minWidth: 0 }}>
              <thead><tr><th>항목</th><th className="ds-t-right">값</th><th className="ds-t-right">YoY</th></tr></thead>
              <tbody>
                {(finRows ?? []).map((f) => (
                  <tr key={f.label} title={"detail" in f && typeof f.detail === "string" ? f.detail : undefined}>
                    <td>{f.label}</td>
                    <td className="ds-t-right" style={{ fontWeight: 600 }}>{f.value}</td>
                    {/* YoY 가 없으면 0% 가 아니라 `―` — 0 은 "전년과 같다"는 진술이다 */}
                    <td className={`ds-t-right ${f.yoy != null ? deskDirClass(f.yoy) : ""}`}>
                      {f.yoy != null ? `${f.yoy > 0 ? "+" : ""}${f.yoy.toFixed(1)}%` : "―"}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {!finRows && <DeskInfoSectionEmpty subject="재무 요약" status={finStatus} rows={3} />}
          {finRows && finRows.length === 0 && (
            <div className="ds-ob-note">아직 표시할 재무 항목이 없습니다.</div>
          )}
        </div>

        {/* 최근 5개년 재무 추이 — 표만으로는 성장 곡선이 안 보인다 */}
        <div className="ds-card ds-stack">
          <div className="ds-row" style={{ flexWrap: "wrap" }}>
            <span className="ds-data-lg" style={{ fontWeight: 600 }}>최근 5개년 재무</span>
            <DeskFinancialSourceBadges badges={financials?.sourceBadges} />
            <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
              {financials?.series[0]?.unit ?? "―"}
            </span>
          </div>
          {financials ? (
            <>
              <div className="ds-row" style={{ flexWrap: "wrap", gap: 10 }}>
                {financials.series.map((sr, i) => (
                  <span key={sr.label} className="ds-row ds-data-sm" style={{ gap: 4 }}>
                    <span style={{ width: 10, height: 10, borderRadius: 2, background: categoricalColor(theme, i) }} />
                    {sr.label}
                  </span>
                ))}
              </div>
              <DeskFinancialBars financials={financials} theme={theme} />
            </>
          ) : (
            <>
              {financialsStatus.phase === "pending" && <DeskSkeletonRows rows={3} height={28} />}
              <DeskEmptyNote subject="5개년 재무" status={financialsStatus} />
            </>
          )}
        </div>
      </div>
      )}

      {/* ⑤ TradingAgents 실행 API의 분석 보고서 연결 */}
      <div className="ds-card ds-card--flush">
        <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
          <span className="ds-data-lg" style={{ fontWeight: 600 }}>AI 분석 보고서</span>
          {agentReports && <span className="ds-badge ds-badge--muted">{agentReports.length}건</span>}
        </div>
        <div className="ds-table-scroll">
          <table className="ds-table">
            <thead><tr><th>분석일</th><th className="ds-t-right">시그널</th><th>요약</th><th className="ds-t-right">보고서</th></tr></thead>
            <tbody>
              {(agentReports ?? []).map((r) => (
                <tr key={r.runId}>
                  <td className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{r.date}</td>
                  <td className={`ds-t-right ${deskDirClass(r.tone)}`} style={{ fontWeight: 700 }}>{r.signal}</td>
                  <td className="ds-data-md" style={{ color: "var(--ds-ink-secondary)" }}>{r.summary}</td>
                  <td className="ds-t-right"><DeskSourceLink href={r.href}>열기</DeskSourceLink></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {!agentReports && <DeskInfoSectionEmpty subject="AI 분석 보고서" status={agentsStatus} rows={3} />}
        {agentReports && agentReports.length === 0 && (
          <div className="ds-ob-note">이 종목의 분석 실행 기록이 없습니다</div>
        )}
      </div>
    </div>
  );
}

/* ── 커뮤니티 ──────────────────────────────────────────────────────────── */

/** 출처 스티커 팔레트 — 장식 전용이라 방향색(`ds-up`/`ds-down`)과 섞이지 않는다. */
const DESK_COMMUNITY_STICKER: Record<string, string> = {
  naver: "var(--ds-sticker-teal)",
  thinkpool: "var(--ds-sticker-purple)",
  toss: "var(--ds-sticker-sky)",
  reddit: "var(--ds-sticker-orange)",
  stocktwits: "var(--ds-sticker-pink)",
};

/** 소스 열 수 → 디자인 시스템 그리드. 접힘(900px→2열, 600px→1열)은 CSS 담당. */
function deskGridClass(cols: number): string {
  return cols >= 4 ? "ds-grid-4" : cols === 3 ? "ds-grid-3" : cols === 2 ? "ds-grid-2" : "ds-stack";
}

/**
 * 소스 열 **안쪽** 글 카드 그리드 — 열 수는 인라인 변수로, 접힘은 이 규칙이 맡는다.
 *
 * 공용 `ds-grid-2` 를 그대로 쓰면 미장 4열(소스 2 × 글 2)이 600px 까지 버텨
 * 카드 폭이 200px 대로 눌린다(제목이 세 줄로 깨진다). 소스 열 접힘(900px)보다
 * **먼저** 글 열을 접어야 카드 폭이 유지되므로 1200px 에서 1열로 내린다.
 * `primitives.css` 는 생성물이라 손대지 않고 이 컴포넌트 안에서 끝낸다
 * (React 19 `<style href precedence>` 호이스팅 — head 에 1회만 올라간다).
 */
function DeskCommunityGridStyle() {
  return (
    <style href="ds-desk-community" precedence="default">{`
.ds-desk-comm-posts {
  display: grid;
  grid-template-columns: repeat(var(--ds-comm-cols, 1), minmax(0, 1fr));
  gap: var(--ds-space-md);
  align-content: start;
}
/* Fit each desktop source scroller above the information bar. The old fixed
   640px inner height required a second outer scroll to reach its bottom. */
@media (min-width: 901px) {
  .ds-desk-community > .ds-desk-community-sources { flex: 1; min-height: 0; }
  .ds-desk-community-sources > .ds-stack { height: 100%; min-height: 0; }
  .ds-desk-community-sources .ds-desk-comm-posts { flex: 1; min-height: 0; }
}
@media (max-width: 1200px) { .ds-desk-comm-posts { grid-template-columns: minmax(0, 1fr); } }
`}</style>
  );
}

/** 소스 한 열 — 머리(수집 상태·건수·갱신 시각) + 글 카드 그리드. */
function DeskCommunityColumn({
  src, postCols, fallbackRefreshedAt,
}: {
  src: DeskCommunitySource;
  /** 이 열 안에서 글 카드를 몇 열로 깔지. 국장 3소스=1열, 미장 2소스=2열. */
  postCols: number;
  /** 소스가 자기 갱신 시각을 안 주면 패널 공통 시각을 쓴다. */
  fallbackRefreshedAt: string;
}) {
  const badge =
    src.status === "ok" ? { cls: "ds-badge--up", label: "수집됨" }
    : src.status === "empty" ? { cls: "ds-badge--muted", label: "게시글 없음" }
    : { cls: "ds-badge--down", label: "수집 대기" };
  const hay = deskCommunityHay(src);
  const stickerColor =
    Object.entries(DESK_COMMUNITY_STICKER).find(([k]) => hay.includes(k))?.[1] ?? "var(--ds-ink-faint)";
  const refreshedAt = src.refreshedAt ?? fallbackRefreshedAt;

  return (
    <div className="ds-stack" style={{ gap: "var(--ds-space-sm)", minWidth: 0 }}>
      {/* 열 머리 — 소스별 수집 상태와 갱신 시각은 이 자리에 유지한다 */}
      <div className="ds-row" style={{ flexWrap: "wrap" }}>
        <span className="ds-sticker" style={{ background: stickerColor }} />
        <span className="ds-data-lg" style={{ fontWeight: 600 }}>{src.sourceLabel}</span>
        {src.status === "unavailable" && <span className={`ds-badge ds-direction-info ${badge.cls}`}>{badge.label}</span>}
        <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>({src.posts.length}건)</span>
        {src.note && <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{src.note}</span>}
        <div className="ds-topbar-spacer" />
        {refreshedAt && (
          <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>갱신 {refreshedAt}</span>
        )}
      </div>

      {src.posts.length === 0 ? (
        <div className="ds-ob-note">
          {src.status === "unavailable"
            ? "이번 갱신에서 가져온 글이 없습니다. 다음 갱신 때 다시 가져옵니다."
            : "표시할 게시글이 아직 없습니다."}
        </div>
      ) : (
        // 소스마다 글 수가 달라 열 높이가 크게 갈린다 — 열별로 스크롤을 두어야
        // 세 열을 나란히 비교할 수 있고 페이지가 끝없이 길어지지 않는다.
        <div
          className="ds-desk-comm-posts"
          style={{ ...({ "--ds-comm-cols": postCols } as CSSProperties), maxHeight: 640, overflowY: "auto", paddingBottom: "var(--ds-space-md)" }}
        >
          <DeskCommunityGridStyle />
          {src.posts.map((p, i) => (
            // `minWidth: 0` + `overflowWrap: "anywhere"` 는 장식이 아니라 필수다.
            // StockTwits 는 글 본문에 **맨 URL 을 그대로** 싣는다(실측:
            // `$NVDA https://stocktwits.com/news/equity/markets/nvda-stock-…/cZN43deRJP5 $SPY`).
            // 공백 없는 긴 토큰이라 기본 `overflow-wrap: normal` 로는 줄이 안 꺾이고,
            // 그리드 트랙(`minmax(0,1fr)`)이 있어도 카드 자신이 min-content 로 부풀어
            // 카드 테두리 밖으로 148px 넘쳤다. 제목과 발췌 **둘 다** 같은 URL 을 싣는다.
            <a key={`${p.url}-${i}`} href={p.url} target="_blank" rel="noopener noreferrer"
               className="ds-card ds-stack ds-card--link"
               style={{ gap: 8, padding: "var(--ds-space-md)", textDecoration: "none", color: "inherit", minWidth: 0 }}>
              <div className="ds-row" style={{ flexWrap: "wrap" }}>
                {p.topic && <span className="ds-badge ds-badge--muted">{p.topic}</span>}
                {p.holdingStatus && <span className="ds-badge">{p.holdingStatus}</span>}
                <div className="ds-topbar-spacer" />
                <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{p.writtenAt}</span>
              </div>
              <span className="ds-prose-sm" style={{ fontWeight: 600, overflowWrap: "anywhere" }}>{p.title}</span>
              <p
                className="ds-data-lg"
                style={{ color: "var(--ds-ink-secondary)", margin: 0, lineHeight: 1.5, overflowWrap: "anywhere" }}
              >
                {p.excerpt}
              </p>
              {p.tradeContext && p.tradeContext.length > 0 && (
                <div className="ds-row" style={{ flexWrap: "wrap", gap: 4 }}>
                  {p.tradeContext.map((t) => (
                    <span key={t} className="ds-legend-chip" style={{ cursor: "default" }}>{t}</span>
                  ))}
                </div>
              )}
              {p.imageUrls && p.imageUrls.length > 0 && (
                <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
                  이미지 {p.imageUrls.length}장
                </span>
              )}
              <div className="ds-row ds-data-sm" style={{ color: "var(--ds-ink-muted)", flexWrap: "wrap" }}>
                {p.author && <span>{p.author}</span>}
                {p.likeCount != null && <span>· 좋아요 {p.likeCount.toLocaleString("ko-KR")}</span>}
                {p.replyCount != null && <span>· 댓글 {p.replyCount.toLocaleString("ko-KR")}</span>}
                {p.readCount != null && <span>· 조회 {p.readCount.toLocaleString("ko-KR")}</span>}
              </div>
            </a>
          ))}
        </div>
      )}
    </div>
  );
}

/**
 * 커뮤니티 — **소스 개수만큼 열을 잡는다.**
 *   · 국장 3소스(토스/네이버/씽크풀) → 소스 3열 × 글 1열 = 화면 3열
 *   · 미장 2소스(StockTwits/Reddit) → 소스 2열 × 글 2열 = 화면 4열
 *
 * 좁은 화면 접힘은 **안쪽부터** 일어난다(열이 사라지지 않고 아래로 쌓인다):
 *   1200px — 글 열이 1열로(미장 4열 → 2열). 카드 폭을 먼저 지킨다.
 *    900px — 소스 열이 2열로(국장 3열 → 2열, `ds-grid-3`).
 *    600px — 소스 열이 1열로(전 시장 1열, `ds-grid-*`).
 */
export function DeskCommunityPanel({ data }: { data: DeskCommunity }) {
  const sources = sortCommunitySources(data.sources, COMMUNITY_SOURCE_ORDER[data.market]);

  const sourceCols = Math.min(4, Math.max(1, sources.length));
  // 화면 전체 글 열 수를 4 안팎으로 유지한다 — 소스 1개면 3열, 2개면 각 2열,
  // 3개 이상이면 각 1열(=국장 3열).
  const postCols = sources.length === 1 ? 3 : sources.length === 2 ? 2 : 1;

  // 안내 문구는 **실제 연동된 소스 이름**에서 만든다 — "네이버 종토방과 토스
  // 커뮤니티" 처럼 고정 문구를 찍으면 씽크풀이 붙어도 화면은 계속 두 곳만
  // 말하게 된다.
  const sourceNames = sources.map((s) => s.sourceLabel).filter(Boolean).join(" · ");

  return (
    <div className="ds-stack ds-desk-community" style={{ flex: 1, minHeight: 0, overflow: "auto" }}>
      {/* 동기화 메타 — sample/live, 갱신 시각, stale 사유, 오류 */}
      <div className="ds-card ds-row" style={{ flexWrap: "wrap" }}>
        <span className="ds-data-lg" style={{ fontWeight: 600 }}>커뮤니티</span>
        <span className={`ds-badge ${data.origin === "live" ? "ds-badge--solid" : "ds-badge--muted"}`}>
          {data.origin === "live" ? "공개 커뮤니티 연동" : "샘플"}
        </span>
        <span className="ds-data-md" style={{ color: "var(--ds-ink-muted)" }}>
          {sourceNames
            ? `${sourceNames} 글을 주기적으로 갱신합니다.`
            : "연동된 커뮤니티가 없습니다."}
        </span>
        <div className="ds-topbar-spacer" />
        <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>갱신 {data.refreshedAt}</span>
        {data.stale && <span className="ds-badge ds-badge--muted">마지막 조회 · {data.refreshedAt}</span>}
        {data.error && <span className="ds-badge ds-direction-info ds-badge--down">{data.error}</span>}
      </div>

      {sources.length === 0 ? (
        <div className="ds-ob-note">표시할 커뮤니티가 아직 없습니다.</div>
      ) : (
        <div className={`${deskGridClass(sourceCols)} ds-desk-community-sources`} style={{ alignItems: "start" }}>
          {sources.map((src) => (
            <DeskCommunityColumn
              key={src.source || src.sourceLabel}
              src={src}
              postCols={postCols}
              fallbackRefreshedAt={data.refreshedAt}
            />
          ))}
        </div>
      )}
    </div>
  );
}

/* ── 종목 상단 요약 (Hero) ─────────────────────────────────────────────
 * 거래량·거래대금·52주 고저·PER/PBR/EPS 처럼 트레이더가 상시 보던 값들.
 * 시가/고가/저가만 남기면 이 정보들이 통째로 사라진다.
 * ------------------------------------------------------------------- */
export function DeskHeroStatsBar({
  stats, position, presentation, collapsed, onToggle, variant = "card",
  status = DESK_SLOT_PENDING,
}: {
  /** 요약이 아직 없으면 `undefined` — 52주/PER 자리를 목업으로 채우지 않는다. */
  stats?: DeskHeroStats;
  /** 이 종목을 보유 중이면 평단·수량·평가손익을 함께 붙인다. */
  position?: DeskMyPosition | null;
  presentation: MarketPresentation;
  /** 기본 정보가 세로를 많이 먹어 아래 콘텐츠가 밀린다 — 접을 수 있게 둔다. */
  collapsed: boolean;
  onToggle: () => void;
  /**
   * `footer` = 페이지 최하단 가로 전체 띠. 지워진 면책 문구 푸터가 있던 자리라
   * 카드 테두리를 다시 두르면 겹쳐 보인다. 대신 가로가 넓으니 기본 정보와
   * 내 포지션을 아래위가 아니라 **좌우로** 편다.
   */
  variant?: "card" | "footer";
  status?: DeskSlotStatus;
}) {
  const footer = variant === "footer";

  const positionEntries = position
    ? [
        { label: position.stale ? "보유수량 · 지연 확인 중" : "보유수량", value: `${presentation.qty(position.qty)}주`, tone: "" },
        { label: "평균단가", value: presentation.price(position.avgPrice), tone: "" },
        { label: "현재가", value: presentation.price(position.lastPrice), tone: "" },
        {
          label: "평가손익",
          value: position.pnl === null ? "—" : `${position.pnl > 0 ? "+" : ""}${presentation.price(Math.round(position.pnl))}`,
          tone: deskDirClass(position.pnl),
        },
        {
          label: "수익률",
          value: position.pnlRate === null ? "—" : `${position.pnlRate > 0 ? "+" : ""}${position.pnlRate.toFixed(2)}%`,
          tone: deskDirClass(position.pnlRate),
        },
      ]
    : [];

  const infoEntries = (stats?.rows ?? []).map((r) => ({ label: r.label, value: r.value, tone: r.tone ?? "" }));

  /** 요약 미도착 자리 — 라벨을 지어내지 않고 스켈레톤/사유만 둔다. */
  const infoFallback = (
    <div className="ds-stack" style={{ gap: 4 }}>
      {status.phase === "pending"
        ? <DeskSkeleton width="min(560px, 100%)" height={16} />
        : (
          <span className="ds-data-md" style={{ color: status.phase === "failed" ? "var(--ds-down-text)" : "var(--ds-ink-muted)" }}>
            {status.phase === "failed"
              ? `종목 정보를 불러올 수 없습니다.${status.reason ? ` ${deskUserReason(status.reason)}` : ""}`
              : "종목 정보가 없습니다."}
          </span>
        )}
    </div>
  );

  // 최하단 띠는 가로가 넉넉하다 — 라벨을 값 위에 쌓지 않고 한 줄에 붙인다.
  const inline = (entries: { label: string; value: string; tone: string }[]) => (
    <div className="ds-hero-inline">
      {entries.map((e) => (
        <span key={e.label} className="ds-hero-item">
          <span className="ds-stat-label">{e.label}</span>
          <span className={`ds-hero-value ${e.tone}`}>{e.value}</span>
        </span>
      ))}
    </div>
  );

  const positionCells = position ? (
    <>
      {positionEntries.map((e) => (
        <div key={e.label} className="ds-stat" style={{ gap: 2 }}>
          <span className="ds-stat-label">{e.label}</span>
          <span className={`ds-data-lg ${e.tone}`} style={{ fontWeight: 700 }}>{e.value}</span>
        </div>
      ))}
    </>
  ) : null;

  const infoCells = infoEntries.map((e) => (
    <div key={e.label} className="ds-stat" style={{ gap: 2 }}>
      <span className="ds-stat-label">{e.label}</span>
      <span className={`ds-data-lg ${e.tone}`} style={{ fontWeight: 700 }}>{e.value}</span>
    </div>
  ));

  const head = (
    <button onClick={onToggle} className="ds-hero-toggle">
      <span className="ds-eyebrow">종목 기본 정보{position ? " · 내 포지션" : ""}</span>
      <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
        {collapsed ? "펼치기 ▾" : "접기 ▴"}
      </span>
    </button>
  );

  if (footer) {
    return (
      <div className="ds-stack" style={{ gap: "var(--ds-space-xs)" }}>
        {head}
        {!collapsed && (
          // 가로 전체 띠라 기본 정보 / 내 포지션을 좌우로 나눈다.
          <div className="ds-hero-split">
            <div className="ds-hero-col">
              <span className="ds-eyebrow">기본 정보</span>
              {stats ? inline(infoEntries) : infoFallback}
            </div>
            {positionEntries.length > 0 && (
              <div className="ds-hero-col ds-hero-col--position">
                <span className="ds-eyebrow">내 포지션</span>
                {inline(positionEntries)}
              </div>
            )}
          </div>
        )}
      </div>
    );
  }

  return (
    <div className="ds-card ds-stack" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)", gap: "var(--ds-space-xs)" }}>
      {head}
      {!collapsed && (stats ? <div className="ds-hero-stats">{infoCells}</div> : infoFallback)}
      {!collapsed && positionCells && (
        <>
          <hr className="ds-divider" style={{ margin: 0 }} />
          <div className="ds-hero-stats">{positionCells}</div>
        </>
      )}
    </div>
  );
}


/* ── 5개년 재무 막대 ───────────────────────────────────────────────────── */
export function DeskFinancialBars({
  financials, theme,
}: {
  financials: DeskFinancialSeries;
  theme: ThemeName;
}) {
  const peak = Math.max(...financials.series.flatMap((s) => s.values.flatMap((value, i) => value == null || s.failedPeriods?.includes(financials.years[i]) ? [] : [Math.abs(value)])), 1);
  return (
    <div className="ds-stack" style={{ gap: 6 }}>
      <div className="ds-fin-grid">
        {financials.years.map((yr, yi) => (
          <div key={yr} className="ds-stack" style={{ gap: 4, alignItems: "center" }}>
            <div className="ds-row" style={{ gap: 3, alignItems: "flex-end", height: 120 }}>
              {financials.series.map((sr, si) => {
                const value = sr.failedPeriods?.includes(yr) ? null : sr.values[yi];
                const missing = sr.failedPeriods?.includes(yr) || value === undefined ? "조회 실패" : "자료 없음";
                return value == null ? (
                  <span key={sr.label} className="ds-data-sm" title={`${yr} ${sr.label} · ${missing}`}>{missing}</span>
                ) : (
                  <div key={sr.label} title={`${yr} ${sr.label} ${value.toLocaleString("ko-KR")} ${sr.unit}`}
                    style={{ width: 14, height: `${Math.max(2, (Math.abs(value) / peak) * 100)}%`,
                      background: categoricalColor(theme, si), borderRadius: "2px 2px 0 0" }} />
                );
              })}
            </div>
            <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{yr}</span>
          </div>
        ))}
      </div>
    </div>
  );
}
