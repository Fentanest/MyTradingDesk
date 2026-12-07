/**
 * 재무제표 라이브 매핑 — context-service financials 패널 → DeskFinancials.
 *
 * **국장/미장 공용 1개** 매퍼다: 소스는 국장=DART(fnlttSinglAcntAll),
 * 미장=us_finance(yfinance)로 다르지만 context-service 가 같은 제네릭
 * 스키마(statement_groups + statement_history_groups + statement_format)로
 * 내보내므로 시장 분기는 `market` 파라미터 하나뿐이다.
 *
 * 실측 스키마(2026-08 기준, GET /api/context/{kr|us}/{ticker}/financials):
 *  - statement_history_groups: (income|balance|cashflow)_(annual|semiannual|
 *    quarterly) = statement 시계열, (profitability|growth|stability)_* = 비율
 *    시계열. 월별 시계열은 없다 → `월` 축은 빈 periods 로 두고 패널이 버튼을
 *    숨긴다.
 *  - KR statement_groups metric 은 {label, value:"N KRW (prev: M, detail: D)"}
 *    문자열이고, US 는 current_value/previous_value 숫자 문자열이다.
 *  - **포괄손익계산서는 어느 시장 소스에도 없다** — 지어내지 않고 빈 표로
 *    두면 패널이 "소스 미제공" 빈 상태를 보여 준다.
 *  - byPeriod 표는 **전체 시계열을 컬럼으로** 싣는다(연=5개년/반기/분기,
 *    최신이 왼쪽). 종전에는 시계열의 마지막 2개만 당기/전기로 잘라 썼다.
 *  - US 는 재무상태표/현금흐름표의 **시계열이 없다**(스냅샷만) → 해당 표만
 *    당기/전기 2컬럼 스냅샷으로 채우고 partialNote 에 명시한다. 자본변동표는
 *    US 소스에 없고, KR 자본변동표도 스냅샷(당기/전기)뿐이다.
 */

import type { ContextPanelMeta } from "@/lib/api/context";
import { loadContextPanel } from "./context-panel";
import type {
  DeskFinancialPeriod,
  DeskFinancialSeries,
  DeskFinancials,
  DeskRatioPeriodicity,
  DeskRatioSeries,
  DeskRatioSeriesGroup,
  DeskStatementKind,
  DeskStatementTable,
} from "../types";
import type { DeskDomainPatch } from "./types";
import { collectFinancialSourceBadges } from "../DeskFinancialSourceBadges";

type HistoryGroup = NonNullable<ContextPanelMeta["statement_history_groups"]>[number];
type HistoryRow = HistoryGroup["series"][number];
type StatementGroup = NonNullable<ContextPanelMeta["statement_groups"]>[number];
type StatementMetric = StatementGroup["metrics"][number];

const GRANULARITIES = ["annual", "semiannual", "quarterly"] as const;
type Granularity = (typeof GRANULARITIES)[number];

const PERIODICITY: Record<Granularity, DeskRatioPeriodicity> = {
  annual: "년",
  semiannual: "반기",
  quarterly: "분기",
};
const STATEMENT_PERIOD: Record<Granularity, DeskFinancialPeriod> = {
  annual: "연",
  semiannual: "반기",
  quarterly: "분기",
};

const RATIO_META: Record<string, { title: DeskRatioSeriesGroup["title"]; zeroLine: boolean }> = {
  profitability: { title: "수익성", zeroLine: false },
  growth: { title: "성장성", zeroLine: true },
  stability: { title: "안정성", zeroLine: false },
};

/* ── 값 파서 ───────────────────────────────────────────────────────────── */

function toNumber(value: unknown): number | null {
  if (typeof value === "number") return Number.isFinite(value) ? value : null;
  if (typeof value === "string") {
    const trimmed = value.trim();
    if (!trimmed || trimmed === "-" || trimmed === "None") return null;
    const parsed = Number(trimmed.replaceAll(",", ""));
    return Number.isFinite(parsed) ? parsed : null;
  }
  return null;
}

/** KR DART 스냅샷 값 문자열: "633339604000000 KRW (prev: 566942110000000, detail: -)". */
function parseKrSnapshotValue(value: string | undefined): {
  current: number | null;
  previous: number | null;
  detail: string | null;
} {
  const match = /^(-?[\d.]+)\s*\w*\s*\(prev:\s*(-?[\d.]+|None)\s*,\s*detail:\s*(.*)\)\s*$/.exec(
    `${value ?? ""}`.trim(),
  );
  if (!match) return { current: toNumber(value), previous: null, detail: null };
  const detail = match[3].trim();
  return {
    current: toNumber(match[1]),
    previous: match[2] === "None" ? null : toNumber(match[2]),
    detail: detail === "-" ? null : detail,
  };
}

