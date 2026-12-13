"use client";

import { useEffect, useMemo, useState } from "react";

import { getRealtimeKeys, type RealtimeKeysResponse } from "@/lib/api/realtime-keys";
import { getDomesticTrendWatchlist, getOverseasTrendWatchlist } from "@/lib/api/trend-recorder";
import { watchBotMarketForStocks } from "@/lib/watch-bot/runtime-events";
import {
  MAX_WATCH_BOT_STOCKS_PER_JOB,
  computeSlotAdvice,
  mergeImportedStocks,
  parseUniverseInput,
  type ImportMergeResult,
  type WatchBotImportMarket,
} from "@/lib/watch-bot/universe-import";
import type { WatchBotStock } from "@/types/watch-bot";

interface UniverseBulkImportProps {
  value: WatchBotStock[];
  onChange: (stocks: WatchBotStock[]) => void;
}

function describe(result: ImportMergeResult) {
  if (!result.applied) return result.error ?? "가져오지 못했습니다.";
  const parts = [`${result.added}종목 추가`];
  if (result.duplicates) parts.push(`중복 ${result.duplicates}종목 제외`);
  if (result.skippedOtherMarket) parts.push(`다른 시장 ${result.skippedOtherMarket}종목 제외`);
  return parts.join(" · ");
}

/** 국장·미장 공용: 관심종목·BT 유니버스(JSON/CSV) 일괄 가져오기 + 50종목 상한·실시간 구독 칸 안내. */
export function UniverseBulkImport({ value, onChange }: UniverseBulkImportProps) {
  const [text, setText] = useState("");
  const [open, setOpen] = useState(false);
  const [message, setMessage] = useState<{ tone: "ok" | "error"; text: string } | null>(null);
  const [keys, setKeys] = useState<RealtimeKeysResponse | null>(null);
  const [keysError, setKeysError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let cancelled = false;
    getRealtimeKeys()
      .then((response) => { if (!cancelled) setKeys(response); })
      .catch((error: unknown) => { if (!cancelled) setKeysError(error instanceof Error ? error.message : "실시간 구독 현황을 불러오지 못했습니다."); });
    return () => { cancelled = true; };
  }, []);

  const market = watchBotMarketForStocks(value);
  const jobMarket: WatchBotImportMarket | null = market === "kr" || market === "us" ? market : null;
  const advice = useMemo(() => computeSlotAdvice(keys, value.length, jobMarket), [keys, value.length, jobMarket]);
  const pct = Math.min(100, Math.round((value.length / MAX_WATCH_BOT_STOCKS_PER_JOB) * 100));

  const apply = (result: ImportMergeResult) => {
    if (result.applied) onChange(result.stocks);
    setMessage({ tone: result.applied ? "ok" : "error", text: describe(result) });
  };

  const importWatchlist = async (target: WatchBotImportMarket) => {
    setBusy(true);
    try {
      let incoming: WatchBotStock[] = [];
      if (target === "kr") {
        const response = await getDomesticTrendWatchlist();
        if (response.status !== "success") throw new Error(response.message ?? "관심종목을 불러오지 못했습니다.");
        incoming = (response.data?.entries ?? []).map((entry) => ({
          code: entry.code, name: entry.name, exchange: entry.exchange ?? undefined, exchange_name: entry.exchange_name,
        }));
      } else {
        const response = await getOverseasTrendWatchlist();
        if (response.status !== "success") throw new Error(response.message ?? "관심종목을 불러오지 못했습니다.");
        incoming = (response.data?.entries ?? []).map((entry) => ({
          code: entry.symbol, name: entry.name, exchange: entry.exchange.toLowerCase(),
        }));
      }
      if (incoming.length === 0) {
        setMessage({ tone: "error", text: "관심종목이 비어 있습니다." });
        return;
      }
      apply(mergeImportedStocks(value, incoming, { filterMarket: target }));
    } catch (error) {
      setMessage({ tone: "error", text: error instanceof Error ? error.message : "관심종목을 불러오지 못했습니다." });
    } finally {
      setBusy(false);
    }
  };

  const importText = () => {
    const parsed = parseUniverseInput(text);
    if (!parsed.ok) {
      setMessage({ tone: "error", text: parsed.error });
      return;
    }
    const merged = mergeImportedStocks(value, parsed.stocks, { declaredMarket: parsed.market });
    apply(merged);
    if (merged.applied) setText("");
  };

  return (
    <div style={{ display: "grid", gap: "var(--ds-space-xs)" }}>
      <div role="status" aria-label="작업당 종목 수" style={{ display: "grid", gap: 4 }}>
        <div style={{ display: "flex", justifyContent: "space-between" }}>
          <span className="ds-caption">선택 종목 {value.length} / {MAX_WATCH_BOT_STOCKS_PER_JOB}종목</span>
          {advice.overCap ? <span className="ds-caption" style={{ color: "var(--ds-danger, #c00)" }}>상한 초과 — 저장할 수 없습니다</span> : null}
        </div>
        <progress max={MAX_WATCH_BOT_STOCKS_PER_JOB} value={Math.min(value.length, MAX_WATCH_BOT_STOCKS_PER_JOB)} aria-valuenow={pct} style={{ width: "100%" }} />
        {advice.providers.length > 0 ? (
          <span className="ds-caption">
            실시간 구독 여유(실전 종목당 체결+호가 2칸 기준):{" "}
            {advice.providers.map((usage) => `${usage.provider === "ls" ? "LS" : "한투"} ${usage.freeSlots}칸`).join(" · ")}
          </span>
        ) : keysError ? (
          <span className="ds-caption">실시간 구독 현황을 확인하지 못했습니다: {keysError}</span>
        ) : null}
        {advice.warnings.map((warning) => (
          <span key={warning} className="ds-caption" role="alert" style={{ color: "var(--ds-warning, #b60)" }}>{warning}</span>
        ))}
      </div>
      <div style={{ display: "flex", gap: "var(--ds-space-xs)", flexWrap: "wrap" }}>
        <button type="button" className="ds-btn ds-btn--utility" disabled={busy || market === "us" || market === "mixed"} onClick={() => void importWatchlist("kr")}>
          관심종목 가져오기 (국장)
        </button>
        <button type="button" className="ds-btn ds-btn--utility" disabled={busy || market === "kr" || market === "mixed"} onClick={() => void importWatchlist("us")}>
          관심종목 가져오기 (미장)
        </button>
        <button type="button" className="ds-btn ds-btn--utility" onClick={() => setOpen((prev) => !prev)}>
          유니버스 JSON/CSV 가져오기
        </button>
      </div>
      {market === "kr" || market === "us" ? (
        <span className="ds-caption">{market === "kr" ? "국장" : "미장"} 작업입니다. 다른 시장 종목은 가져오지 않습니다.</span>
      ) : null}
      {open ? (
        <div style={{ display: "grid", gap: "var(--ds-space-xs)" }}>
          <textarea
            className="ds-input"
            rows={5}
            value={text}
            onChange={(event) => setText(event.target.value)}
            placeholder={'BT 유니버스 JSON(universe-snapshot) 또는 CSV (code,name,exchange)'}
            aria-label="유니버스 JSON 또는 CSV"
          />
          <div>
            <button type="button" className="ds-btn ds-btn--utility" disabled={!text.trim()} onClick={importText}>가져오기</button>
          </div>
        </div>
      ) : null}
      {message ? (
        <span role={message.tone === "error" ? "alert" : "status"} className="ds-caption" style={{ color: message.tone === "error" ? "var(--ds-danger, #c00)" : undefined }}>
          {message.text}
        </span>
      ) : null}
    </div>
  );
}
