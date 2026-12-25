import type { PortfolioPageData, PortfolioPageValuation } from "@/lib/api/portfolio";
import type { DecimalMetric, NativeTotal } from "@/lib/api/portfolio-contract";
import { groupThousands } from "@/lib/number-parse";

const brokerNames: Record<string, string> = { kis: "한국투자증권", kiwoom: "키움증권", ls: "LS증권", toss: "토스증권" };

/** Presentation only: decimal strings are rounded for display with integer
 * arithmetic. Totals, multiplication and weighted returns remain server-owned. */
export function decimalText(value: string | null | undefined, digits = 2): string {
 if (value == null || !/^-?\d+(?:\.\d+)?$/.test(value)) return "—";
 const negative = value.startsWith("-"), [whole, fraction = ""] = (negative ? value.slice(1) : value).split(".");
 const scale = BigInt(10) ** BigInt(digits); let units = BigInt(whole) * scale + BigInt((fraction.slice(0, digits) + "0".repeat(digits)).slice(0, digits) || "0");
 if (Number(fraction[digits] ?? "0") >= 5) units += BigInt(1);
 const integer = groupThousands((units / scale).toString());
 const tail = digits ? (units % scale).toString().padStart(digits, "0").replace(/0+$/, "") : "";
 return `${negative && units !== BigInt(0) ? "-" : ""}${integer}${tail ? `.${tail}` : ""}`;
}
function decimalFixed(value: string | null | undefined, digits: number): string {
 const s = decimalText(value, digits); if (s === "—") return s;
 const [whole, fraction = ""] = s.split("."); return `${whole}.${fraction.padEnd(digits, "0")}`;
}
/** KRW is shown in 원; USD always with two decimals so one table never mixes 5,713.1 and 1,648.35. */
export function decimalMoney(value: string | null | undefined, currency: string) {
 if (currency === "USD") { const s = decimalFixed(value, 2); return s === "—" ? s : `${s} USD`; }
 const s = decimalText(value); if (s === "—") return s;
 return currency === "KRW" ? `${s}원` : `${s} ${currency}`;
}
/** Exact a - b for two server decimals (same currency and scope); null when either is absent. */
export function decimalSubtract(a: string | null | undefined, b: string | null | undefined): string | null {
 const pattern = /^-?\d+(?:\.\d+)?$/;
 if (a == null || b == null || !pattern.test(a) || !pattern.test(b)) return null;
 const digits = Math.max(a.split(".")[1]?.length ?? 0, b.split(".")[1]?.length ?? 0);
 const units = (v: string) => { const negative = v.startsWith("-"), [whole, fraction = ""] = (negative ? v.slice(1) : v).split("."); const n = BigInt(whole + fraction.padEnd(digits, "0")); return negative ? -n : n; };
 const result = units(a) - units(b), negative = result < BigInt(0), text = (negative ? -result : result).toString().padStart(digits + 1, "0");
 return `${negative ? "-" : ""}${digits ? `${text.slice(0, -digits)}.${text.slice(-digits)}` : text}`;
}
/** A base amount (purchase, evaluation, cash). partial = confirmed accounts only. */
export function nativeMetricDisplay(metric: Pick<DecimalMetric, "amount" | "status" | "missing_count">, currency: string) {
 if (metric.amount === null) return { value: metric.missing_count ? `미확인 ${metric.missing_count}` : "미조회", partial: metric.status !== "available" };
 return { value: `${decimalMoney(metric.amount, currency)}${metric.missing_count ? ` · 미확인 ${metric.missing_count}` : ""}`, partial: metric.status === "partial" };
}
/** Native cash status is per currency. A partial sum must never look like verified zero. */
export function nativeCashDisplay(cash: { amount: string | null; status: "available" | "partial" | "unavailable"; basis: string }, currency: string) {
 const verified = cash.status === "available" && cash.amount !== null;
 const confirmedPart = cash.status === "partial" && cash.amount !== null;
 return {
  value: verified || confirmedPart ? decimalMoney(cash.amount, currency) : "미조회",
  reason: verified ? cashBasisLabel(cash.basis) : confirmedPart ? `${currency} 현금 일부 계좌 미조회` : `${currency} 현금 미조회`,
  partial: !verified,
 };
}
/** Two decimals; a nonzero value that would round to 0.00 keeps four so +0.31 USD never reads 0.00%. */
export function decimalPercent(value: string | null | undefined) {
 let s = decimalFixed(value, 2); if (s === "—") return s;
 if (/^0\.00$/.test(s) && !/^-?0+(?:\.0+)?$/.test(value!)) { const fine = decimalText(value, 4); if (fine !== "0") s = fine; }
 return `${s}%`;
}
export function decimalDirection(value: string | null | undefined) { if (value == null || !/^-?\d+(?:\.\d+)?$/.test(value)) return ""; if (/^-?0+(?:\.0+)?$/.test(value)) return "ds-flat"; return value.startsWith("-") ? "ds-down" : "ds-up"; }
export function stableAccountLabels(accounts: readonly { broker: string; broker_label: string; account_ref: string }[], previous: ReadonlyMap<string, string> = new Map()) {
 const labels = new Map(previous); const counts = new Map<string, number>();
 for (const label of labels.values()) { const match = /^(.*) · 계좌 (\d+)$/.exec(label); if (match) counts.set(match[1], Math.max(counts.get(match[1]) ?? 0, Number(match[2]))); }
 for (const a of [...accounts].sort((a,b) => `${a.broker}:${a.account_ref}`.localeCompare(`${b.broker}:${b.account_ref}`))) { if (labels.has(a.account_ref)) continue; const broker = brokerNames[a.broker] || a.broker_label || brokerName(a.broker); const count = (counts.get(broker) ?? 0) + 1; counts.set(broker, count); labels.set(a.account_ref, `${broker} · 계좌 ${count}`); }
 return labels;
}

