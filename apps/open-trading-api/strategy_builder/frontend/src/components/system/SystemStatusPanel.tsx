"use client";

/**
 * Phase-3 system operations board.
 * N9-13 adds one aggregate line to the existing response; another timer, card,
 * or per-job polling flow was rejected.
 *
 * Status polling is visibility-aware and deliberately low-frequency. Operator
 * mutations are authorized by the WTS login session (AUTH-04); no token input
 * exists. Mutation controls still use the gateway challenge then
 * credential-validation path.
 */

import { useCallback, useEffect, useState } from "react";

import { formatKstTimestamp } from "@/lib/markets/shared/desk-format";
import {
  apiProviderLabel,
  feedSummaryState,
  socketReservationSummary,
  credentialOperationLabel,
  credentialResultLabel,
  formatCredentialSummaryDisplay,
  formatSocketLastTick,
  systemHeaderState,
  systemStateLabel,
  systemServiceLabel,
} from "./status-display";
import { BoardShell } from "@/components/board/BoardShell";
import { useDsTheme } from "@/components/board/use-ds-theme";
import {
  getSystemStatus,
  formatOperatorError,
  issueOperatorChallenge,
  manualCredentialTarget,
  validateCredentialNow,
  collectOfficialCalendarNow,
  type SystemCredential,
  type SystemStatus,
} from "@/lib/api/system-status";
import { assertWebSessionGeneration, webSessionGeneration } from "@/lib/api/web-session";

import { RealtimeKeyPanel } from "./RealtimeKeyPanel";
import { OfficialCalendarPanel } from "./OfficialCalendarPanel";
import { OrderReconcilePanel } from "./OrderReconcilePanel";

const messageOf = formatOperatorError;

function statusTone(status: string): string {
  return ["healthy", "fresh", "success", "ready", "idle", "waiting"].includes(status)
    ? "var(--ds-success)"
    : ["unavailable", "unreachable", "unhealthy", "timeout", "stale", "degraded"].includes(status)
      ? "var(--ds-danger)"
      : "var(--ds-ink-muted)";
}

function credentialLabel(item: SystemCredential): string {
  return item.credential_kind === "client_identity" ? `${item.id} · 클라이언트 식별자` : item.id;
}

function kstOrDash(value: string | null | undefined): string {
  return value ? formatKstTimestamp(value, { date: true, seconds: true }) : "—";
}

function credentialResultText(item: SystemCredential): string {
  const label = `${credentialOperationLabel(item.last_operation_class)} · ${credentialResultLabel(item.last_result_class)}`;
  if (item.last_result_class && item.last_result_class !== "success" && item.last_success_at) {
    return `${label} · 최근 성공 ${kstOrDash(item.last_success_at)}`;
  }
  return label;
}

function apiUsageClassLabel(classification: string): string {
  return classification === "estimated" ? "앱 집계" : classification === "unsupported" ? "잔여량 미제공" : "확인 필요";
}

// 모르는 호출 수는 0회가 아니라 —.
function usageCount(value: number | null | undefined): string {
  return typeof value === "number" && Number.isFinite(value) ? `${value}회` : "—";
}

