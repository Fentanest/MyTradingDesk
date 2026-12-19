/**
 * 투자자 집계 표의 표시 계산(SW-P16-F1).
 *
 * - 0440 행의 순매수 합계(net_value)는 공식 ntby_qty(금액은 4주체 대금 합) 그대로이며
 *   외국인 + 기관계 + 기타법인 + 기타단체의 합이다 — 개인만 빠진다(운영 응답 30행 전부 일치).
 *   그래서 표에 「기타법인·단체」 열을 함께 두어 행 안에서 합이 맞게 보이게 한다(INV-01).
 * - 0441 기관 상위표도 화면의 수량/금액 전환을 따른다(INV-03). 금액 값이 없는 구버전 응답은 null.
 */

export function otherInvestorValue(r: { other_value: number | null; national_local_value: number | null }): number | null {
  // 한 항목이라도 없으면 합계도 모른다 — 0 으로 메우지 않는다.
  return r.other_value == null || r.national_local_value == null ? null : r.other_value + r.national_local_value;
}

export function aggregate0441Metric(section: { metric?: string } | null | undefined): "qty" | "amount" {
  return section?.metric === "amount" ? "amount" : "qty";
}

export function aggregate0441Net(r: { net_qty: number | null; net_amount?: number | null }, metric: "qty" | "amount"): number | null {
  return metric === "amount" ? r.net_amount ?? null : r.net_qty;
}

/**
 * SW-P16-F3: 0441 표 하나의 상태. 매수·매도 중 한쪽만 실패하면 묶음은 available 이지만
 * 실패한 표는 rows 가 null 일 수 있다 — 그 표만 「조회 실패」로 두고 다른 표는 보인다.
 */
export function aggregate0441TableRows<T>(
  section: { available?: boolean } | null | undefined,
  table: { available?: boolean; rows: T[] | null } | null | undefined,
): T[] | "failed" | null {
  if (!section) return null;
  if (!section.available || !table || table.available === false || !Array.isArray(table.rows)) return "failed";
  return table.rows;
}


/** 투자자 집계 표의 종목 행 → 데스크 직접 진입 경로. */
export function investorAggregateDeskHref(code: string): string {
  return `/markets?symbol=${encodeURIComponent(code.trim())}`;
}
