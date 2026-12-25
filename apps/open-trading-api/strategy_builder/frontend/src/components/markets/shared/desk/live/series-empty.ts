/**
 * 빈 계열 / 얼어붙은 계열의 **공용 문형**. 국장·미장이 같은 말투로 말하기 위한
 * 순수 함수 모음이다(훅이 아니므로 규칙 14 와 무관하다).
 *
 * 왜 필요했나: 같은 사실을 시장마다 다른 문장으로 말하고 있었다 —
 * "차트 데이터가 없습니다"(us.ts), "이 구간에 봉이 없습니다"(us.ts),
 * "해당 구간에 체결된 3분봉이 없습니다"(DeskFeaturePanels),
 * "일봉 데이터가 없습니다"(kr.ts throw). 국장 고지를 새로 지어 넣으면 흩어짐이
 * 하나 더 늘 뿐이라, 문형을 여기 한 곳에 모은다.
 *
 * ── 문구가 주장할 수 있는 것의 한계 (데이터 날조 금지) ─────────────────────
 * 서버가 아는 사실은 "그 축·주기의 스토어 파일 상태 / 창 필터 전 행수 / 오늘 봉
 * LS 프로브 결과"뿐이다. 그것으로 **"이 종목은 NXT 에서 거래되지 않는다"** 는
 * 말할 수 없다 — 상장·거래 사실에 대한 진술이고, 실측상 nxt/D 스토어는
 * 2026-07-01 에 멈춘 갱신 결손 상태(비어 있지 않은 1,903개 중 1,295개가 같은
 * 날짜)라 "빈 파일 = 무체결" 추론도 성립하지 않는다. 그래서 화면은 서버가 만든
 * 문장을 **그대로** 옮기고, 여기서는 접두(축·단위)와 도움말만 붙인다.
 */

import { MARKET_SESSION_AXIS_LABELS } from "@/generated/frontend-shared/utils/market-sessions";

/** 세션 축 → 화면 라벨. `DeskChartPanel` 의 `AXIS_LABEL` 과 같은 어휘를 쓴다. */
export const SERIES_AXIS_LABEL: Record<string, string> = { ...MARKET_SESSION_AXIS_LABELS };

export function seriesAxisLabel(axis?: string | null): string | undefined {
  if (!axis) return undefined;
  return SERIES_AXIS_LABEL[axis] ?? axis;
}

/**
 * 빈 계열 한 줄 고지.
 *
 * `${축} 구간에 ${단위}이 없습니다` (+ ` — ${detail}`) (+ ` · ${hint}`)
 * `detail` 에는 **서버가 만든 `empty_reason`** 을 그대로 넣는다. 서버 사유가 이미
 * 축·단위를 포함한 완결 문장이면 접두를 중복시키지 않는다.
 */
export function emptySeriesNote(a: {
  axisLabel?: string;
  unitLabel: string;
  detail?: string | null;
  hint?: string | null;
}): string {
  const detail = a.detail?.trim() || "";
  // 서버 사유가 자기 축·단위를 이미 말했으면 그 문장이 곧 고지다.
  if (detail && detail.includes(a.unitLabel)) {
    return [detail, a.hint?.trim() || undefined].filter(Boolean).join(" · ");
  }
  const head = a.axisLabel
    ? `${a.axisLabel} 구간에 ${a.unitLabel}이 없습니다`
    : `이 계열에 ${a.unitLabel}이 없습니다`;
  return [detail ? `${head} — ${detail}` : head, a.hint?.trim() || undefined]
    .filter(Boolean)
    .join(" · ");
}

/** Today's empty success is a display fact, not evidence of no trades.
 * Server diagnostics remain in state; they must not bypass user-facing copy. */
export function emptyTodaySeriesNote(status?: string | null, detail?: string): string {
  return status === "calendar_unavailable" || status === "fetch_failed"
    || /calendar_(?:unavailable|unverified)|거래일.*확인.*불가|거래 창 확인.*불가/i.test(detail ?? "")
    ? "거래 내역을 불러오지 못했습니다. 잠시 후 다시 시도해 주세요."
    : "아직 표시할 거래가 없습니다.";
}

/**
 * 축 지연 고지 임계(캘린더 일).
 *
 * 서버가 주는 `axis_stale_days` 는 **캘린더 일수**다 — 엔진에 휴장 달력이 없어
 * 거래일 지연을 정확히 셀 수 없다. 그래서 주말(최대 3일)과 연휴(설·추석 최장
 * 5거래일 ≈ 9캘린더일)를 흡수할 만큼 넉넉히 잡는다. 실측 nxt/D stale 분포는
 * 중앙값 45일 / p25 45일 / p90 227일이라 이 임계로 1,293개가 잡히고, 정상 축
 * (krx/D 는 매일 갱신)은 잡히지 않는다.
 */
export const AXIS_STALE_NOTICE_DAYS = 14;

/**
 * 계열이 얼어 있을 때의 한 줄 고지. 임계 미만이면 `undefined`.
 *
 * **`empty_reason` 과 섞지 않는다** — 0행이 아니므로 의미가 다르다. 0행이 아닌
 * 계열은 고지 계약(빈 계열)을 통째로 빠져나가 "8개월 전에서 끊긴 차트"를 최신인
 * 척 보여 준다. 실측 000050/NX: count=124, 마지막 봉 2025-12-30.
 */
export function staleSeriesNote(a: {
  axisLabel?: string;
  latestBarDate?: string | null;
  staleDays?: number | null;
}): string | undefined {
  const days = a.staleDays;
  if (typeof days !== "number" || days < AXIS_STALE_NOTICE_DAYS) return undefined;
  const ymd = a.latestBarDate?.trim();
  const pretty =
    ymd && ymd.length === 8
      ? `${ymd.slice(0, 4)}-${ymd.slice(4, 6)}-${ymd.slice(6, 8)}`
      : undefined;
  const where = a.axisLabel ? `${a.axisLabel} 축` : "이 축";
  return pretty
    ? `${where} 데이터가 ${pretty}에서 멈춰 있습니다(${days}일 전)`
    : `${where} 데이터가 ${days}일 전에서 멈춰 있습니다`;
}