export function SystemStatusPanel() {
  const [theme, toggleTheme] = useDsTheme();
  const [status, setStatus] = useState<SystemStatus | null>(null);
  const [readError, setReadError] = useState("");
  const [operatorNotice, setOperatorNotice] = useState("");
  const [validating, setValidating] = useState("");
  const [collectingCalendar, setCollectingCalendar] = useState(false);
  const [calendarNotice, setCalendarNotice] = useState("");

  const refresh = useCallback(async (signal?: AbortSignal) => {
    try {
      const next = await getSystemStatus(signal);
      if (signal?.aborted) return;
      setStatus(next);
      setReadError("");
    } catch (cause) {
      if (!signal?.aborted) {
        setReadError(messageOf(cause));
      }
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void refresh(controller.signal);
    const poll = () => {
      if (document.visibilityState === "visible") void refresh(controller.signal);
    };
    const timer = window.setInterval(poll, 15_000);
    document.addEventListener("visibilitychange", poll);
    return () => {
      controller.abort();
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", poll);
    };
  }, [refresh]);

  async function validateCredential(item: SystemCredential) {
    const target = manualCredentialTarget(item.id);
    if (!target || !window.confirm(`${credentialLabel(item)} 연결을 지금 확인할까요?`)) return;
    setValidating(item.id);
    setOperatorNotice("");
    const key = `credential-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`;
    try {
      const generation = webSessionGeneration();
      const issued = await issueOperatorChallenge({
        operation_class: "credential_validation",
        scope: { request_id: target },
        idempotency_key: key,
      });
      // 챌린지를 받는 동안 세션이 바뀌었으면 실행 단계를 보내지 않는다.
      assertWebSessionGeneration(generation);
      const result = await validateCredentialNow(target, key, issued.challenge_id);
      setOperatorNotice(`${credentialLabel(item)} · ${result.result_class ? credentialResultLabel(result.result_class) : "완료"}`);
      await refresh();
    } catch (cause) {
      setOperatorNotice(messageOf(cause));
    } finally {
      setValidating("");
    }
  }

  async function collectCalendar() {
    if (collectingCalendar) return;
    setCollectingCalendar(true);
    setCalendarNotice("");
    try {
      const key = `calendar-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`;
      const result = await collectOfficialCalendarNow(key);
      setStatus((previous) => previous ? { ...previous, official_calendar: result.official_calendar } : previous);
      setCalendarNotice(result.result_class === "in_progress" ? "이미 외부 달력을 받고 있습니다." : result.result_class === "success" ? "외부 달력을 받았습니다." : "일부 달력을 받지 못했습니다. 상세 결과를 확인해 주세요.");
    } catch (cause) {
      setCalendarNotice(messageOf(cause));
    } finally {
      setCollectingCalendar(false);
    }
  }

  const feed = status?.market_feed;
  const cycles = status?.watch_bot_cycles;
  const cycleSeconds = (us: number | null | undefined) => us == null ? "—" : `${(us / 1_000_000).toFixed(3)}초`;
  // 요약과 상세(자격증명 표)가 어긋나지 않게 같은 기준으로 센다.
  const credentialCard = formatCredentialSummaryDisplay(status?.credentials);
  // SY-01: 소켓 하나라도 오류면 시세 요약·머리줄을 낮춘다(원문 진단과 같은 사실).
  const feedState = feedSummaryState(feed);
  // D47: 머리줄도 자격증명 실패·시세 연결 오류를 같은 사실로 반영한다.
  const headerState = systemHeaderState(status?.status, feedState, status?.credentials);
  const serviceState = (name: string, state: string) => (name === "ls-market-feed" && state === "healthy" && feedState === "degraded" ? "degraded" : state);

  return (
    <BoardShell
      title="시스템 현황"
      subtitle="거래 서비스와 시세 연결 상태"
      active="/system/status"
      theme={theme}
      onToggleTheme={toggleTheme}
      status={<span className="ds-badge ds-badge--muted">{status ? `${systemStateLabel(headerState)} · 15초마다 갱신` : "동기화 중"}</span>}
    >
      <div style={{ width: "100%", maxWidth: 1500, margin: "0 auto" }}>
        {readError ? <div className="ds-card ds-negative" role="alert" style={{ padding: 12 }}>시스템 상태를 불러오지 못했습니다.</div> : null}
        <p className="ds-caption">최근 확인: {status?.checked_at ? formatKstTimestamp(status.checked_at, { date: true, seconds: true }) : "확인 중"} · 시세 {systemStateLabel(feedState)}</p>
        <section aria-label="서비스 상태" style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(180px, 1fr))", gap: 10 }}>
          {(status?.services ?? []).map((service) => (
            <article className="ds-card" key={service.name} style={{ padding: 14 }}>
              <div className="ds-stat-label">{systemServiceLabel(service.name)}</div>
              <strong style={{ color: statusTone(serviceState(service.name, service.status)) }}>{systemStateLabel(serviceState(service.name, service.status))}</strong>

            </article>
          ))}
          {status?.credentials?.length ? (
            <article className="ds-card" style={{ padding: 14 }}>
              <div className="ds-stat-label">연결 정보</div>
              <strong style={{ color: credentialCard.tone === "negative" ? "var(--ds-danger)" : credentialCard.tone === "positive" ? "var(--ds-success)" : "var(--ds-ink-muted)" }}>
                {credentialCard.text}
              </strong>
            </article>
          ) : null}
        </section>

        <details className="ds-card" style={{ padding: 14, marginTop: 14 }}><summary>관리자 진단</summary>
        {readError ? <pre style={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>{readError}</pre> : null}
        <section aria-label="서비스·시세 연결 진단" style={{ overflowX: "auto" }}>
          {[{ title: "서비스 응답", rows: status?.services ?? [] }, { title: "준비 상태 확인(연결된 서비스)", rows: status?.readiness?.dependencies ?? [] }].map((group) => group.rows.length ? (
            <div key={group.title}>
              <h3 style={{ marginBottom: 4 }}>{group.title}</h3>
              <table className="ds-table" style={{ width: "100%", minWidth: 520 }}>
                <thead><tr><th>서비스</th><th>상태</th><th>응답 코드</th><th>확인 시각</th></tr></thead>
                <tbody>{group.rows.map((probe, index) => (
                  <tr key={`${probe.name}:${index}`}><td>{systemServiceLabel(probe.name)}</td><td>{systemStateLabel(probe.status)}</td><td>{probe.http_status ?? "—"}</td><td>{kstOrDash(probe.checked_at)}</td></tr>
                ))}</tbody>
              </table>
            </div>
          ) : null)}
          {feed ? (<>
            <h3 style={{ marginBottom: 4 }}>실시간 시세 연결</h3>
            <p data-ls-socket-reservations className="ds-muted" style={{ margin: "0 0 6px" }}>{socketReservationSummary(feed.ws_sessions)}</p>
            <p className="ds-muted" style={{ margin: "0 0 6px" }}>연결 {feed.connected_sockets ?? "—"}/{feed.total_sockets ?? "—"} · 구독 {feed.subscribed ?? "—"}종목 · 최근 오류 {feed.recent_errors ?? 0}건</p>
            <table className="ds-table" style={{ width: "100%", minWidth: 620 }}>
              <thead><tr><th>연결</th><th>시장</th><th>상태</th><th>구독</th><th>마지막 시세</th><th>재연결</th><th>전달 오류</th></tr></thead>
              <tbody>{feed.sockets.map((socket) => (
                <tr key={socket.id}><td>{socket.id}</td><td>{socket.market === "kr" ? "국장" : socket.market === "us" ? "미장" : "국장·미장"}</td><td>{socket.connected ? systemStateLabel(socket.status) : "끊김"}</td><td>{socket.subscribed}/{socket.total}</td><td title={!socket.last_tick_at && socket.connected ? "연결 후 체결 수신 없음(휴장·장외 대기)" : undefined}>{formatSocketLastTick(socket.last_tick_at, socket.connected)}</td><td>{socket.reconnects}회</td><td>{socket.publish_errors}건</td></tr>
              ))}</tbody>
            </table>
          </>) : null}
        </section>
        <div className="ds-muted" style={{ fontSize: 12, whiteSpace: "nowrap", overflow: "hidden", textOverflow: "ellipsis" }}>
          워치봇 활성 {cycles?.active_jobs ?? "—"}개 · 사이클 중앙값/상위 5% {cycleSeconds(cycles?.logical_cycle_total.p50_us)}/{cycleSeconds(cycles?.logical_cycle_total.p95_us)} · 평가 중앙값/상위 5% {cycleSeconds(cycles?.evaluation_attempt_total.p50_us)}/{cycleSeconds(cycles?.evaluation_attempt_total.p95_us)}
        </div>

        <RealtimeKeyPanel feedStatus={feedState} recentErrors={feed?.recent_errors} />
        </details>
        <details className="ds-card" style={{ padding: 14, marginTop: 14 }}><summary>관리자 도구 · 수집 및 인증 상세</summary>
        <OfficialCalendarPanel status={status?.official_calendar} busy={collectingCalendar} authorized notice={calendarNotice} onCollect={() => void collectCalendar()} />
        <section className="ds-card" style={{ padding: 16, marginTop: 14 }} aria-label="AI 분석 자료 출처">
          <h2 style={{ marginTop: 0 }}>AI 분석 자료 출처</h2>
                    <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(220px, 1fr))", gap: 7 }}>
            {(status?.data_sources ?? []).map((source) => (
              <div key={source.key} className="ds-card ds-card--sunken" style={{ padding: 9 }}>
                <strong>{source.label}</strong>
                <div className="ds-muted" style={{ fontSize: 11 }}>빠질 때 영향: {source.impact || "—"}</div>
              </div>
            ))}
            {!(status?.data_sources?.length) ? <div className="ds-empty">AI 분석 자료 출처를 불러오지 못했습니다.</div> : null}
          </div>
        </section>

        <section style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(300px, 1fr))", gap: 12, marginTop: 14 }}>
          <article className="ds-card" style={{ padding: 16 }}>
            <div className="ds-stat-label">서비스 준비 상태</div>
            <h2 style={{ color: statusTone(status?.readiness.status ?? "unknown") }}>{status ? systemStateLabel(status.readiness.status) : "확인 중"}</h2>
          </article>
        </section>

        <section className="ds-card" style={{ padding: 16, marginTop: 14 }}>
          <h2 style={{ marginTop: 0 }}>API 사용량</h2>
          {(status?.api_usage ?? []).map((usage) => (
            <div key={usage.id} style={{ marginBottom: 10 }}>
              <strong>{apiProviderLabel(usage.id)}</strong> <span className="ds-badge ds-badge--muted">{apiUsageClassLabel(usage.classification)}</span>
              {usage.classification === "estimated" ? <span> · 미국 동부 기준 오늘 {usageCount(usage.et_day_calls)} · 최근 24시간 {usageCount(usage.rolling_24h_calls)} · 예상 잔여 {usageCount(usage.estimated_remaining)}</span> : null}
              <div className="ds-muted" style={{ fontSize: 12 }}>{usage.classification === "estimated" ? "앱 호출 기록 기준" : usage.classification === "unsupported" ? "잔여량 미제공" : null}</div>
            </div>
          ))}
        </section>

        <section className="ds-card" style={{ padding: 16, marginTop: 14, overflowX: "auto" }}>
          <div style={{ display: "flex", justifyContent: "space-between", gap: 12, alignItems: "end", flexWrap: "wrap" }}>
            <div><h2 style={{ margin: 0 }}>연결 정보 현황</h2><p className="ds-muted">값은 표시하지 않습니다. 자동 주기 검증은 없으며 키움은 실계좌 안전 경계로 수동 검증에서 제외됩니다.</p></div>
          </div>
          <table className="ds-table" style={{ width: "100%", minWidth: 900 }}>
            <thead><tr><th>연결 정보</th><th>소유자</th><th>설정</th><th>최근 관측</th><th>최근 결과</th><th>수동 검증</th></tr></thead>
            <tbody>{(status?.credentials ?? []).map((item) => {
              const target = manualCredentialTarget(item.id);
              const excluded = item.id.startsWith("kiwoom");
              return <tr key={`${item.owner}:${item.id}`}><td>{credentialLabel(item)}</td><td>{systemServiceLabel(item.owner)}</td><td>{item.configured ? item.masked_value || "••••" : "미설정"}</td><td>{kstOrDash(item.last_observed_at)}</td><td>{credentialResultText(item)}</td><td><button className="ds-btn ds-btn--secondary ds-btn--sm" style={{ whiteSpace: "nowrap" }} title={excluded ? "키움 실계좌에는 자동·수동 연결 확인을 실행하지 않습니다." : undefined} disabled={!target || excluded || validating !== ""} onClick={() => void validateCredential(item)}>{excluded ? "실계좌 안전 경계 — 수동 검증 제외" : validating === item.id ? "검증 중" : "지금 검증"}</button></td></tr>;
            })}</tbody>
          </table>
        </section>

        {operatorNotice ? <p role="status">{operatorNotice}</p> : null}
        </details>

        <details className="ds-card" style={{ padding: 14, marginTop: 14 }}><summary>관리자 도구 · 주문 대사·종결·재개</summary>
          <OrderReconcilePanel />
        </details>
      </div>
    </BoardShell>
  );
}
