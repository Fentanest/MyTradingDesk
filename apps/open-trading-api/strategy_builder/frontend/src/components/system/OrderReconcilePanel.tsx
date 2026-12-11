"use client";

/**
 * 관리자 대사·종결·명시 재개 패널 (PLAN §3.4, D1·D2·D3).
 *
 * 기존 웹 세션 기반 관리자 조작 경계(`RequireOperator`)만 사용한다 — 새 권한/RBAC
 * 체계를 만들지 않는다. 여기서는 전송 본문을 조립·검증하고 서버 판정을 표시한다.
 * 브라우저가 `verified: true` 를 만들지 않는다(서버가 근거 원문·해시를 검증).
 */

import { useCallback, useEffect, useState } from "react";

import {
  closeOrderReconcileOperation,
  getAdminOrderReconcileOperations,
  resumeOrderReconcile,
  runAdminOrderReconcile,
  type AdminOrderReconcileResponse,
  type AdminReconcileOperation,
  type ConnectionHaltDTO,
  type ReconcileCloseAssertion,
  type ReconcileCloseBody,
  type ReconcileMarket,
  type ReconcileResumeBody,
  type ReconcileResumeTarget,
} from "@/lib/api/order-reconcile";
import { safeReconcileLabel, serverTimeLabel } from "@/components/markets/shared/desk/order-reconcile-view";

export type ReconcileAssertionField = "order_no" | "quantity" | "filled";

export type ReconcileAssertionSpec = {
  value: ReconcileCloseAssertion;
  label: string;
  hint: string;
  required: ReconcileAssertionField[];
  quantityLabel: string;
};

export const RECONCILE_ASSERTIONS: ReconcileAssertionSpec[] = [
  {
    value: "order_found_with_number",
    label: "접수됨 — 주문번호 확인",
    hint: "정확한 주문번호와 실제 접수된 총 주문수량이 필요합니다. 체결을 만들지 않으며 예약은 유지됩니다.",
    required: ["order_no", "quantity"],
    quantityLabel: "접수 총수량",
  },
  {
    value: "no_such_order_confirmed",
    label: "주문 없음 확인",
    hint: "번호/수량을 입력하지 않습니다. 종결만으로 예약 수량/한도를 해제하지 않으며 예약 유지 중으로 표시됩니다.",
    required: [],
    quantityLabel: "",
  },
  {
    value: "cancel_confirmed",
    label: "취소됨 — 취소수량 확인",
    hint: "대상 주문번호·확인 취소수량(양수)·동반 누적 체결수량(0 포함)이 필요합니다.",
    required: ["order_no", "quantity", "filled"],
    quantityLabel: "확인 취소수량",
  },
  {
    value: "filled_qty_confirmed",
    label: "체결 N주 — 누적 체결수량 확인",
    hint: "주문번호와 확인 누적 체결수량(양수)이 필요합니다. 새로 더할 delta 가 아닙니다.",
    required: ["order_no", "quantity"],
    quantityLabel: "누적 체결수량",
  },
];

export type ReconcileCloseForm = {
  assertion: ReconcileCloseAssertion;
  evidence_ref: string;
  evidence_sha256: string;
  reason: string;
  order_no: string;
  quantity: string;
  filled: string;
};

export function emptyCloseForm(assertion: ReconcileCloseAssertion = "order_found_with_number"): ReconcileCloseForm {
  return { assertion, evidence_ref: "", evidence_sha256: "", reason: "", order_no: "", quantity: "", filled: "" };
}

function positive(value: string): boolean {
  const parsed = Number(value);
  return Number.isFinite(parsed) && parsed > 0;
}

function nonNegative(value: string): boolean {
  if (!value.trim()) return false;
  const parsed = Number(value);
  return Number.isFinite(parsed) && parsed >= 0;
}

const SHA256_HEX = /^[0-9a-f]{64}$/i;

/**
 * 서버 계약 본문을 조립한다. 브라우저 `verified` 필드는 만들지 않고,
 * `no_such_order_confirmed` 에는 번호/수량을 보내지 않는다.
 */
