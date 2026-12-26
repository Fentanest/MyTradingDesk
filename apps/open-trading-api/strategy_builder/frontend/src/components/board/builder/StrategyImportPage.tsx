"use client";

import Link from "next/link";
import { useEffect, useRef, useState, type DragEvent } from "react";
import { BoardShell } from "@/components/board/BoardShell";
import { useDsTheme } from "@/components/board/use-ds-theme";
import { Eye, EyeOff, FileText, Trash2, Upload } from "@/generated/frontend-shared/ui/icons";
import type { ThemeName } from "@/generated/frontend-shared/design/tokens";
import { useMounted } from "@/generated/frontend-shared/hooks/use-mounted";
import { decodeStrategyHandoffHash, resolvePeerServiceUrl, type PeerLocationLike } from "@/generated/frontend-shared/utils/service-links";
import { strategyImportError, type StrategyImportError } from "@/generated/frontend-shared/strategy/importError";
import { builderYamlErrorText } from "@/lib/builder/yamlImporter";
import { checkStrategyImport } from "@/lib/builder/importCheck";
import { deleteImportedStrategy } from "@/lib/builder/import-actions";
import { importedStrategyBadges, strategyYamlPreview } from "@/lib/builder/import-status";
import { screenErrorMessage, screenText } from "@/lib/api/client";
import { deleteStrategy, loadConfirmedStrategies, saveStrategy } from "@/lib/builder/storage";
import type { BuilderState, StoredStrategy } from "@/types/builder";

function isYamlFileName(name: string): boolean {
  return /\.(?:ya?ml)$/i.test(name);
}

export function ImportedStrategyCard({
  item,
  previewOpen,
  previewYaml,
  locked,
  itemBusy,
  onTogglePreview,
  onDelete,
}: {
  item: StoredStrategy;
  previewOpen: boolean;
  previewYaml?: string;
  locked: boolean;
  itemBusy: boolean;
  onTogglePreview: () => void;
  onDelete: () => void;
}) {
  return <article className="ds-builder-strategy-card" data-testid={`imported-strategy-${item.id}`}>
    <div className="ds-builder-strategy-head">
      <strong>{item.name}</strong>
      <div className="ds-builder-strategy-meta">
        {importedStrategyBadges(item.state).map(badge => (
          <span key={badge.label} className={`ds-badge ds-badge--${badge.tone}`} title={badge.title}>{badge.label}</span>
        ))}
      </div>
    </div>
    <p style={{ margin: 0 }}>{item.state.metadata.description}</p>
    <div className="ds-builder-import-actions">
      <button type="button" className="ds-btn ds-btn--secondary ds-btn--sm" aria-expanded={previewOpen} disabled={itemBusy} onClick={onTogglePreview}>
        {previewOpen ? <EyeOff className="ds-icon ds-icon--sm" aria-hidden="true" /> : <FileText className="ds-icon ds-icon--sm" aria-hidden="true" />}
        {previewOpen ? "YAML 닫기" : "YAML 미리보기"}
      </button>
      <button type="button" className="ds-btn ds-btn--danger ds-btn--sm" disabled={locked} onClick={onDelete}>
        <Trash2 className="ds-icon ds-icon--sm" aria-hidden="true" />{itemBusy ? "삭제하는 중…" : "삭제"}
      </button>
    </div>
    {previewOpen && <pre className="ds-builder-yaml-preview" data-testid={`strategy-yaml-preview-${item.id}`}>{previewYaml ?? ""}</pre>}
  </article>;
}

export function buildBacktestEditorUrl(
  theme: ThemeName,
  envOverride?: string,
  currentLocation?: PeerLocationLike | null,
): string {
  return resolvePeerServiceUrl({
    target: "backtest",
    path: "/backtest/strategies",
    query: { theme },
    envOverride,
    currentLocation: currentLocation ?? null,
  });
}

