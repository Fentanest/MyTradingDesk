import { formatKstTimestamp } from "@/lib/markets/shared/desk-format";
import type { OfficialCalendarStatus } from "@/lib/api/system-status";

/** 출처 묶음 — 내부 수집 식별자(krx-rule-…·nxt-reg-list-…·rules_pdf.pdf)를 사용자 이름으로 바꾼다(SW-P16-F1 SY-05). */
const SOURCE_GROUPS: readonly { match: RegExp; label: (year?: string) => string }[] = [
  { match: /^krx\/(\d{4})$/, label: (year) => `한국거래소 ${year}년` },
  { match: /^nxt\/(\d{4})$/, label: (year) => `넥스트레이드 ${year}년` },
  { match: /^nyse\/(\d{4})$/, label: (year) => `뉴욕증권거래소 ${year}년` },
  { match: /^nasdaq\/(\d{4})$/, label: (year) => `나스닥 ${year}년` },
  { match: /^krx-annual-(\d{4})$/, label: (year) => `한국거래소 ${year}년 휴장일` },
  { match: /^kasi-annual-(\d{4})$/, label: (year) => `천문연구원 ${year}년 공휴일` },
  { match: /^kasi-publication-(\d{4})$/, label: (year) => `천문연구원 ${year}년 월력요항` },
  { match: /^krx-monitor-closures$/, label: () => "한국거래소 임시 휴장 공지" },
  { match: /^krx-monitor-times$/, label: () => "한국거래소 매매시간 변경 공지" },
  { match: /^krx-rule-/, label: () => "한국거래소 규정" },
  { match: /^nxt-bylaw$/, label: () => "넥스트레이드 업무규정 시행세칙" },
  { match: /^rules_pdf\.pdf$/, label: () => "넥스트레이드 업무규정 문서" },
  { match: /^nxt-reg-list-/, label: () => "넥스트레이드 규정 목록" },
  { match: /^nxt-list-/, label: () => "넥스트레이드 공지 목록" },
  { match: /^nxt-notice-/, label: () => "넥스트레이드 공지" },
  { match: /^nxt-file-/, label: () => "넥스트레이드 공지 첨부" },
];

/** 출처 이름 목록 — 같은 묶음이 여러 개면 나온 순서로 번호를 붙인다(연도 묶음은 연도로 구분). */
export function officialSourceLabels(ids: readonly string[]): string[] {
  const seen = new Map<string, number>();
  return ids.map((id) => {
    const group = SOURCE_GROUPS.find((candidate) => candidate.match.test(id));
    if (!group) return "기타 출처";
    const year = id.match(group.match)?.[1];
    const base = group.label(year);
    if (year) return base;
    const total = ids.filter((other) => group.match.test(other)).length;
    const n = (seen.get(base) ?? 0) + 1;
    seen.set(base, n);
    return total > 1 ? `${base} ${n}` : base;
  });
}

export function officialSourceStateLabel(state: string | undefined): string {
  if (state === "verified") return "성공";
  if (state === "held") return "미확인";
  if (state === "stale") return "오래됨";
  if (state === "transient") return "실패 (일시 오류 · 다음 받기 때 다시 시도)";
  if (state === "semantic") return "실패 (내용 확인 안 됨)";
  return "실패";
}

/** Collection diagnostics only; successful collection is not order permission. */
export function OfficialCalendarPanel({ status, busy, authorized, notice, onCollect }: {
  status?: OfficialCalendarStatus;
  busy: boolean;
  authorized: boolean;
  notice: string;
  onCollect: () => void;
}) {
  const timestamp = (value?: string | null) => value ? formatKstTimestamp(value, { date: true, seconds: true }) : "—";
  const entries = Object.entries(status?.sources ?? {});
  const labels = officialSourceLabels(entries.map(([id]) => id));
  return (
    <section className="ds-card" style={{ padding: 16, marginTop: 14, overflowX: "auto" }} aria-label="외부 달력 받기">
      <h2 style={{ marginTop: 0 }}>공식 달력</h2>
      <p className="ds-muted">최근 시도 {timestamp(status?.last_attempt)} · 이번 받기 성공 {entries.filter(([, source]) => source.state === "verified").length}/{entries.length}곳 · 모든 외부 범위를 한꺼번에 받은 마지막 시각 {timestamp(status?.last_success)}</p>
      <button className="ds-btn" disabled={!authorized || busy || status?.running} onClick={onCollect}>
        {busy || status?.running ? "외부 달력 받는 중" : "외부 달력 지금 받기"}
      </button>
      {!authorized ? <p className="ds-caption">관리자 인증 필요</p> : null}
      {notice ? <p role="status">{notice}</p> : null}
      <table className="ds-table" style={{ width: "100%" }}>
        <thead><tr><th>외부 범위</th><th>최근 결과</th><th>마지막 유효 확인 (한국 시각)</th></tr></thead>
        <tbody>{entries.map(([id, source], index) => (
          <tr key={id}><td>{labels[index]}</td><td>{officialSourceStateLabel(source.state)}</td><td>{timestamp(source.last_success)}</td></tr>
        ))}</tbody>
      </table>
      {!Object.keys(status?.sources ?? {}).length ? <p className="ds-muted">받기 결과가 아직 없습니다.</p> : null}
    </section>
  );
}
