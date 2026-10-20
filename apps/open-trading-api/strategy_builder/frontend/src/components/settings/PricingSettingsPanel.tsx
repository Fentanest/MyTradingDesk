"use client";

/**
 * N4 계좌별 비용 오버레이 화면.
 *
 * 기본 계약은 읽기 전용으로 그대로 보여 주고 계좌 파일에는 바뀐 숫자 leaf만
 * 저장한다. 세금 수정, 기본값 복사, operator 토큰 저장, 클라이언트의
 * verification 승격은 기각했다. 복원은 patch 삭제다.
 */

import { useCallback, useEffect, useMemo, useState } from "react";

import { pricingValue, pricingRowLabel, pricingRowAxis, pricingComponentLabel, pricingRounding } from "./pricing-display";
import { BoardShell } from "@/components/board/BoardShell";
import { useDsTheme } from "@/components/board/use-ds-theme";
import {
  getPricingSettings,
  patchPricingProfile,
  patchPricingRow,
  restoreAllPricing,
  restorePricingRow,
  type PricingSettings,
  type PricingSettingsRow,
} from "@/lib/api/pricing";
import { formatOperatorError, issueOperatorChallenge } from "@/lib/api/system-status";
import { publishPricingRevision } from "@/components/portfolio/pricing-revision-sync";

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