export function buildAdminCloseBody(form: ReconcileCloseForm): { body?: ReconcileCloseBody; error?: string } {
  const spec = RECONCILE_ASSERTIONS.find((item) => item.value === form.assertion);
  if (!spec) return { error: "종결 단언을 선택해 주세요" };
  const evidenceRef = form.evidence_ref.trim();
  const sha = form.evidence_sha256.trim();
  const reason = form.reason.trim();
  if (!evidenceRef) return { error: "근거 참조를 입력해 주세요" };
  if (!SHA256_HEX.test(sha)) return { error: "근거 SHA-256 64자리를 입력해 주세요" };
  if (!reason) return { error: "관리자 사유를 입력해 주세요" };

  const body: ReconcileCloseBody = {
    assertion: form.assertion,
    evidence_ref: evidenceRef,
    evidence_sha256: sha.toLowerCase(),
    reason,
  };
  if (spec.required.includes("order_no")) {
    const orderNo = form.order_no.trim();
    if (!orderNo) return { error: "대상 주문번호를 입력해 주세요" };
    body.order_no = orderNo;
  }
  if (spec.required.includes("quantity")) {
    if (!positive(form.quantity.trim())) return { error: `${spec.quantityLabel}를 양수로 입력해 주세요` };
    body.quantity = form.quantity.trim();
  }
  if (spec.required.includes("filled")) {
    const filled = form.filled.trim();
    if (!nonNegative(filled)) return { error: "동반 누적 체결수량을 0 이상으로 입력해 주세요" };
    body.filled = filled;
  }
  return { body };
}

export type ReconcileResumeForm = {
  target: ReconcileResumeTarget;
  scope_key: string;
  connection_key: string;
  generation: number;
  reason: string;
};

/** D1 — 서버가 준 정확한 generation 을 그대로 보낸다. */
export function buildAdminResumeBody(form: ReconcileResumeForm): { body?: ReconcileResumeBody; error?: string } {
  const reason = form.reason.trim();
  if (!reason) return { error: "관리자 재개 사유를 입력해 주세요" };
  if (!Number.isInteger(form.generation) || form.generation < 0) return { error: "재개 세대를 확인하지 못했습니다" };
  if (form.target === "symbol_lock") {
    if (!form.scope_key.trim()) return { error: "잠금 범위를 확인하지 못했습니다" };
    return { body: { target: form.target, scope_key: form.scope_key.trim(), generation: form.generation, reason } };
  }
  if (!form.connection_key.trim()) return { error: "연결 범위를 확인하지 못했습니다" };
  return { body: { target: form.target, connection_key: form.connection_key.trim(), generation: form.generation, reason } };
}

/** 관리자 목록에서 미해소·확정 재개 대기·관리자 종결·모순 재개방을 구분한다. */
export function groupAdminReconcile(payload: AdminOrderReconcileResponse) {
  const unresolved: AdminReconcileOperation[] = [];
  const resumable: AdminReconcileOperation[] = [];
  const operatorClosed: AdminReconcileOperation[] = [];
  const contradiction: AdminReconcileOperation[] = [];
  for (const op of payload.operations ?? []) {
    if (op.reconcile_status === "contradiction" || /모순/.test(op.status_label ?? "")) contradiction.push(op);
    else if (op.operator_closed) operatorClosed.push(op);
    else if (op.resumable) resumable.push(op);
    else unresolved.push(op);
  }
  return {
    unresolved,
    resumable,
    operatorClosed,
    contradiction,
    connectionHalts: (payload.connection_halts ?? []).filter((halt) => halt.halted),
    symbolLocks: (payload.symbol_locks ?? []).filter((lock) => lock.locked),
  };
}

/**
 * 재개 대상 증권사 연결 키. DTO가 준 키/provider·profile만 쓰고, 없으면 상단
 * 입력칸으로 추측하지 않는다(다른 연결 재개 방지).
 */
export function connectionHaltKey(halt: ConnectionHaltDTO): string {
  const key = halt.connection_key?.trim();
  if (key) return key;
  const provider = halt.provider?.trim();
  const profile = halt.profile?.trim();
  return provider && profile ? `${provider}|${profile}` : "";
}

export function operationStatusText(op: AdminReconcileOperation): string {  const base = safeReconcileLabel(op.status_label, "주문 결과 미확인");
  if (op.v1_reservation_release?.status_label) {
    return `${base} · ${safeReconcileLabel(op.v1_reservation_release.status_label, "예약 유지 중")}`;
  }
  if (op.reservation_status_label) return `${base} · ${safeReconcileLabel(op.reservation_status_label, "예약 유지 중")}`;
  return base;
}