export type StrategyHandoffState =
  | { kind: "none" }
  | { kind: "invalid"; error: string }
  | { kind: "yaml"; yaml: string };

export function resolveStrategyHandoffHash(hash: string): StrategyHandoffState {
  const decoded = decodeStrategyHandoffHash(hash);
  if (decoded === null) return { kind: "none" };
  if (!decoded.ok) return { kind: "invalid", error: decoded.error };
  return { kind: "yaml", yaml: decoded.yaml };
}

export function clearStrategyHandoffHash(): boolean {
  if (typeof window === "undefined" || !window.location.hash) return false;
  const body = window.location.hash.replace(/^#/, "");
  const parts = body.split("&");
  const hasHandoff = parts.some((part) => {
    const key = part.split("=", 1)[0];
    return key === "bt_yaml" || key === "bt_import_yaml";
  });
  if (!hasHandoff) return false;
  const remaining = parts.filter((part) => {
    if (!part) return false;
    const key = part.split("=", 1)[0];
    return key !== "bt_yaml" && key !== "bt_import_yaml";
  });
  const pathname = window.location.pathname || "/";
  const next = `${pathname}${window.location.search}${remaining.length ? `#${remaining.join("&")}` : ""}`;
  try {
    window.history?.replaceState?.(window.history.state ?? null, "", next);
    return true;
  } catch {
    // URL 정리 실패는 가져오기 흐름을 막지 않는다.
    return false;
  }
}

export interface StrategyHandoffRefs {
  handled: boolean;
  pendingYaml: string | null;
}

export interface StrategyHandoffCallbacks {
  onInvalid: (error: string) => void;
  onYaml: (yaml: string) => void;
  clearHash?: () => void;
  getHash?: () => string;
}

export type StrategyHandoffEffectResult = "none" | "invalid" | "yaml" | "resumed" | "skipped";

export function runStrategyHandoffEffect(
  refs: StrategyHandoffRefs,
  callbacks: StrategyHandoffCallbacks,
): StrategyHandoffEffectResult {
  if (refs.handled === true) {
    if (refs.pendingYaml !== null) {
      callbacks.onYaml(refs.pendingYaml);
      return "resumed";
    }
    return "skipped";
  }
  refs.handled = true;
  const hash = callbacks.getHash
    ? callbacks.getHash()
    : (typeof window !== "undefined" ? window.location.hash : "");
  if (!hash) return "none";
  const handoff = resolveStrategyHandoffHash(hash);
  if (handoff.kind === "none") return "none";
  const clearHash = callbacks.clearHash ?? clearStrategyHandoffHash;
  if (handoff.kind === "invalid") {
    callbacks.onInvalid(handoff.error);
    clearHash();
    return "invalid";
  }
  refs.pendingYaml = handoff.yaml;
  callbacks.onYaml(handoff.yaml);
  clearHash();
  return "yaml";
}

export function StrategyImportWarnings({ warnings }: { warnings: readonly string[] }) {
  if (warnings.length === 0) return null;
  return (
    <div
      role="status"
      data-testid="strategy-import-warnings"
      className="ds-alert ds-alert--warning"
      style={{
        border: "1px solid var(--ds-warning)",
        borderRadius: 8,
        padding: "10px 12px",
        display: "flex",
        flexDirection: "column",
        gap: 6,
      }}
    >
      <strong>주의사항 ({warnings.length}건)</strong>
      <ul style={{ margin: 0, paddingLeft: 18 }}>
        {warnings.map((warning, index) => (
          <li key={index}>{warning}</li>
        ))}
      </ul>
    </div>
  );
}

export function StrategyImportPage() {
  const [theme, toggleTheme] = useDsTheme();
  const [source, setSource] = useState("");
  const [fileName, setFileName] = useState("");
  const [dragOver, setDragOver] = useState(false);
  const [checked, setChecked] = useState<{ state: BuilderState; warnings: string[] } | null>(null);
  const [items, setItems] = useState<StoredStrategy[]>([]);
  const [error, setError] = useState<StrategyImportError | null>(null);
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  const [checking, setChecking] = useState(false);
  const [deletingId, setDeletingId] = useState("");
  const [preview, setPreview] = useState<{ id: string; yaml: string } | null>(null);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const checkSeqRef = useRef(0);
  const checkAbortRef = useRef<AbortController | null>(null);
  const [replacement, setReplacement] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const mounted = useMounted();
  const editorUrl = buildBacktestEditorUrl(
    theme,
    process.env.NEXT_PUBLIC_BACKTEST_URL,
    mounted && typeof window !== "undefined" ? window.location : undefined,
  );
  const locked = busy || checking || Boolean(deletingId);
  const handoffRef = useRef<StrategyHandoffRefs>({ handled: false, pendingYaml: null });
  useEffect(() => () => {
    checkSeqRef.current += 1;
    checkAbortRef.current?.abort();
    checkAbortRef.current = null;
  }, []);
  useEffect(() => {
    let cancelled = false;
    loadConfirmedStrategies().then(value => {
      if (!cancelled) { setItems(value); setConfirmed(true); }
    }).catch(() => { if (!cancelled) setError({ message: "보관된 전략을 확인하지 못했습니다. 새로고침 후 다시 확인해주세요." }); });
    return () => { cancelled = true; };
  }, []);
  function cancelCheck() {
    checkSeqRef.current += 1;
    checkAbortRef.current?.abort();
    checkAbortRef.current = null;
    setChecking(false);
  }
  function changeSource(value: string) {
    cancelCheck();
    handoffRef.current.pendingYaml = null;
    setSource(value); setChecked(null); setError(null); setNotice("");
  }
  async function acceptFile(file: File | undefined) {
    if (!file) return;
    if (!isYamlFileName(file.name)) {
      setError({ message: "YAML(.yaml, .yml) 파일만 선택할 수 있습니다." });
      return;
    }
    try {
      const text = await file.text();
      setFileName(file.name);
      changeSource(text);
    } catch {
      setError({ message: "파일을 읽지 못했습니다." });
    }
  }
  function onFileDrop(event: DragEvent<HTMLDivElement>) {
    event.preventDefault();
    setDragOver(false);
    if (locked) return;
    void acceptFile(event.dataTransfer.files?.[0]);
  }
  async function check(yamlOverride?: string) {
    cancelCheck();
    const seq = checkSeqRef.current;
    const controller = new AbortController();
    checkAbortRef.current = controller;
    const handoff = typeof yamlOverride === "string";
    if (!handoff) handoffRef.current.pendingYaml = null;
    setChecked(null); setError(null); setNotice(""); setChecking(true);
    try {
      const result = await checkStrategyImport(handoff ? yamlOverride : source, controller.signal);
      if (seq !== checkSeqRef.current) return;
      if (handoff) handoffRef.current.pendingYaml = null;
      setChecked(result);
      if (handoff) setNotice("백테스트에서 전달된 전략을 자동으로 검사했습니다. 내용을 확인한 뒤 전략 가져오기를 눌러주세요.");
    } catch (err) {
      if (seq !== checkSeqRef.current) return;
      if (handoff) handoffRef.current.pendingYaml = null;
      const message = err instanceof Error ? err.message : "";
      // Plain guidance first; the contract code/path remains available in details.
      setError(/^[A-Z][A-Z_]+:/.test(message) ? strategyImportError(message) : { message: builderYamlErrorText(err, screenText(message, "전략 YAML을 확인해주세요.")) });
    } finally {
      if (seq === checkSeqRef.current) { setChecking(false); checkAbortRef.current = null; }
    }
  }
  useEffect(() => {
    runStrategyHandoffEffect(handoffRef.current, {
      onInvalid: (message) => {
        setError({ message });
        setNotice("");
        setChecked(null);
      },
      onYaml: (yaml) => {
        setSource(yaml);
        setChecked(null);
        setError(null);
        void check(yaml);
      },
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  async function receive() {
    if (!checked || locked) return;
    setBusy(true); setError(null); setNotice("");
    try {
      await saveStrategy(checked.state, replacement || undefined);
      // Completion requires a fresh authoritative read, not cache success.
      const stored = await loadConfirmedStrategies();
      setItems(stored); setConfirmed(true);
      setNotice("가져오기 완료 · 보관된 전략을 확인했습니다.");
      clearStrategyHandoffHash();
      setChecked(null); setReplacement("");
    } catch (err) {
      setError({ message: screenErrorMessage(err, "전략을 가져오지 못했습니다. 보관 상태를 새로고침 후 확인해주세요.") });
    } finally { setBusy(false); }
  }
  function togglePreview(item: StoredStrategy) {
    if (preview?.id === item.id) { setPreview(null); return; }
    try {
      setPreview({ id: item.id, yaml: strategyYamlPreview(item.state) });
      setError(null);
    } catch {
      setError({ message: "전략 YAML 미리보기를 만들지 못했습니다." });
    }
  }
  async function remove(item: StoredStrategy) {
    if (deletingId || busy) return;
    setDeletingId(item.id); setError(null); setNotice("");
    try {
      const result = await deleteImportedStrategy(item, {
        confirm: message => window.confirm(message),
        deleteStrategy,
        loadConfirmedStrategies,
      });
      if (result.status === "cancelled") return;
      if (result.status === "failed") {
        setError({ message: result.message });
        return;
      }
      setItems(result.items); setConfirmed(true);
      if (preview?.id === item.id) setPreview(null);
      if (replacement === item.id) setReplacement("");
      setNotice(result.notice);
    } finally { setDeletingId(""); }
  }
  return <BoardShell title="전략 가져오기" subtitle="백테스트에서 만든 YAML 가져오기" active="/builder" theme={theme} onToggleTheme={toggleTheme}>
    <section className="ds-card ds-stack" style={{ padding: 24, gap: 16 }}>
      <h2 className="ds-prose-h2">전략 가져오기</h2>
      <p>전략 작성과 수정은 백테스트에서 합니다. 완성한 YAML을 가져온 뒤 워치봇에서 실행값을 설정해주세요.</p>
      <div className="ds-builder-import-actions"><a className="ds-btn ds-btn--secondary" href={editorUrl} target="_blank" rel="noreferrer">백테스트 전략 편집기 열기</a></div>
      <div className="ds-field">
        <span className="ds-label">YAML 파일</span>
        <div
          className="ds-builder-file-drop"
          data-testid="strategy-file-drop"
          data-drag-over={dragOver ? "true" : undefined}
          onDragOver={event => { if (locked) return; event.preventDefault(); setDragOver(true); }}
          onDragLeave={() => setDragOver(false)}
          onDrop={onFileDrop}
        >
          <input
            ref={fileInputRef}
            id="strategy-yaml-file"
            className="ds-builder-file-input"
            type="file"
            accept=".yaml,.yml"
            aria-label="YAML 파일 선택"
            disabled={locked}
            onChange={async event => { await acceptFile(event.target.files?.[0]); event.target.value = ""; }}
          />
          <button
            type="button"
            className="ds-btn ds-btn--secondary ds-btn--sm"
            disabled={locked}
            onClick={() => fileInputRef.current?.click()}
          >
            <Upload className="ds-icon ds-icon--sm" aria-hidden="true" />YAML 파일 선택
          </button>
          <span className="ds-builder-file-name" data-testid="strategy-file-name">
            {fileName || "선택된 파일 없음"}
          </span>
          <span className="ds-hint">또는 파일을 여기로 끌어다 놓으세요</span>
        </div>
      </div>
      <label className="ds-field">YAML 붙여넣기<textarea className="ds-input" aria-label="YAML 붙여넣기" value={source} disabled={locked} onChange={event => changeSource(event.target.value)} rows={10} spellCheck={false} style={{ width: "100%", minWidth: 0, padding: 12, fontFamily: "monospace", background: "var(--ds-surface)", color: "var(--ds-ink)", border: "1px solid var(--ds-hairline-strong)", borderRadius: 8 }} /></label>
      <div className="ds-builder-import-actions">
        <button
          type="button"
          className="ds-btn ds-btn--primary"
          disabled={!source.trim() || locked}
          style={
            !source.trim() || locked
              ? {
                  opacity: 0.78,
                  color: "var(--ds-ink-secondary)",
                  background: "var(--ds-surface-sunken)",
                  borderColor: "var(--ds-hairline-strong)",
                  cursor: "not-allowed",
                }
              : undefined
          }
          onClick={() => void check()}
        >
          YAML 검사
        </button>
      </div>
      {error && (
        <div
          role="alert"
          className="ds-alert ds-alert--danger"
          style={{
            whiteSpace: "pre-wrap",
            overflowWrap: "anywhere",
            color: "var(--ds-danger)",
            border: "1px solid var(--ds-danger)",
            background: "color-mix(in srgb, var(--ds-danger) 10%, var(--ds-surface))",
            borderRadius: 8,
            padding: "10px 12px",
          }}
        >
          <p style={{ margin: 0 }}>{error.message}</p>
          {error.details && <details key={error.details} style={{ marginTop: 6 }}><summary>기술 정보</summary><pre style={{ whiteSpace: "pre-wrap", fontSize: "0.85em", margin: "6px 0 0" }}>{error.details}</pre></details>}
        </div>
      )}
      {checked && <section aria-label="검사 결과" className="ds-stack" style={{ gap: 12 }}>
        <h2 className="ds-prose-title">검사 통과 · {checked.state.metadata.name}</h2>
        <p>지표 {checked.state.indicators.length}개 · {checked.state.signalTimeframe || "1d"}</p>
        <StrategyImportWarnings warnings={checked.warnings} />
        <label>보관 방식 <select className="ds-select" aria-label="보관 방식" value={replacement} onChange={e => setReplacement(e.target.value)} disabled={locked}>
          <option value="">새 전략으로 추가</option>
          {items.map(item => <option key={item.id} value={item.id}>{item.name} 교체</option>)}
        </select></label>
        {replacement && <p>선택한 기존 전략의 정의를 이 YAML로 교체합니다. 기존 워치봇의 저장된 설정은 별도로 유지됩니다.</p>}
        <div className="ds-builder-import-actions">
          <button type="button" className="ds-btn ds-btn--primary" disabled={locked} onClick={receive}>{busy ? "가져오는 중…" : replacement ? "선택한 전략 교체 확인" : "전략 가져오기"}</button>
        </div>
      </section>}
      {notice && <p role="status">{notice}</p>}
    </section>
    <section className="ds-card ds-stack" style={{ padding: 24, gap: 16 }} aria-label="가져온 전략 목록">
      <h2 className="ds-prose-title">가져온 전략 {confirmed ? `(${items.length})` : "· 보관 상태 미확인"}</h2>
      {confirmed && items.length === 0 && <p>아직 가져온 전략이 없습니다.</p>}
      {items.map(item => {
        const previewOpen = preview?.id === item.id;
        const itemBusy = deletingId === item.id;
        return <ImportedStrategyCard
          key={item.id}
          item={item}
          previewOpen={previewOpen}
          previewYaml={previewOpen ? preview?.yaml : undefined}
          locked={locked}
          itemBusy={itemBusy}
          onTogglePreview={() => togglePreview(item)}
          onDelete={() => void remove(item)}
        />;
      })}
      <div className="ds-builder-import-actions">
        <Link className="ds-btn ds-btn--secondary" href="/watch-bot">워치봇에서 실행 설정</Link>
      </div>
    </section>
  </BoardShell>;
}