export function PricingSettingsPanel() {
  const [theme, toggleTheme] = useDsTheme();
  const [settings, setSettings] = useState<PricingSettings | null>(null);
  const [selectedAccount, setSelectedAccount] = useState("");
  const [operatorToken, setOperatorToken] = useState("");
  const [drafts, setDrafts] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const load = useCallback(async (accountRef = selectedAccount, signal?: AbortSignal) => {
    const next = await getPricingSettings(accountRef, signal);
    setSettings(next);
    setSelectedAccount(next.selected_account_ref ?? accountRef);
    setDrafts({});
    return next;
  }, [selectedAccount]);

  useEffect(() => {
    const controller = new AbortController();
    setBusy(true);
    void load("", controller.signal)
      .catch((cause) => { if (!controller.signal.aborted) setError(formatOperatorError(cause)); })
      .finally(() => { if (!controller.signal.aborted) setBusy(false); });
    return () => controller.abort();
  }, []); // eslint-disable-line react-hooks/exhaustive-deps -- initial account discovery runs once

  const selectedBroker = settings?.accounts.find((account) => account.account_ref === selectedAccount)?.broker ?? "";
  // Rows belong to the account the server answered for. While another account
  // loads (or after its load fails) never show or edit them under that account.
  const selectedSettings = settings && (settings.selected_account_ref ?? "") === selectedAccount ? settings : null;
  const rows = useMemo(() => selectedSettings?.rows ?? [], [selectedSettings]);

  async function challengeFor(target: string) {
    if (!operatorToken || !selectedAccount) throw new Error("계좌를 선택하고 관리자 인증을 완료하세요.");
    const idempotencyKey = `pricing-${Date.now()}-${crypto.randomUUID()}`;
    const challenge = await issueOperatorChallenge(operatorToken, {
      operation_class: "pricing_settings_update",
      scope: { request_id: `pricing:${selectedAccount}:${target}` },
      idempotency_key: idempotencyKey,
    });
    return { idempotency_key: idempotencyKey, challenge_id: challenge.challenge_id };
  }

  async function saveRow(row: PricingSettingsRow) {
    const path = editablePath(row);
    const value = drafts[row.row_id];
    if (!path || value == null || value.trim() === "") return;
    setBusy(true); setError(""); setNotice("");
    try {
      const auth = await challengeFor(row.row_id);
      const result = await patchPricingRow(operatorToken, selectedAccount, row.row_id, { [path]: value.trim() }, auth);
      publishPricingRevision(result.pricing_revision);
      await load(selectedAccount);
      setNotice("저장했습니다. 보유종목 비용 평가에 반영됩니다.");
    } catch (cause) {
      setError(formatOperatorError(cause));
    } finally {
      setBusy(false);
    }
  }

  async function restoreRow(row: PricingSettingsRow) {
    if (!window.confirm(`${pricingRowLabel(row)}의 계좌 설정을 삭제하고 기본값을 다시 따를까요?`)) return;
    setBusy(true); setError(""); setNotice("");
    try {
      const auth = await challengeFor(row.row_id);
      const result = await restorePricingRow(operatorToken, selectedAccount, row.row_id, auth);
      publishPricingRevision(result.pricing_revision);
      await load(selectedAccount);
      setNotice("기본값으로 복원했습니다.");
    } catch (cause) {
      setError(formatOperatorError(cause));
    } finally {
      setBusy(false);
    }
  }

  async function restoreAll() {
    if (!window.confirm("이 계좌의 수수료·환전 개별 설정을 모두 삭제하고 기본값을 따를까요?")) return;
    setBusy(true); setError(""); setNotice("");
    try {
      const auth = await challengeFor("__all__");
      const result = await restoreAllPricing(operatorToken, selectedAccount, auth);
      publishPricingRevision(result.pricing_revision);
      await load(selectedAccount);
      setNotice("전체 기본값으로 복원했습니다.");
    } catch (cause) {
      setError(formatOperatorError(cause));
    } finally {
      setBusy(false);
    }
  }

  async function saveKISProfile(accountType: string) {
    setBusy(true); setError(""); setNotice("");
    try {
      const auth = await challengeFor("__profile__");
      const result = await patchPricingProfile(operatorToken, selectedAccount, accountType, auth);
      publishPricingRevision(result.pricing_revision);
      await load(selectedAccount);
      setNotice("계좌 요율 유형을 저장했습니다.");
    } catch (cause) {
      setError(formatOperatorError(cause));
    } finally {
      setBusy(false);
    }
  }

  return (
    <BoardShell title="수수료 및 세금 설정" subtitle="계좌별 수수료와 적용 세금 확인" active="/settings" theme={theme} onToggleTheme={toggleTheme}
      status={<span className="ds-badge ds-badge--muted">{busy ? "처리 중" : settings?.writes_locked ? "키 변경 감지 · 설정 잠김" : "기본값 및 계좌별 설정"}</span>}>
      <div style={{ width: "100%", maxWidth: 1500, margin: "0 auto" }} data-testid="pricing-settings-panel">
        <section className="ds-card" style={{ padding: 16 }}>
          <div className="ds-row" style={{ justifyContent: "space-between", alignItems: "flex-start", flexWrap: "wrap", gap: 12 }}>
            <div>
              <h1 style={{ margin: "0 0 6px" }}>비용 기본값과 현재 적용 값</h1>
              <p className="ds-muted" style={{ margin: 0 }}>미검증 기본값은 후보로 보이지만 계산에는 쓰이지 않습니다. 세금은 법령 시행일과 근거를 확인하는 읽기 전용 행입니다.</p>
            </div>
            <div className="ds-row" style={{ flexWrap: "wrap", gap: 8 }}>
              <label>계좌 <select aria-label="비용 설정 계좌" value={selectedAccount} onChange={(event) => { const value = event.target.value; setSelectedAccount(value); setBusy(true); void load(value).catch((cause) => setError(formatOperatorError(cause))).finally(() => setBusy(false)); }}>
                <option value="">계좌 선택</option>
                {(settings?.accounts ?? []).map((account) => <option key={account.account_ref} value={account.account_ref}>{account.broker_label} · {account.account_ref}</option>)}
              </select></label>
              <details><summary>관리자 설정</summary><label>관리자 인증 토큰 <input aria-label="관리자 인증 토큰" type="password" autoComplete="off" value={operatorToken} onChange={(event) => setOperatorToken(event.target.value)} /></label>
              <button className="ds-btn ds-btn--utility" disabled={busy || !selectedAccount || !operatorToken || settings?.writes_locked} onClick={() => void restoreAll()}>전체 기본값 복원</button>
          {selectedBroker === "kis" ? <div className="ds-row" style={{ marginTop: 12, gap: 8 }}>
            <span>한투 계좌 요율 유형</span>
            <button className="ds-btn ds-btn--utility" disabled={busy || !operatorToken} onClick={() => void saveKISProfile("bankis_direct")}>BanKIS 비대면으로 확인</button>
            <button className="ds-btn ds-btn--utility" disabled={busy || !operatorToken} onClick={() => void saveKISProfile("unknown")}>미확인으로 되돌림</button>
          </div> : null}
              </details>
            </div>
          </div>
          <p className="ds-caption" data-testid="pricing-return-impact">설정을 저장하면 보유종목의 비용 평가에 반영됩니다.</p>
          {notice ? <p role="status" style={{ color: "var(--ds-positive)" }}>{notice}</p> : null}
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
                <td>{pricingValue(row.current)}</td>
                <td>{pricingValue(row.default)}</td>
                <td><span className="ds-badge ds-badge--muted">{row.evidence_badge}</span>{sourceURL ? <div><a href={sourceURL} target="_blank" rel="noreferrer">원문</a></div> : null}</td>
                <td><span className={`ds-badge ${row.current?.resolver_eligible ? "ds-badge--solid" : "ds-badge--muted"}`}>{row.calculation_badge}</span></td>
                <td>{row.default.effective_from} ~ {row.default.effective_to ?? "현재"}<div className="ds-muted">{pricingRounding(row.default)}</div></td>
                <td>{row.editable && path ? <details><summary>관리자 편집</summary><div className="ds-row" style={{ gap: 6 }}>
                  <input aria-label={`${pricingRowLabel(row)} 수정 값 (${path.includes("notional_rate") ? "소수 비율" : row.default.currency})`} title={path.includes("notional_rate") ? "소수 비율로 입력 (예: 0.001 = 0.1%)" : undefined} inputMode="decimal" value={drafts[row.row_id] ?? ""} placeholder={editableDefaultValue(row, path) || "값 입력"} onChange={(event) => setDrafts((current) => ({ ...current, [row.row_id]: event.target.value }))} />
                  <button className="ds-btn ds-btn--primary" disabled={busy || !operatorToken || !drafts[row.row_id]?.trim()} onClick={() => void saveRow(row)}>저장</button>
                  <button className="ds-btn ds-btn--utility" disabled={busy || !operatorToken} onClick={() => void restoreRow(row)}>행 복원</button>
                </div></details> : <span className="ds-muted">{row.owner_array === "market_charges" ? "세금 행 읽기 전용" : row.default.rules?.length ? "조건별 요율 설정" : "선택 계좌만 편집"}</span>}</td>
              </tr>;
            })}</tbody>
          </table>
        </section>
      </div>
    </BoardShell>
  );
}
