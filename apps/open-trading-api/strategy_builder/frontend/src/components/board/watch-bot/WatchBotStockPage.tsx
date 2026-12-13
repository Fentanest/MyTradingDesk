"use client";

import { normalizeDomesticStockCode } from "@/lib/domestic-stock-code";
import Link from "next/link";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ArrowLeft, RefreshCw } from "@/generated/frontend-shared/ui/icons";
import { validWatchBotPriceLines, watchBotMarket } from "@/lib/watch-bot/stock-chart";
import { BoardShell } from "@/components/board/BoardShell";
import { useDsTheme } from "@/components/board/use-ds-theme";
import { VIBadge } from "@/components/markets/shared/VIBadge";
import { useActiveVIs, viUnverifiedFor } from "@/components/markets/shared/useMarketRealtimeAlerts";
import { useViewportMode } from "@/hooks/useViewportMode";
import { getWatchBotStockDetail, upsertWatchBotJournal } from "@/lib/api/watch-bot";
import { watchBotFillCostStatus } from "@/lib/watch-bot/analytics";
import {
  formatCount,
  formatMoney,
  formatSignedMoney,
  formatSignedPercent,
} from "@/lib/watch-bot/format";
import { WATCH_BOT_WORKSPACE_KIND } from "@/lib/watch-bot-profile";
import type { WatchBotStockDetailData } from "@/types/watch-bot";
import { WatchBotExplainPanel } from "./WatchBotExplainPanel";
import { WatchBotStockChart } from "./WatchBotStockChart";
import { useVisiblePolling } from "./useVisiblePolling";
import { formatWatchBotTime as formatDateTime, watchBotSyncLabel, watchBotErrorMessage, watchBotErrorText, watchBotStatusLabel, watchBotMessage } from "./workspace-display";

function Metric({
  label,
  value,
  hint,
}: {
  label: string;
  value: string;
  hint?: string;
}) {
  return (
    <div className="ds-stat">
      <span className="ds-stat-label">{label}</span>
      <strong className="ds-data-md">{value}</strong>
      {hint ? <span className="ds-caption">{hint}</span> : null}
    </div>
  );
}

function Group({
  title,
  children,
}: {
  title: string;
  children: React.ReactNode;
}) {
  return (
    <div className="ds-card">
      <strong>{title}</strong>
      <div className="ds-grid-2" style={{ marginTop: 10 }}>
        {children}
      </div>
    </div>
  );
}

export function WatchBotStockPage({
  jobId,
  stockCode,
}: {
  jobId: string;
  stockCode: string;
}) {
  return <StockDetail key={`${jobId}:${stockCode}`} jobId={jobId} stockCode={stockCode} />;
}