export function cashBasisLabel(basis: string) { return ({kis_dnca_tot_amt:"국내 예수금",kis_prvs_rcdl_excc_amt:"D+2 예수금",kis_frcr_dncl_amt_2:"외화 예수금",kis_frcr_dncl_amt1:"외화 예수금",kiwoom_krw_d2:"D+2 예수금",kiwoom_usd_d0:"D0 외화 예수금",ls_krw_d2:"D+2 예수금",ls_fcurr_dps:"외화 예수금",toss_krw_buying_power:"주문가능 현금",toss_usd_buying_power:"주문가능 현금",cash_unavailable:"미조회",cash_unverified:"—",legacy_response_unverified:"—",mixed_native_cash_basis:"계좌별 예수금"} as Record<string,string>)[basis] ?? "예수금"; }
export function portfolioStateLabel(state: string) { return ({available:"확인",complete:"조회 완료",partial:"일부 미조회",exchange_rate_unavailable:"환율 확인 대기",unavailable:"확인 불가",coverage_unverified:"기록 확인 불가",legacy_coverage_unverified:"이전 기록 확인 불가",market_closed:"기준일 휴장 · 기록 없음",pending:"확인 대기",source_unavailable:"미조회",write_error:"저장 실패",read_failed:"조회 실패",no_records:"기록 없음",no_data:"기록 없음"} as Record<string,string>)[state] ?? "확인 중"; }

/** Completed account counts do not prove the stored daily record is verified. */
export function performanceRecordLabel(reason?: string, logicalDate?: string): string {
 switch (reason) {
  case "complete": return "기록 확인 완료";
  case "partial": return "일부 계좌 기록 미완료";
  case "pending": return "기록 대기";
  case "read_failed": return "기록 조회 실패";
  case "no_records": return "기록 없음";
  case "market_closed": case "both_markets_closed": return `수익률 기준일 ${logicalDate && /^\d{4}-\d{2}-\d{2}$/.test(logicalDate) ? `${Number(logicalDate.slice(5, 7))}/${Number(logicalDate.slice(8, 10))}` : "—"}(휴장) 기록`;
  default: return "기록 확인 필요";
 }
}

