import type { CSSProperties } from "react";
import type { PortfolioPageValuation } from "@/lib/api/portfolio";
import type { PortfolioProjection } from "@/lib/api/pricing";
import { unavailableTotals } from "@/lib/api/portfolio-contract";
import { formatPrice } from "@/lib/markets/shared/desk-format";
import { decimalMoney, nativeCashDisplay, portfolioStateLabel } from "./native-display";

const brokers = [
  { id: "kis", label: "한국투자" },
  { id: "kiwoom", label: "키움" },
  { id: "ls", label: "LS" },
  { id: "toss", label: "토스" },
];
const rowHeader: CSSProperties = { position: "sticky", left: 0, zIndex: 1, background: "var(--ds-surface-sunken)" };
const metrics = [
  { label: "국내 매입가액 (KRW)", currency: "KRW", field: "purchase_amount" },
  { label: "국내 평가금액 (KRW)", currency: "KRW", field: "evaluation_amount" },
  { label: "국내 예수금 (KRW)", currency: "KRW", field: "cash_amount" },
  { label: "해외 매입가액 (USD)", currency: "USD", field: "purchase_amount" },
  { label: "해외 평가금액 (USD)", currency: "USD", field: "evaluation_amount" },
  { label: "해외 예수금 (USD)", currency: "USD", field: "cash_amount" },
] as const;

/** Presentation only: each account keeps its own snapshot NAV and accepted native totals. */
export function PortfolioAccountTable({ valuations, projectedValuations, accountLabels }: {
  valuations: readonly PortfolioPageValuation[];
  projectedValuations?: PortfolioProjection["account_valuations"];
  accountLabels: ReadonlyMap<string, string>;
}) {
  const rows = brokers.flatMap<{ broker: typeof brokers[number]; account: PortfolioPageValuation | null }>(broker => {
    const accounts = valuations.filter(account => account.broker === broker.id);
    return accounts.length ? accounts.map(account => ({ broker, account })) : [{ broker, account: null }];
  });

  return (
    <section className="ds-card" aria-label="계좌 요약" style={{ minWidth: 0, maxWidth: "100%", marginTop: 14, padding: 14 }}>
      <div className="ds-table-scroll" role="region" aria-label="증권사별 포트폴리오" tabIndex={0} style={{ maxWidth: "100%" }}>
        <table className="ds-table" data-testid="portfolio-accounts-table">
          <thead><tr>
            <th scope="col" style={rowHeader}>증권사</th>
            <th scope="col" className="ds-t-right">총자산<small style={{ display: "block" }}>원화 환산 · 현금 포함</small></th>
            {metrics.map(metric => <th scope="col" className="ds-t-right" key={metric.label}>{metric.label}</th>)}
            <th scope="col" className="ds-t-right">상태</th>
          </tr></thead>
          <tbody>
            {rows.map(({ broker, account }) => {
              const projectedAccount = projectedValuations?.find(value => value.account_ref === account?.account_ref);
              const totals = projectedAccount?.native_currency_totals
                ?? account?.native_currency_totals ?? unavailableTotals();
              const status = projectedAccount
                ? totals.every(total => [total.purchase_amount, total.evaluation_amount, total.cash_amount].every(metric => metric.status === "available"))
                  ? "재평가 확인" : "재평가 일부 미확인"
                : portfolioStateLabel(account?.status ?? "source_unavailable");
              return <tr key={account?.account_ref ?? broker.id}>
                <th scope="row" style={rowHeader}>{account ? accountLabels.get(account.account_ref) || broker.label : broker.label}</th>
                <td className="ds-t-right">{account ? <span title={account.status === "complete" ? undefined : "현금 또는 평가 자료 일부 미조회"}>
                  {account.nav_krw != null && Number.isFinite(account.nav_krw) ? formatPrice(account.nav_krw) : "—"}
                  {account.status === "complete" ? "" : " · 일부 미조회"}
                </span> : "—"}</td>
                {metrics.map(metric => {
                  const total = totals.find(value => value.currency === metric.currency);
                  const cash = total && metric.field === "cash_amount" ? nativeCashDisplay(total.cash_amount, total.currency) : null;
                  return <td key={metric.label} className="ds-t-right">{metric.field === "cash_amount"
                    ? cash ? <span title={cash.reason}>{cash.value}</span> : "미조회"
                    : decimalMoney(total?.[metric.field].amount, metric.currency)}</td>;
                })}
                <td className="ds-t-right">{account ? `${account.holding_count}종목 · ${status}` : "미조회"}</td>
              </tr>;
            })}
          </tbody>
        </table>
      </div>
      <p className="ds-caption">총자산 = 국내·해외 평가액 + 현금(조회 시점). 평가액은 시세에 따라 바뀜.</p>
      <p className="ds-caption" style={{ marginBottom: 0 }}>토스 예수금 = 주문가능 현금(출금가능액과 다를 수 있음).</p>
    </section>
  );
}
