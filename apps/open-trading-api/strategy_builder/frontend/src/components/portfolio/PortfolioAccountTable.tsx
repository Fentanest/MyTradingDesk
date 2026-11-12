import type { PortfolioPageValuation } from "@/lib/api/portfolio";
import { unavailableTotals } from "@/lib/api/portfolio-contract";
import { formatKstTimestamp, formatPrice } from "@/lib/markets/shared/desk-format";
import { accountUnreadDetail, ledgerProgressLabel, nativeCashDisplay, nativeMetricDisplay, portfolioStateLabel } from "./native-display";

const brokers = [
  { id: "kis", label: "한국투자증권" },
  { id: "kiwoom", label: "키움증권" },
  { id: "ls", label: "LS증권" },
  { id: "toss", label: "토스증권" },
];
const metrics = [
  { label: "국내 매입가액", currency: "KRW", field: "purchase_amount" },
  { label: "국내 평가금액", currency: "KRW", field: "evaluation_amount" },
  { label: "국내 예수금", currency: "KRW", field: "cash_amount" },
  { label: "해외 매입가액", currency: "USD", field: "purchase_amount" },
  { label: "해외 평가금액", currency: "USD", field: "evaluation_amount" },
  { label: "해외 예수금", currency: "USD", field: "cash_amount" },
] as const;

/** Total assets and every detail column come from the same account snapshot
 * (same prices, cash and exchange rate). Live revaluation is shown in the
 * currency cards and the holdings table, never mixed into this row. */
export function PortfolioAccountTable({ valuations, accountLabels, asOf, classes = {} }: {
  valuations: readonly PortfolioPageValuation[];
  accountLabels: ReadonlyMap<string, string>;
  asOf?: string;
  /** CSS module classes from the page (phone card layout); node tests render without them. */
  classes?: { scroll?: string; table?: string; label?: string };
}) {
  const label = (text: string) => classes.label ? <span aria-hidden="true" className={classes.label}>{text}</span> : null;
  const rows = brokers.flatMap<{ broker: typeof brokers[number]; account: PortfolioPageValuation | null }>(broker => {
    const accounts = valuations.filter(account => account.broker === broker.id);
    return accounts.length ? accounts.map(account => ({ broker, account })) : [{ broker, account: null }];
  });

  return (
    <section className="ds-card" aria-label="계좌 요약" style={{ minWidth: 0, maxWidth: "100%", marginTop: 14, padding: 14 }}>
      <div className={`ds-table-scroll ${classes.scroll ?? ""}`.trim()} role="region" aria-label="증권사별 포트폴리오" tabIndex={0}>
        <table className={`ds-table ${classes.table ?? ""}`.trim()} data-testid="portfolio-accounts-table">
          <thead><tr>
            <th scope="col">증권사</th>
            <th scope="col" className="ds-t-right">총자산(원화 환산)</th>
            {metrics.map(metric => <th scope="col" className="ds-t-right" key={metric.label}>{metric.label}</th>)}
            <th scope="col" className="ds-t-right">상태</th>
          </tr></thead>
          <tbody>
            {rows.map(({ broker, account }) => {
              const totals = account?.native_currency_totals ?? unavailableTotals();
              const unread = account ? accountUnreadDetail(account) : "";
              const status = !account ? "미조회" : account.status === "complete" ? `${account.holding_count}종목 · 조회 완료` : `${account.holding_count}종목 · ${unread || portfolioStateLabel(account.status)}`;
              const ledger = account ? ledgerProgressLabel(account) : "";
              return <tr key={account?.account_ref ?? broker.id}>
                <th scope="row">{account ? accountLabels.get(account.account_ref) || broker.label : broker.label}</th>
                <td className="ds-t-right">{label("총자산(원화 환산)")}{account ? <span>
                  {account.nav_krw != null && Number.isFinite(account.nav_krw) ? formatPrice(account.nav_krw) : "미조회"}
                  {account.status === "complete" || account.nav_krw == null ? "" : " · 일부 미조회"}
                </span> : "미조회"}</td>
                {metrics.map(metric => {
                  const total = totals.find(value => value.currency === metric.currency);
                  const cash = total && metric.field === "cash_amount" ? nativeCashDisplay(total.cash_amount, total.currency) : null;
                  const amount = total && metric.field !== "cash_amount" ? nativeMetricDisplay(total[metric.field], metric.currency) : null;
                  return <td key={metric.label} className="ds-t-right">{label(metric.label)}{cash
                    ? <span title={cash.reason}>{cash.value}</span>
                    : amount ? amount.value : "미조회"}</td>;
                })}
                <td className="ds-t-right">{label("상태")}{status}{ledger ? ` · ${ledger}` : ""}</td>
              </tr>;
            })}
          </tbody>
        </table>
      </div>
      <p className="ds-caption" style={{ marginBottom: 0 }}>잔고 기준 {asOf ? formatKstTimestamp(asOf, { date: true }) : "조회 대기"}</p>
    </section>
  );
}