export function publicPerformanceLabel(busy: boolean, failed: boolean, status?: string): string {
 if (busy) return "불러오는 중";
 if (failed) return "수익률 조회 실패";
 if (status === "available") return "수익률 집계 완료";
 if (status === "available_unadjusted") return "입출금 미반영 수익률";
 if (status === "unavailable") return "기록 확인 불가";
 if (status === "insufficient_data") return "첫 기록일";
 if (status === "no_data") return "기록 없음";
 return "확인 중";
}

/** The logical date's capture count is separate from the latest stored curve. */
export function performanceSummaryLabel(data?: PortfolioPageData | null): string {
 const state = data?.performance_state;
 const aggregate = data?.aggregate_performance;
 if (state?.reason === "read_failed") return "수익률 기록 조회 실패";
 if (state?.reason === "no_records") return "수익률 기록 없음";
 const closed = state?.reason === "market_closed" || state?.reason === "both_markets_closed";
 if (aggregate?.performance.curve.length && /^\d{4}-\d{2}-\d{2}$/.test(aggregate.performance.as_of_date) && (state?.reason === "complete" || closed)) {
  const date = aggregate.performance.as_of_date;
  const logicalDate = state?.logical_date ?? "";
  const closedDate = /^\d{4}-\d{2}-\d{2}$/.test(logicalDate) ? `${Number(logicalDate.slice(5, 7))}/${Number(logicalDate.slice(8, 10))}` : "기준일";
  return `최근 수익률 기록 ${Number(date.slice(5, 7))}/${Number(date.slice(8, 10))} · ${aggregate.included_accounts.length}/${aggregate.expected_accounts}계좌${closed ? ` (${closedDate} 기록 없음)` : ""}`;
 }
 // Unknown counts are not 0/0 (원장 38).
 const counts = typeof state?.complete_accounts === "number" && typeof state?.expected_accounts === "number" && state.expected_accounts > 0
  ? ` ${state.complete_accounts}/${state.expected_accounts}계좌` : "";
 return `수익률 기록${counts} · ${performanceRecordLabel(state?.reason, state?.logical_date)}`;
}

/** Korean broker name; an unknown code never reaches the screen as raw text. */
export const brokerName = (broker: string) => brokerNames[broker] || "기타 증권사";
const accountName = (account: Pick<PortfolioPageValuation, "broker" | "broker_label">) => brokerNames[account.broker] || account.broker_label || brokerName(account.broker);
const metricsComplete = (total: NativeTotal | undefined) => !total || [total.purchase_amount, total.evaluation_amount, total.cash_amount].every(metric => metric.status === "available");

/** Page count of a server "… n pages received" progress text; null when it carries none. */
export const progressPages = (text: string): number | null => { const match = /(\d+) pages received/.exec(text); return match ? Number(match[1]) : null; };
/** One fixed wording for a paged read that is still running; only the count changes. */
export const progressLabel = (pages: number | null) => pages === null ? "조회 진행 중" : `조회 진행 중 ${pages}쪽`;

/** What part of one account is unread, from the same per-currency metrics the table shows. */
export function accountUnreadDetail(account: Pick<PortfolioPageValuation, "status" | "native_currency_totals" | "in_progress">): string {
 // A read that is still running is not "미조회": say so, with how far it got.
 const running = new Map((account.in_progress ?? []).map(item => [/^(KRW|USD) /.exec(item)?.[1] ?? "", progressPages(item)] as const));
 const label = (currency: "KRW" | "USD") => currency === "USD" ? "해외 잔고" : "국내 잔고";
 const parts = (["KRW", "USD"] as const).filter(currency => !metricsComplete(account.native_currency_totals?.find(total => total.currency === currency)))
  .map(currency => running.has(currency) ? `${label(currency)} ${progressLabel(running.get(currency) ?? null)}` : `${label(currency)} 미조회`);
 if (parts.length) return parts.join("·");
 if (account.status === "exchange_rate_unavailable") return "환율 확인 대기";
 return account.status === "complete" ? "" : portfolioStateLabel(account.status);
}

