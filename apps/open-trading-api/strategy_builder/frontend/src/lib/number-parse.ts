/** 느슨한 숫자 파싱 공용 헬퍼 — 콤마/공백/빈 문자열 처리 규약을 옵션으로 보존한다. */

export interface ToFiniteNumberOptions {
  /** 내부 공백까지 제거한다(문자열 `"1 234"` → 1234). */
  stripWhitespace?: boolean;
}

/** number/문자열을 유한 숫자로 파싱한다. 파싱 불가·빈 값·비유한 값은 null. */
export function toFiniteNumber(
  value: unknown,
  options: ToFiniteNumberOptions = {},
): number | null {
  if (typeof value === "number") return Number.isFinite(value) ? value : null;
  if (typeof value !== "string") return null;
  let normalized = value.trim();
  if (!normalized) return null;
  normalized = normalized.replaceAll(",", "");
  if (options.stripWhitespace) normalized = normalized.replace(/\s+/g, "");
  const parsed = Number(normalized);
  return Number.isFinite(parsed) ? parsed : null;
}

/** Group an integer digit string with comma thousands separators. */
export function groupThousands(integer: string): string {
  return integer.replace(/\B(?=(\d{3})+(?!\d))/g, ",");
}

/** 파싱 실패·빈 값은 fallback(기본 0)으로 반환한다. */
export function toNumber(
  value: unknown,
  fallback = 0,
  options: ToFiniteNumberOptions = {},
): number {
  return toFiniteNumber(value, options) ?? fallback;
}
