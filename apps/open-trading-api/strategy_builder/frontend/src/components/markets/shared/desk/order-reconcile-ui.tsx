/**
 * 국장·미장 공용 대사 표시 컴포넌트.
 *
 * 서버 DTO가 준 한국어 라벨만 표시한다 — 영문 내부 코드·HTTP 코드·trace ID 를
 * 화면 문구로 만들지 않는다(project-contracts 「화면 문구」).
 */

import type { MarketPresentation } from "./types";
import {
  RECONCILE_HALT_LABEL,
  RECONCILE_RESUMABLE_LABEL,
  RECONCILE_RUNNING_LABEL,
  serverTimeLabel,
  type DeskReconcileNotice,
  type DeskReconcileRow,
} from "./order-reconcile-view";

export function DeskReconcileNotices({
  notices,
  queryNote,
}: {
  notices: DeskReconcileNotice[];
  queryNote?: string | null;
}) {
  if (!notices.length && !queryNote) return null;
  return (
    <div className="ds-stack" style={{ gap: 4 }} data-desk-reconcile-notices="">
      {notices.map((notice) => (
        <div
          key={`${notice.kind}-${notice.label}`}
          className="ds-ob-note"
          role="status"
          data-desk-reconcile-notice={notice.kind}
          style={{ color: "var(--ds-danger)" }}
        >
          <strong>{notice.label}</strong>
          {notice.kind === "connection_halt" && notice.resumable ? (
            <span className="ds-badge ds-badge--muted" style={{ marginLeft: 6 }}>{RECONCILE_RESUMABLE_LABEL}</span>
          ) : null}
          <span style={{ marginLeft: 6 }}>{notice.detail}</span>
        </div>
      ))}
      {/* 진행 상태는 고정된 보조 위치에만 — running↔idle 마다 안내를 붙였다 떼지 않는다. */}
      <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)", minHeight: "1.2em" }} data-desk-reconcile-progress="">
        {queryNote ?? ""}
      </span>
    </div>
  );
}

function quantityText(presentation: MarketPresentation, value: string): string {
  const parsed = Number(value);
  return Number.isFinite(parsed) ? `${presentation.qty(parsed)}주` : "—";
}

function priceText(presentation: MarketPresentation, value: string): string {
  const parsed = Number(value);
  return Number.isFinite(parsed) ? presentation.price(parsed) : "—";
}

export function DeskReconcileOperations({
  rows,
  presentation,
}: {
  rows: DeskReconcileRow[];
  presentation: MarketPresentation;
}) {
  if (!rows.length) return null;
  return (
    <div className="ds-card ds-card--flush" data-desk-reconcile-operations="">
      <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)", flexWrap: "wrap" }}>
        <span className="ds-data-lg" style={{ fontWeight: 600 }}>대사 동작</span>
        <span className="ds-badge ds-badge--muted">{rows.length}건</span>
      </div>
      <div className="ds-table-scroll">
        <table className="ds-table">
          <thead>
            <tr>
              <th>최초 발생</th><th>종목</th><th>구분</th>
              <th className="ds-t-right">수량</th>
              <th className="ds-t-right">주문가</th>
              <th>상태</th>
              <th>마지막 조회</th>
              <th>마지막 성공</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => (
              <tr key={row.operation_id} data-desk-reconcile-operation={row.operation_id}>
                <td className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{serverTimeLabel(row.created_at)}</td>
                <td className="ds-data-sm" style={{ fontWeight: 600 }}>{row.symbol || "—"}</td>
                <td><span className={`ds-badge ds-direction-info ${row.side === "매수" ? "ds-badge--up" : "ds-badge--down"}`}>{row.side}{row.order_no ? ` · ${row.order_no}` : ""}</span></td>
                <td className="ds-t-right">{quantityText(presentation, row.quantity)}</td>
                <td className="ds-t-right">{priceText(presentation, row.price)}</td>
                <td className="ds-data-sm">
                  <span className="ds-dot ds-dot--warn" /> {row.label}
                  {row.reservation_label && row.reservation_label !== row.label ? <div className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{row.reservation_label}</div> : null}
                </td>
                <td className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{serverTimeLabel(row.last_query_at)}</td>
                <td className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{serverTimeLabel(row.last_success_at)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <div className="ds-ob-note">
        대사 동작은 시간 경과로 지우지 않습니다 · 수량 합계·매도가능수량에는 넣지 않습니다.
      </div>
    </div>
  );
}

export { RECONCILE_HALT_LABEL, RECONCILE_RUNNING_LABEL };
