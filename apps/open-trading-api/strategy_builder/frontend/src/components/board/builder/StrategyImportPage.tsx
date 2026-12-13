"use client";

import Link from "next/link";
import { useEffect, useRef, useState } from "react";
import { BoardShell } from "@/components/board/BoardShell";
import { useDsTheme } from "@/components/board/use-ds-theme";
import { backtestUrl } from "@/generated/frontend-shared/nav/services";
import { strategyImportError, type StrategyImportError } from "@/generated/frontend-shared/strategy/importError";
import { builderYamlErrorText } from "@/lib/builder/yamlImporter";
import { checkStrategyImport } from "@/lib/builder/importCheck";
import { screenText } from "@/lib/api/client";
import { loadConfirmedStrategies, saveStrategy } from "@/lib/builder/storage";
import type { BuilderState, StoredStrategy } from "@/types/builder";

export function StrategyImportPage() {
  const [theme, toggleTheme] = useDsTheme();
  const [source, setSource] = useState("");
  const [checked, setChecked] = useState<{ state: BuilderState; warnings: string[] } | null>(null);
  const [items, setItems] = useState<StoredStrategy[]>([]);
  const [error, setError] = useState<StrategyImportError | null>(null);
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  const [checking, setChecking] = useState(false);
  const checkSeqRef = useRef(0);
  const checkAbortRef = useRef<AbortController | null>(null);
  const [replacement, setReplacement] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const editorUrl = process.env.NEXT_PUBLIC_BACKTEST_URL ? backtestUrl(false) : undefined;
  useEffect(() => () => { checkAbortRef.current?.abort(); }, []);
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
    setSource(value); setChecked(null); setError(null); setNotice("");
  }
  async function check() {
    cancelCheck();
    const seq = checkSeqRef.current;
    const controller = new AbortController();
    checkAbortRef.current = controller;
    setChecked(null); setError(null); setNotice(""); setChecking(true);
    try {
      const result = await checkStrategyImport(source, controller.signal);
      if (seq !== checkSeqRef.current) return;
      setChecked(result);
    } catch (err) {
      if (seq !== checkSeqRef.current) return;
      const message = err instanceof Error ? err.message : "";
      // Plain guidance first; the contract code/path remains available in details.
      setError(/^[A-Z][A-Z_]+:/.test(message) ? strategyImportError(message) : { message: builderYamlErrorText(err, screenText(message, "전략 YAML을 확인해주세요.")) });
    } finally {
      if (seq === checkSeqRef.current) { setChecking(false); checkAbortRef.current = null; }
    }
  }
  async function receive() {
    if (!checked || busy) return;
    setBusy(true); setError(null); setNotice("");
    try {
      await saveStrategy(checked.state, replacement || undefined);
      // Completion requires a fresh authoritative read, not cache success.
      const stored = await loadConfirmedStrategies();
      setItems(stored); setConfirmed(true);
      setNotice("가져오기 완료 · 보관된 전략을 확인했습니다.");
      setChecked(null); setReplacement("");
    } catch (err) {
      setError({ message: screenText(err instanceof Error ? err.message : "", "전략을 가져오지 못했습니다. 보관 상태를 새로고침 후 확인해주세요.") });
    } finally { setBusy(false); }
  }
  return <BoardShell title="전략 가져오기" subtitle="백테스트에서 만든 YAML 가져오기" active="/builder" theme={theme} onToggleTheme={toggleTheme}>
    <section className="ds-card ds-stack" style={{ padding: 24, gap: 16 }}>
      <h1 className="ds-prose-h2">전략 가져오기</h1>
      <p>전략 작성과 수정은 백테스트에서 합니다. 완성한 YAML을 가져온 뒤 워치봇에서 실행값을 설정해주세요.</p>
      {editorUrl ? <a className="ds-btn ds-btn--secondary" href={editorUrl} target="_blank" rel="noreferrer">백테스트 전략 편집기 열기</a> : <p>백테스트 주소를 설정하면 전략 편집기로 연결할 수 있습니다.</p>}
      <label className="ds-stack">YAML 파일<input type="file" accept=".yaml,.yml" disabled={busy || checking} onChange={async event => {
        const file = event.target.files?.[0];
        if (file) { try { changeSource(await file.text()); } catch { setError({ message: "파일을 읽지 못했습니다." }); } }
        event.target.value = "";
      }} /></label>
      <label className="ds-stack" style={{ gap: 8 }}>YAML 붙여넣기<textarea className="ds-input" aria-label="YAML 붙여넣기" value={source} disabled={busy || checking} onChange={event => changeSource(event.target.value)} rows={10} spellCheck={false} style={{ width: "100%", minWidth: 0, padding: 12, fontFamily: "monospace", background: "var(--ds-surface)", color: "var(--ds-ink)", border: "1px solid var(--ds-hairline-strong)", borderRadius: 8 }} /></label>
      <button className="ds-btn ds-btn--primary" disabled={!source.trim() || busy || checking} onClick={check}>YAML 검사</button>
      {error && <div role="alert" style={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>
        <p>{error.message}</p>
        {error.details && <details key={error.details}><summary>기술 정보</summary><pre style={{ whiteSpace: "pre-wrap", fontSize: "0.85em" }}>{error.details}</pre></details>}
      </div>}
      {checked && <section aria-label="검사 결과" className="ds-stack" style={{ gap: 12 }}>
        <h2 className="ds-prose-title">검사 통과 · {checked.state.metadata.name}</h2>
        <p>지표 {checked.state.indicators.length}개 · {checked.state.signalTimeframe || "1d"}</p>
        {checked.warnings.map((warning, i) => <p key={i}>{warning}</p>)}
        <label>보관 방식 <select className="ds-select" aria-label="보관 방식" value={replacement} onChange={e => setReplacement(e.target.value)} disabled={busy}>
          <option value="">새 전략으로 추가</option>
          {items.map(item => <option key={item.id} value={item.id}>{item.name} 교체</option>)}
        </select></label>
        {replacement && <p>선택한 기존 전략의 정의를 이 YAML로 교체합니다. 기존 워치봇의 저장된 설정은 별도로 유지됩니다.</p>}
        <button className="ds-btn ds-btn--primary" disabled={busy} onClick={receive}>{busy ? "가져오는 중…" : replacement ? "선택한 전략 교체 확인" : "전략 가져오기"}</button>
      </section>}
      {notice && <p role="status">{notice}</p>}
    </section>
    <section className="ds-card ds-stack" style={{ padding: 24, gap: 16 }} aria-label="가져온 전략 목록">
      <h2 className="ds-prose-title">가져온 전략 {confirmed ? `(${items.length})` : "· 보관 상태 미확인"}</h2>
      {confirmed && items.length === 0 && <p>아직 가져온 전략이 없습니다.</p>}
      {items.map(item => <div key={item.id} style={{ borderBottom: "1px solid var(--ds-hairline-strong)", paddingBottom: 12 }}><strong>{item.name}</strong><p>{item.state.metadata.description}</p></div>)}
      <Link className="ds-btn ds-btn--secondary" href="/watch-bot">워치봇에서 실행 설정</Link>
    </section>
  </BoardShell>;
}
