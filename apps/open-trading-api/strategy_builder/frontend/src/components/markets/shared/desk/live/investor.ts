/**
 * 시장 전체 투자자 매매추이 — 시계열 스토어.
 *
 * 원천은 게이트웨이 `/api/markets/investor-time-trend` 하나다(한투 0403 KRX 축 1분
 * 기록, U20). LS 실시간 투자자(BMT/UBT/NBT)·t1602 는 제거됐고, NXT·통합 축은 한투
 * 공식에 없어 화면에 칸을 만들지 않는다(사용자 10/22 결정 4).
 *
 * ── 시장 문맥 격리 ─────────────────────────────────────────────────────
 * 스토어 키에 시장(kospi/kosdaq)을 넣는다. 문맥이 바뀌면 이전 키를 통째로 버려서
 * 다른 시장 값이 한 시계열에 섞이지 않게 한다.
 *
 * ── 거래일 격리 ────────────────────────────────────────────────────────
 * 라벨이 "HH:MM"뿐이라 날짜 축이 없다. 탭을 열어둔 채 자정을 넘기면 전일 라벨이
 * 오늘 곡선에 섞이므로, 버킷마다 거래일(KST YYYYMMDD)을 들고 있다가 날짜가 바뀌면
 * 통째로 버린다.
 *
 * ── 단위 ────────────────────────────────────────────────────────────────
 * 스토어는 **백만원**으로 보관하고, 억원 환산은 카드로 나갈 때 한 번만 한다.
 */

import type { InvestorTimeTrendRow } from "@/lib/api/market";
import { formatKstYmd } from "@/lib/markets/shared/desk-format";
import type { DeskFlow } from "../types";
import { registerWebSessionCache } from "@/lib/api/web-session";
import { nowTimeLabel } from "./types";

/** 라벨 상한 — 30초 2행 다운샘플 기준 하루치를 넉넉히 덮는다. */
const SERIES_MAX_LABELS = 600;

/* ── 스토어 ────────────────────────────────────────────────────────────── */

export type InvestorSeriesKey = `K:${"kospi" | "kosdaq"}`;

/** 카드에 실리는 주체 필드 — 게이트웨이 0403 응답의 이름. */
type InvestorField =
  | "individual"
  | "foreign_total"
  | "institution_total"
  | "securities"
  | "invest_trust"
  | "private_fund"
  | "bank"
  | "insurance"
  | "merchant_bank"
  | "pension_fund";

/** 카드 계약(types.ts marketInvestorIntradaySeries)의 그룹/라벨 — 기존 그대로. */
const SERIES_SPEC: {
  title: "주체" | "기관 세부";
  series: { label: string; field: InvestorField }[];
}[] = [
  {
    title: "주체",
    series: [
      { label: "개인", field: "individual" },
      { label: "외국인", field: "foreign_total" },
      { label: "기관계", field: "institution_total" },
    ],
  },
  {
    // 라벨은 같은 카드의 0403 스냅샷 바와 동일 명명(증권→금융투자).
    title: "기관 세부",
    series: [
      { label: "금융투자", field: "securities" },
      { label: "투신", field: "invest_trust" },
      { label: "사모펀드", field: "private_fund" },
      { label: "은행", field: "bank" },
      { label: "보험", field: "insurance" },
      { label: "종금", field: "merchant_bank" },
      { label: "기금", field: "pension_fund" },
    ],
  },
];

type InvestorPoint = {
  /** 원문 시각(HHMMSS). */
  time: string;
  /** 백만원 단위. 정보 없음은 null. */
  values: Partial<Record<InvestorField, number | null>>;
};

/** 한 문맥의 시계열 — 거래일(KST YYYYMMDD) + 라벨 맵. */
type InvestorBucket = {
  date: string;
  points: Map<string, InvestorPoint>;
};

/** 문맥(거래소:시장)별 버킷. 모듈 스코프. */
const seriesStore = new Map<InvestorSeriesKey, InvestorBucket>();
registerWebSessionCache(() => seriesStore.clear());