/** 스냅샷 metric → 당기/전기 숫자(원·달러 원단위) + 표시 라벨. */
function snapshotMetric(metric: StatementMetric): {
  label: string;
  current: number | null;
  previous: number | null;
} {
  // US: current_value/previous_value 필드가 실린다. KR: value 문자열뿐이다.
  const direct = toNumber(metric.current_value);
  if (direct != null || toNumber(metric.previous_value) != null) {
    return { label: metric.label, current: direct, previous: toNumber(metric.previous_value) };
  }
  const parsed = parseKrSnapshotValue(metric.value);
  // KR 자본변동표는 모든 행이 "자본총계" 라벨이고 detail 이 실제 계정이다
  // (예: "자본|지배기업 소유주지분|자본금" → "자본금").
  let label = metric.label;
  if (parsed.detail && !parsed.detail.includes("[member]")) {
    const segments = parsed.detail.split("|").map((s) => s.trim()).filter(Boolean);
    label = segments[segments.length - 1] || metric.label;
  }
  return { label, current: parsed.current, previous: parsed.previous };
}

/** 원단위 금액 → 백만 단위 표시 문자열(스냅샷 전용 — 시계열은 이미 백만 단위). */
function fmtRawToMillion(value: number | null): string {
  if (value == null) return "-";
  return Math.round(value / 1e6).toLocaleString("ko-KR");
}

/**
 * 스냅샷 셀 포맷 — 소스가 태깅한 value_format 존중. 주식수/주당 지표는
 * 표 공통 단위(백만USD)가 적용되지 않으므로 셀 안에 단위를 직접 쓴다.
 */
function fmtSnapshotCell(value: number | null, valueFormat: string | undefined): string {
  if (value == null) return "-";
  if (valueFormat === "shares") {
    return `${Math.round(value / 1e6).toLocaleString("ko-KR")} 백만주`;
  }
  if (valueFormat === "per_share") {
    return `${value.toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 })} /주`;
  }
  return fmtRawToMillion(value);
}

function fmtMillion(value: number | null | undefined): string {
  if (value == null) return "-";
  return Math.round(value).toLocaleString("ko-KR");
}

function rowUnit(row: HistoryRow): string {
  if (row.value_format === "percent") return "%";
  if (row.value_format === "multiple") return "배";
  return row.unit_label?.trim() || "";
}

/* ── 시계열 다듬기 ─────────────────────────────────────────────────────── */

/**
 * 축 공통 periods 에서 **모든 행이 null 인 선행 구간**만 잘라낸다(KR 연간
 * 2021 등). 남은 내부 null 은 값이 진짜 없는 것이므로 0 으로 메꾸지 않고
 * null 그대로 둔다 — DeskSeriesChart 가 결측 구간을 선 끊김으로 그린다.
 */
function trimStart(groups: HistoryGroup[]): number {
  let first = Number.MAX_SAFE_INTEGER;
  for (const group of groups) {
    for (const row of [...(group.rows ?? []), ...(group.series ?? [])]) {
      const idx = (row.values ?? []).findIndex((v) => v != null);
      if (idx >= 0) first = Math.min(first, idx);
    }
  }
  return first === Number.MAX_SAFE_INTEGER ? 0 : first;
}

/* ── 매퍼 본체 ─────────────────────────────────────────────────────────── */

function emptyAxis(): DeskRatioSeries[DeskRatioPeriodicity] {
  return { periods: [], groups: [] };
}

/** 절대치 그래프/5개년용 표시 단위 축소 — 백만원→조원, 백만USD→$B. */
function absoluteScale(unitLabel: string): { factor: number; unit: string } {
  if (unitLabel.includes("백만원")) return { factor: 1e-6, unit: "조원" };
  if (unitLabel.toUpperCase().includes("USD")) return { factor: 1e-3, unit: "$B" };
  return { factor: 1, unit: unitLabel };
}

/**
 * 조회는 `live/context-panel.ts` 의 공용 로더를 거친다 — 같은 financials 응답을
 * **기업정보 도메인(재무 요약)** 도 쓰기 때문이다. 프라미스 캐시가 두 도메인의
 * 호출을 하나로 합치므로 화면에 카드가 둘이어도 HTTP 는 1회다(규칙 7).
 */
