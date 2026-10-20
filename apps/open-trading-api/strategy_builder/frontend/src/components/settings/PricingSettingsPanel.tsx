"use client";

/**
 * N4 계좌별 비용 오버레이 화면.
 *
 * 기본 계약은 읽기 전용으로 그대로 보여 주고 계좌 파일에는 바뀐 숫자 leaf만
 * 저장한다. 세금 수정, 기본값 복사, operator 토큰 저장, 클라이언트의
 * verification 승격은 기각했다. 복원은 patch 삭제다.
 */

import { Fragment, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";

import { pricingValue, pricingRowLabel, pricingRowAxis, pricingComponentLabel, pricingRounding } from "./pricing-display";
import { BoardShell } from "@/components/board/BoardShell";
import { useDsTheme } from "@/components/board/use-ds-theme";
import {
  getPricingSettings,
  patchPricingProfile,
  patchPricingRow,
  restoreAllPricing,
  restorePricingRow,
  type PricingChargeFields,
  type PricingMutationResult,
  type PricingSettings,
  type PricingSettingsRow,
} from "@/lib/api/pricing";
import { ApiError } from "@/lib/api/client";
import { formatOperatorError, issueOperatorChallenge } from "@/lib/api/system-status";
import { publishPricingRevision } from "@/components/portfolio/pricing-revision-sync";
import { stableAccountLabels } from "@/components/portfolio/native-display";
import { ChevronDown } from "@/generated/frontend-shared/ui/icons";
import { useViewportMode } from "@/hooks/useViewportMode";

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

// Meaning comes from the gateway's badge codes. The badge strings are read only
// for responses without codes (older gateway); anything unknown is shown as received.
const calculationCodeText: Record<string, string> = {
  applied: "계산에 사용",
  observed: "계좌 실측 값 · 계산에 사용",
  unverified: "수수료 미확인 — 계산에서 제외",
  not_applicable: "증권사 고객 부과 표기 없음 — 계산에서 제외",
  fund_tax_type_unavailable: "ETF·ETN 과세 구분 미확인 — 계산에서 제외",
  commission_only_tax_unavailable: "수수료 계산 · 과세 유형 미확인",
  kis_account_type_required: "계좌 요율 유형 미지정 — 계산에서 제외",
};
const legacyCalculationCode: Record<string, string> = {
  "계산 사용": "applied", "계좌 실측 · 계산 사용": "observed", "미검증 · 계산 미사용": "unverified",
  "시장 일정 · 지원 증권사 고객 비용 미적용": "not_applicable", "과세 유형 확인 전 계산 보류": "fund_tax_type_unavailable",
  "계좌 유형 확인 전 계산 보류": "kis_account_type_required",
};
const evidenceCodeText: Record<string, string> = { official: "공식 공시", corroborated: "교차 확인", user_provided: "사용자 입력", secondary: "비공식 출처" };
const legacyEvidenceCode: Record<string, string> = { 공식: "official", 교차확인: "corroborated", 사용자제공: "user_provided", "2차출처": "secondary" };
export const pricingCalculationCode = (row: Pick<PricingSettingsRow, "calculation_badge" | "calculation_badge_code">) =>
  row.calculation_badge_code || legacyCalculationCode[row.calculation_badge] || "";
export const pricingCalculationText = (row: Pick<PricingSettingsRow, "calculation_badge" | "calculation_badge_code">) =>
  calculationCodeText[pricingCalculationCode(row)] ?? row.calculation_badge;
export const pricingEvidenceText = (row: Pick<PricingSettingsRow, "evidence_badge" | "evidence_badge_code">) =>
  evidenceCodeText[row.evidence_badge_code || legacyEvidenceCode[row.evidence_badge] || ""] ?? row.evidence_badge;
function defaultText(fields: PricingChargeFields): string {
  const hasValue = fields.applicability_status === "not_applicable" || fields.notional_rate != null || fields.per_share != null || fields.fixed != null || !!fields.rules?.length;
  return hasValue ? pricingValue(fields) : "공시 값 없음";
}
// Why a row has no edit control, in user terms.
export function pricingEditNote(row: PricingSettingsRow, hasAccount: boolean, accountConfirmed = true): string {
  if (row.owner_array === "market_charges") return "세금·제도 비용 · 변경 불가";
  if (row.default.rules?.length) return "조건별 요율 · 변경 불가";
  if (hasAccount && !accountConfirmed) return "계좌 확인 후 변경";
  if (!row.editable) return hasAccount ? "다른 증권사용" : "계좌 선택 후 변경";
  return "변경 불가";
}

// The account list state next to the picker; the rate table is shown regardless.
export function pricingAccountListNote(settings: Pick<PricingSettings, "accounts" | "accounts_status">): string {
  if (settings.accounts_status === "unavailable") return "계좌 목록 미확인";
  if (settings.accounts_status === "partial") return "일부 계좌 목록 미확인";
  return settings.accounts_status === "available" && settings.accounts.length === 0 ? "계좌 0개" : "";
}

type AccountMessage = { account: string; text: string };

// Load failures show only a status and the HTTP number, never the raw server/browser text.
function loadFailureText(cause: unknown): string {
  if (cause instanceof ApiError && cause.payload?.code === "accounts_unavailable") return "계좌 목록 미확인";
  return cause instanceof ApiError ? `비용 설정 조회 실패 (HTTP ${cause.statusCode})` : "비용 설정 조회 실패";
}

export function PricingSettingsPanel() {
  const [theme, toggleTheme] = useDsTheme();
  const viewportMode = useViewportMode();
  const [settings, setSettings] = useState<PricingSettings | null>(null);
  const [selectedAccount, setSelectedAccount] = useState("");
  const [operatorToken, setOperatorToken] = useState("");
  const [drafts, setDrafts] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);
  const [loading, setLoading] = useState(false);
  // Write results keep the account they belong to; another account's result is shown with its name.
  const [error, setError] = useState<AccountMessage | null>(null);
  const [loadError, setLoadError] = useState("");
  const [notice, setNotice] = useState<AccountMessage | null>(null);
  // Per account: rows saved since its last successful load ("all" for account-wide writes).
  // The shown values may predate those saves until that account loads again.
  const [unconfirmed, setUnconfirmed] = useState<Record<string, string[] | "all">>({});
  // The user's current pick and the newest load. A response is applied only
  // while it is the newest load, so a late answer for an earlier account (or
  // the initial discovery) never moves the selection or replaces the rows.
  const selectedRef = useRef("");
  const loadSeq = useRef(0);
  // One clock for load starts and successful writes. A load confirms an account's
  // saves only if it started after that account's last successful write.
  const clock = useRef(0);
  const savedAt = useRef<Record<string, number>>({});
  // Same "증권사 · 계좌 N" names as the portfolio screen; internal refs never reach the screen.
  const labelsRef = useRef<Map<string, string>>(new Map());

  const load = useCallback(async (accountRef: string, signal?: AbortSignal): Promise<"ok" | "failed" | "stale"> => {
    const seq = ++loadSeq.current;
    const startedAt = ++clock.current;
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
      const loaded = next.selected_account_ref ?? "";
      if (startedAt > (savedAt.current[loaded] ?? 0)) setUnconfirmed((current) => { const rest = { ...current }; delete rest[loaded]; return rest; });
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

  function scopedMessage(message: AccountMessage): string {
    return message.account === selectedAccount ? message.text : `${labelsRef.current.get(message.account) ?? "이전 계좌"} · ${message.text}`;
  }

  function selectAccount(value: string) {
    selectedRef.current = value;
    setSelectedAccount(value);
    void load(value);
  }

  // Account-specific values and every write need the response to be for the selected account.
  const accountConfirmed = !!settings && (settings.selected_account_ref ?? "") === selectedAccount;
  const selectedBroker = settings && accountConfirmed ? settings.accounts.find((account) => account.account_ref === selectedAccount)?.broker ?? "" : "";
  // The rate table: rows answered for the selected account, or the account-independent
  // default rows sent with an unconfirmed account list. Another account's rows are never
  // shown under this one while it loads or after its load fails.
  const selectedSettings = settings && ((settings.selected_account_ref ?? "") === selectedAccount || settings.accounts_status === "unavailable") ? settings : null;
  const rows = useMemo(() => selectedSettings?.rows ?? [], [selectedSettings]);
  const locked = busy || loading;
  const accountNote = settings ? pricingAccountListNote(settings) : "";
  const adminRef = useRef<HTMLDetailsElement>(null);
  const profileRef = useRef<HTMLDivElement>(null);
  // Shortcut from a "요율 유형 미지정" row to the account rate-type control in the admin area.
  function openKISProfile() {
    if (adminRef.current) adminRef.current.open = true;
    profileRef.current?.scrollIntoView({ block: "center" });
    profileRef.current?.querySelector("button")?.focus();
  }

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
    setBusy(true); setError(null); setNotice(null);
    try {
      const auth = await challengeFor(account, target);
      const result = await send(account, auth);
      publishPricingRevision(result.pricing_revision);
      savedAt.current[account] = ++clock.current;
      setNotice({ account, text: done });
      setUnconfirmed((current) => {
        const previous = current[account] ?? [];
        return { ...current, [account]: rowID == null || previous === "all" ? "all" : [...previous.filter((id) => id !== rowID), rowID] };
      });
      if (selectedRef.current === account) await load(account);
    } catch (cause) {
      setError({ account, text: formatOperatorError(cause) });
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

  function rowCells(row: PricingSettingsRow) {
    const path = editablePath(row);
    const sourceURL = row.default.source_url;
    const pending = unconfirmed[selectedAccount];
    const rowUnconfirmed = pending === "all" || !!pending?.includes(row.row_id);
    return {
      target: <><strong>{pricingRowLabel(row)}</strong><div className="ds-muted">{pricingRowAxis(row)}</div></>,
      component: <>{pricingComponentLabel(row.component_id)}{row.default.applicability_status === "not_applicable" ? <div className="ds-muted">비과세</div> : null}</>,
      current: <><span data-testid="pricing-current">{accountConfirmed ? pricingValue(row.current) : "계좌 미확인"}</span>{rowUnconfirmed ? <div className="ds-muted">저장됨 · 최신 값 미확인</div> : null}</>,
      defaultValue: defaultText(row.default),
      evidence: <span className="ds-row" style={{ gap: 6, alignItems: "center", flexWrap: "wrap" }}><span className="ds-badge ds-badge--muted">{pricingEvidenceText(row)}</span>{sourceURL ? <a className="ds-link" href={sourceURL} target="_blank" rel="noreferrer">공시 원문 ↗</a> : null}</span>,
      calculation: <><span className={`ds-badge ${row.current?.resolver_eligible ? "ds-badge--solid" : "ds-badge--muted"}`} style={{ whiteSpace: "normal", height: "auto" }}>{pricingCalculationText(row)}</span>{pricingCalculationCode(row) === "kis_account_type_required" && selectedBroker === "kis" ? <div><button type="button" className="ds-link" style={{ background: "none", border: 0, padding: 0, cursor: "pointer" }} onClick={openKISProfile}>요율 유형 지정</button></div> : null}</>,
      period: <>{row.default.effective_from} ~ {row.default.effective_to ?? "현재"}<div className="ds-muted">{pricingRounding(row.default)}</div></>,
      edit: accountConfirmed && row.editable && path ? <details><summary className="ds-btn ds-btn--utility ds-btn--sm" style={{ listStyle: "none" }}>값 변경 <ChevronDown className="ds-icon ds-icon--sm" aria-hidden="true" /></summary><div className="ds-row" style={{ gap: 6, marginTop: 6, flexWrap: "wrap" }}>
        <input className="ds-input" aria-label={`${pricingRowLabel(row)} 수정 값 (${path.includes("notional_rate") ? "소수 비율" : row.default.currency})`} title={path.includes("notional_rate") ? "소수 비율로 입력 (예: 0.001 = 0.1%)" : undefined} inputMode="decimal" value={drafts[row.row_id] ?? ""} placeholder={editableDefaultValue(row, path) || "값 입력"} onChange={(event) => setDrafts((current) => ({ ...current, [row.row_id]: event.target.value }))} />
        <button className="ds-btn ds-btn--primary" disabled={locked || !operatorToken || !drafts[row.row_id]?.trim()} onClick={() => void saveRow(row)}>저장</button>
        <button className="ds-btn ds-btn--utility" disabled={locked || !operatorToken} onClick={() => void restoreRow(row)}>행 복원</button>
      </div></details> : <span className="ds-muted">{pricingEditNote(row, !!selectedAccount, accountConfirmed)}</span>,
    };
  }

  const statusText = locked ? "처리 중" : settings?.writes_locked ? "키 변경 감지 · 설정 잠김" : "";

  return (
    <BoardShell title="수수료 및 세금 설정" subtitle="계좌별 수수료와 적용 세금 확인" active="/settings" theme={theme} onToggleTheme={toggleTheme}
      status={statusText ? <span className="ds-badge ds-badge--muted">{statusText}</span> : null}>
      <div style={{ width: "100%", maxWidth: 1500, margin: "0 auto" }} data-testid="pricing-settings-panel">
        <section className="ds-card" style={{ padding: 16 }}>
          <div className="ds-row" style={{ justifyContent: "space-between", alignItems: "flex-start", flexWrap: "wrap", gap: 12 }}>
            <div>
              <h1 style={{ margin: "0 0 6px" }}>비용 기본값과 현재 적용 값</h1>
              <p className="ds-muted" style={{ margin: 0 }}>보유종목 비용 계산에 쓰는 수수료와 세금입니다. 공시로 확인되지 않은 값은 계산에서 제외됩니다.</p>
            </div>
            <div className="ds-row" style={{ flexWrap: "wrap", gap: 8, alignItems: "center" }}>
              <label className="ds-row" style={{ gap: 6, alignItems: "center", whiteSpace: "nowrap" }}>계좌 <select className="ds-select" aria-label="비용 설정 계좌" value={selectedAccount} onChange={(event) => selectAccount(event.target.value)}>
                <option value="">계좌 선택</option>
                {selectedAccount && !(settings?.accounts ?? []).some((account) => account.account_ref === selectedAccount) ? <option value={selectedAccount}>{labelsRef.current.get(selectedAccount) ?? "이전 계좌"}</option> : null}
                {(settings?.accounts ?? []).map((account) => <option key={account.account_ref} value={account.account_ref}>{labelsRef.current.get(account.account_ref) ?? account.broker_label}</option>)}
              </select></label>
              {accountNote ? <span className={settings?.accounts_status === "unavailable" ? "ds-negative" : "ds-caption"} data-testid="pricing-account-note">{accountNote}</span> : null}
              <button className="ds-btn ds-btn--utility" disabled={loading} onClick={() => void load(selectedRef.current)}>다시 조회</button>
              <details ref={adminRef}>
                <summary className="ds-btn ds-btn--utility" style={{ listStyle: "none" }}>관리자 설정 <ChevronDown className="ds-icon ds-icon--sm" aria-hidden="true" /></summary>
                <div className="ds-field" style={{ marginTop: 8, gap: 8 }}>
                  <label className="ds-field">관리자 인증 토큰<input className="ds-input" aria-label="관리자 인증 토큰" type="password" autoComplete="off" value={operatorToken} onChange={(event) => setOperatorToken(event.target.value)} /></label>
                  <button className="ds-btn ds-btn--utility" disabled={locked || !selectedAccount || !accountConfirmed || !operatorToken || settings?.writes_locked} onClick={() => void restoreAll()}>전체 기본값 복원</button>
                  {selectedBroker === "kis" ? <div ref={profileRef} className="ds-row" style={{ gap: 8, flexWrap: "wrap", alignItems: "center" }}>
                    <span>한투 계좌 요율 유형</span>
                    <button className="ds-btn ds-btn--utility" disabled={locked || !operatorToken} onClick={() => void saveKISProfile("bankis_direct")}>BanKIS 비대면으로 확인</button>
                    <button className="ds-btn ds-btn--utility" disabled={locked || !operatorToken} onClick={() => void saveKISProfile("unknown")}>미확인으로 되돌림</button>
                  </div> : null}
                </div>
              </details>
            </div>
          </div>
          <p className="ds-caption" data-testid="pricing-return-impact">설정을 저장하면 보유종목의 비용 평가에 반영됩니다.</p>
          {notice ? <p role="status" style={{ color: "var(--ds-positive)" }}>{scopedMessage(notice)}</p> : null}
          {loadError ? <p role="alert" className="ds-negative">{loadError}</p> : null}
          {error ? <p role="alert" className="ds-negative">{scopedMessage(error)}</p> : null}
          {(settings && accountConfirmed ? settings.warnings : []).map((warning) => <p key={warning} role="alert" className="ds-negative">{warning}</p>)}
        </section>

        {viewportMode === "mobile" ? (
          <section className="ds-card" style={{ marginTop: 14, padding: "4px 12px" }} data-testid="pricing-mobile-cards">
            {rows.map((row) => {
              const cells = rowCells(row);
              const fields: [string, ReactNode][] = [["비용 구분", cells.component], ["현재 적용 값", cells.current], ["기본값", cells.defaultValue], ["근거", cells.evidence], ["계산", cells.calculation], ["시행기간", cells.period], ["계좌별 설정", cells.edit]];
              return <div key={row.row_id} data-testid={`pricing-row-${row.row_id}`} style={{ padding: "12px 0", borderBottom: "1px solid var(--ds-hairline)" }}>
                <div>{cells.target}</div>
                <dl style={{ display: "grid", gridTemplateColumns: "auto minmax(0, 1fr)", gap: "6px 12px", margin: "8px 0 0" }}>
                  {fields.map(([label, value]) => <Fragment key={label}><dt className="ds-muted">{label}</dt><dd style={{ margin: 0, minWidth: 0, overflowWrap: "anywhere" }}>{value}</dd></Fragment>)}
                </dl>
              </div>;
            })}
          </section>
        ) : (
          <section className="ds-card" style={{ marginTop: 14, padding: 16, overflowX: "auto" }}>
            <table className="ds-table" style={{ width: "100%", minWidth: 1120 }}>
              <thead><tr><th>적용 대상</th><th>비용 구분</th><th>현재 적용 값</th><th>기본값</th><th>근거</th><th>계산</th><th>시행기간</th><th>계좌별 설정</th></tr></thead>
              <tbody>{rows.map((row) => {
                const cells = rowCells(row);
                return <tr key={row.row_id} data-testid={`pricing-row-${row.row_id}`}>
                  <td>{cells.target}</td><td>{cells.component}</td><td>{cells.current}</td><td>{cells.defaultValue}</td>
                  <td>{cells.evidence}</td><td>{cells.calculation}</td><td>{cells.period}</td><td>{cells.edit}</td>
                </tr>;
              })}</tbody>
            </table>
          </section>
        )}
      </div>
    </BoardShell>
  );
}