type CloseDraft = Record<string, ReconcileCloseForm>;
type ReasonDraft = Record<string, string>;

export function OrderReconcilePanel() {
  const [data, setData] = useState<AdminOrderReconcileResponse | null>(null);
  const [readError, setReadError] = useState("");
  const [busy, setBusy] = useState("");
  const [notice, setNotice] = useState("");
  const [market, setMarket] = useState<ReconcileMarket>("kr");
  const [provider, setProvider] = useState("kis");
  const [profile, setProfile] = useState("prod");
  const [closeDrafts, setCloseDrafts] = useState<CloseDraft>({});
  const [resumeReasons, setResumeReasons] = useState<ReasonDraft>({});

  const load = useCallback(async (signal?: AbortSignal) => {
    try {
      const next = await getAdminOrderReconcileOperations(undefined, signal ? { signal } : undefined);
      if (signal?.aborted) return;
      setData(next);
      setReadError("");
    } catch {
      if (!signal?.aborted) setReadError("대사 목록을 불러오지 못했습니다.");
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  const groups = data ? groupAdminReconcile(data) : null;

  async function run(key: string, action: () => Promise<unknown>, done: string) {
    if (busy) return;
    setBusy(key);
    setNotice("");
    try {
      await action();
      setNotice(done);
      await load();
    } catch {
      setNotice("요청이 거부되었습니다. 근거와 현재 상태를 확인해 주세요.");
    } finally {
      setBusy("");
    }
  }

  function draftFor(operation: AdminReconcileOperation): ReconcileCloseForm {
    return closeDrafts[operation.operation_id] ?? emptyCloseForm();
  }

  function patchDraft(operation: AdminReconcileOperation, patch: Partial<ReconcileCloseForm>) {
    setCloseDrafts((prev) => ({
      ...prev,
      [operation.operation_id]: { ...(prev[operation.operation_id] ?? emptyCloseForm()), ...patch },
    }));
  }

  function closeOperation(operation: AdminReconcileOperation) {
    const built = buildAdminCloseBody(draftFor(operation));
    if (!built.body) { setNotice(built.error ?? "입력을 확인해 주세요"); return; }
    void run(
      `close:${operation.operation_id}`,
      () => closeOrderReconcileOperation(operation.operation_id, built.body!),
      "종결 근거를 기록했습니다.",
    );
  }

  function resume(target: ReconcileResumeTarget, id: string, generation: number, scopeKey?: string, connectionKey?: string) {
    const built = buildAdminResumeBody({
      target, generation,
      scope_key: scopeKey ?? "",
      connection_key: connectionKey ?? "",
      reason: resumeReasons[id] ?? "",
    });
    if (!built.body) { setNotice(built.error ?? "입력을 확인해 주세요"); return; }
    void run(`resume:${id}`, () => resumeOrderReconcile(built.body!), "관리자 재개를 요청했습니다. 서버 검증 결과를 확인해 주세요.");
  }

  const resumeField = (id: string, enabled: boolean, label: string, onResume: () => void) => (
    <div className="ds-row" style={{ gap: 6, flexWrap: "wrap" }}>
      <input
        className="ds-input"
        value={resumeReasons[id] ?? ""}
        placeholder="관리자 재개 사유"
        aria-label={label}
        onChange={(event) => setResumeReasons((prev) => ({ ...prev, [id]: event.target.value }))}
      />
      <button type="button" className="ds-btn ds-btn--sm" disabled={!enabled || busy !== ""} onClick={onResume}>명시 재개</button>
    </div>
  );

  return (
    <section className="ds-card" style={{ padding: 16, marginTop: 14 }} aria-label="주문 대사 관리자 조작" data-order-reconcile-panel="">
      <div className="ds-row" style={{ justifyContent: "space-between", alignItems: "end", flexWrap: "wrap" }}>
        <div>
          <h2 style={{ margin: 0 }}>주문 대사 · 종결 · 재개</h2>
          <p className="ds-muted" style={{ margin: "4px 0" }}>
            읽기 전용 대사만 실행하며 주문 재전송은 없습니다. 종결·재개는 기존 관리자 세션으로만 동작합니다.
          </p>
        </div>
        <button type="button" className="ds-btn" disabled={busy !== ""} onClick={() => void load()}>새로고침</button>
      </div>
      {readError ? <div className="ds-negative" role="alert" style={{ padding: 8 }}>{readError}</div> : null}
      {notice ? <p role="status">{notice}</p> : null}

      <div className="ds-row" style={{ gap: 6, flexWrap: "wrap", margin: "8px 0" }}>
        <label className="ds-data-sm">시장
          <select className="ds-input" value={market} onChange={(event) => setMarket(event.target.value as ReconcileMarket)}>
            <option value="kr">국장</option>
            <option value="us">미장</option>
          </select>
        </label>
        <label className="ds-data-sm">증권사
          <input className="ds-input" value={provider} onChange={(event) => setProvider(event.target.value)} />
        </label>
        <label className="ds-data-sm">계좌 구분
          <input className="ds-input" value={profile} onChange={(event) => setProfile(event.target.value)} />
        </label>
        <button
          type="button"
          className="ds-btn ds-btn--primary"
          disabled={busy !== ""}
          onClick={() => void run(
            "run",
            () => runAdminOrderReconcile({ provider: provider.trim(), profile: profile.trim(), market }),
            "읽기 전용 대사를 실행했습니다. 주문은 재전송되지 않습니다.",
          )}
        >
          읽기 전용 대사 실행
        </button>
      </div>

      <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(160px, 1fr))", gap: 8 }}>
        <div className="ds-card ds-card--sunken" style={{ padding: 9 }}><div className="ds-stat-label">증권사 연결 정지</div><strong>{groups?.connectionHalts.length ?? "—"}건</strong></div>
        <div className="ds-card ds-card--sunken" style={{ padding: 9 }}><div className="ds-stat-label">계좌·종목 잠금</div><strong>{groups?.symbolLocks.length ?? "—"}건</strong></div>
        <div className="ds-card ds-card--sunken" style={{ padding: 9 }}><div className="ds-stat-label">미해소</div><strong>{groups?.unresolved.length ?? "—"}건</strong></div>
        <div className="ds-card ds-card--sunken" style={{ padding: 9 }}><div className="ds-stat-label">확정 · 재개 가능</div><strong>{groups?.resumable.length ?? "—"}건</strong></div>
        <div className="ds-card ds-card--sunken" style={{ padding: 9 }}><div className="ds-stat-label">모순 재개방</div><strong>{groups?.contradiction.length ?? "—"}건</strong></div>
        <div className="ds-card ds-card--sunken" style={{ padding: 9 }}><div className="ds-stat-label">관리자 종결</div><strong>{groups?.operatorClosed.length ?? "—"}건</strong></div>
      </div>

      <h3 style={{ marginBottom: 4 }}>증권사 연결 정지(D2)</h3>
      {groups?.connectionHalts.length ? (
        <table className="ds-table" style={{ width: "100%", minWidth: 620 }}>
          <thead><tr><th>연결</th><th>사유</th><th>세대</th><th>정지 시각</th><th>재개</th></tr></thead>
          <tbody>{groups.connectionHalts.map((halt, index) => {
            const key = connectionHaltKey(halt);
            const id = key || `halt-${index}`;
            return (
              <tr key={id}>
                <td>{key || "연결 식별 미확인"}</td>
                <td>{safeReconcileLabel(halt.reason_label, "증거 손상")}</td>
                <td>{halt.generation}</td>
                <td>{serverTimeLabel(halt.halted_at)}</td>
                <td>{halt.resumable && key
                  ? resumeField(id, true, "연결 재개 사유", () => resume("connection_halt", id, halt.generation, undefined, key))
                  : key ? "재개 불가 · 원인 수리 필요" : "연결 식별 미확인 · 재개 불가"}</td>
              </tr>
            );
          })}</tbody>
        </table>
      ) : <p className="ds-muted">증권사 연결 정지 없음</p>}

      <h3 style={{ marginBottom: 4 }}>계좌·종목 잠금(D2)</h3>
      {groups?.symbolLocks.length ? (
        <table className="ds-table" style={{ width: "100%", minWidth: 720 }}>
          <thead><tr><th>종목</th><th>상태</th><th>미해소</th><th>세대</th><th>재개</th></tr></thead>
          <tbody>{groups.symbolLocks.map((lock) => (
            <tr key={lock.scope_key}>
              <td>{lock.symbol}</td>
              <td>{safeReconcileLabel(lock.status_label, "주문 결과 미확인")}</td>
              <td>{lock.unresolved_count}건</td>
              <td>{lock.generation}</td>
              <td>{lock.resumable ? resumeField(lock.scope_key, true, `${lock.symbol} 재개 사유`, () => resume("symbol_lock", lock.scope_key, lock.generation, lock.scope_key)) : "미해소 · 재개 불가"}</td>
            </tr>
          ))}</tbody>
        </table>
      ) : <p className="ds-muted">계좌·종목 잠금 없음</p>}

      <h3 style={{ marginBottom: 4 }}>미해소 · 종결 · 재개 대기</h3>
      {groups && groups.unresolved.length + groups.resumable.length + groups.operatorClosed.length + groups.contradiction.length > 0 ? (
        <div style={{ overflowX: "auto" }}>
          <table className="ds-table" style={{ width: "100%", minWidth: 980 }}>
            <thead><tr><th>동작</th><th>종목</th><th>수량</th><th>상태</th><th>최초 발생</th><th>마지막 성공</th><th>건별 증거 종결</th></tr></thead>
            <tbody>
              {[...groups.unresolved, ...groups.resumable, ...groups.contradiction, ...groups.operatorClosed].map((op) => {
                const draft = draftFor(op);
                const spec = RECONCILE_ASSERTIONS.find((item) => item.value === draft.assertion)!;
                return (
                  <tr key={op.operation_id}>
                    <td className="ds-data-sm">{op.operation_id}</td>
                    <td>{op.symbol}</td>
                    <td>{op.quantity}주</td>
                    <td>{operationStatusText(op)}</td>
                    <td className="ds-data-sm">{serverTimeLabel(op.created_at)}</td>
                    <td className="ds-data-sm">{serverTimeLabel(op.last_success_at)}</td>
                    <td>
                      <div className="ds-stack" style={{ gap: 4, minWidth: 380 }}>
                        <select
                          className="ds-input"
                          value={draft.assertion}
                          aria-label={`${op.operation_id} 종결 단언`}
                          onChange={(event) => patchDraft(op, { assertion: event.target.value as ReconcileCloseAssertion })}
                        >
                          {RECONCILE_ASSERTIONS.map((item) => <option key={item.value} value={item.value}>{item.label}</option>)}
                        </select>
                        <span className="ds-muted" style={{ fontSize: 11 }}>{spec.hint}</span>
                        {spec.required.includes("order_no") ? <input className="ds-input" placeholder="대상 주문번호" aria-label="대상 주문번호" value={draft.order_no} onChange={(event) => patchDraft(op, { order_no: event.target.value })} /> : null}
                        {spec.required.includes("quantity") ? <input className="ds-input" placeholder={spec.quantityLabel} aria-label={spec.quantityLabel} value={draft.quantity} onChange={(event) => patchDraft(op, { quantity: event.target.value })} /> : null}
                        {spec.required.includes("filled") ? <input className="ds-input" placeholder={draft.assertion === "cancel_confirmed" ? "동반 누적 체결수량(0 포함)" : "누적 체결수량"} aria-label="누적 체결수량" value={draft.filled} onChange={(event) => patchDraft(op, { filled: event.target.value })} /> : null}
                        <input className="ds-input" placeholder="근거 참조(gateway:/n18:/op:)" aria-label="근거 참조" value={draft.evidence_ref} onChange={(event) => patchDraft(op, { evidence_ref: event.target.value })} />
                        <input className="ds-input" placeholder="근거 SHA-256(64자리)" aria-label="근거 SHA-256" value={draft.evidence_sha256} onChange={(event) => patchDraft(op, { evidence_sha256: event.target.value })} />
                        <input className="ds-input" placeholder="관리자 사유" aria-label="관리자 사유" value={draft.reason} onChange={(event) => patchDraft(op, { reason: event.target.value })} />
                        <button type="button" className="ds-btn ds-btn--sm" disabled={busy !== ""} onClick={() => closeOperation(op)}>{busy === `close:${op.operation_id}` ? "기록 중" : "증거 종결 기록"}</button>
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      ) : <p className="ds-muted">표시할 대사 동작이 없습니다.</p>}
      {data ? <p className="ds-muted" style={{ fontSize: 12 }}>서버 기준 시각: {serverTimeLabel(data.server_time)}</p> : null}
    </section>
  );
}
