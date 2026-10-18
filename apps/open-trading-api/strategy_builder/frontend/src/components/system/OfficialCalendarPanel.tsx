import { formatKstTimestamp } from "@/lib/markets/shared/desk-format";
import type { OfficialCalendarStatus } from "@/lib/api/system-status";

/** Collection diagnostics only; successful collection is not order permission. */
export function OfficialCalendarPanel({ status, busy, authorized, notice, onCollect }: {
  status?: OfficialCalendarStatus;
  busy: boolean;
  authorized: boolean;
  notice: string;
  onCollect: () => void;
}) {
  const timestamp = (value?: string | null) => value ? formatKstTimestamp(value, { date: true, seconds: true }) : "—";
  return (
    <section className="ds-card" style={{ padding: 16, marginTop: 14, overflowX: "auto" }} aria-label="외부 달력 받기">
      <h2 style={{ marginTop: 0 }}>공식 달력</h2>
      <p className="ds-muted">최근 시도 {timestamp(status?.last_attempt)} · 마지막 다운로드 성공 {timestamp(status?.last_success)}</p>
      <button className="ds-btn" disabled={!authorized || busy || status?.running} onClick={onCollect}>
        {busy || status?.running ? "외부 달력 받는 중" : "외부 달력 지금 받기"}
      </button>
      {!authorized ? <p className="ds-caption">아래 자격증명 현황에서 운영자 토큰을 입력해 주세요.</p> : null}
      {notice ? <p role="status">{notice}</p> : null}
      <table className="ds-table" style={{ width: "100%" }}>
        <thead><tr><th>외부 범위</th><th>최근 결과</th><th>마지막 valid 확인 (한국 시각)</th></tr></thead>
        <tbody>{Object.entries(status?.sources ?? {}).map(([id, source]) => (
          <tr key={id}><td>{id}</td><td>{source.state === "verified" ? "성공" : `실패 (${source.state})`}</td><td>{timestamp(source.last_success)}</td></tr>
        ))}</tbody>
      </table>
      {!Object.keys(status?.sources ?? {}).length ? <p className="ds-muted">받기 결과가 아직 없습니다.</p> : null}
    </section>
  );
}
