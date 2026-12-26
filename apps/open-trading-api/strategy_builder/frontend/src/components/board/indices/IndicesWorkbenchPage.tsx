"use client";

/**
 * 지수·업종 워크벤치. 6개 대표 지수의 배치 시세와 선택 업종만 조회하며,
 * 당일 분봉/기간봉·캔들/라인·SMA·거래량·수평선·다중 오버레이를 한 상태 경계에서
 * 관리한다. 폴링은 숨김 탭에서 중지하고 실패 시 마지막 성공값을 보존한다.
 * 국내 카드는 LS IJ_와 KIS 조회 시세를 사용하고 차트는 core 시세 캐시를 사용한다. 서버가 당일
 * 전체 경과 구간을 검증한 국내 지수만 당일로 표시한다. 마지막 관측 곡선은
 * 원래 거래일과 조회 상태를 표시하고 자동 계산에서 제외한다. 브라우저
 * 오늘·순차 시각 조립과 해외 월봉→연봉 OHLCV 합성은 기각한다.
 */

import { toChartRows } from "./overlay-points";
import { screenText } from "@/lib/api/client";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  CandlestickChart,
  Check,
  Eye,
  EyeOff,
  LineChart,
  Minus,
  MousePointer2,
  Plus,
  RotateCcw,
  Search,
  Trash2,
} from "@/generated/frontend-shared/ui/icons";
import { categoricalColor } from "@/generated/frontend-shared/design/tokens";
import { deskDirClass, DeskResizable } from "@/components/markets/shared/desk";
import { marketDate } from "@/lib/boards/index-series";
import { useAuth } from "@/hooks/useAuth";
import { useIndicesChartConfig } from "@/hooks/markets/useIndicesChartConfig";
import { BoardShell } from "@/components/board/BoardShell";
import { useDsTheme } from "@/components/board/use-ds-theme";
import { formatNumber, formatPercent, formatYmdDash } from "@/generated/frontend-shared/utils/desk-format";
import { effectiveIndexIndicators, indexDataNotice, retainIndexChart, indexRanges, indexRangeLabels, indexRangeCount, resolveIndexSelectionTimeframe, visibleIndexChartSeries } from "./index-display";
import "./indices-workbench.css";
import {
  IndicesWorkbenchChart,
  buildOverlayPoints,
  type OverlaySeries,
} from "./IndicesWorkbenchChart";
import {
  DAILY_CACHE_MS,
  INDEX_TILE_INPUTS,
  MAJOR_INDICES,
  SECTOR_GROUPS,
  SECTOR_REFRESH_MS,
  TILE_REFRESH_MS,
  applyKRIndexLiveTick,
  fetchCachedIndexSeries,
  fetchOlderIndexSeries,
  fetchSectorRows,
  fetchSectorSeries,
  openKRIndexStream,
  type IndexChartPoint,
  type IndexDef,
  type IndexTimeframe,
  type KRIndexLiveTick,
  type SectorRow,
  type TileSnapshot,
} from "@/lib/boards/indices-data";

import { loadIndexTiles } from "./index-tile-loader";

import { IndexSeriesUnavailable } from "@/lib/boards/index-series";

/* ── 포맷터 ────────────────────────────────────────────────────────────── */

const fmtIndex = (v: number) => formatNumber(v, 2, 2);
const fmtSignedIndex = (v: number | null) =>
  v === null ? "—" : `${v > 0 ? "+" : v < 0 ? "-" : ""}${fmtIndex(Math.abs(v))}`;
const fmtPct = (v: number | null) => v === null ? "—" : formatPercent(v);
const fmtCount = (v: number) => formatNumber(v, 3);

