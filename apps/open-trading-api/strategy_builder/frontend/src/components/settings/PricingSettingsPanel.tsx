"use client";

/**
 * N4 계좌별 비용 오버레이 화면.
 *
 * 기본 계약은 읽기 전용으로 그대로 보여 주고 계좌 파일에는 바뀐 숫자 leaf만
 * 저장한다. 세금 수정, 기본값 복사, operator 토큰 저장, 클라이언트의
 * verification 승격은 기각했다. 복원은 patch 삭제다. 쓰기 권한은 WTS 로그인
 * 세션(AUTH-04)이며 토큰 입력은 없다. 쓰기마다 서버 일회성 확인을 받는다.
 */

import { Fragment, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";

import { pricingValue, pricingRowLabel, pricingRowAxis, pricingComponentLabel, pricingRounding, percentToRatio, ratioToPercent, pricingRate } from "./pricing-display";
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
import { issueOperatorChallenge } from "@/lib/api/system-status";
import { assertWebSessionGeneration, webSessionGeneration } from "@/lib/api/web-session";
import { publishPricingRevision } from "@/components/portfolio/pricing-revision-sync";
import { ChartCacheSettingsPanel } from "./ChartCacheSettingsPanel";
import { stableAccountLabels } from "@/components/portfolio/native-display";
import { ChevronDown } from "@/generated/frontend-shared/ui/icons";
import { useViewportMode } from "@/hooks/useViewportMode";
import { randomUUID } from "@/lib/random-uuid";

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

function chargeAt(fields: PricingChargeFields | null, path: string): string {
  if (!fields) return "";
  if (path === "/notional_rate") return fields.notional_rate ?? "";
  if (path === "/per_share") return fields.per_share ?? "";
  if (path === "/fixed") return fields.fixed ?? "";
  const match = path.match(/^\/rules\/(\d+)\/charge\/notional_rate$/);
  if (match) return fields.rules?.[Number(match[1])]?.charge.notional_rate ?? "";
  return "";
}
const editableDefaultValue = (row: PricingSettingsRow, path: string) => chargeAt(row.default, path);

// Meaning comes from the gateway's badge codes. The badge strings are read only
// for responses without codes (older gateway); anything unknown is shown as received.
const calculationCodeText: Record<string, string> = {
  applied: "계산에 사용",
  observed: "계좌 적용 요율",
  unverified: "수수료를 입력해 주세요",
  not_applicable: "부과 없음",
  fund_tax_type_unavailable: "과세 유형을 확인해 주세요",
  commission_only_tax_unavailable: "수수료 적용",
  estimated: "예상 비용",
  // Older gateways only: an unspecified KIS rate type was excluded there (now the 뱅키스 default rate applies).
  kis_account_type_required: "계좌 유형 미지정",
};
const legacyCalculationCode: Record<string, string> = {
  "계산 사용": "applied", "계좌 실측 · 계산 사용": "observed", "미검증 · 계산 미사용": "unverified",
  "시장 일정 · 지원 증권사 고객 비용 미적용": "not_applicable", "과세 유형 확인 전 계산 보류": "fund_tax_type_unavailable",
  "계좌 유형 확인 전 계산 보류": "kis_account_type_required",
};
export const pricingCalculationCode = (row: Pick<PricingSettingsRow, "calculation_badge" | "calculation_badge_code">) =>
  row.calculation_badge_code || legacyCalculationCode[row.calculation_badge] || "";
export const pricingCalculationText = (row: Pick<PricingSettingsRow, "calculation_badge" | "calculation_badge_code">) =>
  calculationCodeText[pricingCalculationCode(row)] ?? "—";
// A row with a saved account override: the gateway's user_override (SW-P22-F3) is the saved
// patch whatever the current value's source (observed rate, tax gate). Older gateways without
// the field: only overridden rows are user_asserted (pricing/store.go applyOverride).
export const pricingOverridden = (row: Pick<PricingSettingsRow, "current" | "user_override">) =>
  row.user_override !== undefined ? row.user_override !== null : row.current?.resolution_status === "user_asserted";
// The saved own-account value (percent for rates), plus the current source when another one applies.
export function pricingOverrideText(row: PricingSettingsRow): string {
  if (!pricingOverridden(row)) return "";
  const path = editablePath(row);
  const saved = path ? (row.user_override ? row.user_override[path] ?? "" : chargeAt(row.current, path)) : "";
  const value = !saved || !path ? "" : path.endsWith("notional_rate") ? ` ${ratioToPercent(saved) ?? saved}%` : ` ${saved} ${row.default.currency}`;
  // The saved value is what applies when the current source is the user's input (gateway SW-P22-F4:
  // override > observed > official). Only a different current source is named.
  const source = row.current?.resolution_status;
  const suffix = !row.current || source === "user_asserted" ? "" : source === "observed" ? " · 현재 계좌 요율 적용" : " · 현재 기본 요율 적용";
  return `직접 입력${value}${suffix}`;
}
// Toss ETF/ETN rows have no published rate: without a saved override they need user input (원장 120).
export function pricingInputNeededNote(row: Pick<PricingSettingsRow, "broker" | "instrument_type" | "editable" | "calculation_badge" | "calculation_badge_code" | "current" | "user_override">): string {
  const fund = row.instrument_type === "ETF" || row.instrument_type === "ETN";
  return row.broker === "toss" && fund && row.editable && pricingCalculationCode(row) === "unverified" && !pricingOverridden(row) ? "직접 입력 필요" : "";
}
// A KIS rate row for the other account type is not used for this account (원장 115).
export function pricingAccountTypeNote(row: Pick<PricingSettingsRow, "broker" | "account_type">, accountType: string | null): string {
  if (!accountType || row.broker !== "kis" || !row.account_type || row.account_type === "any") return "";
  return row.account_type === accountType ? "" : "이 계좌 유형 미적용";
}
// Account overlay warnings from the gateway are internal codes; show counts in user terms.
export function pricingWarningTexts(warnings: string[]): string[] {
  const orphan = warnings.filter((warning) => warning.startsWith("orphan_override:")).length;
  const duplicate = warnings.filter((warning) => warning.startsWith("duplicate_override:")).length;
  const other = warnings.length - orphan - duplicate;
  return [
    orphan ? `적용 대상이 없는 직접 입력 ${orphan}건` : "",
    duplicate ? `중복된 직접 입력 ${duplicate}건` : "",
    other ? `계좌 설정 확인 필요 ${other}건` : "",
  ].filter(Boolean);
}
function defaultText(fields: PricingChargeFields): string {
  const hasValue = fields.applicability_status === "not_applicable" || fields.notional_rate != null || fields.per_share != null || fields.fixed != null || !!fields.rules?.length;
  return hasValue ? pricingValue(fields) : "공시 요율 없음";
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
  if (settings.accounts_status === "unavailable") return "계좌 목록 조회 실패";
  if (settings.accounts_status === "partial") return "일부 계좌 목록 조회 실패";
  return settings.accounts_status === "available" && settings.accounts.length === 0 ? "계좌 0개" : "";
}

type AccountMessage = { account: string; text: string };

// A lost response does not establish whether the write reached the server.
export function writeFailureText(cause: unknown): string {
  if (!(cause instanceof ApiError)) return "저장 결과를 확인하지 못했습니다. 다시 조회해 주세요";
  if (cause.statusCode === 401 || cause.statusCode === 403) return "관리자 인증 실패";
  if (cause.statusCode === 423) return "키 불일치로 설정이 잠겨 있어 저장할 수 없습니다";
  if (cause.statusCode === 409) return "저장 실패 · 다시 조회 후 시도";
  if (cause.statusCode >= 400 && cause.statusCode < 500) return "저장 실패";
  return "저장 결과를 확인하지 못했습니다. 다시 조회해 주세요";
}

function loadFailureText(cause: unknown): string {
  if (cause instanceof ApiError && cause.payload?.code === "accounts_unavailable") return "계좌 목록 조회 실패";
  return "비용 설정 조회 실패";
}

export function PricingSettingsPanel() {
  const [theme, toggleTheme] = useDsTheme();
  const viewportMode = useViewportMode();
  const [settings, setSettings] = useState<PricingSettings | null>(null);
  const [selectedAccount, setSelectedAccount] = useState("");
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
  // Per account: writes whose response was lost after the request left the client.
  // Kept apart from reload_failed: the server may have applied these writes.
  const [writeUnconfirmed, setWriteUnconfirmed] = useState<Record<string, string[] | "all">>({});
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
      // A load started after the account's last write confirms it; an older
      // answer cannot clear a write whose outcome is still unknown.
      if (startedAt > (savedAt.current[loaded] ?? 0)) {
        setUnconfirmed((current) => { const rest = { ...current }; delete rest[loaded]; return rest; });
        setWriteUnconfirmed((current) => { const rest = { ...current }; delete rest[loaded]; return rest; });
      }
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
  const writesLocked = !!settings?.writes_locked;
  const accountNote = settings ? pricingAccountListNote(settings) : "";
  const kisAccountType = settings && accountConfirmed && settings.pricing_profile?.account_type === "branch_managed" ? "branch_managed" : "bankis_direct";

  async function challengeFor(account: string, target: string) {
    const idempotencyKey = `pricing-${Date.now()}-${randomUUID()}`;
    const challenge = await issueOperatorChallenge({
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
    if (!account) { setError({ account, text: "계좌를 선택하세요." }); return; }
    setBusy(true); setError(null); setNotice(null);
    // Distinguishes a write that never left the client (challenge/session
    // failure) from one whose response was lost after sending.
    let sent = false;
    try {
      const generation = webSessionGeneration();
      const auth = await challengeFor(account, target);
      // 챌린지를 받는 동안 세션이 바뀌었으면 실행 단계를 보내지 않는다.
      assertWebSessionGeneration(generation);
      sent = true;
      const result = await send(account, auth);
      publishPricingRevision(result.pricing_revision);
      savedAt.current[account] = ++clock.current;
      setNotice({ account, text: done });
      // A confirmed write supersedes an earlier lost-response marker: this row
      // (or the whole account) is no longer unknown. A failed reload below is
      // reported separately as reload_failed, not as write_unconfirmed.
      setWriteUnconfirmed((current) => {
        const previous = current[account];
        if (previous === undefined) return current;
        if (rowID == null) { const rest = { ...current }; delete rest[account]; return rest; }
        // A single row's success proves nothing about the other account-wide writes.
        if (previous === "all") return current;
        const rest = previous.filter((id) => id !== rowID);
        if (rest.length) return { ...current, [account]: rest };
        const next = { ...current }; delete next[account]; return next;
      });
      setUnconfirmed((current) => {
        const previous = current[account] ?? [];
        return { ...current, [account]: rowID == null || previous === "all" ? "all" : [...previous.filter((id) => id !== rowID), rowID] };
      });
      if (selectedRef.current === account) await load(account);
    } catch (cause) {
      setError({ account, text: writeFailureText(cause) });
      // A lost response (network or 5xx) leaves the write's outcome unknown.
      // Move the account's save clock so a query already in flight before this
      // write cannot clear the marker, and record the rows as write_unconfirmed.
      if (sent && (!(cause instanceof ApiError) || cause.statusCode >= 500)) {
        savedAt.current[account] = ++clock.current;
        setWriteUnconfirmed((current) => {
          const previous = current[account] ?? [];
          return { ...current, [account]: rowID == null || previous === "all" ? "all" : [...previous.filter((id) => id !== rowID), rowID] };
        });
      }
    } finally {
      setBusy(false);
    }
  }

  async function saveRow(row: PricingSettingsRow) {
    const path = editablePath(row);
    const value = drafts[row.row_id];
    if (!path || value == null || value.trim() === "") return;
    // Rates are typed in percent and stored as ratios; amounts are stored as typed.
    const stored = path.endsWith("notional_rate") ? percentToRatio(value) : value.trim();
    if (stored == null) { setError({ account: selectedAccount, text: "요율은 0 이상 100 미만의 퍼센트 숫자로 입력하세요." }); return; }
    await write(row.row_id, row.row_id, (account, auth) => patchPricingRow(account, row.row_id, { [path]: stored }, auth), "저장했습니다. 보유종목 비용 평가에 반영됩니다.");
  }

  async function restoreRow(row: PricingSettingsRow) {
    if (!window.confirm(`${pricingRowLabel(row)}에 직접 입력한 요율을 지우고 기본값으로 되돌릴까요?`)) return;
    await write(row.row_id, row.row_id, (account, auth) => restorePricingRow(account, row.row_id, auth), "기본값으로 복원했습니다.");
  }

  async function restoreAll() {
    if (!window.confirm("이 계좌에 직접 입력한 요율을 모두 지우고 기본값으로 되돌릴까요?")) return;
    await write("__all__", null, (account, auth) => restoreAllPricing(account, auth), "전체 기본값으로 복원했습니다.");
  }

  async function saveKISProfile(accountType: string) {
    await write("__profile__", null, (account, auth) => patchPricingProfile(account, accountType, auth), "한국투자증권 계좌 요율 유형을 저장했습니다.");
  }

  function rowCells(row: PricingSettingsRow) {
    const path = editablePath(row);
    const sourceURL = row.default.source_url;
    const pending = unconfirmed[selectedAccount];
    const reloadFailed = pending === "all" || !!pending?.includes(row.row_id);
    const writing = writeUnconfirmed[selectedAccount];
    const writeUnknown = writing === "all" || !!writing?.includes(row.row_id);
    const isRate = !!path?.endsWith("notional_rate");
    const defaultInput = path ? editableDefaultValue(row, path) : "";
    const defaultShown = isRate ? (defaultInput ? pricingRate(defaultInput) : "공시 요율 없음") : defaultInput ? `${defaultInput} ${row.default.currency}` : "공시 금액 없음";
    const overridden = accountConfirmed && pricingOverridden(row);
    const inputName = isRate ? "내 계좌 적용 요율" : "내 계좌 적용 금액";
    const accountTypeNote = accountConfirmed ? pricingAccountTypeNote(row, kisAccountType) : "";
    return {
      target: <><strong>{pricingRowLabel(row)}</strong><div className="ds-muted">{pricingRowAxis(row)}</div></>,
      component: <>{pricingComponentLabel(row.component_id)}{row.default.applicability_status === "not_applicable" ? <div className="ds-muted">비과세</div> : null}</>,
      current: <><span data-testid="pricing-current">{accountConfirmed ? pricingValue(row.current) : "—"}</span>{overridden ? <div><span className="ds-badge ds-badge--muted" style={{ whiteSpace: "normal", wordBreak: "keep-all", height: "auto" }}>{pricingOverrideText(row)}</span></div> : null}{writeUnknown ? <div className="ds-muted">저장 결과 미확인 · 다시 조회해 주세요</div> : reloadFailed ? <div className="ds-muted">저장 후 조회 실패 · 다시 조회해 주세요</div> : null}{accountTypeNote ? <div className="ds-muted">{accountTypeNote}</div> : null}</>,
      defaultValue: defaultText(row.default),
      evidence: sourceURL ? <a className="ds-link" href={sourceURL} target="_blank" rel="noreferrer">공시 원문 ↗</a> : <span className="ds-muted">—</span>,
      calculation: <><span className={`ds-badge ${row.current?.resolver_eligible ? "ds-badge--solid" : "ds-badge--muted"}`} style={{ whiteSpace: viewportMode === "mobile" ? "normal" : "nowrap", wordBreak: "keep-all", height: "auto" }}>{pricingCalculationText(row)}</span>{accountConfirmed && pricingInputNeededNote(row) ? <div className="ds-muted">{pricingInputNeededNote(row)}</div> : null}</>,
      period: <>{row.default.effective_from} ~ {row.default.effective_to ?? "현재"}<div className="ds-muted">{pricingRounding(row.default)}</div></>,
      edit: accountConfirmed && row.editable && path ? <div className="ds-field" style={{ gap: 6 }}>
        <details><summary className="ds-btn ds-btn--utility ds-btn--sm" style={{ listStyle: "none" }}>{inputName} <ChevronDown className="ds-icon ds-icon--sm" aria-hidden="true" /></summary><div className="ds-row" style={{ gap: 6, marginTop: 6, flexWrap: "wrap", alignItems: "center" }}>
          <input className="ds-input" style={{ width: 120 }} aria-label={`${pricingRowLabel(row)} ${inputName} (${isRate ? "%" : row.default.currency})`} inputMode="decimal" value={drafts[row.row_id] ?? ""} placeholder={(isRate ? ratioToPercent(defaultInput) : defaultInput) || ""} onChange={(event) => setDrafts((current) => ({ ...current, [row.row_id]: event.target.value }))} />
          <span>{isRate ? "%" : row.default.currency}</span>
          <span className="ds-muted">기본 {defaultShown}</span>
          <button className="ds-btn ds-btn--primary" disabled={locked || writesLocked || !drafts[row.row_id]?.trim()} onClick={() => void saveRow(row)}>저장</button>
        </div></details>
        {overridden ? <button className="ds-btn ds-btn--utility ds-btn--sm" disabled={locked || writesLocked} onClick={() => void restoreRow(row)}>기본값으로</button> : null}
      </div> : <span className="ds-muted">{pricingEditNote(row, !!selectedAccount, accountConfirmed)}</span>,
    };
  }

  const statusText = locked ? "처리 중" : settings?.writes_locked ? "설정 잠김" : "";

  return (
    <BoardShell title="수수료 및 세금 설정" subtitle="계좌별 수수료와 적용 세금 확인" active="/settings" theme={theme} onToggleTheme={toggleTheme}
      status={statusText ? <span className="ds-badge ds-badge--muted">{statusText}</span> : null}>
      <div style={{ width: "100%", maxWidth: 1500, margin: "0 auto" }} data-testid="pricing-settings-panel">
        <section className="ds-card" style={{ padding: 16 }}>
          <div className="ds-row" style={{ justifyContent: "space-between", alignItems: "flex-start", flexWrap: "wrap", gap: 12 }}>
            <div>
              <h2 style={{ margin: "0 0 6px" }}>비용 기본값과 현재 적용 값</h2>
              <p className="ds-muted" style={{ margin: 0 }}>보유종목 비용 계산에 쓰는 기본 수수료와 세금입니다. 우대 요율을 받는 계좌는 내 계좌 적용 요율을 직접 입력하세요.</p>
            </div>
            <div className="ds-row" style={{ flexWrap: "wrap", gap: 8, alignItems: "center" }}>
              <label className="ds-row" style={{ gap: 6, alignItems: "center", whiteSpace: "nowrap" }}>계좌 <select className="ds-select" aria-label="비용 설정 계좌" value={selectedAccount} onChange={(event) => selectAccount(event.target.value)}>
                <option value="">계좌 선택</option>
                {selectedAccount && !(settings?.accounts ?? []).some((account) => account.account_ref === selectedAccount) ? <option value={selectedAccount}>{labelsRef.current.get(selectedAccount) ?? "이전 계좌"}</option> : null}
                {(settings?.accounts ?? []).map((account) => <option key={account.account_ref} value={account.account_ref}>{labelsRef.current.get(account.account_ref) ?? account.broker_label}</option>)}
              </select></label>
              {accountNote ? <span className={settings?.accounts_status === "unavailable" ? "ds-negative" : "ds-caption"} data-testid="pricing-account-note">{accountNote}</span> : null}
              <button className="ds-btn ds-btn--utility" disabled={loading} onClick={() => void load(selectedRef.current)}>다시 조회</button>
              <details>
                <summary className="ds-btn ds-btn--utility" style={{ listStyle: "none" }}>관리자 설정 <ChevronDown className="ds-icon ds-icon--sm" aria-hidden="true" /></summary>
                <div className="ds-field" style={{ marginTop: 8, gap: 8 }}>
                  <button className="ds-btn ds-btn--utility" disabled={locked || writesLocked || !selectedAccount || !accountConfirmed} onClick={() => void restoreAll()}>전체 기본값 복원</button>
                  {selectedBroker === "kis" ? <label className="ds-row" style={{ gap: 8, flexWrap: "wrap", alignItems: "center" }}>한국투자증권 계좌 요율 유형
                    <select className="ds-select" aria-label="한국투자증권 계좌 요율 유형" value={kisAccountType} disabled={locked || writesLocked} onChange={(event) => void saveKISProfile(event.target.value)}>
                      <option value="bankis_direct">뱅키스 계좌(기본)</option>
                      <option value="branch_managed">영업점 관리 계좌</option>
                    </select>
                  </label> : null}
                </div>
              </details>
            </div>
          </div>
          {writesLocked ? <p role="alert" className="ds-negative" data-testid="pricing-writes-locked-note">계좌 식별 키가 변경되어 비용 설정 저장이 잠겼습니다. 키 회전 도구로 기존 이력과 설정을 이관한 뒤 다시 시작하세요.</p> : null}
          {rows.some(row => ["commission_only_tax_unavailable", "fund_tax_type_unavailable"].includes(pricingCalculationCode(row))) &&
            <p className="ds-caption" data-testid="pricing-fund-tax-note">ETF·ETN 세금은 종목별 과세 유형을 확인한 뒤 계산합니다. 수수료 적용 여부는 각 행에 표시합니다.</p>}
          <p className="ds-caption" data-testid="pricing-return-impact">설정을 저장하면 보유종목의 비용 평가에 반영됩니다.</p>
          {notice ? <p role="status" style={{ color: "var(--ds-success)" }}>{scopedMessage(notice)}</p> : null}
          {loadError ? <p role="alert" className="ds-negative">{loadError}</p> : null}
          {error ? <p role="alert" className="ds-negative">{scopedMessage(error)}</p> : null}
          {pricingWarningTexts(settings && accountConfirmed ? settings.warnings : []).map((warning) => <p key={warning} role="alert" className="ds-negative">{warning}</p>)}
        </section>

        <ChartCacheSettingsPanel />
        {viewportMode === "mobile" ? (
          <section className="ds-card" style={{ marginTop: 14, padding: "4px 12px" }} data-testid="pricing-mobile-cards">
            {rows.map((row) => {
              const cells = rowCells(row);
              const fields: [string, ReactNode][] = [["비용 구분", cells.component], ["현재 적용 값", cells.current], ["기본값", cells.defaultValue], ["요율 안내", cells.evidence], ["계산", cells.calculation], ["시행기간", cells.period], ["계좌별 설정", cells.edit]];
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
              <thead><tr><th>적용 대상</th><th>비용 구분</th><th>현재 적용 값</th><th>기본값</th><th>요율 안내</th><th style={{ minWidth: 132, whiteSpace: "nowrap" }}>계산</th><th>시행기간</th><th>계좌별 설정</th></tr></thead>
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