function StockDetail({
  jobId,
  stockCode,
}: {
  jobId: string;
  stockCode: string;
}) {
  const [theme, toggleTheme] = useDsTheme();
  const [detail, setDetail] = useState<WatchBotStockDetailData | null>(null);
  const [phase, setPhase] = useState<"pending" | "ready" | "failed">("pending");
  const [stale, setStale] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [syncedAt, setSyncedAt] = useState<number | null>(null);
  const [eventLevel, setEventLevel] = useState("all");
  const [journalId, setJournalId] = useState("");
  const [journalThesis, setJournalThesis] = useState("");
  const [journalEvidence, setJournalEvidence] = useState("");
  const [journalScreenshots, setJournalScreenshots] = useState("");
  const [journalPostmortem, setJournalPostmortem] = useState("");
  const [journalComparedStrategies, setJournalComparedStrategies] = useState("");
  const [journalSaving, setJournalSaving] = useState(false);
  const [journalError, setJournalError] = useState<string | null>(null);
  const viewportMode = useViewportMode();
  const requestVersion = useRef(0);
  const mounted = useRef(true);
  const detailRef = useRef<WatchBotStockDetailData | null>(null);
  const inFlight = useRef<Promise<void> | null>(null);
  const activeVIs = useActiveVIs();
  const viCode = normalizeDomesticStockCode(stockCode);
  const stockVI = activeVIs.byCode.get(stockCode) ?? (viCode ? activeVIs.byCode.get(viCode) : null) ?? null;

  const refresh = useCallback(
    (background: boolean): Promise<void> => {
      if (inFlight.current) return inFlight.current;
      const version = ++requestVersion.current;
      const request = Promise.resolve().then(async () => {
      if (!background)
        setPhase((current) => (detailRef.current ? current : "pending"));
      try {
        const next = await getWatchBotStockDetail(
          WATCH_BOT_WORKSPACE_KIND,
          jobId,
          stockCode,
        );
        if (!mounted.current || version !== requestVersion.current) return;
        detailRef.current = next;
        setDetail(next);
        setPhase("ready");
        setStale(false);
        setError(null);
        setSyncedAt(Date.now());
      } catch (reason) {
        if (!mounted.current || version !== requestVersion.current) return;
        setPhase(detailRef.current ? "ready" : "failed");
        setStale(Boolean(detailRef.current));
        setError(
          watchBotErrorMessage(reason, "종목 상세 조회 실패"),
        );
      } finally {
        if (version === requestVersion.current) inFlight.current = null;
      }
      });
      inFlight.current = request;
      return request;
    },
    [jobId, stockCode],
  );
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      requestVersion.current += 1;
      inFlight.current = null;
    };
  }, []);
  useEffect(() => {
    detailRef.current = detail;
  }, [detail]);
  useVisiblePolling(refresh);

  const stock = detail?.stock;
  const levels = useMemo(
    () =>
      [...new Set((detail?.events ?? []).map((event) => event.level))].sort(),
    [detail],
  );
  const events = useMemo(
    () =>
      (detail?.events ?? []).filter(
        (event) => eventLevel === "all" || event.level === eventLevel,
      ),
    [detail, eventLevel],
  );
  const status = watchBotSyncLabel(phase, stale, syncedAt);
  const jobHref = `/watch-bot/jobs/${encodeURIComponent(jobId)}`;
  const resetJournal = useCallback(() => {
    setJournalId("");
    setJournalThesis("");
    setJournalEvidence("");
    setJournalScreenshots("");
    setJournalPostmortem("");
    setJournalComparedStrategies("");
    setJournalError(null);
  }, []);
  const saveJournal = useCallback(async () => {
    setJournalSaving(true);
    setJournalError(null);
    try {
      await upsertWatchBotJournal(WATCH_BOT_WORKSPACE_KIND, jobId, {
        id: journalId || undefined,
        stock_code: stockCode,
        compared_strategy_ids: journalComparedStrategies.split("\n").map((row) => row.trim()).filter(Boolean),
        thesis: journalThesis,
        evidence: journalEvidence.split("\n").map((row) => row.trim()).filter(Boolean),
        screenshot_refs: journalScreenshots.split("\n").map((row) => row.trim()).filter(Boolean),
        postmortem: journalPostmortem,
      });
      resetJournal();
      await refresh(true);
    } catch (reason) {
      setJournalError(watchBotErrorMessage(reason, "매매 기록 저장 실패"));
    } finally {
      setJournalSaving(false);
    }
  }, [jobId, journalComparedStrategies, journalEvidence, journalId, journalPostmortem, journalScreenshots, journalThesis, refresh, resetJournal, stockCode]);

  return (
    <BoardShell
      title={stock?.name ?? stockCode}
      subtitle={`${WATCH_BOT_WORKSPACE_KIND === "live-order" ? "실전" : "모의"} · 종목 상세`}
      active="/watch-bot"
      market={watchBotMarket(detail?.currency)}
      theme={theme}
      onToggleTheme={toggleTheme}
      status={
        <span className="ds-row ds-data-sm" role="status">
          <span
            className={`ds-dot ${phase === "ready" && !stale ? "ds-dot--live" : "ds-dot--warn"}`}
          />
          {status}
        </span>
      }
    >
      <p className="ds-caption ds-board-status-inline" role="status">{status}</p>
      <div className="ds-card">
        <div className="ds-card-head">
          <div>
            <Link href={jobHref} className="ds-row ds-caption">
              <ArrowLeft className="ds-icon ds-icon--sm" /> 작업 상세
            </Link>
            <div className="ds-row" style={{ marginTop: 6, flexWrap: "wrap" }}>
              <strong className="ds-data-lg" style={{ wordBreak: "keep-all" }}>{stock?.name ?? stockCode}</strong>
              <span className="ds-badge ds-badge--muted">{stockCode}</span>
              <VIBadge vi={stockVI} unverified={detail?.currency === "KRW" && viUnverifiedFor(activeVIs, detail?.market_session)} />
              {stock?.last_price != null ? (
                <span className="ds-data-md">
                  {formatMoney(stock.last_price, detail?.currency)}
                </span>
              ) : null}
            </div>
            <p className="ds-caption">
              {detail?.job_name ?? jobId} · 현재 자산{" "}
              {formatMoney(detail?.performance.current_equity, detail?.currency)} · 누적{" "}
              {formatSignedPercent(detail?.performance.total_return_pct)}
            </p>
          </div>
          <button
            type="button"
            className="ds-btn ds-btn--sm ds-btn--utility"
            onClick={() => void refresh(false)}
          >
            <RefreshCw className="ds-icon ds-icon--sm" /> 새로고침
          </button>
        </div>
      </div>
      {error ? (
        <div
          className="ds-card"
          style={{ color: "var(--ds-danger)", borderColor: "var(--ds-danger)", overflowWrap: "anywhere" }}
        >
          {error}
          {stale ? " · 마지막 성공 데이터를 유지합니다." : ""}
        </div>
      ) : null}
      {detail?.job_last_error ? (
        <div className="ds-card" style={{ color: "var(--ds-danger)", borderColor: "var(--ds-danger)", overflowWrap: "anywhere" }}>
          <strong>작업 실행 오류</strong>
          <p className="ds-caption">{watchBotErrorText(detail.job_last_error)}</p>
          {detail.job_last_error !== watchBotErrorText(detail.job_last_error) ? (
              <details>
                <summary>오류 원문</summary>
                <pre style={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>{detail.job_last_error}</pre>
              </details>
            ) : null}
        </div>
      ) : null}
      {detail?.job_buy_halt ? (
        <div className="ds-card" style={{ color: "var(--ds-danger)", borderColor: "var(--ds-danger)", overflowWrap: "anywhere" }}>
          <strong>매수 보류</strong>
          <p className="ds-caption">{watchBotMessage(detail.job_buy_halt.reason)} · {formatDateTime(detail.job_buy_halt.since)}부터</p>
        </div>
      ) : null}
      {(detail?.ownership_issues ?? []).map((issue) => (
        <div
          key={`${issue.kind}:${issue.stock_code}:${issue.status}`}
          className="ds-card"
          style={{ color: "var(--ds-danger)", borderColor: "var(--ds-danger)", overflowWrap: "anywhere" }}
        >
          <strong>소유권 {watchBotStatusLabel(issue.status)}</strong>
          <p className="ds-caption">{watchBotMessage(issue.message)}</p>
          <p className="ds-caption">
            작업 {issue.job_owned_quantity}주 · 같은 계좌 작업 합계 {issue.account_owned_total ?? "—"}주 · 브로커 {issue.broker_quantity ?? "—"}주
            {issue.allocation_ambiguous ? " · 잡별 부족분 배분 불명확" : ""}
          </p>
          <p className="ds-caption">보유 귀속 확인 필요. 워치봇 작업 목록에서 귀속을 정하거나 직접 청산하세요.</p>
        </div>
      ))}
      {!detail || !stock ? (
        <div className="ds-card">
          <div className="ds-empty">
            {phase === "failed"
              ? "조회 실패 · 표시할 자료가 없습니다."
              : "종목 상세를 불러오는 중입니다."}
          </div>
        </div>
      ) : (
        <>
          <div className="ds-card">
            <div className="ds-card-head">
              <div>
                <strong>가격 차트</strong>
                <p className="ds-caption">
                  분봉·일봉·주봉·월봉 · 거래소별 매수·매도 체결
                </p>
              </div>
            </div>
            <WatchBotStockChart
              key={`${stockCode}:${detail.currency}:${detail.market_session}`}
              jobId={jobId}
              code={stockCode}
              market={watchBotMarket(detail.currency)}
              exchange={stock.exchange ?? undefined}
              session={detail.market_session ?? (detail.currency === "USD" ? "regular" : "J")}
              theme={theme}
              fills={detail.fills}
              signalTimeframe={detail.signal_timeframe}
              priceLines={validWatchBotPriceLines([
                { price: stock.strategy_avg_entry_price, label: "평단", kind: "avg" },
                { price: stock.protect?.exit_level, label: "보호 청산", kind: "protect" },
                { price: detail.protective_stop_price, label: "손절", kind: "stop" },
                { price: detail.protective_take_profit_price, label: "익절", kind: "take" },
                { price: stock.trailing_reference_price, label: "추적 기준", kind: "trail" },
              ])}
            />
          </div>
          <WatchBotExplainPanel explain={stock.last_explain} market={watchBotMarket(detail.currency)} />
          <div className="ds-card">
            <div className="ds-card-head">
              <strong>최근 차단·거절 이력</strong>
            </div>
            {(detail.recent_blocks ?? []).length === 0 ? (
              <div className="ds-empty">최근 차단·거절 기록이 없습니다.</div>
            ) : (
              <ul style={{ listStyle: "none", padding: 0, margin: 0, display: "grid", gap: 8 }}>
                {(detail.recent_blocks ?? []).map((block) => (
                  <li key={`${block.first_seen_at}:${block.signal_label}:${block.status}`} style={{ overflowWrap: "anywhere" }}>
                    <strong>{watchBotStatusLabel(block.signal_label)} · {watchBotStatusLabel(block.status)}</strong>
                    {block.count > 1 ? ` · ${block.count}회 반복` : ""}
                    <div className="ds-caption">
                      최근 {formatDateTime(block.timestamp)} · 최초 {formatDateTime(block.first_seen_at)}
                    </div>
                    <div className="ds-caption">{watchBotMessage(block.message)}</div>
                  </li>
                ))}
              </ul>
            )}
          </div>
          <div className="ds-grid-4">
            <Metric
              label="전략 평가금액"
              value={formatMoney(stock.strategy_market_value, detail.currency)}
            />
            <Metric
              label="미실현손익"
              value={formatSignedMoney(stock.strategy_unrealized_pnl, detail.currency)}
            />
            <Metric
              label="실현손익"
              value={formatSignedMoney(stock.strategy_realized_pnl, detail.currency)}
            />
            <Metric
              label="보유 / 전략 수량"
              value={`${formatCount(stock.holding_qty)} / ${formatCount(stock.strategy_qty)}`}
            />
          </div>
          <div className="ds-card">
            <div className="ds-card-head">
              <div>
                <strong>매매 기록 · {detail.journal_entries.length}</strong>
                <p className="ds-caption">전략 비교와 매매 근거를 기록합니다.</p>
              </div>
              {journalId ? <button type="button" className="ds-btn ds-btn--sm ds-btn--utility" onClick={resetJournal}>새 기록</button> : null}
            </div>
            <div className="ds-grid-2">
              <label className="ds-field">
                <span className="ds-label">투자 논지</span>
                <textarea className="ds-input" rows={4} value={journalThesis} onChange={(event) => setJournalThesis(event.target.value)} />
              </label>
              <label className="ds-field">
                <span className="ds-label">사후 평가</span>
                <textarea className="ds-input" rows={4} value={journalPostmortem} onChange={(event) => setJournalPostmortem(event.target.value)} />
              </label>
              <label className="ds-field">
                <span className="ds-label">근거 · 한 줄에 하나</span>
                <textarea className="ds-input" rows={4} value={journalEvidence} onChange={(event) => setJournalEvidence(event.target.value)} />
              </label>
              <label className="ds-field">
                <span className="ds-label">스크린샷 주소 · 한 줄에 하나</span>
                <textarea className="ds-input" rows={4} value={journalScreenshots} onChange={(event) => setJournalScreenshots(event.target.value)} />
              </label>
              <label className="ds-field">
                <span className="ds-label">비교 전략 번호 · 한 줄에 하나</span>
                <textarea className="ds-input" rows={3} value={journalComparedStrategies} onChange={(event) => setJournalComparedStrategies(event.target.value)} />
              </label>
            </div>
            {journalError ? <p className="ds-caption" style={{ color: "var(--ds-danger)" }}>{journalError}</p> : null}
            <div className="ds-row" style={{ marginTop: 10 }}>
              <button type="button" className="ds-btn ds-btn--primary" disabled={journalSaving} onClick={() => void saveJournal()}>
                {journalSaving ? "저장 중" : journalId ? "기록 수정" : "기록 추가"}
              </button>
            </div>
            <div className="ds-grid-2" style={{ marginTop: 12 }}>
              {detail.journal_entries.map((entry) => (
                <article className="ds-card" key={entry.id}>
                  <div className="ds-card-head">
                    <div><strong>{entry.strategy_id || "전략 ID 없음"}</strong><div className="ds-caption">{formatDateTime(entry.updated_at)}</div></div>
                    <button type="button" className="ds-btn ds-btn--sm ds-btn--utility" onClick={() => {
                      setJournalId(entry.id);
                      setJournalThesis(entry.thesis);
                      setJournalEvidence(entry.evidence.join("\n"));
                      setJournalScreenshots(entry.screenshot_refs.join("\n"));
                      setJournalPostmortem(entry.postmortem);
                      setJournalComparedStrategies(entry.compared_strategy_ids.join("\n"));
                      setJournalError(null);
                    }}>편집</button>
                  </div>
                  {entry.compared_strategy_ids.length ? <p className="ds-caption">비교: {entry.compared_strategy_ids.join(", ")}</p> : null}
                  {entry.thesis ? <p>{entry.thesis}</p> : null}
                  {entry.evidence.length ? <ul>{entry.evidence.map((line) => <li key={line}>{line}</li>)}</ul> : null}
                  {entry.screenshot_refs.length ? <div className="ds-caption">스크린샷: {entry.screenshot_refs.map((reference, index) => <span key={`${reference}-${index}`}>{index ? " · " : ""}{reference}</span>)}</div> : null}
                  {entry.postmortem ? <p className="ds-caption">사후 평가: {entry.postmortem}</p> : null}
                </article>
              ))}
              {detail.journal_entries.length === 0 ? <div className="ds-empty">매매 기록이 없습니다.</div> : null}
            </div>
          </div>
          <div className="ds-grid-3">
            <Group title="포지션">
              <Metric
                label="보유 평가"
                value={formatMoney(stock.holding_eval_amount, detail.currency)}
              />
              <Metric
                label="보유 매입"
                value={formatMoney(stock.holding_purchase_amount, detail.currency)}
              />
              <Metric
                label="보유 비중"
                value={
                  stock.holding_ratio_pct == null
                    ? "—"
                    : `${stock.holding_ratio_pct.toFixed(2)}%`
                }
                hint={stock.holding_ratio_basis === "evaluation" ? "평가금액 기준" : stock.holding_ratio_basis === "purchase" ? "매입금액 기준" : undefined}
              />
              <Metric
                label="전략 평균단가"
                value={formatMoney(stock.strategy_avg_entry_price, detail.currency)}
              />
              <Metric
                label="전략 원가"
                value={formatMoney(stock.strategy_cost_amount, detail.currency)}
              />
              <Metric
                label="종결 거래"
                value={formatCount(stock.strategy_closed_trades)}
              />
            </Group>
            <Group title="신호·레짐">
              <Metric
                label="최근 신호"
                value={watchBotStatusLabel(stock.last_signal_action ?? "HOLD")}
                hint={formatDateTime(stock.last_signal_at)}
              />
              <Metric
                label="신호 강도"
                value={
                  stock.last_signal_strength == null
                    ? "—"
                    : stock.last_signal_strength.toFixed(2)
                }
                hint={watchBotMessage(stock.last_signal_reason)}
              />
              <Metric
                label="레짐"
                value={watchBotStatusLabel(stock.current_regime)}
                hint={
                  stock.current_regime_score == null
                    ? undefined
                    : `점수 ${stock.current_regime_score.toFixed(2)}`
                }
              />
              <Metric
                label="트레일"
                value={stock.trailing_active ? "활성" : "대기"}
                hint={formatMoney(stock.trailing_reference_price, detail.currency)}
              />
              <Metric
                label="진입 후 고가 / 저가"
                value={`${formatMoney(stock.strategy_peak_price, detail.currency)} / ${formatMoney(stock.strategy_trough_price, detail.currency)}`}
              />
              <Metric
                label="장 시작 가격 범위"
                value={`${formatMoney(stock.opening_range_low, detail.currency)} – ${formatMoney(stock.opening_range_high, detail.currency)}`}
                hint={
                  stock.opening_range_range_pct == null
                    ? undefined
                    : `${stock.opening_range_range_pct.toFixed(2)}%`
                }
              />
            </Group>
            <Group title="주문 상태">
              <Metric
                label="미체결 수량"
                value={formatCount(stock.pending_qty)}
              />
              <Metric
                label="최근 액션"
                value={watchBotStatusLabel(stock.last_order_action)}
              />
              <Metric
                label="최근 상태"
                value={watchBotStatusLabel(stock.last_order_status)}
              />
              <Metric
                label="최근 주문"
                value={formatDateTime(stock.last_order_at)}
              />
              <Metric
                label="최근 시도"
                value={formatDateTime(stock.last_attempt_at)}
              />
              <Metric
                label="주문 번호"
                value={stock.last_order_id ?? "—"}
                hint={watchBotMessage(stock.last_order_message)}
              />
            </Group>
          </div>
          <div className="ds-card ds-card--flush">
            <div className="ds-card-head">
              <div>
                <strong>주문 처리 이력 · {detail.order_timeline.length}</strong>
                <p className="ds-caption">주문 접수·체결·취소 및 확인 상태</p>
              </div>
            </div>
            <div className="ds-table-scroll">
              <table className="ds-table">
                <thead>
                  <tr>
                    <th>시각</th>
                    <th>단계 / 상태</th>
                    <th>요청 번호</th>
                    <th>브로커 주문</th>
                    <th className="ds-t-right">체결 / 잔량</th>
                    <th>구분</th>
                  </tr>
                </thead>
                <tbody>
                  {detail.order_timeline.length === 0 ? (
                    <tr><td colSpan={6} className="ds-empty">주문 처리 기록이 없습니다.</td></tr>
                  ) : detail.order_timeline.map((entry) => (
                    <tr key={entry.id}>
                      <td>{formatDateTime(entry.timestamp)}</td>
                      <td>{watchBotStatusLabel(entry.phase)}<div className="ds-caption">{watchBotStatusLabel(entry.status)}</div></td>
                      <td>{entry.client_intent_id ?? "—"}</td>
                      <td>{entry.order_id ?? "—"}<div className="ds-caption">{watchBotStatusLabel(entry.provider)} / {watchBotStatusLabel(entry.profile)}</div></td>
                      <td className="ds-t-right">{formatCount(entry.quantity)} / {formatCount(entry.remaining_quantity)}</td>
                      <td>{watchBotStatusLabel(entry.source)}<div className="ds-caption">{watchBotMessage(entry.message)}</div></td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
          <div className="ds-card ds-card--flush">
            <div className="ds-card-head">
              <strong>체결 / 주문 이력 · {detail.fills.length}</strong>
              <span className="ds-caption">증권사 내역 확인 상태 포함</span>
            </div>
            <div className="ds-table-scroll">
              <table className="ds-table">
                <thead>
                  <tr>
                    <th>시각</th>
                    <th>방향</th>
                    <th className="ds-t-right">수량</th>
                    <th className="ds-t-right">체결가</th>
                    <th className="ds-t-right">실현손익</th>
                    <th className="ds-t-right">비용</th>
                    <th>주문 / 내역 확인</th>
                  </tr>
                </thead>
                <tbody>
                  {detail.fills.length === 0 ? (
                    <tr>
                      <td colSpan={7} className="ds-empty">
                        체결 기록이 없습니다.
                      </td>
                    </tr>
                  ) : (
                    detail.fills.map((fill) => {
                      const cost = watchBotFillCostStatus(fill);
                      return (
                      <tr key={fill.id}>
                        <td>{formatDateTime(fill.timestamp)}</td>
                        <td>
                          <span
                            className={`ds-badge ds-direction-info ${fill.side === "BUY" ? "ds-badge--up" : "ds-badge--down"}`}
                          >
                            {fill.side === "BUY" ? "매수" : "매도"}
                          </span>
                        </td>
                        <td className="ds-t-right">
                          {formatCount(fill.quantity)}
                        </td>
                        <td className="ds-t-right">{formatMoney(fill.price, detail.currency)}</td>
                        <td className="ds-t-right">
                          {formatSignedMoney(fill.realized_pnl, detail.currency)}
                        </td>
                        <td className="ds-t-right">
                          {cost.status === "none" ? (
                            <span className="ds-muted">—</span>
                          ) : (
                            <>
                              <span
                                className={`ds-badge ${cost.status === "unconfirmed" ? "ds-badge--muted" : "ds-badge--solid"}`}
                              >
                                {cost.label}
                              </span>
                              {cost.settlementDiff != null && cost.settlementDiff !== 0 ? (
                                <div className="ds-caption">
                                  추정 대비{" "}
                                  {formatSignedMoney(cost.settlementDiff, detail.currency)}
                                </div>
                              ) : null}
                            </>
                          )}
                        </td>
                        <td>
                          {fill.order_id ?? "—"}
                          <div className="ds-caption">
                            {watchBotStatusLabel(fill.reconciliation_status)}
                          </div>
                        </td>
                      </tr>
                      );
                    })
                  )}
                </tbody>
              </table>
            </div>
          </div>
          <div className="ds-card ds-card--flush">
            <div className="ds-card-head">
              <strong>
                종목 이벤트 · {events.length}/{detail.events.length}
              </strong>
              <select
                className="ds-select"
                value={eventLevel}
                onChange={(event) => setEventLevel(event.target.value)}
              >
                <option value="all">전체 레벨</option>
                {levels.map((level) => (
                  <option key={level} value={level}>{watchBotStatusLabel(level)}</option>
                ))}
              </select>
            </div>
            <div className={viewportMode === "mobile" ? "ds-watchbot-card-list" : "ds-table-scroll"}>
              <table className={viewportMode === "mobile" ? "ds-watchbot-card-table ds-watchbot-event-card-table" : "ds-table"}>
                <thead>
                  <tr>
                    <th>시각</th>
                    <th>레벨</th>
                    <th>종류</th>
                    <th>액션</th>
                    <th>메시지</th>
                  </tr>
                </thead>
                <tbody>
                  {events.length === 0 ? (
                    <tr>
                      <td colSpan={5} className="ds-empty">
                        이벤트가 없습니다.
                      </td>
                    </tr>
                  ) : (
                    events.map((event) => (
                      <tr key={event.id}>
                        <td data-label="시각">{formatDateTime(event.timestamp)}</td>
                        <td data-label="레벨">{watchBotStatusLabel(event.level)}</td>
                        <td data-label="종류">{watchBotStatusLabel(event.kind)}</td>
                        <td data-label="액션">{watchBotStatusLabel(event.action)}</td>
                        <td data-label="메시지">{watchBotMessage(event.message)}</td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          </div>
        </>
      )}
    </BoardShell>
  );
}