function fmtTime(ts: number): string {
  return new Intl.DateTimeFormat("ko-KR", { timeZone: "Asia/Seoul", hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23" }).format(new Date(ts));
}
const fmtDate = (date: string | undefined) => formatYmdDash(date, "—");

/* ── 상태 타입 ─────────────────────────────────────────────────────────── */

type DataState = "live" | "observed" | "stored" | "stale" | "unavailable";
type TileView = { snap: TileSnapshot | null; source: DataState; context?: string; requestError?: string };
type SeriesEntry = {
  context?: string;
  reason?: string;
  label: string;
  region: "domestic" | "overseas";
  points: IndexChartPoint[];
  source: DataState;
};

function tileChartSource(tile: TileView | undefined): DataState {
  if (tile?.snap?.chartError) return "unavailable";
  const freshness = tile?.snap?.chartFreshness;
  if (freshness === "stale" || freshness === "unavailable") return freshness;
  if (tile?.requestError) return "stale";
  return tile?.snap?.points.length ? "stored" : "unavailable";
}

function tileSeries(definition: IndexDef, tile: TileView | undefined): SeriesEntry {
  const source = tileChartSource(tile);
  return {
    label: definition.label, region: definition.region, source,
    points: source === "unavailable" ? [] : tile?.snap?.points ?? [],
    reason: tile?.requestError ?? tile?.snap?.chartError ?? tile?.snap?.chartStaleReason,
  };
}

const TIMEFRAMES: { value: IndexTimeframe; label: string }[] = [
  { value: "intraday", label: "당일" },
  { value: "D", label: "일" },
  { value: "W", label: "주" },
  { value: "M", label: "월" },
  { value: "Y", label: "년" },
];

function unavailableTiles(): Record<string, TileView> {
  return Object.fromEntries(
    MAJOR_INDICES.map((def) => [
      def.id,
      { snap: null, source: "unavailable" as const },
    ]),
  );
}

/* ── 페이지 ────────────────────────────────────────────────────────────── */

export function IndicesWorkbenchPage() {
  const [theme, toggleTheme] = useDsTheme();
  const { mode } = useAuth();

  const [activeKey, setActiveKey] = useState("major:kospi");
  const [mobileToolsOpen, setMobileToolsOpen] = useState(false);
  const [selectedKeys, setSelectedKeys] = useState<Set<string>>(
    () => new Set(["major:kospi", "major:kosdaq"]),
  );
  const [timeframe, setTimeframe] = useState<IndexTimeframe>("intraday");
  const modeKey = mode || "prod";
  const viewContext = `${modeKey}:${timeframe}`;
  const [query, setQuery] = useState("");
  const [seriesView, setSeriesView] = useState<Record<string, SeriesEntry>>({});
  const {
    normalize,
    setNormalize,
    chartType,
    setChartType,
    indicators,
    setIndicators,
    rangePreset,
    setRangePreset,
    tool,
    setTool,
    rightPanelVisible,
    setRightPanelVisible,
    isExpanded,
    setIsExpanded,
    clearDrawingsToken,
    setClearDrawingsToken,
    resetViewToken,
    setResetViewToken,
    drawingCount,
    setDrawingCount,
  } = useIndicesChartConfig();

  const [tiles, setTiles] = useState<Record<string, TileView>>(unavailableTiles);
  const liveArrival = useRef(new Map<string, { context: string; at: number; receivedAt?: string }>());
  const currentTiles = useMemo(() => Object.fromEntries(Object.entries(tiles).filter(([, tile]) => tile.context === modeKey)), [tiles, modeKey]);
  const currentSeries = useMemo(() => Object.fromEntries(Object.entries(seriesView).filter(([, entry]) => entry.context === viewContext)), [seriesView, viewContext]);
  const [syncAt, setSyncAt] = useState<number | null>(null);
  const receivedTiles = Object.values(currentTiles).filter(tile => tile.source === "live" || tile.source === "observed").length;
  const [sectorTab, setSectorTab] = useState<string>(SECTOR_GROUPS[0].id);
  const [sectors, setSectors] = useState<{
    context?: string;
    groupId: string;
    rows: SectorRow[];
    source: DataState;
    at: number | null;
    detailPriceStatus: "available" | "unimplemented" | null;
  }>(() => ({
    groupId: SECTOR_GROUPS[0].id,
    rows: [],
    source: "unavailable",
    at: null,
    detailPriceStatus: null,
  }));

  const currentSectors = useMemo(() => sectors.context === modeKey && sectors.groupId === sectorTab ? sectors : { ...sectors, rows: [], source: "unavailable" as const, at: null, detailPriceStatus: null }, [sectors, modeKey, sectorTab]);

  useEffect(() => {
    if (!isExpanded) return;
    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    document.body.classList.add("ds-indices-expanded-open");
    return () => {
      document.body.style.overflow = previousOverflow;
      document.body.classList.remove("ds-indices-expanded-open");
    };
  }, [isExpanded]);

  const activeMajor = activeKey.startsWith("major:")
    ? (MAJOR_INDICES.find(
        (definition) => definition.id === activeKey.slice(6),
      ) ?? null)
    : null;

  const seriesCacheRef = useRef(
    new Map<string, { at: number; promise: Promise<IndexChartPoint[]> }>(),
  );
  // X2: 차트를 왼쪽으로 끌면 이어서 받은 과거 봉. 5분 캐시 갱신으로 다시 받아도 잃지 않게 따로 보관한다.
  const olderPointsRef = useRef(new Map<string, IndexChartPoint[]>());
  const olderStateRef = useRef(new Map<string, "loading" | "done">());

  useEffect(() => {
    setSyncAt(null);
  }, [mode]);

  const applyTileResults = useCallback(
    (
      definitions: IndexDef[],
      results: PromiseSettledResult<TileSnapshot>[],
    ) => {
      const now = Date.now();
      const arrivals = new Map(liveArrival.current);
      setTiles((prevTiles) => {
        const next = { ...prevTiles };
        results.forEach((result, index) => {
          const def = definitions[index];
          const previous = prevTiles[def.id];
          const arrival = arrivals.get(def.id);
          // Keep a recently received IJ_ quote through HTTP polling while
          // accepting the independent chart data from that same response.
          const age = now - (arrival?.at ?? 0);
          const live = arrival?.context === modeKey && age >= 0 && age < TILE_REFRESH_MS
            && previous?.context === modeKey && previous.source === "live" ? previous.snap : null;
          if (result.status === "fulfilled") {
            const loaded = retainIndexChart(result.value, previous?.context === modeKey ? previous.snap : null);
            const snap: TileSnapshot = live ? {
              ...loaded, price: live.price, change: live.change ?? loaded.change, changePct: live.changePct ?? loaded.changePct,
              dataAsOf: loaded.dataAsOf ?? live.dataAsOf, quoteSource: "live", freshness: "fresh",
              staleReason: undefined, unavailableReason: undefined,
            } : loaded;
            next[def.id] = {
              snap,
              context: modeKey,
              source:
                snap.freshness === "stale"
                  ? "stale"
                  : snap.freshness === "unavailable"
                    ? "unavailable"
                    : snap.quoteSource === "observed" ? "observed" : "live",
            };
          } else if (next[def.id]?.snap && next[def.id].context === modeKey) {
            next[def.id] = { ...next[def.id], source: live ? "live" : "stale", requestError: screenText(result.reason?.message, "조회 실패") };
          } else {
            next[def.id] = { snap: null, source: "unavailable", context: modeKey, requestError: screenText(result.reason?.message, "조회 실패") };
          }
        });
        return next;
      });
      setSyncAt(Date.now());
    },
    [modeKey],
  );

  /* 대표 지수: 정의·공급자·갱신주기만 입력으로 두고 같은 요청 수명을 쓴다. */
  useEffect(() => {
    const cancel = INDEX_TILE_INPUTS.map(input => loadIndexTiles(
      input.definitions, input.refreshMs, input.fetchTile, mode, applyTileResults,
    ));
    return () => cancel.forEach(stop => stop());
  }, [mode, applyTileResults]);

  useEffect(() => {
    let close: (() => void) | undefined;
    const onTick = (tick: KRIndexLiveTick) => {
      if (tick.event_kind === "tick") {
        const last = liveArrival.current.get(tick.index_id);
        if (last?.context === modeKey && last.receivedAt && tick.received_at
          && (tick.received_at === last.receivedAt || Date.parse(tick.received_at) < Date.parse(last.receivedAt))) return;
        liveArrival.current.set(tick.index_id, { context: modeKey, at: Date.now(), receivedAt: tick.received_at });
      }
      setTiles((prev) => {
        const tile = prev[tick.index_id]?.context === modeKey ? prev[tick.index_id] : undefined;
        const snap = applyKRIndexLiveTick(tile?.snap ?? null, tick);
        const source = snap.quoteSource === "observed" ? "observed" : "live";
        if (tile?.snap === snap && (tick.event_kind === "snapshot" || tile.source === source)) return prev;
        return { ...prev, [tick.index_id]: { ...tile, snap, source, context: modeKey } };
      });
    };
    const syncVisibility = () => {
      if (document.visibilityState === "hidden") {
        close?.();
        close = undefined;
      } else {
        close ??= openKRIndexStream(onTick);
      }
    };
    syncVisibility();
    document.addEventListener("visibilitychange", syncVisibility);
    return () => {
      document.removeEventListener("visibilitychange", syncVisibility);
      close?.();
    };
  }, [modeKey]);

  /* 3. 업종 시세 — 활성 탭 1건만 60초 폴. */
  useEffect(() => {
    const group =
      SECTOR_GROUPS.find((g) => g.id === sectorTab) ?? SECTOR_GROUPS[0];
    let cancelled = false;
    let request = 0;
    const load = async () => {
      const generation = ++request;
      try {
        const result = await fetchSectorRows(group, mode);
        if (!cancelled && generation === request)
          setSectors({
            context: modeKey,
            groupId: group.id,
            rows: result.rows,
            source: "live",
            at: Date.now(),
            detailPriceStatus: result.detailPriceStatus,
          });
      } catch {
        if (cancelled || generation !== request) return;
        setSectors((prev) =>
          // 같은 탭의 이전 성공값은 stale로 명시해 보존한다.
          prev.context === modeKey && prev.groupId === group.id && prev.rows.length > 0
            ? { ...prev, source: "stale" }
            : {
                context: modeKey,
            groupId: group.id,
                rows: [],
                source: "unavailable",
                at: Date.now(),
                detailPriceStatus: null,
              },
        );
      }
    };
    void load();
    const timer = window.setInterval(() => {
      if (document.visibilityState !== "hidden") void load();
    }, SECTOR_REFRESH_MS);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [sectorTab, mode, modeKey]);

  /* 4. 선택된 대표 지수·업종의 차트 데이터. 대표 지수 당일분은 위 타일 배치
     응답을 재사용하고, 업종과 기간봉만 선택 계열 단위로 캐시 조회한다. */
  const visibleKeys = useMemo(
    () =>
      [activeKey, ...selectedKeys].filter(
        (key, index, all) => all.indexOf(key) === index,
      ),
    [activeKey, selectedKeys],
  );
  const visibleSignature = visibleKeys.join("|");

  useEffect(() => {
    let cancelled = false;
    let request = 0;
    const targets = visibleKeys.filter(
      (key) => timeframe !== "intraday" || key.startsWith("sector:"),
    );
    const load = async (force = false) => {
      const generation = ++request;
      const results = await Promise.allSettled(
        targets.map(async (key) => {
          const cacheKey = `${modeKey}:${timeframe}:${key}`;
          const cached = seriesCacheRef.current.get(cacheKey);
          const maxAge =
            timeframe === "intraday" ? TILE_REFRESH_MS : DAILY_CACHE_MS;
          let promise = cached?.promise;
          if (force || !cached || Date.now() - cached.at >= maxAge) {
            if (key.startsWith("major:")) {
              const definition = MAJOR_INDICES.find(
                (item) => item.id === key.slice(6),
              );
              if (!definition) throw new Error("알 수 없는 지수입니다.");
              promise = fetchCachedIndexSeries(definition, timeframe, mode, { force });
            } else {
              const [, , code] = key.split(":");
              if (!code) throw new Error("알 수 없는 업종입니다.");
              promise = fetchSectorSeries(code, timeframe, mode);
            }
            seriesCacheRef.current.set(cacheKey, { at: Date.now(), promise });
          }
          if (!promise) throw new Error("차트 요청을 준비하지 못했습니다.");
          let reason: string | undefined;
          const fetched = await promise.catch((error: unknown) => {
            if (!(error instanceof IndexSeriesUnavailable) || !error.latestFresh) throw error;
            reason = screenText(error.message, "조회 실패");
            return error.displayPoints;
          });
          if (fetched.length === 0) throw new Error("차트 응답이 비어 있습니다.");
          const retained = olderPointsRef.current.get(cacheKey);
          const points = retained?.length
            ? [...retained.filter((point) => point.timestamp < fetched[0].timestamp), ...fetched]
            : fetched;
          const definition = key.startsWith("major:")
            ? MAJOR_INDICES.find((item) => item.id === key.slice(6))
            : null;
          const row = key.startsWith("sector:")
            ? currentSectors.rows.find((item) => item.code === key.split(":")[2])
            : null;
          return [
            key,
            {
              label:
                definition?.label ?? row?.name ?? key.split(":").at(-1) ?? key,
              region: definition?.region ?? "domestic",
              points,
              context: viewContext,
              source: "stored",
              reason,
            } satisfies SeriesEntry,
          ] as const;
        }),
      );
      if (cancelled || generation !== request) return;
      setSeriesView((previous) => {
        const next = { ...previous };
        results.forEach((result, index) => {
          if (result.status === "fulfilled") {
            next[result.value[0]] = result.value[1];
            return;
          }
          const key = targets[index];
          const existing = next[key];
          if (result.reason instanceof IndexSeriesUnavailable && result.reason.displayPoints.length) {
            const definition = MAJOR_INDICES.find(item => item.id === key.slice(6));
            next[key] = { label: definition?.label ?? key, region: definition?.region ?? "overseas",
              context: viewContext, points: result.reason.displayPoints, source: "stale", reason: screenText(result.reason.message, "조회 실패") };
          } else if (existing?.points.length && existing.context === viewContext) {
            next[key] = { ...existing, source: "stale", reason: screenText(result.reason?.message, "조회 실패") };
          } else {
            const definition = key.startsWith("major:")
              ? MAJOR_INDICES.find((item) => item.id === key.slice(6))
              : null;
            next[key] = {
              label: definition?.label ?? key.split(":").at(-1) ?? key,
              region: definition?.region ?? "domestic",
              points: [],
              context: viewContext,
              source: "unavailable",
              reason: screenText(result.reason?.message, "조회 실패"),
            };
          }
        });
        return next;
      });
    };
    void load();
    if (
      timeframe !== "intraday" ||
      !targets.some((key) => key.startsWith("sector:"))
    ) {
      return () => {
        cancelled = true;
      };
    }
    const timer = window.setInterval(() => {
      if (document.visibilityState !== "hidden") void load(true);
    }, TILE_REFRESH_MS);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [mode, modeKey, viewContext, timeframe, visibleSignature, currentSectors.rows, visibleKeys]);

  const handleNeedOlder = useCallback(() => {
    if (timeframe === "intraday" || timeframe === "Y" || !activeMajor) return;
    const cacheKey = `${modeKey}:${timeframe}:${activeKey}`;
    const entry = seriesView[activeKey];
    if (!entry || entry.context !== viewContext || entry.points.length === 0) return;
    if (olderStateRef.current.has(cacheKey)) return;
    olderStateRef.current.set(cacheKey, "loading");
    const firstTs = entry.points[0].timestamp;
    fetchOlderIndexSeries(activeMajor, timeframe, firstTs, mode)
      .then((older) => {
        if (older.length === 0) {
          olderStateRef.current.set(cacheKey, "done");
          return;
        }
        olderPointsRef.current.set(cacheKey, [...older, ...(olderPointsRef.current.get(cacheKey) ?? [])]);
        setSeriesView((previous) => {
          const current = previous[activeKey];
          if (!current || current.context !== viewContext || current.points[0]?.timestamp !== firstTs) return previous;
          return { ...previous, [activeKey]: { ...current, points: [...older.filter((point) => point.timestamp < firstTs), ...current.points] } };
        });
        olderStateRef.current.delete(cacheKey);
      })
      .catch(() => { olderStateRef.current.delete(cacheKey); });
  }, [activeKey, activeMajor, mode, modeKey, seriesView, timeframe, viewContext]);

  const overlaySeries: OverlaySeries[] = useMemo(() => {
    return visibleKeys.flatMap((key, index) => {
      const definition = key.startsWith("major:")
        ? MAJOR_INDICES.find((item) => item.id === key.slice(6))
        : null;
      const entry =
        definition && timeframe === "intraday"
          ? tileSeries(definition, currentTiles[definition.id])
          : currentSeries[key];
      if (!entry || entry.points.length === 0 || entry.source === "unavailable") return [];
      return [
        {
          key,
          label: entry.label,
          color: categoricalColor(
            theme,
            definition?.paletteIdx ?? (9 + index) % 12,
          ),
          points: buildOverlayPoints(
            entry.points.map((point) => ({
              time: point.timestamp,
              value: point.value,
              open: point.open,
              high: point.high,
              low: point.low,
              close: point.close,
              volume: point.volume,
              label: point.label,
              ...(point.forming ? { forming: true } : {}),
            })),
          ),
        } satisfies OverlaySeries,
      ];
    });
  }, [timeframe, currentSeries, theme, currentTiles, visibleKeys]);

  const activeSectorCode = activeKey.startsWith("sector:")
    ? activeKey.split(":")[2]
    : null;
  const activeSector = activeSectorCode
    ? (currentSectors.rows.find((row) => row.code === activeSectorCode) ?? null)
    : null;
  // Retain U9 absence + reason + CTA unless the server proves today's prefix.
  const intradayTile = timeframe === "intraday" && activeMajor ? currentTiles[activeMajor.id] : undefined;
  const intradayCurrent = timeframe === "intraday"
    && intradayTile?.snap?.chartCurrent === true && !intradayTile.requestError;
  const intradayEmpty = timeframe === "intraday" && activeMajor != null
    && tileSeries(activeMajor, intradayTile).points.length === 0;
  const intradayEmptyReason = intradayTile?.requestError ?? intradayTile?.snap?.chartError ?? intradayTile?.snap?.chartStaleReason;
  const chartSeries = useMemo(
    () => visibleIndexChartSeries(overlaySeries, intradayEmpty),
    [overlaySeries, intradayEmpty],
  );

  const chartSource: DataState =
    chartSeries.length === 0
      ? "unavailable"
      : visibleKeys.some((key) => {
            const definition = key.startsWith("major:")
              ? MAJOR_INDICES.find((item) => item.id === key.slice(6))
              : null;
            return definition && timeframe === "intraday"
              ? tileChartSource(currentTiles[definition.id]) !== "stored"
              : currentSeries[key]?.source !== "stored";
          })
        ? "stale"
        : "stored";

  const activeEntry = intradayEmpty ? undefined :
    activeMajor && timeframe === "intraday"
      ? tileSeries(activeMajor, currentTiles[activeMajor.id])
      : currentSeries[activeKey];
  const activeMarket = activeMajor?.region === "overseas" ? "us" : "kr";
  const activePrice = activeMajor
    ? (currentTiles[activeMajor.id]?.snap?.price ?? null)
    : (activeSector?.price ?? activeEntry?.points.at(-1)?.value ?? null);
  const activeChange = activeMajor
    ? (currentTiles[activeMajor.id]?.snap?.change ?? null)
    : (activeSector?.change ?? null);
  const activeChangePct = activeMajor
    ? (currentTiles[activeMajor.id]?.snap?.changePct ?? null)
    : (activeSector?.changePct ?? null);
  const ranges = indexRanges(timeframe);
  const effectiveRange = ranges.includes(rangePreset) ? rangePreset : "ALL";
  const activePoints = activeEntry?.points ?? [];
  const rangeCount = indexRangeCount(activePoints.map(point => point.timestamp), effectiveRange);
  const activeFirst = rangeCount ? activePoints[activePoints.length - rangeCount] : undefined;
  const activeLast = activeEntry?.points.at(-1);
  const primary = activeKey ? chartSeries.find(series => series.key === activeKey) : chartSeries[0];
  const indicatorRows = primary ? toChartRows(primary.points, normalize) : [];
  const effectiveIndicators = effectiveIndexIndicators(indicators, indicatorRows.length);
  const activeRangeReturn =
    activeFirst && activeLast && activeFirst.value !== 0
      ? (activeLast.value / activeFirst.value - 1) * 100
      : null;

  const selectIndexKey = useCallback(
    (key: string) => {
      setActiveKey(key);
      if (!key.startsWith("major:")) return;
      const definition = MAJOR_INDICES.find((item) => item.id === key.slice(6));
      const hasIntraday = definition
        ? tileSeries(definition, currentTiles[definition.id]).points.length > 0
        : false;
      const nextTimeframe = resolveIndexSelectionTimeframe(definition?.region, timeframe, hasIntraday);
      if (nextTimeframe !== timeframe) setTimeframe(nextTimeframe);
    },
    [currentTiles, timeframe],
  );

  const toggleOverlay = (key: string, label?: string) => {
    if (label && key.startsWith("sector:")) {
      setSeriesView((previous) => ({
        ...previous,
        [key]: previous[key] ?? {
          label,
          region: "domestic",
          points: [],
          source: "live",
        },
      }));
    }
    setSelectedKeys((previous) => {
      const next = new Set(previous);
      if (next.has(key)) next.delete(key);
      // 활성 계열은 선택 집합 밖이어도 항상 포함되므로 선택 9 + 활성 1로 제한한다.
      else if (next.size < 9) next.add(key);
      return next;
    });
  };

  const toggleIndicator = (key: keyof typeof indicators) => {
    setIndicators((previous) => ({ ...previous, [key]: !previous[key] }));
  };

  /* ── 상단바 상태 칩 — 실패를 정적 숫자로 채우지 않고 unavailable로 고지 ── */

  const status =
    syncAt === null || receivedTiles === 0 ? (
      <span className="ds-badge ds-badge--muted">
        <span className="ds-dot ds-dot--idle" />
        {syncAt === null ? "불러오는 중" : "조회 실패"}
      </span>
    ) : (
      <span className="ds-badge ds-badge--muted">
        <span
          className={`ds-dot ${receivedTiles === MAJOR_INDICES.length ? "ds-dot--live" : "ds-dot--warn"}`}
        />
        {receivedTiles === MAJOR_INDICES.length
          ? `최근 조회 · ${fmtTime(syncAt)}`
          : `시세 ${receivedTiles}/${MAJOR_INDICES.length} · ${fmtTime(syncAt)}`}
      </span>
    );

  const activeGroup =
    SECTOR_GROUPS.find((g) => g.id === sectorTab) ?? SECTOR_GROUPS[0];

  // 실데이터의 output2 업종 행에는 상승/하락 종목수 필드가 없다(output1 요약에만
  // 있음) — 값이 실제로 있을 때(목업 등)만 열을 그린다.
  const hasIssueCounts = currentSectors.rows.some((row) => row.issuesUp !== null);

  return (
    <BoardShell
      title="시장 지수"
      subtitle="국내 / 해외"
      active="/markets/indices"
      theme={theme}
      onToggleTheme={toggleTheme}
      status={status}
    >
      {/* 미장 타일은 자체 data-market 스코프에서 상승 초록/하락 빨강을 사용한다. */}
      <div className="ds-grid-3 indices-tiles">
        {MAJOR_INDICES.map((def) => {
          const tile = currentTiles[def.id] ?? { snap: null, source: "unavailable" as const };
          const color = categoricalColor(theme, def.paletteIdx);
          const key = `major:${def.id}`;
          const active = key === activeKey;
          const snap = tile.snap;
          const spark = snap?.spark ?? [];
          const sparkMin = Math.min(...spark);
          const sparkMax = Math.max(...spark);
          const sparkSpan = sparkMax - sparkMin || 1;
          return (
            <button
              key={def.id}
              data-market={def.region === "overseas" ? "us" : "kr"}
              onClick={() => selectIndexKey(key)}
              aria-pressed={active}
              className="ds-card ds-card--link indices-tile"
              style={{
                font: "inherit",
                textAlign: "left",
                cursor: "pointer",
                width: "100%",
                borderColor: active ? "var(--ds-primary)" : undefined,
                boxShadow: active ? "var(--ds-elev-1)" : undefined,
              }}
            >
              <div
                className="ds-row"
                style={{ justifyContent: "space-between", marginBottom: 4 }}
              >
                <span className="ds-row" style={{ gap: 6 }}>
                  {/* 계열 색 스와치 — 아래 비교 차트 범례와 같은 색 */}
                  <span
                    style={{
                      width: 8,
                      height: 8,
                      borderRadius: 2,
                      background: color,
                      flex: "none",
                    }}
                  />
                  <span className="ds-prose-title">{def.label}</span>
                  <span
                    className="ds-data-sm"
                    style={{ color: "var(--ds-ink-muted)" }}
                  >
                    {def.subtitle}
                  </span>
                </span>
                <span className="ds-badge ds-badge--muted">
                  {def.region === "domestic" ? "국내" : "미국"}
                  {tile.source === "stale"
                    ? " · 지연"
                    : tile.source === "unavailable"
                      ? " · 미수신"
                      : tile.source === "observed" ? " · 조회 시세" : ""}
                </span>
              </div>
              <div className="indices-tile-dates">
              {snap?.dataAsOf ? (
                <div className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
                  {snap.dataAsOf.includes("T")
                    ? `시세 수신 ${snap.dataAsOf}`
                    : `시세 기준일 ${fmtDate(snap.dataAsOf)}${snap.quoteSource === "observed" ? " · 마지막 제공값" : ""}`}
                </div>
              ) : null}
              {snap?.sparkDailyAsOf && <div className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>최근 일봉 · {fmtDate(snap.sparkDailyAsOf)}까지</div>}
              {snap?.chartDataAsOf && snap.chartDataAsOf !== snap.dataAsOf && <div className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>차트 기준일 {fmtDate(snap.chartDataAsOf)}</div>}
              </div>
              <div className="ds-stat">
                <span className="ds-stat-value">
                  {snap ? fmtIndex(snap.price) : "—"}
                </span>
                {snap ? (
                  <span
                    className={`ds-data-md ${snap.change === null ? "" : deskDirClass(snap.change)}`}
                  >
                    {fmtSignedIndex(snap.change)} ({fmtPct(snap.changePct)})
                  </span>
                ) : null}
              </div>
              {snap && (snap.change === null || snap.changePct === null) && (
                <p className="ds-caption">등락 정보가 일부 제공되지 않았습니다.</p>
              )}
              {spark.length >= 2 ? (
                <svg
                  viewBox="0 0 100 32"
                  preserveAspectRatio="none"
                  style={{
                    width: "100%",
                    height: 36,
                    display: "block",
                    marginTop: 6,
                  }}
                >
                  <polyline
                    points={spark
                      .map(
                        (v, i) =>
                          `${(i / (spark.length - 1)) * 100},${30 - ((v - sparkMin) / sparkSpan) * 28}`,
                      )
                      .join(" ")}
                    fill="none"
                    stroke={color}
                    strokeWidth="1.5"
                    vectorEffect="non-scaling-stroke"
                  />
                </svg>
              ) : <div className="indices-spark-empty ds-data-sm">{spark.length === 1 ? "차트 1개 지점" : `차트 ${indexDataNotice(tile.requestError ?? snap?.chartError, true, !snap && !tile.requestError)}`}</div>}
            </button>
          );
        })}
      </div>

      <div
        className={`ds-card ds-card--flush ds-indices-chart-shell ${isExpanded ? "is-expanded" : ""}`}
      >
        <div
          className="ds-card-head"
          data-market={activeMarket}
          style={{ padding: "var(--ds-space-sm)", flexWrap: "wrap", gap: 8 }}
        >
          <div className="ds-row indices-heading" style={{ minWidth: 220 }}>
            <strong className="ds-prose-title">
              {activeEntry?.label ??
                activeMajor?.label ??
                activeSector?.name ??
                "지수 워크벤치"}
            </strong>
            <span className={`ds-data-md ${activeChange === null ? "" : deskDirClass(activeChange)}`}>
              {activePrice !== null ? fmtIndex(activePrice) : "—"}
              {activeChange !== null
                ? ` · ${fmtSignedIndex(activeChange)} (${fmtPct(activeChangePct)})`
                : ""}
            </span>
            <span className="ds-badge ds-badge--muted">
              {intradayEmpty ? "당일 데이터 없음" : intradayCurrent ? "당일 데이터" : chartSource === "stored"
                ? "기준일 시세"
                : chartSource === "stale"
                  ? "지연 데이터"
                  : "데이터 미수신"}
            </span>
          </div>
          <div className="ds-row ds-indices-toolbar" style={{ marginLeft: "auto" }}>
            <div
              className="ds-row ds-indices-primary-tools"
              style={{ flexWrap: "wrap" }}
            >
              <button
                className="ds-icon-btn"
                onClick={() => setRightPanelVisible((value) => !value)}
                title="지수·업종 목록"
              >
                {rightPanelVisible ? (
                  <Eye className="ds-icon ds-icon--sm" />
                ) : (
                  <EyeOff className="ds-icon ds-icon--sm" />
                )}
              </button>
              {TIMEFRAMES.map((option) => (
                <button
                  key={option.value}
                  onClick={() => setTimeframe(option.value)}
                  className={`ds-btn ds-btn--sm ${timeframe === option.value ? "ds-btn--primary" : "ds-btn--utility"}`}
                >
                  {option.label}
                </button>
              ))}
              <button
                className={`ds-icon-btn ${chartType === "candles" ? "ds-icon-btn--active" : ""}`}
                onClick={() => setChartType("candles")}
                title="캔들"
              >
                <CandlestickChart className="ds-icon ds-icon--sm" />
              </button>
              <button
                className={`ds-icon-btn ${chartType === "line" ? "ds-icon-btn--active" : ""}`}
                onClick={() => setChartType("line")}
                title="라인"
              >
                <LineChart className="ds-icon ds-icon--sm" />
              </button>
              <button
                className={`ds-btn ds-btn--sm ${normalize ? "ds-btn--primary" : "ds-btn--utility"}`}
                onClick={() => setNormalize((value) => !value)}
              >
                추세 비교 %
              </button>
              <button
                className="ds-btn ds-btn--sm ds-btn--utility"
                onClick={() => setIsExpanded((value) => !value)}
              >
                {isExpanded ? "축소" : "확대"}
              </button>
            </div>
            <button
              className={`ds-btn ds-btn--sm ${mobileToolsOpen ? "ds-btn--primary" : "ds-btn--utility"} ds-indices-tools-toggle`}
              type="button"
              aria-expanded={mobileToolsOpen}
              aria-controls="indices-secondary-tools"
              onClick={() => setMobileToolsOpen((value) => !value)}
            >
              도구
            </button>
          </div>
        </div>

        <div
          id="indices-secondary-tools"
          className={`ds-row ds-indices-secondary-tools ${mobileToolsOpen ? "is-open" : ""}`}
          style={{
            padding: "0 var(--ds-space-sm) var(--ds-space-sm)",
            flexWrap: "wrap",
            alignItems: "flex-start",
          }}
        >
          <div className="ds-row" style={{ flexWrap: "wrap", flex: 1 }}>
            {(
              [
                ["ma20", "이동평균 20"],
                ["ma50", "이동평균 50"],
                ["ma100", "이동평균 100"],
                ["ma200", "이동평균 200"],
                ["volume", "거래량"],
              ] as const
            ).map(([key, label]) => (
              <button
                key={key}
                onClick={() => toggleIndicator(key)}
                aria-pressed={effectiveIndicators[key]}
                className={`ds-btn ds-btn--sm ${effectiveIndicators[key] ? "ds-btn--primary" : "ds-btn--utility"}`}
              >
                {effectiveIndicators[key] && <Check className="ds-icon ds-icon--sm" />}
                {label}{key !== "volume" && indicators[key] && !effectiveIndicators[key] ? " · 자료 부족" : ""}
              </button>
            ))}
          </div>
          <div className="ds-row">
            <button
              className={`ds-icon-btn ${tool === "cursor" ? "ds-icon-btn--active" : ""}`}
              onClick={() => setTool("cursor")}
              title="커서"
            >
              <MousePointer2 className="ds-icon ds-icon--sm" />
            </button>
            <button
              className={`ds-icon-btn ${tool === "horizontal-line" ? "ds-icon-btn--active" : ""}`}
              onClick={() => setTool("horizontal-line")}
              title="수평선"
            >
              <Minus className="ds-icon ds-icon--sm" />
            </button>
            <button
              className="ds-icon-btn"
              onClick={() => { setRangePreset("ALL"); setResetViewToken((value) => value + 1); }}
              title="화면 맞춤"
            >
              <RotateCcw className="ds-icon ds-icon--sm" />
            </button>
            <button
              className="ds-icon-btn"
              onClick={() => setClearDrawingsToken((value) => value + 1)}
              disabled={drawingCount === 0}
              title="수평선 삭제"
            >
              <Trash2 className="ds-icon ds-icon--sm" />
            </button>
          </div>
        </div>

        <div
          className={`ds-indices-workbench-grid ${rightPanelVisible ? "has-panel" : ""}`}
          style={{
            minHeight: 0,
          }}
        >
          <div className="indices-chart-column" style={{ minWidth: 0 }}>
            <div className="ds-row" style={{ alignItems: "center", gap: 8, padding: 8, flexWrap: "wrap" }}>
              <div role="status" data-testid="indices-data-state" className="ds-data-sm" style={{ minWidth: 0 }}>
                {intradayEmpty ? chartSeries.length ? `${activeMajor?.label} · ${indexDataNotice(intradayEmptyReason, true)}` : "" :
                  intradayCurrent ? `${fmtDate(intradayTile?.snap?.chartDataAsOf)} · 당일 · 한투` :
                  activeEntry?.points.length ? `${fmtDate(marketDate(activeEntry.points.at(-1)!.timestamp, timeframe === "intraday" ? (activeMarket === "us" ? "America/New_York" : "Asia/Seoul") : "UTC"))} · 마지막 조회 · ${activeMarket === "us" ? "LS" : "한투"}` : ""}
                {timeframe !== "intraday" && activeEntry?.points.some(point => point.forming)
                  ? " · 진행 중인 기간 봉은 확정 전 값(윤곽만 표시)입니다" : ""}
                {intradayEmpty
                  ? `${intradayTile?.snap?.chartDataAsOf ? ` · 기준일 ${fmtDate(intradayTile.snap.chartDataAsOf)}` : ""}`
                  : activeEntry?.reason ? ` · ${indexDataNotice(activeEntry.reason, false)}` : ""}
              </div>
            </div>
            <div className="indices-plot">
            {chartSeries.length === 0 ? (
              <div role="status" className="ds-empty indices-chart-empty">
                {indexDataNotice(intradayEmptyReason ?? activeEntry?.reason, timeframe === "intraday",
                  timeframe === "intraday" && activeMajor
                    ? !intradayTile?.snap && !intradayTile?.requestError
                    : !activeEntry)}
              </div>
            ) : <IndicesWorkbenchChart
              series={chartSeries}
              primaryKey={activeKey}
              market={activeMarket}
              theme={theme}
              chartType={chartType}
              indicators={effectiveIndicators}
              tool={tool}
              rangePreset={effectiveRange}
              normalize={normalize}
              showDate={timeframe !== "intraday"}
              clearDrawingsToken={clearDrawingsToken}
              resetViewToken={resetViewToken}
              renderHeight={isExpanded ? 650 : 520}
              onToolChange={setTool}
              onDrawingsChange={setDrawingCount}
              onNeedOlder={handleNeedOlder}
            />}
            </div>
            <div className="indices-range-bar">
              <div className="indices-ranges">
              {ranges.map((item) => (
                <button
                  key={item}
                  onClick={() => setRangePreset(item)}
                  className={`ds-btn ds-btn--sm ${effectiveRange === item ? "ds-btn--primary" : "ds-btn--utility"}`}
                >
                  {indexRangeLabels[item]}
                </button>
              ))}
              </div>
              <span className="ds-data-sm indices-chart-summary">
                {activeRangeReturn !== null ? `구간 등락 ${fmtPct(activeRangeReturn)} · ` : ""}
                비교 선택 {selectedKeys.size} · 표시 {chartSeries.length}
              </span>
            </div>
          </div>

          {rightPanelVisible && (
            <aside
              className="ds-indices-side-panel"
              style={{
                minWidth: 0,
              }}
            >
              <div className="ds-row" style={{ padding: 8 }}>
                <Search className="ds-icon ds-icon--sm" />
                <input
                  className="ds-input"
                  value={query}
                  onChange={(event) => setQuery(event.target.value)}
                  placeholder="지수·업종 검색"
                  style={{ flex: 1 }}
                />
              </div>
              <div
                className="ds-table-scroll"
                style={{ maxHeight: isExpanded ? 650 : 520 }}
              >
                {MAJOR_INDICES.filter((definition) =>
                  `${definition.label} ${definition.code}`
                    .toLowerCase()
                    .includes(query.trim().toLowerCase()),
                ).map((definition) => {
                  const key = `major:${definition.id}`;
                  const tile = currentTiles[definition.id] ?? { snap: null, source: "unavailable" as const };
                  return (
                    <div
                      key={key}
                      data-market={
                        definition.region === "overseas" ? "us" : "kr"
                      }
                      role="button"
                      tabIndex={0}
                      className="ds-row"
                      onClick={() => selectIndexKey(key)}
                      onKeyDown={(event) => {
                        if (event.key === "Enter" || event.key === " ")
                          selectIndexKey(key);
                      }}
                      style={{
                        width: "100%",
                        padding: "8px 10px",
                        border: 0,
                        borderLeft:
                          activeKey === key
                            ? "2px solid var(--ds-primary)"
                            : "2px solid transparent",
                        background:
                          activeKey === key
                            ? "var(--ds-primary-soft)"
                            : "transparent",
                        color: "inherit",
                        font: "inherit",
                        cursor: "pointer",
                        textAlign: "left",
                      }}
                    >
                      <button
                        type="button"
                        aria-label={`${definition.label} 비교선 ${selectedKeys.has(key) ? "제거" : "추가"}`}
                        onClick={(event) => {
                          event.stopPropagation();
                          toggleOverlay(key);
                        }}
                        className="ds-icon-btn"
                        style={{ width: 24, height: 24 }}
                      >
                        {selectedKeys.has(key) ? (
                          <Check className="ds-icon ds-icon--sm" />
                        ) : (
                          <Plus className="ds-icon ds-icon--sm" />
                        )}
                      </button>
                      <span style={{ flex: 1, fontWeight: 650 }}>
                        {definition.label}
                        <span
                          className="ds-data-sm"
                          style={{
                            display: "block",
                            color: "var(--ds-ink-muted)",
                          }}
                        >
                          {definition.region === "domestic" ? "국내" : "미국"}
                        </span>
                      </span>
                      <span
                        className={`ds-data-md ds-t-right ${tile.snap?.change == null ? "" : deskDirClass(tile.snap.change)}`}
                      >
                        {tile.snap ? fmtIndex(tile.snap.price) : "—"}
                        <span style={{ display: "block" }}>
                          {tile.snap
                            ? tile.snap.changePct === null
                              ? "등락률 미제공"
                              : fmtPct(tile.snap.changePct)
                            : "미수신"}
                        </span>
                      </span>
                    </div>
                  );
                })}
                {currentSectors.rows
                  .filter((row) =>
                    `${row.name} ${row.code}`
                      .toLowerCase()
                      .includes(query.trim().toLowerCase()),
                  )
                  .map((row) => {
                    const key = `sector:${sectorTab}:${row.code}`;
                    return (
                      <div
                        key={key}
                        role="button"
                        tabIndex={0}
                        className="ds-row"
                        onClick={() => setActiveKey(key)}
                        onKeyDown={(event) => {
                          if (event.key === "Enter" || event.key === " ")
                            setActiveKey(key);
                        }}
                        style={{
                          width: "100%",
                          padding: "8px 10px",
                          border: 0,
                          borderLeft:
                            activeKey === key
                              ? "2px solid var(--ds-primary)"
                              : "2px solid transparent",
                          background:
                            activeKey === key
                              ? "var(--ds-primary-soft)"
                              : "transparent",
                          color: "inherit",
                          font: "inherit",
                          cursor: "pointer",
                          textAlign: "left",
                        }}
                      >
                        <button
                          type="button"
                          aria-label={`${row.name} 비교선 ${selectedKeys.has(key) ? "제거" : "추가"}`}
                          onClick={(event) => {
                            event.stopPropagation();
                            toggleOverlay(key, row.name);
                          }}
                          className="ds-icon-btn"
                          style={{ width: 24, height: 24 }}
                        >
                          {selectedKeys.has(key) ? (
                            <Check className="ds-icon ds-icon--sm" />
                          ) : (
                            <Plus className="ds-icon ds-icon--sm" />
                          )}
                        </button>
                        <span style={{ flex: 1, fontWeight: 650 }}>
                          {row.name}
                          <span
                            className="ds-data-sm"
                            style={{
                              display: "block",
                              color: "var(--ds-ink-muted)",
                            }}
                          >
                            {activeGroup.label} · {row.code}
                          </span>
                        </span>
                        <span
                          className={`ds-data-md ds-t-right ${deskDirClass(row.changePct ?? 0)}`}
                        >
                          {fmtIndex(row.price)}
                          <span style={{ display: "block" }}>
                            {row.changePct === null
                              ? "—"
                              : fmtPct(row.changePct)}
                          </span>
                        </span>
                      </div>
                    );
                  })}
              </div>
            </aside>
          )}
        </div>
      </div>

      {/* 실등록 IJ_ store 검증 전에는 catalog만 확인하고 가격 행을 만들지 않는다. */}
        <section
          className="ds-card ds-card--flush"
          style={{ display: "flex", flexDirection: "column" }}
        >
          <div
            className="ds-card-head"
            style={{
              padding: "var(--ds-space-xs) var(--ds-space-md)",
              flexWrap: "wrap",
            }}
          >
            <div className="ds-row">
              <span className="ds-data-lg" style={{ fontWeight: 600 }}>
                업종 시세
              </span>
              <span className="ds-badge ds-badge--muted">
                {currentSectors.detailPriceStatus === "unimplemented"
                  ? "시세 없음"
                  : currentSectors.source === "live"
                    ? `최근 조회${currentSectors.at !== null ? ` · ${fmtTime(currentSectors.at)}` : ""}`
                  : currentSectors.source === "stale"
                    ? "지연 데이터"
                    : "데이터 미수신"}
              </span>
              <span
                className="ds-data-sm"
                style={{ color: "var(--ds-ink-muted)" }}
              >
                60초 갱신
              </span>
            </div>
            <div className="ds-row" style={{ flexWrap: "wrap" }}>
              {SECTOR_GROUPS.map((g) => (
                <button
                  key={g.id}
                  onClick={() => setSectorTab(g.id)}
                  className={`ds-btn ds-btn--sm ${sectorTab === g.id ? "ds-btn--primary" : "ds-btn--utility"}`}
                >
                  {g.label}
                </button>
              ))}
            </div>
          </div>
          {currentSectors.rows.length === 0 ? (
            <p className="ds-caption" role="status" style={{ padding: "12px 16px" }}>
              {currentSectors.detailPriceStatus === "unimplemented" ? "상세 업종 시세 없음" : "업종 시세 조회 실패"}
            </p>
          ) : <DeskResizable storageKey="preview-indices-sectors" initial={400} min={220}>
          <div className="ds-table-scroll" style={{ height: "100%" }}>
            <table className="ds-table">
              <thead>
                <tr>
                  <th>업종명</th>
                  <th className="ds-t-right">현재가</th>
                  <th className="ds-t-right">전일대비</th>
                  <th className="ds-t-right">등락률</th>
                  <th className="ds-t-right">거래량</th>
                  {hasIssueCounts && (
                    <th className="ds-t-right">상승/보합/하락</th>
                  )}
                </tr>
              </thead>
              <tbody>
                {currentSectors.rows.map((row) => (
                  <tr key={row.code}>
                    <td>
                      <span style={{ fontWeight: 600 }}>{row.name}</span>
                      <span
                        className="ds-data-sm"
                        style={{ color: "var(--ds-ink-muted)", marginLeft: 6 }}
                      >
                        {activeGroup.label} · {row.code}
                      </span>
                    </td>
                    <td className="ds-t-right">{fmtIndex(row.price)}</td>
                    <td
                      className={`ds-t-right ${deskDirClass(row.change ?? 0)}`}
                    >
                      {row.change !== null ? fmtSignedIndex(row.change) : "—"}
                    </td>
                    <td
                      className={`ds-t-right ${deskDirClass(row.changePct ?? 0)}`}
                      style={{ fontWeight: 600 }}
                    >
                      {row.changePct !== null ? fmtPct(row.changePct) : "—"}
                    </td>
                    <td className="ds-t-right">
                      {row.volume !== null ? fmtCount(row.volume) : "—"}
                    </td>
                    {hasIssueCounts && (
                      <td
                        className="ds-t-right ds-data-sm"
                        style={{ color: "var(--ds-ink-muted)" }}
                      >
                        <span className="ds-up ds-direction-info">{row.issuesUp ?? "—"}</span>
                        {" / "}
                        {row.issuesFlat ?? "—"}
                        {" / "}
                        <span className="ds-down ds-direction-info">{row.issuesDown ?? "—"}</span>
                      </td>
                    )}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          </DeskResizable>}
        </section>
    </BoardShell>
  );
}

export default IndicesWorkbenchPage;
