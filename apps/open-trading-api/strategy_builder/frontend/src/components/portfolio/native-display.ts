import type { PortfolioPageData, PortfolioPageValuation } from "@/lib/api/portfolio";
import type { NativeTotal } from "@/lib/api/portfolio-contract";

/** Presentation only: decimal strings are rounded for display with integer
 * arithmetic. Totals, multiplication and weighted returns remain server-owned. */
export function decimalText(value: string | null | undefined, digits = 2): string {
 if (value == null || !/^-?\d+(?:\.\d+)?$/.test(value)) return "—";
 const negative = value.startsWith("-"), [whole, fraction = ""] = (negative ? value.slice(1) : value).split(".");
 const scale = BigInt(10) ** BigInt(digits); let units = BigInt(whole) * scale + BigInt((fraction.slice(0, digits) + "0".repeat(digits)).slice(0, digits) || "0");
 if (Number(fraction[digits] ?? "0") >= 5) units += BigInt(1);
 const integer = (units / scale).toString().replace(/\B(?=(\d{3})+(?!\d))/g, ",");
 const tail = digits ? (units % scale).toString().padStart(digits, "0").replace(/0+$/, "") : "";
 return `${negative && units !== BigInt(0) ? "-" : ""}${integer}${tail ? `.${tail}` : ""}`;
}
export function decimalMoney(value: string | null | undefined, currency: string) { const s = decimalText(value); return s === "—" ? s : `${s} ${currency}`; }
/** Native cash status is per currency. A partial sum must never look like verified zero. */
export function nativeCashDisplay(cash: { amount: string | null; status: "available" | "partial" | "unavailable"; basis: string }, currency: string) {
 const verified = cash.status === "available" && cash.amount !== null;
 return {
  value: verified ? decimalMoney(cash.amount, currency) : "미조회",
  reason: verified ? cashBasisLabel(cash.basis) : `${currency} 현금 미조회 · ${cashBasisLabel(cash.basis)} · 일부 계좌 또는 현금 조회 실패`,
  partial: !verified,
 };
}
export function decimalPercent(value: string | null | undefined) { const s = decimalText(value); if(s==="—")return s;const [whole,fraction=""]=s.split(".");return `${whole}.${fraction.padEnd(2,"0")}%`; }
export function decimalDirection(value: string | null | undefined) { if (value == null || !/^-?\d+(?:\.\d+)?$/.test(value)) return ""; if (/^-?0+(?:\.0+)?$/.test(value)) return "ds-flat"; return value.startsWith("-") ? "ds-down" : "ds-up"; }
export function stableAccountLabels(accounts: readonly { broker: string; broker_label: string; account_ref: string }[], previous: ReadonlyMap<string, string> = new Map()) {
 const labels = new Map(previous); const counts = new Map<string, number>();
 for (const label of labels.values()) { const match = /^(.*) · 계좌 (\d+)$/.exec(label); if (match) counts.set(match[1], Math.max(counts.get(match[1]) ?? 0, Number(match[2]))); }
 for (const a of [...accounts].sort((a,b) => `${a.broker}:${a.account_ref}`.localeCompare(`${b.broker}:${b.account_ref}`))) { if (labels.has(a.account_ref)) continue; const broker = a.broker_label || a.broker.toUpperCase(); const count = (counts.get(broker) ?? 0) + 1; counts.set(broker, count); labels.set(a.account_ref, `${broker} · 계좌 ${count}`); }
 return labels;
}

export function cashBasisLabel(basis: string) { return ({kis_dnca_tot_amt:"국내 예수금",kis_frcr_dncl_amt_2:"외화 예수금",kis_frcr_dncl_amt1:"외화 예수금(통화별 증거금 조회)",kiwoom_krw_d2:"D+2 예수금",kiwoom_usd_d0:"D0 외화 예수금",ls_krw_d2:"D+2 예수금",ls_fcurr_dps:"외화 예수금",toss_krw_buying_power:"주문가능 현금(출금가능·예수금과 다를 수 있음)",toss_usd_buying_power:"주문가능 현금(출금가능·예수금과 다를 수 있음)",cash_unavailable:"확인 불가",cash_unverified:"근거 미확인",legacy_response_unverified:"구 응답 · 근거 미확인"} as Record<string,string>)[basis] ?? "원본 예수금 기준"; }
export function portfolioStateLabel(state: string) { return ({available:"확인",complete:"조회 완료",partial:"일부 미반영",exchange_rate_unavailable:"환율 확인 대기",unavailable:"확인 불가",coverage_unverified:"기록 근거 미확인",legacy_coverage_unverified:"이전 기록의 계좌 구성 미확인",market_closed:"기준일 휴장 · 기록 없음",pending:"확인 대기",source_unavailable:"계좌 수신 대기",write_error:"저장 실패"} as Record<string,string>)[state] ?? "근거 확인 중"; }

