/** 종목 심볼 정규화 공용 헬퍼 — trim + 대문자. */
export function normalizeSymbol(value: string): string {
  return value.trim().toUpperCase();
}