export async function fetchContextFinancials(
  market: "kr" | "us",
  ticker: string,
  signal?: AbortSignal,
): Promise<DeskDomainPatch> {
  const panel = await loadContextPanel(market, ticker, "financials", signal);
  const meta = panel.meta;
  const history = meta?.statement_history_groups ?? panel.statement_history_groups ?? [];
  if (history.length === 0) {
    if (panel.status === "failed") throw new Error("재무 조회 실패");
  }

  if (history.some(group => group.status === "failed") && !history.some(group => group.granularity)) throw new Error("재무 조회 실패");

  const unitLabel = meta?.statement_format?.unit_label?.trim() || (market === "kr" ? "백만원" : "백만USD");
  const scale = absoluteScale(unitLabel);
  const notes: string[] = [];

  // granularity 별 그룹 색인.
  const byGran = new Map<Granularity, HistoryGroup[]>();
  for (const group of history) {
    const gran = GRANULARITIES.find((g) => g === group.granularity);
    if (!gran) continue;
    const list = byGran.get(gran) ?? [];
    list.push(group);
    byGran.set(gran, list);
  }

  const find = (gran: Granularity, prefix: string) =>
    (byGran.get(gran) ?? []).find((g) => g.id === `${prefix}_${gran}`);

  const ratioSeries: DeskRatioSeries = { "월": emptyAxis(), "분기": emptyAxis(), "반기": emptyAxis(), "년": emptyAxis() };
  const absoluteSeries: DeskRatioSeries = { "월": emptyAxis(), "분기": emptyAxis(), "반기": emptyAxis(), "년": emptyAxis() };
  const byPeriod = {} as DeskFinancials["byPeriod"];
  const granularities: DeskFinancialPeriod[] = [];
  let fiveYear: DeskFinancialSeries | null = null;

  // 스냅샷(statement_groups) — KR 자본변동표, US 재무상태/현금흐름 폴백용.
  // 시계열이 없는 제표라 당기/전기 2컬럼 표로 같은 계약을 쓴다.
  const snapshotGroups = meta?.statement_groups ?? [];
  const snapshot = (pattern: RegExp): DeskStatementTable => {
    const rows = snapshotGroups
      .filter((g) => pattern.test(g.statement))
      .flatMap((g) => g.metrics)
      .map((metric) => {
        const { label, current, previous } = snapshotMetric(metric);
        return {
          label,
          values: [
            fmtSnapshotCell(current, metric.value_format),
            fmtSnapshotCell(previous, metric.value_format),
          ],
        };
      });
    return { periods: rows.length > 0 ? ["당기", "전기"] : [], rows };
  };

  for (const gran of GRANULARITIES) {
    const groups = byGran.get(gran) ?? [];
    if (groups.length === 0) continue;
    const start = trimStart(groups);
    const slice = <T,>(arr: T[] | undefined) => (arr ?? []).slice(start);
    const income = find(gran, "income");
    const periods = slice(income?.periods ?? groups[0]?.periods ?? []);
    if (periods.length === 0) continue;

    const periodicity = PERIODICITY[gran];
    const statementPeriod = STATEMENT_PERIOD[gran];
    const sourceBadges = collectFinancialSourceBadges(groups);
    granularities.push(statementPeriod);

    // ── 비율 3그룹 (수익성/성장성/안정성) ─ 소스 category 그대로.
    const ratioGroups: DeskRatioSeriesGroup[] = [];
    for (const key of ["profitability", "growth", "stability"] as const) {
      const group = find(gran, key);
      if (!group) continue;
      const meta = RATIO_META[key];
      ratioGroups.push({
        title: meta.title,
        zeroLine: meta.zeroLine,
        series: (group.rows ?? group.series ?? []).map((row) => ({
          label: row.label,
          unit: rowUnit(row),
          values: slice(row.values),
          failedPeriods: group.failed_periods,
        })),
      });
    }
    ratioSeries[periodicity] = { periods, groups: ratioGroups };

    // ── 절대치(실적 추이) — income 하이라이트 3계열(매출/영업이익/순이익).
    // title 유니온 제약상 "수익성"을 쓰지만 패널 실적 추이 카드는 title 을
    // 표기하지 않는다(그래프 전용 그룹).
    if (income) {
      absoluteSeries[periodicity] = {
        periods,
        groups: [{
          title: "수익성",
          zeroLine: true,
          series: (income.series ?? []).map((row) => ({
            label: row.label,
            unit: scale.unit,
            failedPeriods: income.failed_periods,
            values: slice(row.values).map((v) => (v == null ? null : Number((v * scale.factor).toFixed(2)))),
          })),
        }],
      };
    }

    // ── 재무제표 표 — **전체 시계열을 컬럼으로**(최신이 왼쪽). 종전에는
    // 마지막 2개만 당기/전기로 잘라 분기를 눌러도 최근 분기 하나만 보였다.
    const historyTable = (group: HistoryGroup | undefined): DeskStatementTable => {
      const rows = group?.rows ?? group?.series ?? [];
      if (rows.length === 0) return { periods: [], rows: [] };
      // 그룹 자체 periods 우선 — 축 공통 periods 와 어긋나는 소스 방어.
      const own = slice(group?.periods);
      const tablePeriods = own.length > 0 ? own : periods;
      const reversed = [...tablePeriods].reverse();
      return {
        periods: reversed,
        rows: rows.map((row) => {
          const values = slice(row.values);
          return {
            label: row.label,
            // 소스는 과거→최신 순 — 최신이 왼쪽이 되게 뒤에서부터 읽는다.
            values: reversed.map((period, i) => values[tablePeriods.length - 1 - i] == null
              ? group?.failed_periods?.includes(period) ? "조회 실패" : "자료 없음"
              : fmtMillion(values[tablePeriods.length - 1 - i])),
          };
        }),
      };
    };

    const balance = find(gran, "balance");
    const cashflow = find(gran, "cashflow");
    const emptyTable: DeskStatementTable = { periods: [], rows: [] };
    const statements: Record<DeskStatementKind, DeskStatementTable> = {
      "손익계산서": historyTable(income),
      // 소스에 없는 재무제표는 빈 표 — 패널이 "소스 미제공"을 보여 준다.
      "포괄손익계산서": emptyTable,
      "재무상태표": balance ? historyTable(balance) : snapshot(/재무상태|Balance/i),
      "자본변동표": snapshot(/자본변동/),
      "현금흐름표": cashflow ? historyTable(cashflow) : snapshot(/현금흐름|Cash Flow/i),
    };
    byPeriod[statementPeriod] = {
      statements,
      ...(sourceBadges.length > 0 ? { sourceBadges } : {}),
    };

    // ── 5개년: 연간 income 하이라이트 시계열.
    if (gran === "annual" && income) {
      const fiveYearBadges = collectFinancialSourceBadges([income]);
      fiveYear = {
        years: periods,
        series: (income.series ?? []).map((row) => ({
          label: row.label,
          unit: scale.unit,
          failedPeriods: income.failed_periods,
          values: slice(row.values).map((v) => (v == null ? null : Number((v * scale.factor).toFixed(2)))),
        })),
        ...(fiveYearBadges.length > 0 ? { sourceBadges: fiveYearBadges } : {}),
      };
    }
  }

  if (granularities.length === 0 || !fiveYear) {
    if (history.length > 0 && granularities.length === 0) throw new Error("재무 조회 실패");
    fiveYear ??= { years: [], series: [] };
  }

  // byPeriod 는 Record 전체 키가 필요하다 — 소스에 없는 축은 연간으로 채운다
  // (현재 실측상 3축 전부 존재해 실행되지 않는 방어 경로).
  for (const p of ["연", "반기", "분기"] as DeskFinancialPeriod[]) {
    if (!byPeriod[p]) byPeriod[p] = byPeriod["연"] ?? byPeriod[granularities[0]] ?? { statements: { "손익계산서": { periods: [], rows: [] }, "포괄손익계산서": { periods: [], rows: [] }, "재무상태표": { periods: [], rows: [] }, "자본변동표": { periods: [], rows: [] }, "현금흐름표": { periods: [], rows: [] } } };
  }

  if (market === "us") {
    notes.push("재무상태·현금흐름 · 최근 분기");
  }
  if (panel.status && panel.status !== "ok") notes.push("재무 일부 미조회");
  if (panel.stale_reason) notes.push("마지막 조회 자료");

  const financials: Partial<DeskFinancials> = {
    ratioSeries,
    absoluteSeries,
    granularities,
    unitLabel,
    byPeriod,
    fiveYear,
  };
  return {
    overlay: { financials, financials5y: fiveYear },
    partialNote: notes.join(" · "),
  };
}
