"use client";

/**
 * N4 계좌별 비용 오버레이 화면.
 *
 * 기본 계약은 읽기 전용으로 그대로 보여 주고 계좌 파일에는 바뀐 숫자 leaf만
 * 저장한다. 세금 수정, 기본값 복사, operator 토큰 저장, 클라이언트의
 * verification 승격은 기각했다. 복원은 patch 삭제다.
 */

import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import { pricingValue, pricingRowLabel, pricingRowAxis, pricingComponentLabel, pricingRounding } from "./pricing-display";
import { BoardShell } from "@/components/board/BoardShell";
import { useDsTheme } from "@/components/board/use-ds-theme";
import {
  getPricingSettings,
  patchPricingProfile,
  patchPricingRow,
  restoreAllPricing,
  restorePricingRow,
  type PricingMutationResult,
  type PricingSettings,
  type PricingSettingsRow,
} from "@/lib/api/pricing";
import { ApiError } from "@/lib/api/client";
import { formatOperatorError, issueOperatorChallenge } from "@/lib/api/system-status";
import { publishPricingRevision } from "@/components/portfolio/pricing-revision-sync";
import { stableAccountLabels } from "@/components/portfolio/native-display";

function editablePath(row: PricingSettingsRow): string | null {
  if (row.default.rules?.length) {
    const otherwiseIndex = row.default.rules.findIndex((rule) => rule.otherwise && rule.charge.notional_rate != null);
    if (otherwiseIndex >= 0) return `/rules/${otherwiseIndex}/charge/notional_rate`;
  }
  if (row.default.notional_rate != null || (row.owner_array === "broker_pricing" || row.owner_array === "fx_pricing") && !row.default.rules?.length) return "/notional_rate";
  if (row.default.per_share != null) return "/per_share";
  if (row.default.fixed != null) return "/fixed";
  return null;
}

function editableDefaultValue(row: PricingSettingsRow, path: string): string {
  if (path === "/notional_rate") return row.default.notional_rate ?? "";
  if (path === "/per_share") return row.default.per_share ?? "";
  if (path === "/fixed") return row.default.fixed ?? "";
  const match = path.match(/^\/rules\/(\d+)\/charge\/notional_rate$/);
  if (match) return row.default.rules?.[Number(match[1])]?.charge.notional_rate ?? "";
  return "";
}

// Load failures show only a status and the HTTP number, never the raw server/browser text.
function loadFailureText(cause: unknown): string {
  return cause instanceof ApiError ? `비용 설정 조회 실패 (HTTP ${cause.statusCode})` : "비용 설정 조회 실패";
}