/** A ledger (cashflow) read still running, independent of whether the balances are complete:
 * "원장 조회 진행 중 n쪽", "" when no ledger read is running. Never turns a complete balance into unread. */
export function ledgerProgressLabel(account: Pick<PortfolioPageValuation, "in_progress">): string {
 const item = (account.in_progress ?? []).find(text => text.startsWith("cashflow "));
 return item === undefined ? "" : `원장 ${progressLabel(progressPages(item))}`;
}

/** Header line: unread accounts and broker failures counted from the same rows the table shows. */
export function captureSummaryLabel(data: Pick<PortfolioPageData, "valuations" | "broker_errors"> | null | undefined): string {
 if (!data) return "잔고 조회 중";
 const complete = data.valuations.filter(account => account.status === "complete").length;
 const unread = data.valuations.filter(account => account.status !== "complete").map(account => `${accountName(account)} ${accountUnreadDetail(account)}`.trim());
 const failed = [...new Set(data.broker_errors.filter(item => item.error_class !== "in_progress").map(item => brokerName(item.broker)))];
 const running = data.broker_errors.filter(item => item.error_class === "in_progress").map(item => `${brokerName(item.broker)} ${progressLabel(progressPages(item.detail ?? ""))}`);
 const ledger = data.valuations.map(account => [account, ledgerProgressLabel(account)] as const).filter(([, label]) => label).map(([account, label]) => `${accountName(account)} ${label}`);
 return [
  `조회 완료 ${complete}계좌`,
  unread.length ? `일부 미조회 ${unread.length}계좌(${unread.join(", ")})` : "",
  running.length ? running.join(", ") : "",
  ledger.length ? ledger.join(", ") : "",
  failed.length ? `조회 실패 ${failed.length}곳(${failed.join(", ")})` : "",
 ].filter(Boolean).join(" · ");
}

type ScopeField = "purchase_amount" | "evaluation_amount" | "cash_amount" | "gross_profit_loss" | "projected_liquidation_cost";
/** Accounts a partial currency total leaves out for one metric, from the same per-account
 * metrics the server summed (a number, confirmed 0 included, means the account is in). */
export function excludedAccounts(total: NativeTotal, field: ScopeField, valuations: readonly Pick<PortfolioPageValuation, "broker" | "broker_label" | "native_currency_totals">[]): string[] {
 if (total[field].status === "available") return [];
 const fields = field === "gross_profit_loss" ? ["purchase_amount", "evaluation_amount"] as const : [field];
 return [...new Set(valuations.filter(account => {
  const currency = account.native_currency_totals?.find(value => value.currency === total.currency);
  return !currency || fields.some(name => currency[name].amount === null);
 }).map(accountName))];
}
/** Short visible scope for a metric that shows a partial number: 「토스 제외」. "" for a complete or empty metric. */
export function metricScopeLabel(total: NativeTotal, field: ScopeField, valuations: Parameters<typeof excludedAccounts>[2]): string {
 if (total[field].status === "available" || total[field].amount === null || total[field].missing_count) return "";
 const names = excludedAccounts(total, field, valuations);
 return names.length ? `${names.join("·")} 제외` : "일부 계좌 제외";
}

/** Card caption: whether every base amount covers every account. Per-metric scope is shown beside each number. */
export function nativeTotalCoverageLabel(total: NativeTotal, valuations: Parameters<typeof excludedAccounts>[2]): string {
 const fields = ["purchase_amount", "evaluation_amount", "cash_amount"] as const;
 if (total.evaluation_amount.missing_count) return "확보된 종목 기준";
 if (fields.every(field => total[field].status === "available")) return "전 계좌 반영";
 if (fields.every(field => total[field].amount === null)) {
  const names = excludedAccounts(total, "evaluation_amount", valuations);
  return names.length ? `미조회 — ${total.currency === "USD" ? "해외" : "국내"} 잔고: ${names.join("·")}` : "미조회";
 }
 return "일부 계좌 제외";
}