/**
 * 현재 KST 거래일(YYYYMMDD). 브라우저 로컬 타임존과 무관하게 서울 기준으로 끊는다
 * — 조회는 `day=today`(= KRX 당일)다.
 */
export function investorTradeDateKST(at: Date = new Date()): string {
  return formatKstYmd(at);
}

/**
 * 문맥 버킷을 가져온다. 거래일이 바뀌었으면 **통째로 버리고** 새로 만든다 —
 * 전일 라벨이 오늘 곡선에 남지 않게(자정을 넘긴 탭, 개장 전 백필 모두 해당).
 */
function bucketFor(key: InvestorSeriesKey, date: string): InvestorBucket {
  const bucket = seriesStore.get(key);
  if (bucket && bucket.date === date) return bucket;
  const fresh: InvestorBucket = {
    date,
    points: new Map<string, InvestorPoint>(),
  };
  seriesStore.set(key, fresh);
  return fresh;
}

/** 라벨 상한 초과분(가장 오래된 것부터) 정리. 라벨은 HH:MM 고정폭이라 문자열 비교로 충분. */
function trimBucket(bucket: Map<string, InvestorPoint>): void {
  if (bucket.size <= SERIES_MAX_LABELS) return;
  const labels = Array.from(bucket.keys()).sort();
  for (const label of labels.slice(0, bucket.size - SERIES_MAX_LABELS)) {
    bucket.delete(label);
  }
}

function finite(value: number | null | undefined): number | null {
  return typeof value === "number" && Number.isFinite(value) ? value : null;
}

/** 문맥이 바뀌면 통째로 버린다 — 다른 시장 값이 한 시계열에 섞이지 않게(규칙 12). */
export function resetInvestorSeries(key: InvestorSeriesKey): void {
  seriesStore.delete(key);
}

/** 게이트웨이 0403 기록 rows 로 시계열을 채운다(같은 라벨은 뒤 행이 이긴다). */
export function mergeInvestorBaseline(
  key: InvestorSeriesKey,
  rows: InvestorTimeTrendRow[],
): void {
  // 조회형은 `day=today` 로만 부른다(kr.ts) — 즉 rows 의 거래일은 KST 당일이다.
  const bucket = bucketFor(key, investorTradeDateKST());
  const points = bucket.points;
  for (const row of rows) {
    const label = row.label;
    if (!label) continue;
    const values: InvestorPoint["values"] = {};
    for (const group of SERIES_SPEC) {
      for (const spec of group.series) {
        values[spec.field] = finite(row.investors?.[spec.field]);
      }
    }
    // 30초 2행(같은 HH:MM)은 누적 계열이라 뒤 행이 그 분의 값이다 — 덮어쓰기.
    points.set(label, { time: row.time ?? "", values });
  }
  trimBucket(points);
}

/**
 * 카드 계약(`DeskFlow["marketInvestorIntradaySeries"]`)으로 빌드.
 * 스토어는 백만원, 카드는 억원 — 환산은 여기서 한 번만 한다.
 */
export function buildInvestorSeriesPatch(
  key: InvestorSeriesKey,
  note: string,
): DeskFlow["marketInvestorIntradaySeries"] | null {
  const bucket = seriesStore.get(key)?.points;
  if (!bucket || bucket.size === 0) return null;
  const labels = Array.from(bucket.keys()).sort();
  const eok = (value: number | null | undefined): number | null =>
    typeof value === "number" && Number.isFinite(value) ? Math.round(value / 100) : null;
  return {
    times: labels,
    groups: SERIES_SPEC.map((group) => ({
      title: group.title,
      series: group.series.map((spec) => ({
        label: spec.label,
        values: labels.map((label) => eok(bucket.get(label)?.values[spec.field])),
      })),
    })),
    unit: "억원",
    asOf: nowTimeLabel(),
    note,
  };
}