export function PricingSettingsPanel() {
  const [theme, toggleTheme] = useDsTheme();
  const [settings, setSettings] = useState<PricingSettings | null>(null);
  const [selectedAccount, setSelectedAccount] = useState("");
  const [operatorToken, setOperatorToken] = useState("");
  const [drafts, setDrafts] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [loadError, setLoadError] = useState("");
  const [notice, setNotice] = useState("");
  // A write that succeeded but whose reload failed: the shown values may predate it.
  const [unconfirmed, setUnconfirmed] = useState<{ account: string; rowID: string | null } | null>(null);
  // The user's current pick and the newest load. A response is applied only
  // while it is the newest load, so a late answer for an earlier account (or
  // the initial discovery) never moves the selection or replaces the rows.
  const selectedRef = useRef("");
  const loadSeq = useRef(0);
  // Same "증권사 · 계좌 N" names as the portfolio screen; internal refs never reach the screen.
  const labelsRef = useRef<Map<string, string>>(new Map());

  const load = useCallback(async (accountRef: string, signal?: AbortSignal): Promise<"ok" | "failed" | "stale"> => {
    const seq = ++loadSeq.current;
    setLoading(true); setLoadError("");
    try {
      const next = await getPricingSettings(accountRef, signal);
      if (seq !== loadSeq.current) return "stale";
      labelsRef.current = stableAccountLabels(next.accounts, labelsRef.current);
      // Only discovery ("") adopts the server's pick (single account); an explicit pick stays the user's.
      if (accountRef === "") {
        selectedRef.current = next.selected_account_ref ?? "";
        setSelectedAccount(selectedRef.current);
      }
      setSettings(next);
      setDrafts({});
      setUnconfirmed(null);
      return "ok";
    } catch (cause) {
      if (seq !== loadSeq.current || signal?.aborted) return "stale";
      setLoadError(loadFailureText(cause));
      return "failed";
    } finally {
      if (seq === loadSeq.current) setLoading(false);
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void load("", controller.signal);
    return () => controller.abort();
  }, [load]);

  function selectAccount(value: string) {
    selectedRef.current = value;
    setSelectedAccount(value);
    void load(value);
  }

  const selectedBroker = settings?.accounts.find((account) => account.account_ref === selectedAccount)?.broker ?? "";
  // Rows belong to the account the server answered for. While another account
  // loads (or after its load fails) never show or edit them under that account.
  const selectedSettings = settings && (settings.selected_account_ref ?? "") === selectedAccount ? settings : null;
  const rows = useMemo(() => selectedSettings?.rows ?? [], [selectedSettings]);
  const locked = busy || loading;

  async function challengeFor(account: string, target: string) {
    if (!operatorToken || !account) throw new Error("계좌를 선택하고 관리자 인증을 완료하세요.");
    const idempotencyKey = `pricing-${Date.now()}-${crypto.randomUUID()}`;
    const challenge = await issueOperatorChallenge(operatorToken, {
      operation_class: "pricing_settings_update",
      scope: { request_id: `pricing:${account}:${target}` },
      idempotency_key: idempotencyKey,
    });
    return { idempotency_key: idempotencyKey, challenge_id: challenge.challenge_id };
  }

  // A write belongs to the account selected when it started. If the user has
  // moved to another account meanwhile, the result names that account and the
  // screen is not reloaded back to it.
  async function write(target: string, rowID: string | null, send: (account: string, auth: Awaited<ReturnType<typeof challengeFor>>) => Promise<PricingMutationResult>, done: string) {
    const account = selectedAccount;
    const forAccount = (text: string) => (selectedRef.current === account ? text : `${labelsRef.current.get(account) ?? "이전 계좌"} · ${text}`);
    setBusy(true); setError(""); setNotice("");
    try {
      const auth = await challengeFor(account, target);
      const result = await send(account, auth);
      publishPricingRevision(result.pricing_revision);
      setNotice(forAccount(done));
      if (selectedRef.current === account && await load(account) === "failed") setUnconfirmed({ account, rowID });
    } catch (cause) {
      setError(forAccount(formatOperatorError(cause)));
    } finally {
      setBusy(false);
    }
  }

  async function saveRow(row: PricingSettingsRow) {
    const path = editablePath(row);
    const value = drafts[row.row_id];
    if (!path || value == null || value.trim() === "") return;
    await write(row.row_id, row.row_id, (account, auth) => patchPricingRow(operatorToken, account, row.row_id, { [path]: value.trim() }, auth), "저장했습니다. 보유종목 비용 평가에 반영됩니다.");
  }

  async function restoreRow(row: PricingSettingsRow) {
    if (!window.confirm(`${pricingRowLabel(row)}의 계좌 설정을 삭제하고 기본값을 다시 따를까요?`)) return;
    await write(row.row_id, row.row_id, (account, auth) => restorePricingRow(operatorToken, account, row.row_id, auth), "기본값으로 복원했습니다.");
  }

  async function restoreAll() {
    if (!window.confirm("이 계좌의 수수료·환전 개별 설정을 모두 삭제하고 기본값을 따를까요?")) return;
    await write("__all__", null, (account, auth) => restoreAllPricing(operatorToken, account, auth), "전체 기본값으로 복원했습니다.");
  }

  async function saveKISProfile(accountType: string) {
    await write("__profile__", null, (account, auth) => patchPricingProfile(operatorToken, account, accountType, auth), "계좌 요율 유형을 저장했습니다.");
  }

  return (
    <BoardShell title="수수료 및 세금 설정" subtitle="계좌별 수수료와 적용 세금 확인" active="/settings" theme={theme} onToggleTheme={toggleTheme}
      status={<span className="ds-badge ds-badge--muted">{locked ? "처리 중" : settings?.writes_locked ? "키 변경 감지 · 설정 잠김" : "기본값 및 계좌별 설정"}</span>}>
      <div style={{ width: "100%", maxWidth: 1500, margin: "0 auto" }} data-testid="pricing-settings-panel">
        <section className="ds-card" style={{ padding: 16 }}>
          <div className="ds-row" style={{ justifyContent: "space-between", alignItems: "flex-start", flexWrap: "wrap", gap: 12 }}>
            <div>
              <h1 style={{ margin: "0 0 6px" }}>비용 기본값과 현재 적용 값</h1>
              <p className="ds-muted" style={{ margin: 0 }}>미검증 기본값은 후보로 보이지만 계산에는 쓰이지 않습니다. 세금은 법령 시행일과 근거를 확인하는 읽기 전용 행입니다.</p>
            </div>
            <div className="ds-row" style={{ flexWrap: "wrap", gap: 8 }}>
              <label>계좌 <select aria-label="비용 설정 계좌" value={selectedAccount} onChange={(event) => selectAccount(event.target.value)}>
                <option value="">계좌 선택</option>
                {(settings?.accounts ?? []).map((account) => <option key={account.account_ref} value={account.account_ref}>{labelsRef.current.get(account.account_ref) ?? account.broker_label}</option>)}
              </select></label>
              <button className="ds-btn ds-btn--utility" disabled={loading} onClick={() => void load(selectedRef.current)}>다시 조회</button>
              <details><summary>관리자 설정</summary><label>관리자 인증 토큰 <input aria-label="관리자 인증 토큰" type="password" autoComplete="off" value={operatorToken} onChange={(event) => setOperatorToken(event.target.value)} /></label>
              <button className="ds-btn ds-btn--utility" disabled={locked || !selectedAccount || !operatorToken || settings?.writes_locked} onClick={() => void restoreAll()}>전체 기본값 복원</button>
          {selectedBroker === "kis" ? <div className="ds-row" style={{ marginTop: 12, gap: 8 }}>
            <span>한투 계좌 요율 유형</span>
            <button className="ds-btn ds-btn--utility" disabled={locked || !operatorToken} onClick={() => void saveKISProfile("bankis_direct")}>BanKIS 비대면으로 확인</button>
            <button className="ds-btn ds-btn--utility" disabled={locked || !operatorToken} onClick={() => void saveKISProfile("unknown")}>미확인으로 되돌림</button>
          </div> : null}
              </details>
            </div>
          </div>
          <p className="ds-caption" data-testid="pricing-return-impact">설정을 저장하면 보유종목의 비용 평가에 반영됩니다.</p>
          {notice ? <p role="status" style={{ color: "var(--ds-positive)" }}>{notice}</p> : null}
          {loadError ? <p role="alert" className="ds-negative">{loadError}</p> : null}
          {error ? <p role="alert" className="ds-negative">{error}</p> : null}
          {(selectedSettings?.warnings ?? []).map((warning) => <p key={warning} role="alert" className="ds-negative">{warning}</p>)}
        </section>

        <section className="ds-card" style={{ marginTop: 14, padding: 16, overflowX: "auto" }}>
          <table className="ds-table" style={{ width: "100%", minWidth: 1120 }}>
            <thead><tr><th>적용 대상</th><th>비용 구분</th><th>현재 적용 값</th><th>기본값</th><th>근거</th><th>계산</th><th>시행기간</th><th>계좌별 설정</th></tr></thead>
            <tbody>{rows.map((row) => {
              const path = editablePath(row);
              const sourceURL = row.default.source_url;
              return <tr key={row.row_id} data-testid={`pricing-row-${row.row_id}`}>
                <td><strong>{pricingRowLabel(row)}</strong><div className="ds-muted">{pricingRowAxis(row)}</div></td>
                <td>{pricingComponentLabel(row.component_id)}{row.default.applicability_status === "not_applicable" ? <div className="ds-muted">비과세</div> : null}</td>
                <td>{pricingValue(row.current)}{unconfirmed && unconfirmed.account === selectedAccount && (unconfirmed.rowID ?? row.row_id) === row.row_id ? <div className="ds-muted">저장됨 · 최신 값 미확인</div> : null}</td>
                <td>{pricingValue(row.default)}</td>
                <td><span className="ds-badge ds-badge--muted">{row.evidence_badge}</span>{sourceURL ? <div><a href={sourceURL} target="_blank" rel="noreferrer">원문</a></div> : null}</td>
                <td><span className={`ds-badge ${row.current?.resolver_eligible ? "ds-badge--solid" : "ds-badge--muted"}`}>{row.calculation_badge}</span></td>
                <td>{row.default.effective_from} ~ {row.default.effective_to ?? "현재"}<div className="ds-muted">{pricingRounding(row.default)}</div></td>
                <td>{row.editable && path ? <details><summary>관리자 편집</summary><div className="ds-row" style={{ gap: 6 }}>
                  <input aria-label={`${pricingRowLabel(row)} 수정 값 (${path.includes("notional_rate") ? "소수 비율" : row.default.currency})`} title={path.includes("notional_rate") ? "소수 비율로 입력 (예: 0.001 = 0.1%)" : undefined} inputMode="decimal" value={drafts[row.row_id] ?? ""} placeholder={editableDefaultValue(row, path) || "값 입력"} onChange={(event) => setDrafts((current) => ({ ...current, [row.row_id]: event.target.value }))} />
                  <button className="ds-btn ds-btn--primary" disabled={locked || !operatorToken || !drafts[row.row_id]?.trim()} onClick={() => void saveRow(row)}>저장</button>
                  <button className="ds-btn ds-btn--utility" disabled={locked || !operatorToken} onClick={() => void restoreRow(row)}>행 복원</button>
                </div></details> : <span className="ds-muted">{row.owner_array === "market_charges" ? "세금 행 읽기 전용" : row.default.rules?.length ? "조건별 요율 설정" : "선택 계좌만 편집"}</span>}</td>
              </tr>;
            })}</tbody>
          </table>
        </section>
      </div>
    </BoardShell>
  );
}
