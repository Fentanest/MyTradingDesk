// watch-bot 전 페이지 공용 "정본" 포매터 — 신/구 표현층 공용 순수 모듈.
// 대시보드/작업 상세/종목 상세/Analytics 에 복붙돼 있던 formatMoney·formatPercent·
// formatSigned* 변형들을 여기로 단일화한다. (S1 — 후속 스프린트가 페이지를 이 모듈로 이관)
//
// 규칙:
// - null / undefined / NaN 값은 emptyLabel(기본 "-")로 표기한다.
// - 원화는 천단위 구분(ko-KR) + "원" 접미사.
// - 부호 포맷은 +/− 를 명시(양수에 "+"), 0은 부호 없음.

import { formatKrw as formatKrwValue } from "@/lib/markets/shared/desk-format";

/** 대시보드·상세 페이지 공용 폴링 주기 (기존 jobDisplay 정본 이동) */
export const WATCH_BOT_POLL_INTERVAL_MS = 15_000;

/** 수익률 라벨 정본 — "총 수익률"/"누적 수익률"로 갈리던 표기를 통일한다. */
export const RETURN_LABEL = "누적 수익률";

function isEmptyNumber(value?: number | null): value is null | undefined {
  return value == null || Number.isNaN(value);
}

/** 소수부가 있으면 2자리, 정수면 0자리로 천단위 표기 */
function formatDecimalKo(value: number): string {
  return value.toLocaleString("ko-KR", {
    minimumFractionDigits: value % 1 === 0 ? 0 : 2,
    maximumFractionDigits: 2,
  });
}

/** 건수/개수 — 천단위 구분만. (구 formatMaybeNumber) */
export function formatCount(value?: number | null, emptyLabel = "-"): string {
  if (isEmptyNumber(value)) return emptyLabel;
  return value.toLocaleString("ko-KR");
}

/** 리스크 지표 값/한도 — 소수 한 자리까지, 천단위 구분. */
export function formatRiskNumber(value: number): string {
  return value.toLocaleString("ko-KR", { maximumFractionDigits: 1 });
}

/** 원화 금액 — "1,234,567원". (구 formatMoney) */
export function formatKrw(value?: number | null, emptyLabel = "-"): string {
  if (isEmptyNumber(value)) return emptyLabel;
  return formatKrwValue(value);
}

/** 잡의 표시 통화 단위. MIXED 합계는 숫자로 오인하지 않도록 숨긴다. */
export function formatMoney(
  value?: number | null,
  currency = "KRW",
  emptyLabel = "-",
): string {
  if (currency === "MIXED") return "통화별 합산 불가";
  if (isEmptyNumber(value)) return emptyLabel;
  if (currency === "USD") {
    return `$${value.toLocaleString("en-US", {
      minimumFractionDigits: 2,
      maximumFractionDigits: 4,
    })}`;
  }
  return formatKrw(value, emptyLabel);
}

/** 부호 있는 원화 — "+1,234원" / "-1,234원", 0은 "0원". (구 formatMaybeSignedMoney / formatSignedMoney) */
export function formatSignedKrw(
  value?: number | null,
  emptyLabel = "-",
): string {
  if (isEmptyNumber(value)) return emptyLabel;
  const sign = value > 0 ? "+" : "";
  return `${sign}${formatKrwValue(value)}`;
}

export function formatSignedMoney(
  value?: number | null,
  currency = "KRW",
  emptyLabel = "-",
): string {
  if (currency === "MIXED") return "통화별 합산 불가";
  if (isEmptyNumber(value)) return emptyLabel;
  const sign = value > 0 ? "+" : value < 0 ? "-" : "";
  if (currency === "USD") {
    return `${sign}$${Math.abs(value).toLocaleString("en-US", {
      minimumFractionDigits: 2,
      maximumFractionDigits: 4,
    })}`;
  }
  return formatSignedKrw(value, emptyLabel);
}

/** 설정값 금액 — 0 이하·미지정은 "미설정". (구 formatSettingMoney) */
export function formatSettingMoney(
  value?: number | null,
  currency = "KRW",
): string {
  if (isEmptyNumber(value) || value <= 0) return "미설정";
  return formatMoney(value, currency);
}

/**
 * 퍼센트(부호 없음) — "12.34%". 정수는 소수부 생략.
 * zeroIsEmpty: 0 이하를 미설정 취급(설정값 표기용).
 */
export function formatPercent(
  value?: number | null,
  {
    emptyLabel = "-",
    zeroIsEmpty = false,
  }: { emptyLabel?: string; zeroIsEmpty?: boolean } = {},
): string {
  if (isEmptyNumber(value) || (zeroIsEmpty && value <= 0)) return emptyLabel;
  return `${formatDecimalKo(value)}%`;
}

/** 부호 있는 퍼센트 — "+1.23%" / "-1.23%", 0은 "0%". */
export function formatSignedPercent(
  value?: number | null,
  emptyLabel = "-",
): string {
  if (isEmptyNumber(value)) return emptyLabel;
  const sign = value > 0 ? "+" : value < 0 ? "-" : "";
  return `${sign}${formatDecimalKo(Math.abs(value))}%`;
}

/**
 * 간결 한국어 일시 — 기본 "MM. DD. HH:mm:ss".
 * withYear: 연도 포함, withSeconds:false 로 분 단위 표기(구 대시보드 variant).
 * 파싱 불가 문자열은 원문 그대로 반환한다(체크포인트 메시지 호환).
 */
export function formatDateTime(
  value?: string | null,
  {
    withYear = false,
    withSeconds = true,
  }: { withYear?: boolean; withSeconds?: boolean } = {},
): string {
  if (!value) return "-";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) {
    return value;
  }
  return date.toLocaleString("ko-KR", {
    ...(withYear ? { year: "numeric" as const } : {}),
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    ...(withSeconds ? { second: "2-digit" as const } : {}),
  });
}

/** 연도 포함 일시 — 체크포인트/이벤트 타임라인용. (구 formatDateTimeWithYear) */
export function formatDateTimeWithYear(value?: string | null): string {
  return formatDateTime(value, { withYear: true });
}
