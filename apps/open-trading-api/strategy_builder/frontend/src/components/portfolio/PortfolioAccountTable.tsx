import type { CSSProperties, ReactNode } from "react";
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

/** Presentation only: keep each account's snapshot NAV and accepted native totals.
 * Multiple accounts share a broker column without introducing browser sums. */
export function PortfolioAccountTable({ valuations, projectedValuations, accountLabels }: {
  valuations: readonly PortfolioPageValuation[];
  projectedValuations?: PortfolioProjection["account_valuations"];
  accountLabels: ReadonlyMap<string, string>;
}) {
  const columns = brokers.map(broker => ({
    ...broker,
    accounts: valuations.filter(account => account.broker === broker.id).map(account => ({
      ...account,
      totals: projectedValuations?.find(value => value.account_ref === account.account_ref)?.native_currency_totals
        ?? account.native_currency_totals ?? unavailableTotals(),
    })),
  }));
  const cells = (render: (account: typeof columns[number]["accounts"][number]) => ReactNode, empty: string) => columns.map(column => (
    <td key={column.id} className="ds-t-right">
      {column.accounts.length === 0 ? empty : column.accounts.map(account => (
        <div key={account.account_ref}>
          {column.accounts.length > 1 ? <small className="ds-caption">{accountLabels.get(account.account_ref)}: </small> : null}
          {render(account)}
        </div>
      ))}
    </td>
  ));

  return (
    <section className="ds-card" aria-label="계좌 요약" style={{ minWidth: 0, maxWidth: "100%", marginTop: 14, padding: 14 }}>
      <div className="ds-table-scroll" role="region" aria-label="증권사별 포트폴리오" tabIndex={0} style={{ maxWidth: "100%" }}>
        <table className="ds-table" data-testid="portfolio-accounts-table">
          <thead><tr>
            <th scope="col" style={rowHeader}>항목</th>
            {columns.map(column => <th scope="col" className="ds-t-right" key={column.id}>{column.label}</th>)}
          </tr></thead>
          <tbody>
            <tr>
              <th scope="row" style={rowHeader}>총자산<small style={{ display: "block" }}>원화 환산 · 현금 포함</small></th>
              {cells(account => <span title={account.status === "complete" ? undefined : "현금 또는 평가 자료 일부 미조회"}>
                {account.nav_krw != null && Number.isFinite(account.nav_krw) ? formatPrice(account.nav_krw) : "—"}
                {account.status === "complete" ? "" : " · 일부 미조회"}
              </span>, "—")}
            </tr>
            {metrics.map(metric => <tr key={metric.label}>
              <th scope="row" style={rowHeader}>{metric.label}{metric.field === "cash_amount" ? <small style={{ display: "block" }}>토스: 주문가능 현금</small> : null}</th>
              {cells(account => {
                const total = account.totals.find(value => value.currency === metric.currency);
                if (metric.field !== "cash_amount") return decimalMoney(total?.[metric.field].amount, metric.currency);
                if (!total) return "미조회";
                const cash = nativeCashDisplay(total.cash_amount, total.currency);
                return <span title={cash.reason}>{cash.value}</span>;
              }, metric.field === "cash_amount" ? "미조회" : "—")}
            </tr>)}
            <tr>
              <th scope="row" style={rowHeader}>상태</th>
              {columns.map(column => <td key={column.id} className="ds-t-right">
                {column.accounts.length === 0 ? "미조회" : <>
                  <div>{column.accounts.length}계좌</div>
                  {column.accounts.map(account => <div key={account.account_ref}>
                    {column.accounts.length > 1 ? `${accountLabels.get(account.account_ref)}: ` : ""}
                    {account.holding_count}종목 · {portfolioStateLabel(account.status)}
                  </div>)}
                </>}
              </td>)}
            </tr>
          </tbody>
        </table>
      </div>
      <p className="ds-caption">총자산 = 국내·해외 평가액 + 현금(조회 시점). 평가액은 시세에 따라 바뀜.</p>
      <p className="ds-caption" style={{ marginBottom: 0 }}>토스 예수금 = 주문가능 현금(출금가능액과 다를 수 있음).</p>
    </section>
  );
}