/** Completed account counts do not prove the stored daily record is verified. */
export function performanceRecordLabel(reason?: string, logicalDate?: string): string {
 switch (reason) {
  case "complete": return "기록 확인 완료";
  case "partial": return "일부 계좌 기록 미완료";
  case "pending": return "기록 대기";
  case "market_closed": case "both_markets_closed": return `수익률 기준일 ${logicalDate && /^\d{4}-\d{2}-\d{2}$/.test(logicalDate) ? `${Number(logicalDate.slice(5, 7))}/${Number(logicalDate.slice(8, 10))}` : "미확인"}(휴장) 기록`;
  default: return "기록 확인 필요";
 }
}

export function publicPerformanceLabel(busy: boolean, failed: boolean, status?: string): string {
 if (busy) return "불러오는 중";
 if (failed) return "수익률 조회 실패";
 if (status === "available") return "수익률 집계 완료";
 if (status === "available_unadjusted") return "수익률 집계 · 미조정(입출금 미반영)";
 if (status === "unavailable") return "최근 기준일 기록 확인 필요";
 if (status === "insufficient_data") return "구간 부족";
 return "수익률 집계 준비 중";
}

/** The logical date's capture count is separate from the latest stored curve. */
export function performanceSummaryLabel(data?: PortfolioPageData | null): string {
 const state = data?.performance_state;
 const aggregate = data?.aggregate_performance;
 const closed = state?.reason === "market_closed" || state?.reason === "both_markets_closed";
 if (aggregate?.performance.curve.length && /^\d{4}-\d{2}-\d{2}$/.test(aggregate.performance.as_of_date) && (state?.reason === "complete" || closed)) {
  const date = aggregate.performance.as_of_date;
  const logicalDate = state?.logical_date ?? "";
  const closedDate = /^\d{4}-\d{2}-\d{2}$/.test(logicalDate) ? `${Number(logicalDate.slice(5, 7))}/${Number(logicalDate.slice(8, 10))}` : "기준일";
  return `최근 수익률 기록 ${Number(date.slice(5, 7))}/${Number(date.slice(8, 10))} · ${aggregate.included_accounts.length}/${aggregate.expected_accounts}계좌${closed ? ` (${closedDate}은 기록 없는 날)` : ""}`;
 }
 return `수익률 기록 ${state?.complete_accounts ?? 0}/${state?.expected_accounts ?? 0}계좌 · ${performanceRecordLabel(state?.reason, state?.logical_date)}`;
}

/** Explain withheld holdings totals without calculating a partial sum. */
export function nativeTotalCoverageLabel(total: NativeTotal, valuations: readonly Pick<PortfolioPageValuation, "broker" | "broker_label" | "native_currency_totals">[]): string {
 const incomplete = (value: NativeTotal) => [value.purchase_amount, value.evaluation_amount, value.gross_profit_loss].some(metric => metric.status !== "available");
 if (!incomplete(total)) return `보유 ${portfolioStateLabel(total.purchase_amount.status)}`;
 const brokers = [...new Set(valuations.filter(account => {
  const currency = account.native_currency_totals?.find(value => value.currency === total.currency);
  return currency && incomplete(currency);
 }).map(account => account.broker_label || account.broker.toUpperCase()))];
 return `합계 미확정${brokers.length ? ` — ${total.currency === "USD" ? "해외" : "국내"} 잔고 미조회: ${brokers.join("·")}` : " — 잔고 조회 근거 미확인"}`;
}
